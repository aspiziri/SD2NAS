package checks

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// PurgeJob is what a purge goes by among the checks: Progress.Check,
// Status.Queued and Cancel. It takes its turn in their queue, but is no
// check: it has no summary, no settings and no findings.
const PurgeJob = "purge"

// PurgePlan is what purging some quarantined files would do, as far as that
// can be told without reading them: the purge itself reads each kept copy
// before it deletes anything, and leaves out what turns out damaged.
type PurgePlan struct {
	Purgeable   int                      `json:"purgeable"`
	Bytes       int64                    `json:"bytes"`
	KeptGone    []catalog.QuarantineFile `json:"kept_gone"`    // their kept copy is no longer in the archive: left out
	KeptChanged []catalog.QuarantineFile `json:"kept_changed"` // their kept copy isn't as the last scan saw it, or can't be read: left out
	LastGood    []catalog.QuarantineFile `json:"last_good"`    // the archive's copy is damaged, so they may be the last healthy ones: left out
	BothDamaged []catalog.QuarantineFile `json:"both_damaged"` // damaged, as is the archive's copy: the purge compares the two, and deletes this one only when they are identical
	Missing     int                      `json:"missing"`      // already gone from the quarantine folder: only forgotten
	Reads       int                      `json:"reads"`        // kept copies the purge reads first
	ReadBytes   int64                    `json:"read_bytes"`
}

// PurgeResult is one purge, as stored in check_runs and sent as
// QuarantineList.LastPurge.
type PurgeResult struct {
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Files      int       `json:"files"` // asked for
	MoveResult           // what was deleted, and what was left in quarantine and why
	Missing    int       `json:"missing"`           // already gone from the quarantine folder: taken off the list
	Stopped    bool      `json:"stopped,omitempty"` // the files it didn't get to are still in quarantine
	Error      string    `json:"error,omitempty"`
}

// purgeNote is what an unfinished purge's run row holds.
type purgeNote struct {
	IDs []int64 `json:"ids"`
}

// keptCopy is what is known of the archive's copies of one content.
type keptCopy struct {
	state   fitness // of the best copy
	rel     string  // that copy, when fit
	size    int64
	damaged bool // damage of the content is recorded, although no copy is there
}

// keptCopy finds a copy of content sha in the archive that can be relied on,
// prefer first. With read, each is read in full until one matches; a clean
// read from before doesn't count, since the damage may be newer.
func (s *Service) keptCopy(ctx context.Context, sha, prefer string, read bool) (keptCopy, error) {
	k := keptCopy{state: unfitGone}
	ps, err := s.paths(ctx, sha)
	if err != nil {
		return k, err
	}
	slices.SortStableFunc(ps, func(a, b onDisk) int {
		first := func(d onDisk) int {
			if d.rel == prefer {
				return 0
			}
			return 1
		}
		return cmp.Compare(first(a), first(b))
	})
	for _, d := range ps {
		state := s.look(d, true)
		switch {
		case state != fit:
		case d.damaged:
			state = unfitDamaged
		case read:
			if state, err = s.judge(ctx, sha, d); err != nil {
				return k, err
			}
		}
		if state == fit {
			return keptCopy{state: fit, rel: d.rel, size: d.size}, nil
		}
		k.state = max(k.state, state)
	}
	if k.state == unfitGone {
		ds, err := s.db.ArchiveDamagesOf(ctx, sha)
		if err != nil {
			return k, err
		}
		k.damaged = len(ds) > 0
	}
	return k, nil
}

// neededFor is why f must not be purged; "" when it can be. kept looks up
// the archive's copies of a content:
//   - whyKeptGone: the content it was removed in favour of is no longer in
//     the archive (archived, at a path that is on disk);
//   - whyLastGood: that content, or f's own, is in the archive but damaged,
//     with no copy there that reads as it should, and healthy(f) says that f
//     isn't damaged itself. Several such files stay even when one would do;
//   - whyBothBad, whyBothBadEdit: f is damaged too, and identical(f) finds
//     no archive copy with the very same bytes, so either may be the better;
//   - whyOnlyBad: f is damaged, and the archive's damaged copy is gone;
//   - whyKeptChanged, whyKeptUnread: SD2NAS can't tell.
func neededFor(f catalog.QuarantineFile, kept func(sha string) (keptCopy, error), healthy, identical func(catalog.QuarantineFile) (bool, error)) (string, error) {
	worst, there := fit, false // there: a damaged copy is in the archive
	for _, sha := range slices.Compact([]string{f.KeptSHA256, f.SHA256}) {
		if sha == "" {
			continue
		}
		k, err := kept(sha)
		if err != nil {
			return "", err
		}
		there = there || k.state == unfitDamaged
		if k.state == unfitGone {
			switch {
			case sha == f.KeptSHA256:
				return whyKeptGone, nil
			case !k.damaged:
				continue // f's own content left the archive on purpose
			}
			k.state = unfitDamaged
		}
		worst = max(worst, k.state)
	}
	switch worst {
	case fit:
		return "", nil
	case unfitDamaged:
		if ok, err := healthy(f); err != nil || ok {
			return whyLastGood, err
		}
		if !there {
			return whyOnlyBad, nil
		}
		if same, err := identical(f); err != nil || same {
			return "", err
		}
		if f.ChangesetID != 0 {
			return whyBothBadEdit, nil // it can't be restored by itself
		}
		return whyBothBad, nil
	}
	return worst.whyKept(), nil
}

// purged reports whether f's quarantined file is really gone, not merely out
// of reach (the share dropped, a folder that can't be opened).
func (s *Service) purged(f catalog.QuarantineFile) bool {
	if _, err := os.Lstat(s.abs(f.QPath)); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	_, err := os.Stat(s.abs(strings.TrimSuffix(catalog.QuarantineRoot, "/")))
	return err == nil
}

// PurgePreview says what purging ids would do. It reads no file.
func (s *Service) PurgePreview(ctx context.Context, ids []int64) (PurgePlan, error) {
	files, err := s.quarantineFiles(ctx, ids)
	if err != nil {
		return PurgePlan{}, err
	}
	p := PurgePlan{KeptGone: []catalog.QuarantineFile{}, KeptChanged: []catalog.QuarantineFile{}, LastGood: []catalog.QuarantineFile{},
		BothDamaged: []catalog.QuarantineFile{}}
	kept := map[string]keptCopy{}
	reads := map[string]bool{}
	for _, f := range files {
		if s.purged(f) {
			p.Missing++
			continue
		}
		why, err := neededFor(f, func(sha string) (keptCopy, error) {
			k, ok := kept[sha]
			if !ok {
				var err error
				if k, err = s.keptCopy(ctx, sha, f.KeptRelPath, false); err != nil {
					return k, err
				}
				kept[sha] = k
			}
			return k, nil
		}, func(f catalog.QuarantineFile) (bool, error) { return !knownBad(f), nil },
			func(catalog.QuarantineFile) (bool, error) { return false, nil }) // only the purge compares
		if err != nil {
			return PurgePlan{}, err
		}
		switch why {
		case "":
			p.Purgeable++
			p.Bytes += f.Size
			for _, sha := range []string{f.KeptSHA256, f.SHA256} {
				if k := kept[sha]; k.rel != "" && !reads[k.rel] {
					reads[k.rel] = true
					p.Reads++
					p.ReadBytes += k.size
				}
			}
		case whyKeptGone, whyOnlyBad:
			p.KeptGone = append(p.KeptGone, f)
		case whyLastGood:
			p.LastGood = append(p.LastGood, f)
		case whyBothBad, whyBothBadEdit:
			p.BothDamaged = append(p.BothDamaged, f)
		default:
			p.KeptChanged = append(p.KeptChanged, f)
		}
	}
	return p, nil
}

// Purge queues the deletion of quarantined files ids for good, next after
// the running check. Files that may still be needed stay (neededFor). A
// culled asset stays culled, so a card holding it doesn't import it again.
func (s *Service) Purge(ctx context.Context, ids []int64) error {
	files, err := s.quarantineFiles(ctx, ids)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return badRequest("Those files are no longer in quarantine.")
	}
	j := job{id: PurgeJob, trigger: TriggerManual}
	for _, f := range files {
		j.ids = append(j.ids, f.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if s.status.Running != nil && s.status.Running.Check == PurgeJob || slices.Contains(s.status.Queued, PurgeJob) {
		return ErrPurging
	}
	s.queue = slices.Insert(s.queue, 0, j)
	s.status.Queued = slices.Insert(s.status.Queued, 0, PurgeJob)
	s.startLocked()
	return nil
}

// executePurge runs one purge and records it.
func (s *Service) executePurge(ctx context.Context, ids []int64) {
	dbctx := context.WithoutCancel(ctx)
	res := PurgeResult{StartedAt: s.now(), Files: len(ids), MoveResult: MoveResult{Left: []Left{}}}
	// The files go in the run's row first, so that a restart knows which
	// ones this purge may have deleted without getting to say so.
	id, err := s.db.StartCheckRun(dbctx, PurgeJob, TriggerManual, res.StartedAt)
	if err == nil {
		var b []byte
		if b, err = json.Marshal(purgeNote{IDs: ids}); err == nil {
			err = s.db.NoteCheckRun(dbctx, id, string(b))
		}
	}
	if err == nil {
		r := &run{s: s, ctx: ctx, dbctx: dbctx}
		err = s.purge(r, ids, &res)
	}
	switch {
	case err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()):
		res.Stopped = true
		if s.bgCtx.Err() != nil {
			res.Error = msgInterrupted
		}
	case err != nil:
		res.Error = err.Error()
		s.log.Error("purge failed", "err", err)
	}
	if id != 0 {
		if err := s.finishPurge(dbctx, id, &res); err != nil {
			s.log.Error("finish a purge", "err", err)
		}
	}
	s.log.Info("purged quarantined files", "files", res.Done, "bytes", res.Bytes, "left", len(res.Left), "stopped", res.Stopped, "error", res.Error)
	s.mu.Lock()
	s.status.Running = nil
	s.mu.Unlock()
	if err := errors.Join(s.listDamage(dbctx), s.refresh(dbctx)); err != nil {
		s.log.Error("refresh the checks after a purge", "err", err)
	}
}

func (s *Service) finishPurge(ctx context.Context, id int64, res *PurgeResult) error {
	res.FinishedAt = s.now()
	b, err := json.Marshal(res)
	if err != nil {
		return err
	}
	return s.db.FinishCheckRun(ctx, id, res.FinishedAt, string(b))
}

// purge deletes quarantined files ids one by one. Each archive copy they
// rely on is read once, right before the files that rely on it go.
func (s *Service) purge(r *run, ids []int64, res *PurgeResult) error {
	files, err := s.db.QuarantineFilesByID(r.dbctx, ids)
	if err != nil {
		return err
	}
	slices.SortStableFunc(files, func(a, b catalog.QuarantineFile) int {
		return cmp.Or(strings.Compare(cmp.Or(a.KeptSHA256, a.SHA256), cmp.Or(b.KeptSHA256, b.SHA256)), strings.Compare(a.RelPath, b.RelPath))
	})
	r.phase(PhasePurging, len(files))
	var gone []string // culled content: its thumbnails go too
	defer func() {
		if len(gone) > 0 && s.removed != nil {
			s.removed(gone)
		}
	}()
	kept := map[string]keptCopy{}
	for _, f := range files {
		if err := r.wait(); err != nil {
			return err
		}
		r.at(f.RelPath)
		why, dropped, err := s.purgeFile(r, f, kept, res)
		if err != nil {
			return err
		}
		if why != "" {
			res.Left = append(res.Left, Left{RelPath: f.RelPath, Reason: why})
		}
		if dropped && f.AssetCulled {
			gone = append(gone, f.SHA256)
		}
		r.step(f.RelPath)
	}
	return nil
}

// purgeFile deletes quarantined file f unless it is needed (why). kept holds
// what this purge read so far. An error ends the purge.
func (s *Service) purgeFile(r *run, f catalog.QuarantineFile, kept map[string]keptCopy, res *PurgeResult) (why string, dropped bool, err error) {
	if !quarantinePath(f.QPath) {
		return "Its quarantine path is not inside the quarantine folder.", false, nil
	}
	var twin onDisk // the archive copy f is identical to, when both are damaged
	if !s.purged(f) {
		if why := s.unusable(f); why != "" {
			return why, false, nil
		}
		found := "" // what f holds, when it is damaged
		why, err := neededFor(f, func(sha string) (keptCopy, error) {
			k, ok := kept[sha]
			if !ok {
				var err error
				if k, err = s.keptCopy(r.ctx, sha, f.KeptRelPath, true); err != nil {
					return k, err
				}
				kept[sha] = k
			}
			return k, nil
		}, func(f catalog.QuarantineFile) (ok bool, err error) {
			ok, found, err = s.readQuarantined(r.ctx, f)
			return ok, err
		}, func(f catalog.QuarantineFile) (ok bool, err error) {
			twin, ok, err = s.archivedTwin(r.ctx, f, found)
			return ok, err
		})
		if err != nil || why != "" {
			return why, false, err
		}
	}

	// The reads above can take a while, so quarantine and restore go on
	// meanwhile; what they may have changed is looked at again before the
	// file goes.
	s.act.Lock()
	defer s.act.Unlock()
	if err := r.ctx.Err(); err != nil {
		return "", false, err // stopped while it waited
	}
	if now, err := s.db.QuarantineFilesByID(r.dbctx, []int64{f.ID}); err != nil || len(now) == 0 {
		return "", false, err // restored meanwhile
	}
	if s.purged(f) {
		res.Missing++
	} else {
		if why := s.unusable(f); why != "" {
			return why, false, nil
		}
		if twin.rel != "" && !s.present(twin, true) {
			return whyKeptChanged, false, nil
		}
		for _, sha := range []string{f.KeptSHA256, f.SHA256} {
			if k := kept[sha]; k.rel != "" {
				ps, err := s.paths(r.dbctx, sha)
				if err != nil {
					return "", false, err
				}
				if !slices.ContainsFunc(ps, func(d onDisk) bool { return d.rel == k.rel && !d.damaged && s.present(d, true) }) {
					return whyKeptChanged, false, nil
				}
			}
		}
		if err := os.Remove(s.abs(f.QPath)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Error("purge a quarantined file", "path", f.QPath, "err", err)
			return "It couldn't be deleted: " + err.Error(), false, nil
		}
		res.Done++
		res.Bytes += f.Size
	}
	if err := s.db.DropQuarantine(r.dbctx, f.ID); err != nil && !errors.Is(err, catalog.ErrNotFound) {
		return "", false, err // the file stays listed; purging it again takes it off
	}
	s.pruneDirs(path.Dir(f.QPath))
	return "", true, nil
}

// unusable is why quarantined file f, which is there, can't be purged as it is; "" when it can.
func (s *Service) unusable(f catalog.QuarantineFile) string {
	switch present, same := s.inQuarantine(f); {
	case !present:
		return "SD2NAS couldn't read it."
	case !same:
		return whyQChanged
	}
	return ""
}

// archivedTwin finds an archive copy of f's content, or of the one kept in
// its place, that holds exactly what f was found to hold: the same damage,
// byte for byte. It reads them now, whatever was recorded before.
func (s *Service) archivedTwin(ctx context.Context, f catalog.QuarantineFile, found string) (onDisk, bool, error) {
	if found == "" {
		return onDisk{}, false, nil // the disk didn't deliver f: nothing to compare
	}
	for _, sha := range slices.Compact([]string{f.KeptSHA256, f.SHA256}) {
		if sha == "" {
			continue
		}
		ps, err := s.paths(ctx, sha)
		if err != nil {
			return onDisk{}, false, err
		}
		for _, d := range ps {
			if d.size != f.Size || !s.present(d, true) {
				continue
			}
			sum, err := s.hash(ctx, s.abs(d.rel))
			switch {
			case ctx.Err() != nil:
				return onDisk{}, false, ctx.Err()
			case err != nil:
				s.log.Warn("purge: a damaged archive file can't be compared", "path", d.rel, "err", err)
			case sum == found:
				return d, true, nil
			}
		}
	}
	return onDisk{}, false, nil
}

// recoverPurge closes a purge a stop left unfinished. Files it deleted
// without getting to drop their rows come off the list, so that each file is
// either purged or still in quarantine; nothing else is deleted.
func (s *Service) recoverPurge(ctx context.Context, o catalog.CheckRun) error {
	var note purgeNote
	if o.Result != "" { // else it stopped before it deleted anything
		if err := json.Unmarshal([]byte(o.Result), &note); err != nil {
			s.log.Error("an unfinished purge's note is unreadable", "run", o.ID, "err", err)
		}
	}
	files, err := s.db.QuarantineFilesByID(ctx, note.IDs)
	if err != nil {
		return err
	}
	var gone []string
	for _, f := range files {
		if !quarantinePath(f.QPath) || !s.purged(f) {
			continue
		}
		if err := s.db.DropQuarantine(ctx, f.ID); err != nil {
			return err
		}
		if f.AssetCulled {
			gone = append(gone, f.SHA256)
		}
		s.pruneDirs(path.Dir(f.QPath))
	}
	if len(gone) > 0 && s.removed != nil {
		s.removed(gone)
	}
	return s.finishPurge(ctx, o.ID, &PurgeResult{StartedAt: o.StartedAt, Files: len(note.IDs), MoveResult: MoveResult{Left: []Left{}},
		Stopped: true, Error: msgInterrupted})
}

// lastPurge is the newest finished purge; nil before the first.
func (s *Service) lastPurge(ctx context.Context) (*PurgeResult, error) {
	runs, err := s.db.LastCheckRuns(ctx)
	if err != nil {
		return nil, err
	}
	o, ok := runs[PurgeJob]
	if !ok {
		return nil, nil
	}
	var res PurgeResult
	if err := json.Unmarshal([]byte(o.Result), &res); err != nil {
		s.log.Error("a purge's result is unreadable", "run", o.ID, "err", err)
		return nil, nil
	}
	return &res, nil
}
