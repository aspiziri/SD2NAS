package indexer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

const (
	msgArchiveMissing = "Archive/ is missing, so nothing was changed (is the photos share mounted?)"
	msgArchiveUnread  = "Archive/ could not be read, so nothing was changed"
	msgArchiveGone    = "Archive/ went missing during the scan, so it was stopped (is the photos share still mounted?)"
)

// beginPass makes sure Running is set (StartRescan did already) and returns
// the pass's start time.
func (s *Service) beginPass(trigger string, full bool) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Running == nil {
		s.status.Running = &Progress{Trigger: trigger, Full: full, StartedAt: s.now()}
		s.reportLocked(true)
	}
	return s.status.Running.StartedAt
}

// endPass ends the running pass: last is its result, nil if it has none.
// It frees s.pass in the same step, so once the status says that no pass is
// running, another one can start.
func (s *Service) endPass(last *ScanResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userPaused = false // a Pause before the end must not hold the next pass
	if last != nil {
		s.status.Last = last
	}
	s.status.Running = nil
	s.status.Version++
	s.pass.Unlock()
	s.reportLocked(true)
}

// runPass runs one pass, records it in archive_scans and updates the
// status. s.pass is held by the caller; runPass frees it (endPass). It
// returns an error only for catalog failures; a cancelled ctx sets Stopped.
func (s *Service) runPass(ctx context.Context, trigger string, full bool) (ScanResult, error) {
	started := s.beginPass(trigger, full)
	dbctx := context.WithoutCancel(ctx)
	// An unfinished re-index is continued whatever the trigger; checked_at has
	// millisecond precision, so the cut-off does too (see mustReread).
	rereadBefore, err := s.db.PendingReread(dbctx)
	var id int64
	if err == nil {
		switch {
		case !rereadBefore.IsZero():
			full = true
		case full:
			rereadBefore = started.Truncate(time.Millisecond)
		}
		id, err = s.db.StartArchiveScan(dbctx, trigger, rereadBefore, started)
	}
	if err != nil {
		s.endPass(nil)
		return ScanResult{}, err
	}
	s.progress(true, func(p *Progress) { p.Phase, p.Full = PhaseListing, full })

	r := ScanResult{Trigger: trigger, Full: full, StartedAt: started, Errors: []string{},
		Empty: s.lastEmpty()} // until this pass has looked for itself (check)
	err = s.scanArchive(ctx, &r, rereadBefore)
	r.FinishedAt = s.now()
	if err != nil {
		if cerr := ctx.Err(); cerr != nil && errors.Is(err, cerr) {
			r.Stopped = true
			err = nil
		} else {
			r.finalError(err.Error())
			s.log.Error("archive scan failed", "err", err)
		}
	}
	complete := err == nil && !r.Stopped && r.Skipped == ""
	if b, merr := json.Marshal(r); merr != nil {
		err = errors.Join(err, fmt.Errorf("encode scan result: %w", merr))
	} else if ferr := s.db.FinishArchiveScan(dbctx, id, r.FinishedAt, complete, string(b)); ferr != nil {
		err = errors.Join(err, ferr)
	}
	if cerr := s.refreshCounts(dbctx); cerr != nil {
		err = errors.Join(err, cerr)
	}
	if cerr := s.refreshPendingFull(dbctx); cerr != nil {
		err = errors.Join(err, cerr)
	}
	last := r
	last.log = nil
	s.endPass(&last)
	s.log.Info("archive scan", "trigger", trigger, "full", full, "stopped", r.Stopped, "skipped", r.Skipped,
		"listed", r.Listed, "unchanged", r.Unchanged, "added", r.Added, "moved", r.Moved, "changed", r.Changed,
		"reappeared", r.Reappeared, "recovered", r.Recovered, "missing", r.Missing, "empty_folders", len(r.Empty), "copies", r.Copies, "damaged", r.Damaged,
		"in_staging", r.InStaging, "busy_folders", r.BusyFolders,
		"problems", len(r.Errors)+r.ErrorsOmitted)
	return r, err
}

// scanArchive reads the settings once, builds the scan and runs it.
func (s *Service) scanArchive(ctx context.Context, r *ScanResult, rereadBefore time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	set, err := s.db.Settings(ctx)
	if err != nil {
		return err
	}
	sc, err := s.newScan(ctx, set, r)
	if err != nil {
		return err
	}
	sc.rereadBefore = rereadBefore
	sc.confirmed = s.takeConfirmed()
	return sc.run()
}

func (sc *scan) abs(rel string) string {
	return filepath.Join(sc.s.photosRoot, filepath.FromSlash(rel))
}

// mustReread reports whether a file last read at checkedAt is due for a
// re-read whatever its size and time say (a re-index). A file read in the
// re-index's starting millisecond is read again: both times are cut to the
// millisecond, so it may have been read just before the re-index started.
// Only a resumed re-index pays for that, with an extra read.
func (sc *scan) mustReread(checkedAt time.Time) bool {
	return !sc.rereadBefore.IsZero() && !checkedAt.After(sc.rereadBefore)
}

// reindex reports a re-index pass: a file never read before must be read
// in full, so no move is taken on its fingerprint alone.
func (sc *scan) reindex() bool { return sc.mustReread(time.Time{}) }

// isGone: archived content not seen at its path this pass, and inside what the listing could read.
func (sc *scan) isGone(sha string) bool {
	e, ok := sc.bySHA[sha]
	return ok && !sc.seen[sha] && sc.inScope(e.RelPath)
}

// inScope: this pass's listing could have seen rel: the rules reach it, and
// neither it nor a parent directory was skipped (held, unreadable).
func (sc *scan) inScope(rel string) bool {
	if !sc.skip.reaches(rel) {
		return false
	}
	for p := rel; p != "." && p != "/" && p != ArchiveDir; p = path.Dir(p) {
		if sc.skipped[p] {
			return false
		}
	}
	return true
}

// replaced reports whether e's path is known to hold other content this pass,
// so a file there is no sign that e is back: the path was read with other
// content, or another row is confirmed there (two rows can share a path after
// a pass stopped between a move onto it and its check).
func (sc *scan) replaced(e catalog.ArchiveEntry) bool {
	if sc.readOther[e.RelPath] {
		return true
	}
	p, ok := sc.byPath[e.RelPath]
	return ok && p.SHA256 != e.SHA256 && sc.seen[p.SHA256]
}

// unresolved records a listed file the pass left unresolved though it is
// still there (held, unreadable, changing while read, its catalog entry
// moving on): an archived row not seen this pass may have moved to it, and a
// move keeps the size and modified time, so check leaves rows with both the
// same, and a copy row at that path, for the next pass. Matching the time
// too keeps an unrelated file that can't be read from shielding a gone
// file of the same size night after night.
func (sc *scan) unresolved(f *file) {
	sc.unread[sizeTime{f.size, f.mtime}] = true
	sc.unreadAt[f.rel] = true
}

// hasCopy reports whether a copy of content sha was seen at another path this pass.
func (sc *scan) hasCopy(sha string) bool {
	_, ok := sc.seenCopies[sha]
	return ok
}

// before runs the test hook ahead of touching a file, then checks for a stop.
func (sc *scan) before(rel string) error {
	if h := sc.s.beforeRead; h != nil {
		h(sc.ctx, rel)
	}
	return sc.ctx.Err()
}

func (sc *scan) run() error {
	s, r := sc.s, sc.r
	if _, err := os.Stat(filepath.Join(s.photosRoot, ArchiveDir)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			r.Skipped = msgArchiveMissing
			return nil
		}
		r.errorf("%s: %v", ArchiveDir, err)
		r.Skipped = msgArchiveUnread
		return nil
	}
	// Wait before reading the catalog: the pass works from the paths it
	// reads now, and a change to the archive being applied (Busy) moves
	// them. The engine won't start one while a pass runs (MYPR-586).
	if err := sc.wait(); err != nil {
		return err
	}
	entries, err := s.db.ArchiveEntries(sc.ctx)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.State == catalog.StateArchived { // missing rows are found by hash
			sc.byPath[e.RelPath] = e
			sc.bySHA[e.SHA256] = e
		}
	}
	copies, err := s.db.ArchiveCopies(sc.ctx)
	if err != nil {
		return err
	}
	for _, c := range copies {
		sc.copies[c.RelPath] = c
	}
	damage, err := s.db.ArchiveDamages(sc.ctx)
	if err != nil {
		return err
	}
	for _, d := range damage {
		sc.damage[d.RelPath] = d
	}

	if err := sc.walk(filepath.Join(s.photosRoot, ArchiveDir), ArchiveDir, 0); err != nil {
		if cerr := sc.ctx.Err(); cerr != nil {
			return cerr
		}
		if errors.Is(err, fs.ErrNotExist) { // went missing between the check and the listing
			r.Skipped = msgArchiveMissing
			return nil
		}
		r.errorf("%s: %v", ArchiveDir, err)
		r.Skipped = msgArchiveUnread
		return nil
	}

	toHash, bytes := len(sc.fresh)+len(sc.changed), int64(0)
	for _, f := range sc.fresh {
		bytes += f.size
	}
	for _, f := range sc.changed {
		bytes += f.size
	}
	s.progress(true, func(p *Progress) {
		p.Phase, p.Folder, p.Current = PhaseHashing, "", ""
		p.Listed, p.ToHash, p.BytesToHash = r.Listed, toHash, bytes
	})

	// New paths first: a copy of an edited file's old content, made in the
	// same pass, is then seen before the edited path is resolved, so the old
	// content moves to the copy instead of becoming an alias of the edit.
	for _, f := range sc.fresh {
		if err := sc.handle(f, false); err != nil {
			return err
		}
	}
	for _, f := range sc.changed {
		if err := sc.handle(f, true); err != nil {
			return err
		}
	}
	sc.s.progress(true, func(p *Progress) { p.Phase, p.Folder, p.Current = PhaseChecking, "", "" })
	return sc.check()
}

// check (PhaseChecking) runs once every listed file was handled. An archived
// row not seen this pass moves to a copy of its content seen this pass, or is
// marked missing after its path and Archive/ are checked once more. Copy rows
// the pass did not confirm are then dropped. Rows the listing could not see
// (skip rules, held or unreadable folders) are left alone, and so are those
// whose folder is suddenly empty (holdBack).
func (sc *scan) check() error {
	s, r, db := sc.s, sc.r, sc.s.db
	var rows []catalog.ArchiveEntry
	for sha, e := range sc.bySHA { // by hash: two rows can share a path while an edit settles
		if !sc.seen[sha] && sc.inScope(e.RelPath) {
			rows = append(rows, e)
		}
	}
	slices.SortFunc(rows, func(a, b catalog.ArchiveEntry) int {
		return cmp.Or(strings.Compare(a.RelPath, b.RelPath), strings.Compare(a.SHA256, b.SHA256))
	})
	sc.holdBack(rows)
	for _, e := range rows {
		if err := sc.wait(); err != nil {
			return err
		}
		if sc.heldAt[e.RelPath] {
			continue
		}
		if c, ok := sc.seenCopies[e.SHA256]; ok {
			err := db.SetArchivePath(sc.dbctx, e.SHA256, c.RelPath, c.Mtime, s.now())
			if sc.entryChanged(e.RelPath, err) {
				continue
			}
			if err != nil {
				return err
			}
			if err := db.DeleteArchiveCopy(sc.dbctx, c.RelPath); err != nil {
				return err
			}
			r.Moved++
			if _, had := sc.copies[c.RelPath]; !had {
				r.Copies-- // counted as a new copy during hashing; it is the primary now
			}
			delete(sc.seenCopies, e.SHA256)
			continue
		}
		if sc.unread[sizeTime{e.Size, e.Mtime}] || s.held(e.RelPath) {
			continue // it may be a file this pass could not read: the next pass looks again
		}
		if sc.heldSHA[e.SHA256] {
			continue // a copy of it is in a folder that is empty right now
		}
		if h := s.beforeMissing; h != nil {
			h(e.RelPath)
		}
		if !sc.replaced(e) {
			_, err := os.Lstat(sc.abs(e.RelPath))
			if err == nil {
				continue // it is back: the next pass reads it
			}
			if !errors.Is(err, fs.ErrNotExist) {
				r.errorf("%s: %v", e.RelPath, err)
				continue
			}
		}
		// A dropped share reads as "not found" too: nothing is marked once Archive/ itself is gone.
		if _, err := os.Stat(filepath.Join(s.photosRoot, ArchiveDir)); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				r.Skipped = msgArchiveGone
				return nil
			}
			r.errorf("%s: %v; nothing more was marked missing", ArchiveDir, err)
			return nil
		}
		err := db.MarkMissing(sc.dbctx, e.SHA256, s.now())
		if sc.entryChanged(e.RelPath, err) {
			continue
		}
		if err != nil {
			return err
		}
		r.Missing++
	}

	// keepCopy holds every copy seen this pass, including those just made primary.
	for _, rel := range slices.Sorted(maps.Keys(sc.copies)) {
		if sc.keepCopy[rel] || sc.unreadAt[rel] || sc.heldAt[rel] || !sc.inScope(rel) {
			continue
		}
		if err := db.DeleteArchiveCopy(sc.dbctx, rel); err != nil {
			return err
		}
	}
	return nil
}

// found takes one indexed file from the listing.
func (sc *scan) found(f file) {
	sc.r.Listed++
	listed := sc.r.Listed
	sc.s.progress(false, func(p *Progress) { p.Listed = listed })
	if a, ok := sc.byPath[f.rel]; ok {
		sc.seen[a.SHA256] = true
		if a.Size == f.size && a.Mtime == f.mtime && !sc.mustReread(a.CheckedAt) {
			sc.r.Unchanged++
			return
		}
		f.editedFrom = &a
		sc.changed = append(sc.changed, f)
		return
	}
	if c, ok := sc.copies[f.rel]; ok && c.Size == f.size && c.Mtime == f.mtime && !sc.mustReread(c.CheckedAt) {
		switch c.AssetState {
		case catalog.StateArchived:
			sc.keepCopy[f.rel] = true
			sc.sawCopy(c)
			sc.r.Unchanged++
			return
		case catalog.StateStaged: // still staged, and already here: Staging shows it as in the archive
			sc.keepCopy[f.rel] = true
			sc.r.InStaging++
			return
		}
		f.sha = c.SHA256 // known content whose asset left the archive: resolved again without a full read (still fingerprinted)
	}
	sc.fresh = append(sc.fresh, f) // includes paths of missing rows and changed copies
}

// handle reads and records one file; changed is true for a path the catalog
// holds with other size or time. Only cancellation and catalog failures are
// returned.
func (sc *scan) handle(f file, changed bool) (err error) {
	if err := sc.wait(); err != nil {
		return err
	}
	if sc.s.held(f.rel) {
		sc.r.BusyFolders++
		sc.unresolved(&f)
		return nil
	}
	folder, _, _ := strings.Cut(strings.TrimPrefix(f.rel, ArchiveDir+"/"), "/")
	sc.s.progress(false, func(p *Progress) { p.Folder, p.Current = ArchiveDir+"/"+folder, f.rel })
	defer func() {
		if err == nil {
			sc.s.progress(false, func(p *Progress) { p.Hashed++; p.BytesHashed += f.size })
		}
	}()
	if err := sc.before(f.rel); err != nil {
		return err
	}
	if changed {
		return sc.handleChanged(f)
	}

	// A promote that finished after the listing has recorded this path already (pre-flight C5).
	a, err := sc.s.db.ArchiveEntryAt(sc.dbctx, f.rel)
	switch {
	case err == nil:
		sc.byPath[f.rel] = a
		sc.bySHA[a.SHA256] = a
		if a.Size == f.size && a.Mtime == f.mtime && !sc.mustReread(a.CheckedAt) {
			sc.seen[a.SHA256] = true
			sc.r.Unchanged++
			return nil
		}
		f.editedFrom = &a
		return sc.handleChanged(f)
	case !errors.Is(err, catalog.ErrNotFound):
		return err
	}

	// Always fingerprinted, even a copy with a known hash; read in full unless
	// the fingerprint finds a move (not in a re-index).
	ok, err := sc.read(&f, f.sha == "" && sc.reindex())
	if err != nil || !ok {
		return err
	}
	if c, had := sc.copies[f.rel]; had && f.full && c.Size == f.size && c.Mtime == f.mtime {
		if done, err := sc.silentDamage(&f, c.SHA256); done || err != nil {
			return err
		}
	}
	if done, err := sc.damagedMove(f); done || err != nil {
		return err
	}
	return sc.resolve(f)
}

// handleChanged reads a path the catalog holds with other size or time, or
// one a re-index reads again.
func (sc *scan) handleChanged(f file) error {
	ok, err := sc.read(&f, true)
	if err != nil || !ok {
		return err
	}
	old := *f.editedFrom
	if f.size == old.Size && f.mtime == old.Mtime {
		if done, err := sc.silentDamage(&f, old.SHA256); done || err != nil {
			return err
		}
	}
	if f.sha == old.SHA256 { // only touched
		err := sc.s.db.SetArchivePath(sc.dbctx, old.SHA256, f.rel, f.mtime, sc.s.now())
		if sc.entryChanged(f.rel, err) {
			return nil
		}
		if err != nil {
			return err
		}
		sc.r.Unchanged++
		return sc.verified(f)
	}
	delete(sc.seen, old.SHA256)
	sc.readOther[f.rel] = true
	return sc.resolve(f)
}

// silentDamage takes f, read in full at a path the catalog lists with
// content want and f's size and modified time. Content that differs then
// isn't an edit: the file was damaged, so the asset keeps its hash and the
// damage is recorded, whether or not another copy of the content exists
// (MYPR-652). The file is read a second time first. done is false when f
// goes on as usual: it matches, or files were renamed among themselves and
// it holds another one's content (catalog.Renamed).
func (sc *scan) silentDamage(f *file, want string) (done bool, err error) {
	s := sc.s
	if f.sha == want {
		return false, nil
	}
	renamed, err := s.db.Renamed(sc.ctx, f.rel, want, f.sha, f.size, f.mtime, func(rel string) (string, error) { return s.hash(sc.ctx, sc.abs(rel)) })
	if err != nil || renamed {
		return false, err
	}
	p := sc.abs(f.rel)
	again, err := s.hash(sc.ctx, p)
	if err != nil {
		_, err := sc.readFailed(f, err)
		return true, err
	}
	if after, err := os.Lstat(p); err != nil || !f.matches(after) {
		sc.r.errorf("%s changed while it was read (still being copied?); the next scan picks it up", f.rel)
		sc.unresolved(f)
		return true, nil
	}
	if f.sha = again; again == want {
		return false, nil // the first read was wrong, not the file
	}
	now := s.now()
	d := catalog.ArchiveDamage{RelPath: f.rel, SHA256: want, FoundSHA256: f.sha, Size: f.size, Mtime: f.mtime, FoundAt: now, CheckedAt: now}
	err = s.db.RecordDamage(sc.dbctx, d, now)
	if sc.entryChanged(f.rel, err) {
		sc.unresolved(f)
		return true, nil
	}
	if err != nil {
		return true, err
	}
	s.log.Warn("archive file damaged: its contents changed but not its size or modified time", "path", f.rel, "sha256", want, "found", f.sha)
	sc.r.Damaged++
	sc.damage[f.rel] = d
	if c, ok := sc.copies[f.rel]; ok && f.editedFrom == nil {
		sc.keepCopy[f.rel] = true
		if c.AssetState == catalog.StateArchived {
			sc.sawCopy(c)
		}
	} else {
		sc.seen[want] = true
	}
	return true, nil
}

// damagedMove takes f, a file at a path the catalog doesn't list, when it is
// a damaged file known at a path that is gone (or its own, back after going
// missing): the content and its damage move here, so moving a damaged file
// doesn't turn it into a good new one.
func (sc *scan) damagedMove(f file) (done bool, err error) {
	db, now := sc.s.db, sc.s.now()
	for _, d := range sc.damage {
		if !f.full || d.FoundSHA256 != f.sha || d.Size != f.size || d.Mtime != f.mtime {
			continue
		}
		if d.RelPath != f.rel {
			if _, err := os.Lstat(sc.abs(d.RelPath)); !errors.Is(err, fs.ErrNotExist) {
				continue // still there: this is a copy of it
			}
		}
		found, err := db.AssetsByHash(sc.dbctx, []string{d.SHA256})
		if err != nil {
			return true, err
		}
		a := found[d.SHA256]
		_, isCopy := sc.copies[d.RelPath]
		switch {
		case a.RelPath == d.RelPath && (a.State == catalog.StateMissing || a.State == catalog.StateArchived && sc.isGone(a.SHA256)):
			err = db.SetArchivePath(sc.dbctx, a.SHA256, f.rel, f.mtime, now)
			sc.seen[a.SHA256] = true
		case isCopy && d.RelPath != f.rel && a.State == catalog.StateArchived:
			err = db.PutArchiveCopy(sc.dbctx, catalog.ArchiveCopy{RelPath: f.rel, SHA256: d.SHA256, Size: f.size, Mtime: f.mtime, CheckedAt: now})
			sc.keepCopy[f.rel] = true
		default:
			continue
		}
		if sc.entryChanged(f.rel, err) {
			sc.unresolved(&f)
			return true, nil
		}
		if err == nil && d.RelPath != f.rel {
			err = db.MoveDamage(sc.dbctx, d.RelPath, f.rel)
		}
		if err != nil {
			return true, fmt.Errorf("record %s: %w", f.rel, err)
		}
		delete(sc.damage, d.RelPath)
		d.RelPath = f.rel
		sc.damage[f.rel] = d
		sc.r.Moved++
		return true, nil
	}
	return false, nil
}

// verified records that f, read in full, holds the content the catalog now
// lists at its path: damage recorded there is over.
func (sc *scan) verified(f file) error {
	if sc.damage[f.rel].SHA256 == f.sha {
		delete(sc.damage, f.rel)
	}
	return sc.s.db.MarkVerified(sc.dbctx, f.rel, f.sha, f.size, f.mtime, sc.s.now())
}

// damagedCopy reports whether copy c is known to be damaged.
func (sc *scan) damagedCopy(c catalog.ArchiveCopy) bool {
	d, ok := sc.damage[c.RelPath]
	return ok && d.SHA256 == c.SHA256 && d.Size == c.Size && d.Mtime == c.Mtime
}

// sawCopy notes a copy of archived content seen this pass: the asset moves
// to it if its own file is gone, so a damaged copy never displaces a good one.
func (sc *scan) sawCopy(c catalog.ArchiveCopy) {
	if had, ok := sc.seenCopies[c.SHA256]; ok && sc.damagedCopy(c) && !sc.damagedCopy(had) {
		return
	}
	sc.seenCopies[c.SHA256] = c
}

// entryChanged records a catalog entry that moved on under the pass and
// reports whether err was that (the next pass looks again).
func (sc *scan) entryChanged(rel string, err error) bool {
	if errors.Is(err, catalog.ErrWrongState) || errors.Is(err, catalog.ErrNotFound) {
		sc.r.errorf("%s: its catalog entry changed during the scan; the next scan looks again", rel)
		return true
	}
	return false
}

// read fingerprints the file into f and hashes it when full, or when f.sha
// is unknown and the fingerprint finds no move; it takes the size and time
// from after the read. ok is false when the file is to be skipped: gone,
// unreadable, or changing while read. err is a stop or a catalog failure.
func (sc *scan) read(f *file, full bool) (ok bool, err error) {
	s, p := sc.s, sc.abs(f.rel)
	before, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		sc.r.errorf("%s: %v", f.rel, err)
		sc.unresolved(f)
		return false, nil
	}
	if !before.Mode().IsRegular() {
		sc.r.errorf("%s: no longer a regular file", f.rel)
		sc.unresolved(f)
		return false, nil
	}
	if !full && !f.matches(before) {
		full = true // replaced since the listing: neither a copy row's hash nor a move by fingerprint holds
		f.sha = ""
	}
	if f.fp, err = s.fingerprint(p); err != nil {
		return sc.readFailed(f, err)
	}
	if !full && f.sha == "" {
		if f.sha, err = sc.movedContent(*f); err != nil {
			return false, err
		}
		full = f.sha == ""
	}
	if full {
		if f.sha, err = s.hash(sc.ctx, p); err != nil {
			return sc.readFailed(f, err)
		}
	}
	if s.afterHash != nil {
		s.afterHash(p)
	}
	after, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		sc.r.errorf("%s: %v", f.rel, err)
		sc.unresolved(f)
		return false, nil
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		sc.r.errorf("%s changed while it was read (still being copied?); the next scan picks it up", f.rel)
		sc.unresolved(f)
		return false, nil
	}
	f.size, f.mtime, f.full = after.Size(), after.ModTime().UnixNano(), full
	return true, nil
}

// movedContent returns the hash of known content f (fingerprinted) is a move
// of, or "" when it must be read in full. A candidate shares the fingerprint
// and has the listed size and time (a move keeps them; a change in place hands
// the old content's fingerprint to the new asset, so a same-size edit would
// match on size alone), and is missing or archived and gone this pass. Content
// with known damage is read in full: the fingerprint can't tell a damaged
// file from its healthy copy.
func (sc *scan) movedContent(f file) (string, error) {
	cands, err := sc.s.db.AssetsByFingerprint(sc.dbctx, f.fp)
	if err != nil {
		return "", err
	}
	damaged := map[string]bool{}
	for _, d := range sc.damage {
		damaged[d.SHA256] = true
	}
	for _, a := range cands {
		if a.Size != f.size || a.Mtime != f.mtime || damaged[a.SHA256] {
			continue
		}
		if a.State == catalog.StateMissing || a.State == catalog.StateArchived && sc.isGone(a.SHA256) {
			return a.SHA256, nil
		}
	}
	return "", nil
}

// matches reports whether info has the size and time the listing saw: a hash
// taken from the catalog for f.rel is only good for a file that still does.
func (f file) matches(info os.FileInfo) bool {
	return info.Size() == f.size && info.ModTime().UnixNano() == f.mtime
}

// readFailed sorts a failed read: cancellation stops the pass, a vanished
// file is skipped silently, anything else is listed and left unresolved.
func (sc *scan) readFailed(f *file, err error) (bool, error) {
	if cerr := sc.ctx.Err(); cerr != nil {
		return false, cerr
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	sc.r.errorf("%s: %v", f.rel, err)
	sc.unresolved(f)
	return false, nil
}

// resolve records what the content of f is to the catalog.
func (sc *scan) resolve(f file) error {
	db, now := sc.s.db, sc.s.now()
	found, err := db.AssetsByHash(sc.dbctx, []string{f.sha})
	if err != nil {
		return err
	}
	// Not an asset; it may still be an alias (an earlier version of an asset
	// changed in place): RecordArchiveChange and IndexAsset both drop that alias.
	a, known := found[f.sha]
	switch {
	case known && a.State == catalog.StateArchived && a.RelPath == f.rel:
		// already recorded here (a promote finished during the pass): never a copy of itself
		sc.seen[a.SHA256] = true
		if a.Mtime != f.mtime {
			err = db.SetArchivePath(sc.dbctx, a.SHA256, f.rel, f.mtime, now)
		}
		if err == nil {
			sc.r.Unchanged++
		}
	case !known && f.editedFrom != nil && !sc.hasCopy(f.editedFrom.SHA256):
		// the file at this path now holds new content
		err = db.RecordArchiveChange(sc.dbctx, *f.editedFrom, f.sha, f.fp, f.size, f.mtime, now)
		if err == nil {
			sc.r.Changed++
			sc.seen[f.editedFrom.SHA256] = true // the old row no longer exists
			sc.seen[f.sha] = true
		}
	case !known:
		// New content; an edited path whose old content survives as a copy
		// lands here too, and the old content moves to that copy in check.
		err = db.IndexAsset(sc.dbctx, catalog.Asset{SHA256: f.sha, Size: f.size, Kind: f.kind,
			State: catalog.StateArchived, RelPath: f.rel, Mtime: f.mtime, UpdatedAt: now}, f.fp, now)
		if err == nil {
			sc.r.Added++
			sc.seen[f.sha] = true
		}
	case a.State == catalog.StateArchived && sc.isGone(a.SHA256):
		err = db.SetArchivePath(sc.dbctx, a.SHA256, f.rel, f.mtime, now)
		if err == nil {
			sc.r.Moved++
			sc.seen[a.SHA256] = true
		}
	case a.State == catalog.StateArchived:
		// still at its own path, or below a folder this pass skipped: a duplicate in the archive
		c := catalog.ArchiveCopy{RelPath: f.rel, SHA256: a.SHA256, Size: f.size, Mtime: f.mtime, CheckedAt: now, AssetState: a.State}
		err = db.PutArchiveCopy(sc.dbctx, c)
		if err == nil {
			if _, had := sc.copies[f.rel]; !had {
				sc.r.Copies++
			} else {
				sc.r.Unchanged++ // a known copy read again (a re-index)
			}
			sc.keepCopy[f.rel] = true
			sc.sawCopy(c)
		}
	case a.State == catalog.StateMissing:
		err = db.SetArchivePath(sc.dbctx, a.SHA256, f.rel, f.mtime, now)
		if err == nil {
			sc.r.Reappeared++
			sc.seen[a.SHA256] = true
		}
	case a.State == catalog.StateCulled:
		err = db.SetArchivePath(sc.dbctx, a.SHA256, f.rel, f.mtime, now) // M4 Decision 9: a promote stopped before its catalog write
		if err == nil {
			sc.r.Recovered++
		}
	case a.State == catalog.StateStaged:
		// A staged file whose content is already here (imported before the
		// index knew this file), or a promote that stopped before its catalog
		// write; held folders never get here. The copy row lets Staging show
		// the file as in the archive. A cull, promote or forget changes the
		// asset's state, and the next pass settles the row from there.
		c := catalog.ArchiveCopy{RelPath: f.rel, SHA256: a.SHA256, Size: f.size, Mtime: f.mtime, CheckedAt: now, AssetState: a.State}
		err = db.PutArchiveCopy(sc.dbctx, c)
		if err == nil {
			sc.r.InStaging++
			sc.keepCopy[f.rel] = true
		}
	}
	if sc.entryChanged(f.rel, err) {
		sc.unresolved(&f)
		return nil
	}
	if err != nil {
		return fmt.Errorf("record %s: %w", f.rel, err)
	}
	if f.fp != "" && known {
		if err := db.AddFingerprint(sc.dbctx, f.fp, a.SHA256); err != nil { // insert-or-ignore: later moves of this file take the shortcut
			return err
		}
	}
	if !f.full {
		return nil
	}
	if d, was := sc.damage[f.rel]; was && d.SHA256 != f.sha {
		// Other content, recorded above as such. The damage is over when that
		// accepted it (the old content is an alias now), but not when the
		// content that was damaged here is simply gone.
		old, err := db.AssetsByHash(sc.dbctx, []string{d.SHA256})
		if err != nil {
			return err
		}
		if a, ok := old[d.SHA256]; ok && a.RelPath == f.rel && (a.State == catalog.StateMissing || a.State == catalog.StateArchived) {
			return nil
		}
		delete(sc.damage, f.rel)
		if err := db.ClearDamage(sc.dbctx, f.rel); err != nil {
			return err
		}
	}
	if known {
		return sc.verified(f)
	}
	return nil
}
