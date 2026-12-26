package checks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// Item asks to quarantine some files of one finding.
type Item struct {
	ID     int64    `json:"id"`
	Remove []string `json:"remove"` // members' rel_paths; the rest are kept
}

// Left is a file an action left where it was, and why.
type Left struct {
	RelPath string `json:"rel_path"`
	Reason  string `json:"reason"`
}

// MoveResult is what Quarantine, Restore or a purge did.
type MoveResult struct {
	Done  int    `json:"done"`
	Bytes int64  `json:"bytes"`
	Left  []Left `json:"left"`
}

// Reasons a file is left in place.
const (
	whyChanged     = "It changed since the check ran. Run the check again."
	whyHandled     = "It was dismissed or handled already."
	whyBusy        = "A promote is writing into its folder. Try again when it finishes."
	whyDamaged     = "It's damaged: its contents aren't the ones SD2NAS archived. See Silent damage."
	whyUnread      = "SD2NAS couldn't read it, so it can't tell whether it's damaged. Check the file's permissions, then try again."
	whyKeptGone    = "The copy to keep is no longer in the archive."
	whyKeptChanged = "The copy to keep changed since the last scan. Rescan the archive, then try again."
	whyKeptUnread  = "SD2NAS couldn't read the copy to keep. Check that file's permissions, rescan the archive, then try again."
	whyLastCopy    = "It's the last copy of this file in the archive."
	whyKeptBad     = "The copy to keep is damaged, so this may be the last healthy one. See Silent damage."
	whyOthersBad   = "Every other copy of this file in the archive is damaged, so this may be the last healthy one. See Silent damage."
	whyOthersOdd   = "The other copies of this file changed since the last scan or can't be read. Rescan the archive, then try again."
	whyLastGood    = "The copy in the archive is damaged, so this may be the last healthy one. See Silent damage."
	whyBothBad     = "Both this copy and the one in the archive are damaged. First check whether the card or a backup still has a good copy. If not, compare the two (Silent damage names the one in the archive): SD2NAS can't tell which is better. If this one is better, restore it. " + byHand
	whyBothBadEdit = "Both this copy and the one in the archive are damaged. First check whether the card or a backup still has a good copy. If not, compare the two (Silent damage names the one in the archive): SD2NAS can't tell which is better. If this one is better, copy it over the one in the archive. An original has the date from before the change, so that undoes the change for this file. If the copy gets a new modified time, the next scan accepts it as it is, damage included, and the card counts as safe to format. " + byHand
	whyOnlyBad     = "It's damaged, and the copy in the archive is gone. First check whether the card or a backup still has a good copy. If not, this may be all that's left of the file: restore it to keep it. " + byHand
	whyOtherDisk   = "The quarantine folder is on another disk, so it can't be moved there."
	whyTaken       = "Something else is at its old path now."
	whyQGone       = "It's no longer in the quarantine folder."
	whyQChanged    = "Its quarantined file changed size."
	whyChange      = "It belongs to a %s change, so it isn't restored by itself: Revert on the Fixed tab of Folder/date mismatch brings an original back. A copy a revert set aside can only be purged."
)

// byHand is how the owner gets rid of a quarantined file no purge deletes.
const byHand = "If you don't need it, delete it by hand in Management/SD2NAS/Quarantine/, then purge again to take it off the list."

// lockNames are the archive folder names whose locks cover rel: every
// folder from the one right below Archive/ down to rel's own folder. A
// promote target can be any of them ({name}, {year}/{name},
// {year}/{month}/{name}, or a folder typed in), and name locks only clash
// on the exact name.
func lockNames(rel string) []string {
	parts := strings.Split(strings.TrimPrefix(rel, catalog.ArchiveRoot), "/")
	var out []string
	for i := 1; i < len(parts); i++ {
		out = append(out, catalog.ArchiveRoot+strings.Join(parts[:i], "/"))
	}
	return out
}

// lockFor takes the locks covering every path; ok is false when one is
// held (by a promote).
func (s *Service) lockFor(paths []string) (release func(), ok bool) {
	var names []string
	for _, p := range paths {
		if s.held != nil && s.held(p) {
			return nil, false
		}
		names = append(names, lockNames(p)...)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if s.lock == nil || len(names) == 0 {
		return func() {}, true
	}
	release, err := s.lock(names)
	if err != nil {
		return nil, false
	}
	return release, true
}

// onDisk is a catalogued archive path of content sha with the size and
// modified time the catalog has for it.
type onDisk struct {
	rel     string
	size    int64
	mtime   int64
	primary bool // the asset's own path, not an archive copy
	damaged bool // known to be damaged (silent damage): never the copy to rely on
}

// paths returns the catalogued archive paths of archived content sha;
// nil when the asset is gone or no longer archived.
func (s *Service) paths(ctx context.Context, sha string) ([]onDisk, error) {
	found, err := s.db.AssetsByHash(ctx, []string{sha})
	if err != nil {
		return nil, err
	}
	a, ok := found[sha]
	if !ok || a.State != catalog.StateArchived {
		return nil, nil
	}
	out := []onDisk{{rel: a.RelPath, size: a.Size, mtime: a.Mtime, primary: true}}
	copies, err := s.db.ArchiveCopiesOf(ctx, sha)
	if err != nil {
		return nil, err
	}
	for _, c := range copies {
		out = append(out, onDisk{rel: c.RelPath, size: c.Size, mtime: c.Mtime})
	}
	damage, err := s.db.ArchiveDamagesOf(ctx, sha)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].damaged = slices.ContainsFunc(damage, func(d catalog.ArchiveDamage) bool { return d.RelPath == out[i].rel })
	}
	return out, nil
}

// anyDamaged reports whether one of a content's archive paths is known to be damaged.
func anyDamaged(ps []onDisk) bool {
	return slices.ContainsFunc(ps, func(d onDisk) bool { return d.damaged })
}

// fitness is whether an archive file can be relied on when another copy
// goes. Of several unfit copies, the highest is the one worth reporting.
type fitness int

const (
	fit          fitness = iota
	unfitGone            // not there
	unfitChanged         // another size, modified time or content than the catalog's: a rescan sorts it out
	unfitUnread          // SD2NAS can't read it
	unfitDamaged
)

// whyKept is why a file stays when the copy to keep is unfit.
func (f fitness) whyKept() string {
	switch f {
	case unfitDamaged:
		return whyKeptBad
	case unfitUnread:
		return whyKeptUnread
	case unfitChanged:
		return whyKeptChanged
	}
	return whyKeptGone
}

// sound says whether the file at d, one of the archive paths ps of content
// sha, can be relied on when another copy goes: it is there and not known
// to be damaged. Once any path of the content is damaged, the others are
// read in full before they are trusted.
func (s *Service) sound(ctx context.Context, sha string, d onDisk, ps []onDisk) (fitness, error) {
	if f := s.look(d, false); f != fit {
		return f, nil
	}
	if d.damaged {
		return unfitDamaged, nil
	}
	if !anyDamaged(ps) {
		return fit, nil
	}
	return s.judge(ctx, sha, d)
}

// judge reads the file at d in full: fit when it still holds content sha.
// Damage is recorded.
func (s *Service) judge(ctx context.Context, sha string, d onDisk) (fitness, error) {
	st, err := s.verify(ctx, catalog.ArchiveFile{RelPath: d.rel, SHA256: sha, Size: d.size, Mtime: d.mtime, Damaged: d.damaged})
	switch {
	case errors.Is(err, errUnreadable):
		s.log.Warn("an archive file can't be read", "path", d.rel, "err", err)
		return unfitUnread, nil
	case err != nil:
		return unfitUnread, err
	case st == readSame:
		return fit, nil
	case st == readDamaged:
		return unfitDamaged, nil
	}
	return unfitChanged, nil
}

// look says what a stat tells about the file at d: whether it is there with
// its catalogued size (and modified time when exact).
func (s *Service) look(d onDisk, exact bool) fitness {
	fi, err := os.Lstat(s.abs(d.rel))
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return unfitGone
	case err != nil:
		return unfitUnread
	case !fi.Mode().IsRegular():
		return unfitGone
	case fi.Size() != d.size || exact && fi.ModTime().UnixNano() != d.mtime:
		return unfitChanged
	}
	return fit
}

// present reports whether the file at d.rel is there with its catalogued
// size (and modified time when exact).
func (s *Service) present(d onDisk, exact bool) bool { return s.look(d, exact) == fit }

// Quarantine moves the chosen files of findings of check id into the
// quarantine folder, re-checking each one first (Decision 4). A finding
// whose every chosen file moved is resolved.
func (s *Service) Quarantine(ctx context.Context, id string, items []Item) (MoveResult, error) {
	c, ok := s.byID[id]
	if !ok {
		return MoveResult{}, ErrUnknownCheck
	}
	if c.act == actNone {
		return MoveResult{}, badRequest("Nothing from this check can be quarantined.")
	}
	if len(items) == 0 || len(items) > maxIDs {
		return MoveResult{}, badRequest("Pick between 1 and %d findings.", maxIDs)
	}
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	if len(slices.Compact(slices.Sorted(slices.Values(ids)))) != len(ids) {
		return MoveResult{}, badRequest("Each finding can be named once.")
	}
	s.act.Lock()
	defer s.act.Unlock()
	rows, err := s.db.FindingsByID(ctx, id, ids)
	if err != nil {
		return MoveResult{}, err
	}
	res := MoveResult{Left: []Left{}}
	day := s.now().Format("2006-01-02")
	var resolved []int64
	for _, it := range items {
		row, ok := rows[it.ID]
		if !ok {
			for _, p := range it.Remove {
				res.Left = append(res.Left, Left{RelPath: p, Reason: whyChanged})
			}
			continue
		}
		f, err := decodeFinding(row)
		if err != nil {
			return res, err
		}
		remove, keep, err := split(f, it.Remove, c.act)
		if err != nil {
			return res, err
		}
		if row.State != catalog.FindingOpen {
			for _, m := range remove {
				res.Left = append(res.Left, Left{RelPath: m.RelPath, Reason: whyHandled})
			}
			continue
		}
		moved := s.quarantineFinding(ctx, c, f, remove, keep, day, &res)
		if moved == len(remove) {
			resolved = append(resolved, f.ID)
		}
	}
	var errs []error
	if len(resolved) > 0 {
		if _, err := s.db.SetFindingState(context.WithoutCancel(ctx), id, resolved, []string{catalog.FindingOpen}, catalog.FindingResolved, s.now()); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, s.listDamage(context.WithoutCancel(ctx)), s.refresh(context.WithoutCancel(ctx)))
	return res, errors.Join(errs...)
}

// split checks the chosen paths against the finding's members: every one a
// member, at least one, and (unless the check may cull) at least one kept.
func split(f Finding, chosen []string, act action) (remove, keep []Member, err error) {
	if len(chosen) == 0 {
		return nil, nil, badRequest("Pick at least one file of each finding to quarantine.")
	}
	want := map[string]bool{}
	for _, p := range chosen {
		if want[p] {
			return nil, nil, badRequest("A file is named twice.")
		}
		want[p] = true
	}
	for _, m := range f.Members {
		if want[m.RelPath] {
			remove = append(remove, m)
			delete(want, m.RelPath)
		} else {
			keep = append(keep, m)
		}
	}
	if len(want) > 0 {
		return nil, nil, badRequest("A file isn't part of the finding it was sent with.")
	}
	if len(keep) == 0 && (act != actCull || len(f.Members) > 1) {
		return nil, nil, badRequest("Keep at least one file of each finding.")
	}
	return remove, keep, nil
}

// quarantineFinding moves remove (members of f) under the folder locks,
// keeping keep, and returns how many moved.
func (s *Service) quarantineFinding(ctx context.Context, c *check, f Finding, remove, keep []Member, day string, res *MoveResult) int {
	var all []string
	for _, m := range f.Members {
		all = append(all, m.RelPath)
	}
	leave := func(ms []Member, why string) {
		for _, m := range ms {
			res.Left = append(res.Left, Left{RelPath: m.RelPath, Reason: why})
		}
	}
	release, ok := s.lockFor(all)
	if !ok {
		leave(remove, whyBusy)
		return 0
	}
	defer release()

	// Never the last copy: one file to keep must still be in the archive.
	var kept *Member
	worst := unfitGone
	for i, k := range keep {
		ps, err := s.paths(ctx, k.SHA256)
		if err != nil {
			s.log.Error("quarantine: read the copy to keep", "path", k.RelPath, "err", err)
			continue
		}
		j := slices.IndexFunc(ps, func(d onDisk) bool { return d.rel == k.RelPath })
		if j < 0 {
			continue
		}
		state, err := s.sound(ctx, k.SHA256, ps[j], ps)
		if err != nil {
			s.log.Error("quarantine: read the copy to keep", "path", k.RelPath, "err", err)
		}
		if state == fit {
			kept = &keep[i]
			break
		}
		worst = max(worst, state)
	}
	if len(keep) > 0 && kept == nil {
		leave(remove, worst.whyKept())
		return 0
	}
	removing := map[string]bool{}
	for _, m := range remove {
		removing[m.RelPath] = true
	}
	moved := 0
	for _, m := range remove {
		why, err := s.quarantineFile(ctx, c, m, kept, removing, day, res)
		if err != nil {
			s.log.Error("quarantine a file", "path", m.RelPath, "err", err)
			why = "It couldn't be moved: " + err.Error()
		}
		if why != "" {
			res.Left = append(res.Left, Left{RelPath: m.RelPath, Reason: why})
			continue
		}
		moved++
	}
	return moved
}

// quarantineFile moves one file; why is the reason it stayed ("" = moved).
func (s *Service) quarantineFile(ctx context.Context, c *check, m Member, kept *Member, removing map[string]bool, day string, res *MoveResult) (why string, err error) {
	if !archivePath(m.RelPath) {
		return "", fmt.Errorf("%q is not a path inside Archive/", m.RelPath)
	}
	ps, err := s.paths(ctx, m.SHA256)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(ps, func(d onDisk) bool { return d.rel == m.RelPath })
	if i < 0 || !s.present(ps[i], true) {
		return whyChanged, nil
	}
	here := ps[i]
	move := catalog.QuarantineMove{File: catalog.QuarantineFile{CheckID: c.id, Day: day, SHA256: m.SHA256,
		RelPath: m.RelPath, Size: here.size, Mtime: here.mtime, At: s.now()}}
	if kept != nil {
		move.File.KeptSHA256, move.File.KeptRelPath = kept.SHA256, kept.RelPath
	}
	if here.primary {
		// The asset moves to another copy of its content that stays, or
		// (when the check may) leaves the archive.
		worst := fit // of the other copies there
		for _, d := range ps {
			if d.primary || removing[d.rel] || !s.present(d, false) {
				continue
			}
			state, err := s.sound(ctx, m.SHA256, d, ps)
			if err != nil {
				return "", err
			}
			if state != fit {
				worst = max(worst, state)
				continue
			}
			move.NewPrimary = &catalog.ArchiveCopy{RelPath: d.rel, SHA256: m.SHA256, Size: d.size, Mtime: d.mtime}
			break
		}
		if move.NewPrimary == nil {
			switch {
			case worst == unfitDamaged:
				return whyOthersBad, nil
			case worst != fit:
				return whyOthersOdd, nil
			case c.act != actCull:
				return whyLastCopy, nil
			}
			// A culled file counts as dealt with, so a card holding it is safe
			// to format: only when this is what the card held, and not a
			// damaged version of it, known or not (MYPR-652).
			state, err := s.judge(ctx, m.SHA256, here)
			if err != nil {
				return "", err
			}
			switch state {
			case fit:
			case unfitDamaged:
				return whyDamaged, nil
			case unfitUnread:
				return whyUnread, nil
			default:
				return whyChanged, nil
			}
			move.Cull = true
		}
	}
	// The row goes in first, pending (review #2): a stop between the move
	// and its record leaves a trace that New moves back.
	dbctx := context.WithoutCancel(ctx)
	var dst string
	from := 0
	for try := 0; ; try++ {
		qrel, n, err := s.freeQuarantinePath(day, m.RelPath, from)
		if err != nil {
			return "", err
		}
		from = n + 1
		move.File.QPath = qrel
		move.File.ID, err = s.db.AddQuarantineIntent(dbctx, move.File)
		if err != nil {
			if try < 3 {
				continue // a pending row holds that name
			}
			return "", err
		}
		dst = s.abs(qrel)
		if err = os.MkdirAll(filepath.Dir(dst), 0o777); err == nil {
			err = archiveops.MoveNoReplace(s.abs(m.RelPath), dst)
		}
		if err == nil {
			break
		}
		if derr := s.db.DropQuarantine(dbctx, move.File.ID); derr != nil {
			return "", errors.Join(err, derr)
		}
		switch {
		case errors.Is(err, archiveops.ErrTaken) && try < 3:
			continue
		case errors.Is(err, syscall.EXDEV):
			return whyOtherDisk, nil
		}
		return "", err
	}
	if err := s.db.RecordQuarantine(dbctx, move); err != nil {
		if back := archiveops.MoveNoReplace(dst, s.abs(m.RelPath)); back != nil {
			return "", fmt.Errorf("%w; and moving it back from %s failed: %v", err, move.File.QPath, back)
		}
		if derr := s.db.DropQuarantine(dbctx, move.File.ID); derr != nil {
			return "", errors.Join(err, derr)
		}
		if errors.Is(err, catalog.ErrNotFound) || errors.Is(err, catalog.ErrWrongState) {
			return whyChanged, nil
		}
		return "", err
	}
	res.Done++
	res.Bytes += here.size
	return "", nil
}

// freeQuarantinePath is Quarantine/<day>/<rel below Archive/>, with -1, -2 …
// when that name is taken on disk; it tries suffixes from `from` on and
// returns the one it used.
func (s *Service) freeQuarantinePath(day, rel string, from int) (string, int, error) {
	base := catalog.QuarantineRoot + day + "/" + strings.TrimPrefix(rel, catalog.ArchiveRoot)
	dir, name := path.Split(base)
	for n := from; n < from+10000; n++ {
		p := dir + media.SuffixName(name, n)
		if _, err := os.Lstat(s.abs(p)); errors.Is(err, fs.ErrNotExist) {
			return p, n, nil
		} else if err != nil {
			return "", 0, err
		}
	}
	return "", 0, fmt.Errorf("no free name for %s in quarantine", rel)
}

// recoverPending undoes quarantine moves a stop left unconfirmed; the
// catalog never changed for them. Whether the file moved is read from the
// quarantine path itself:
//   - not there: it never moved; only the row goes;
//   - the same file as at its archive path (a stop between moveNoReplace's
//     link and remove): the quarantine name goes;
//   - otherwise it goes back to its archive path (its folder made again if
//     it was removed), never over another file.
//
// A file that can't go back stays, pending and logged.
func (s *Service) recoverPending(ctx context.Context) error {
	rows, err := s.db.PendingQuarantine(ctx)
	if err != nil {
		return err
	}
	for _, f := range rows {
		if !archivePath(f.RelPath) || !quarantinePath(f.QPath) {
			s.log.Error("a pending quarantine row has a path outside the photos share", "id", f.ID)
			continue
		}
		if err := s.undoPending(f); err != nil {
			s.log.Error("a half-quarantined file can't go back; it stays in quarantine", "path", f.RelPath, "qpath", f.QPath, "err", err)
			continue
		}
		if err := s.db.DropQuarantine(ctx, f.ID); err != nil {
			return err
		}
		s.pruneDirs(path.Dir(f.QPath))
	}
	return nil
}

func (s *Service) undoPending(f catalog.QuarantineFile) error {
	q, a := s.abs(f.QPath), s.abs(f.RelPath)
	qi, err := os.Lstat(q)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // it never moved
	}
	if err != nil {
		return err
	}
	if ai, err := os.Lstat(a); err == nil && os.SameFile(qi, ai) {
		if err := os.Remove(q); err != nil {
			return err
		}
		s.log.Warn("removed the second name a stop left in quarantine", "path", f.RelPath, "qpath", f.QPath)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(a), 0o777); err != nil {
		return err
	}
	if err := archiveops.MoveNoReplace(q, a); err != nil {
		return err
	}
	s.log.Warn("moved a file back that a stop left half-quarantined", "path", f.RelPath)
	return nil
}

// Batch is the quarantined files of one check on one day, or of one archive
// change (a Shift times on one folder).
type Batch struct {
	CheckID     string                   `json:"check_id"`
	Day         string                   `json:"day"`
	ChangesetID int64                    `json:"changeset_id,omitempty"`
	Files       []catalog.QuarantineFile `json:"files"`
	Bytes       int64                    `json:"bytes"`
}

// QuarantineList is everything in quarantine, newest day first.
type QuarantineList struct {
	Version uint64  `json:"version"`
	Files   int     `json:"files"`
	Bytes   int64   `json:"bytes"`
	Batches []Batch `json:"batches"`

	LastPurge *PurgeResult `json:"last_purge,omitempty"`
}

// Quarantined lists the quarantine by day and check.
func (s *Service) Quarantined(ctx context.Context) (QuarantineList, error) {
	v := s.Status().Version
	files, err := s.db.QuarantineFiles(ctx)
	if err != nil {
		return QuarantineList{}, err
	}
	out := QuarantineList{Version: v, Batches: []Batch{}}
	if out.LastPurge, err = s.lastPurge(ctx); err != nil {
		return QuarantineList{}, err
	}
	for _, f := range files {
		n := len(out.Batches)
		if n == 0 || out.Batches[n-1].Day != f.Day || out.Batches[n-1].CheckID != f.CheckID || out.Batches[n-1].ChangesetID != f.ChangesetID {
			out.Batches = append(out.Batches, Batch{CheckID: f.CheckID, Day: f.Day, ChangesetID: f.ChangesetID})
			n++
		}
		b := &out.Batches[n-1]
		b.Files = append(b.Files, f)
		b.Bytes += f.Size
		out.Files++
		out.Bytes += f.Size
	}
	return out, nil
}

func (s *Service) quarantineFiles(ctx context.Context, ids []int64) ([]catalog.QuarantineFile, error) {
	if len(ids) == 0 || len(ids) > maxIDs {
		return nil, badRequest("Pick between 1 and %d files.", maxIDs)
	}
	return s.db.QuarantineFilesByID(ctx, ids)
}

// inQuarantine reports whether f's quarantined file is there with its size.
func (s *Service) inQuarantine(f catalog.QuarantineFile) (present, sameSize bool) {
	fi, err := os.Lstat(s.abs(f.QPath))
	if err != nil || !fi.Mode().IsRegular() {
		return false, false
	}
	return true, fi.Size() == f.Size
}

// Restore moves quarantined files ids back to where they were.
func (s *Service) Restore(ctx context.Context, ids []int64) (MoveResult, error) {
	files, err := s.quarantineFiles(ctx, ids)
	if err != nil {
		return MoveResult{}, err
	}
	s.act.Lock()
	defer s.act.Unlock()
	res := MoveResult{Left: []Left{}}
	for _, f := range files {
		why, err := s.restoreFile(ctx, f)
		if err != nil {
			s.log.Error("restore a quarantined file", "path", f.RelPath, "err", err)
			why = "It couldn't be moved back: " + err.Error()
		}
		if why != "" {
			res.Left = append(res.Left, Left{RelPath: f.RelPath, Reason: why})
			continue
		}
		res.Done++
		res.Bytes += f.Size
	}
	return res, errors.Join(s.listDamage(context.WithoutCancel(ctx)), s.refresh(context.WithoutCancel(ctx)))
}

// archivePath reports whether rel is a local path below Archive/ (never
// "..", absolute or empty): the only kind of path a move may touch.
func archivePath(rel string) bool {
	return strings.HasPrefix(rel, catalog.ArchiveRoot) && path.Clean(rel) == rel && filepath.IsLocal(filepath.FromSlash(rel)) && !strings.Contains(rel, "\\")
}

// quarantinePath reports whether q is a clean local path below the
// quarantine folder.
func quarantinePath(q string) bool {
	return strings.HasPrefix(q, catalog.QuarantineRoot) && path.Clean(q) == q && filepath.IsLocal(filepath.FromSlash(q)) && !strings.Contains(q, "\\")
}

func (s *Service) restoreFile(ctx context.Context, f catalog.QuarantineFile) (string, error) {
	if !archivePath(f.RelPath) || !quarantinePath(f.QPath) {
		return "", fmt.Errorf("quarantined file %d has a path outside the photos share", f.ID)
	}
	if f.ChangesetID != 0 {
		// A rewrite's original goes back only with its change's Revert,
		// which also sets the edited copy aside and puts the catalog back.
		return fmt.Sprintf(whyChange, changeName(f)), nil
	}
	release, ok := s.lockFor([]string{f.RelPath})
	if !ok {
		return whyBusy, nil
	}
	defer release()
	if present, same := s.inQuarantine(f); !present {
		return whyQGone, nil
	} else if !same {
		return whyQChanged, nil
	}
	dst := s.abs(f.RelPath)
	if di, err := os.Lstat(dst); err == nil {
		// A restore stopped between moveNoReplace's link and remove leaves
		// the file under both names: finish it by dropping the quarantine name.
		qi, qerr := os.Lstat(s.abs(f.QPath))
		if qerr != nil || !os.SameFile(qi, di) {
			return whyTaken, nil
		}
		if err := os.Remove(s.abs(f.QPath)); err != nil {
			return "", err
		}
		return "", s.finishRestore(ctx, f, dst)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return "", err
	}
	if err := archiveops.MoveNoReplace(s.abs(f.QPath), dst); err != nil {
		switch {
		case errors.Is(err, archiveops.ErrTaken):
			return whyTaken, nil
		case errors.Is(err, syscall.EXDEV):
			return whyOtherDisk, nil
		}
		return "", err
	}
	return "", s.finishRestore(ctx, f, dst)
}

// changeName words the archive change a quarantined file belongs to.
func changeName(f catalog.QuarantineFile) string {
	switch f.CheckID {
	case ShiftTimesLabel:
		return "Shift times"
	case SetDateLabel:
		return "Set date"
	}
	return "change " + strconv.FormatInt(f.ChangesetID, 10)
}

// finishRestore records a file that is back at dst and tidies the quarantine folders.
func (s *Service) finishRestore(ctx context.Context, f catalog.QuarantineFile, dst string) error {
	fi, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	// Once the content is back, damage of a copy that is gone no longer counts.
	damage, err := s.db.ArchiveDamagesOf(ctx, f.SHA256)
	if err != nil {
		return err
	}
	if err := s.db.RecordRestore(context.WithoutCancel(ctx), f.ID, fi.ModTime().UnixNano(), s.now()); err != nil {
		return err // the file is back in Archive/; the indexer records it at its next pass
	}
	s.pruneDirs(path.Dir(f.QPath))
	// Back beside a damaged copy, or in place of one that is gone, it is
	// read at once: a healthy one lifts the "safe to format" block, a damaged
	// one is listed too. So is one that was read in quarantine and found
	// damaged. One that can't be read now stays listed as such, and the block
	// with it (RecordRestore), until a Silent damage run reads it.
	ps, err := s.paths(ctx, f.SHA256)
	if err != nil || len(damage) == 0 && !anyDamaged(ps) && !knownBad(f) {
		return err
	}
	for _, d := range ps {
		if d.rel != f.RelPath {
			continue
		}
		if d.damaged {
			s.unlisted.Store(true)
		}
		if _, err := s.verify(ctx, catalog.ArchiveFile{RelPath: d.rel, SHA256: f.SHA256, Size: d.size, Mtime: d.mtime, Damaged: d.damaged}); err != nil {
			s.log.Warn("read a restored file beside its damaged copy; the next Silent damage run reads it", "path", d.rel, "err", err)
		}
	}
	return nil
}

// pruneDirs removes dir and its parents while they are empty, up to the
// quarantine folder itself (kept).
func (s *Service) pruneDirs(dir string) {
	root := strings.TrimSuffix(catalog.QuarantineRoot, "/")
	for dir != root && strings.HasPrefix(dir, root+"/") {
		if err := os.Remove(s.abs(dir)); err != nil {
			return // not empty (or gone): stop
		}
		dir = path.Dir(dir)
	}
}
