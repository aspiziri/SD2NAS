package checks

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// CheckSilentDamage lists archive files whose contents changed although
// their size and modified time didn't (MYPR-652): a failing disk or a bad
// copy, which nothing else notices.
const CheckSilentDamage = "silent_damage"

// What is known of one copy of a damaged file's content (Member.State).
const (
	StateDamaged   = "damaged"
	StateHealthy   = "healthy"   // read in full since the damage was found, and it matched
	StateUnchecked = "unchecked" // not read since
	StateMissing   = "missing"   // the damaged file itself, gone from the archive since
)

// Groups of silent damage findings.
const (
	groupNoCopy  = "none"    // no healthy copy known
	groupHealthy = "healthy" // a healthy copy, in the archive or in quarantine
)

// silentDamageCheck re-reads a part of the archive on each run, the files
// read longest ago first, so that all of it is read once every cycle_days
// runs. What it finds is stored as it goes (catalog.ArchiveDamage): each
// run lists all damage known, whoever found it, and a stopped run loses
// nothing. It changes no file.
func silentDamageCheck() *check {
	return &check{id: CheckSilentDamage, title: "Silent damage", contents: true, grouped: true,
		options: []option{{key: "cycle_days", def: 90, min: 7, max: 365}},
		run:     runSilentDamage, stored: silentFindings,
		coverage: func(ctx context.Context, db *catalog.DB) (c Coverage, err error) {
			c.Files, c.Checked, err = db.ArchiveCoverage(ctx)
			return c, err
		}}
}

func runSilentDamage(r *run) ([]Finding, error) {
	files, err := r.s.db.ArchiveFiles(r.dbctx)
	if err != nil {
		return nil, err
	}
	var known, rest []catalog.ArchiveFile
	var total int64
	for _, f := range files {
		total += f.Size
		if f.Damaged {
			known = append(known, f) // first, whatever the slice: a restored file clears itself
		} else {
			rest = append(rest, f)
		}
	}
	days := int64(r.intOpt("cycle_days"))
	budget := (total + days - 1) / days
	planned, left := len(known), budget
	for _, f := range rest {
		if left <= 0 {
			break
		}
		left -= f.Size
		planned++
	}
	r.phase(PhaseContents, planned)
	settled := map[string]bool{} // content whose other copies this run looked at
	read := func(f catalog.ArchiveFile) (readState, error) {
		if err := r.wait(); err != nil {
			return readNot, err
		}
		r.step(f.RelPath)
		st, err := r.verify(f)
		if err == nil && st == readDamaged && !settled[f.SHA256] {
			settled[f.SHA256] = true
			err = r.readOthers(f.SHA256)
		}
		return st, err
	}
	for _, f := range known {
		st, err := read(f)
		if err != nil {
			return nil, err
		}
		if st == readNot && !settled[f.SHA256] { // away or being changed: its damage still stands
			settled[f.SHA256] = true
			if err := r.readOthers(f.SHA256); err != nil {
				return nil, err
			}
		}
	}
	// Damaged files that went missing: there may be a healthy copy in quarantine.
	damage, err := r.s.db.ArchiveDamages(r.dbctx)
	if err != nil {
		return nil, err
	}
	for _, d := range damage {
		if d.Missing && !settled[d.SHA256] {
			settled[d.SHA256] = true
			if err := r.readOthers(d.SHA256); err != nil {
				return nil, err
			}
		}
	}
	for i, f := range rest {
		if budget <= 0 {
			break
		}
		st, err := read(f)
		if err != nil {
			return nil, err
		}
		if st == readNot { // it cost nothing: the slice goes on to the next one
			if i+1 < len(rest) {
				r.more(1)
			}
			continue
		}
		budget -= f.Size
	}
	r.phase(PhaseChecking, 0)
	return silentFindings(r)
}

// readOthers reads the other copies of damaged content sha, in the archive
// and in quarantine, unless they were read since the damage was found: only
// that makes one a healthy copy.
func (r *run) readOthers(sha string) error {
	for again := true; again; {
		again = false
		found, err := r.lastFound(sha)
		if err != nil || found.IsZero() {
			return err
		}
		files, err := r.s.db.ArchiveFilesOf(r.dbctx, sha)
		if err != nil {
			return err
		}
		for _, f := range files {
			if f.Damaged || !f.VerifiedAt.Before(found) {
				continue
			}
			if err := r.wait(); err != nil {
				return err
			}
			r.more(1)
			r.step(f.RelPath)
			st, err := r.verify(f)
			if err != nil {
				return err
			}
			if st == readDamaged {
				again = true // newer damage: what was read before it is read again
			}
		}
	}
	found, err := r.lastFound(sha)
	if err != nil {
		return err
	}
	qs, err := r.s.db.QuarantinedCopiesOf(r.dbctx, sha)
	if err != nil {
		return err
	}
	for _, q := range qs {
		if !q.CheckedAt.Before(found) {
			continue
		}
		if err := r.wait(); err != nil {
			return err
		}
		r.more(1)
		r.step(q.RelPath)
		if _, err := r.s.quarantinedHealthy(r.ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// lastFound is when the newest damage of content sha was found; zero: none.
func (r *run) lastFound(sha string) (time.Time, error) {
	ds, err := r.s.db.ArchiveDamagesOf(r.dbctx, sha)
	var last time.Time
	for _, d := range ds {
		if d.FoundAt.After(last) {
			last = d.FoundAt
		}
	}
	return last, err
}

// listDamage brings Silent damage's findings up to date when something other
// than a run met damage, so the page its message points to shows it.
func (s *Service) listDamage(ctx context.Context) error {
	if !s.unlisted.Load() {
		return nil
	}
	now, c := s.now(), s.byID[CheckSilentDamage]
	found, err := silentFindings(&run{s: s, ctx: ctx, dbctx: ctx, c: c})
	if err == nil {
		err = s.store(ctx, c, found, &RunResult{StartedAt: now, FinishedAt: now})
	}
	if err != nil {
		s.unlisted.Store(true)
		return fmt.Errorf("list the damage found: %w", err)
	}
	return nil
}

// silentFindings lists all damage that counts, one finding per damaged path,
// with what is known of the content's other copies. A damaged file that went
// missing stays listed: it is why a card isn't safe to format.
func silentFindings(r *run) ([]Finding, error) {
	r.s.unlisted.Store(false)
	db := r.s.db
	damage, err := db.ArchiveDamages(r.dbctx)
	if err != nil {
		return nil, err
	}
	ingests := map[int64]*IngestRef{}
	var out []Finding
	for _, d := range damage {
		if !d.Live && !d.Missing {
			continue
		}
		member := func(rel string, size int64, state string, at time.Time) Member {
			return Member{SHA256: d.SHA256, RelPath: rel, Size: size, Kind: d.Kind, State: state, ReadAt: at}
		}
		f := Finding{Key: d.RelPath + "\n" + d.SHA256 + "\n" + d.FoundSHA256, Folder: sessionFolder(d.RelPath), Reason: "changed",
			Group: groupNoCopy, FoundAt: d.FoundAt, Members: []Member{member(d.RelPath, d.Size, StateDamaged, d.CheckedAt)}}
		if d.Missing {
			f.Members[0].State = StateMissing
		}
		if d.FoundSHA256 == "" {
			f.Reason = "unreadable"
		}
		files, err := db.ArchiveFilesOf(r.dbctx, d.SHA256)
		if err != nil {
			return nil, err
		}
		for _, o := range files {
			switch {
			case o.RelPath == d.RelPath:
			case o.Damaged:
				f.Members = append(f.Members, member(o.RelPath, o.Size, StateDamaged, time.Time{}))
			case !o.VerifiedAt.Before(d.FoundAt):
				f.Members = append(f.Members, member(o.RelPath, o.Size, StateHealthy, o.VerifiedAt))
			default:
				f.Members = append(f.Members, member(o.RelPath, o.Size, StateUnchecked, time.Time{}))
			}
		}
		qs, err := db.QuarantinedCopiesOf(r.dbctx, d.SHA256)
		if err != nil {
			return nil, err
		}
		for _, q := range qs {
			m := member(q.RelPath, q.Size, StateUnchecked, time.Time{})
			switch {
			case !q.VerifiedAt.Before(d.FoundAt):
				m.State, m.ReadAt = StateHealthy, q.VerifiedAt
			case !q.CheckedAt.Before(d.FoundAt):
				m.State = StateDamaged
			}
			m.Quarantined = true
			f.Members = append(f.Members, m)
		}
		for _, m := range f.Members {
			if m.State == StateHealthy {
				f.Group = groupHealthy
			}
		}
		if f.Members[0].Capture, err = r.captureOfSHA(d.SHA256); err != nil {
			return nil, err
		}
		if f.Ingest, err = r.ingestRef(d.FirstIngest, ingests); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// captureOfSHA is captureOf for content sha, without a header pass.
func (r *run) captureOfSHA(sha string) (string, error) {
	found, err := r.s.db.AssetsByHash(r.dbctx, []string{sha})
	if err != nil {
		return "", err
	}
	if r.metas == nil {
		r.metas = map[string]catalog.AssetMeta{}
	}
	m, err := r.s.db.AssetMetaOf(r.dbctx, sha)
	switch {
	case err == nil:
		r.metas[sha] = m
	case !errors.Is(err, catalog.ErrNotFound):
		return "", err
	}
	return r.captureOf(found[sha]), nil
}

// readState is what reading an archive file in full told.
type readState int

const (
	readNot     readState = iota // not read: gone, changed (the indexer's), locked or not readable by SD2NAS
	readSame                     // it matches
	readOther                    // files were renamed among themselves: it holds another one's content
	readDamaged                  // damaged; recorded
)

// verify reads f for a run, counting it.
func (r *run) verify(f catalog.ArchiveFile) (readState, error) {
	if r.s.held != nil && r.s.held(f.RelPath) {
		return readNot, nil
	}
	st, err := r.s.verify(r.ctx, f)
	if errors.Is(err, errUnreadable) {
		r.s.log.Warn("silent damage: a file can't be read", "path", f.RelPath, "err", err)
		r.res.Unread++
		return readNot, nil
	}
	if err == nil && st != readNot {
		r.res.Checked++
	}
	return st, err
}

// errUnreadable: a file couldn't be read for a reason that says nothing
// about its contents (permissions, too many open files …).
var errUnreadable = errors.New("checks: can't be read")

// verify reads the archive file f in full, compares it with the content
// the catalog has for it and records the outcome. Only a file with its
// catalogued size and modified time, before and after the read, is judged:
// any other is an edit or a move, which the indexer handles.
func (s *Service) verify(ctx context.Context, f catalog.ArchiveFile) (readState, error) {
	st, _, err := s.readFile(ctx, f)
	return st, err
}

// readFile is verify, with the hash of what the file holds; "" when the disk
// couldn't deliver it, or it wasn't read.
func (s *Service) readFile(ctx context.Context, f catalog.ArchiveFile) (st readState, found string, err error) {
	d := onDisk{rel: f.RelPath, size: f.Size, mtime: f.Mtime}
	if !archivePath(f.RelPath) || !s.present(d, true) {
		return readNot, "", nil
	}
	found, err = s.readContent(ctx, s.abs(f.RelPath), f.SHA256)
	if err != nil {
		return readNot, "", err
	}
	if !s.present(d, true) {
		return readNot, "", nil
	}
	dbctx, now := context.WithoutCancel(ctx), s.now()
	if found == f.SHA256 {
		if f.Damaged {
			s.unlisted.Store(true)
		}
		return readSame, found, s.db.MarkVerified(dbctx, f.RelPath, f.SHA256, f.Size, f.Mtime, now)
	}
	if found != "" {
		renamed, err := s.db.Renamed(ctx, f.RelPath, f.SHA256, found, f.Size, f.Mtime, func(rel string) (string, error) { return s.hash(ctx, s.abs(rel)) })
		if err != nil {
			return readNot, "", err
		}
		if renamed {
			if f.Damaged { // what it was before the rename
				s.unlisted.Store(true)
				if err := s.db.ClearDamage(dbctx, f.RelPath); err != nil {
					return readNot, "", err
				}
			}
			return readOther, found, s.db.MarkChecked(dbctx, f.RelPath, f.SHA256, f.Size, f.Mtime, now)
		}
	}
	err = s.db.RecordDamage(dbctx, catalog.ArchiveDamage{RelPath: f.RelPath, SHA256: f.SHA256, FoundSHA256: found, Size: f.Size, Mtime: f.Mtime}, now)
	if errors.Is(err, catalog.ErrNotFound) {
		return readNot, "", nil // its catalog entry changed meanwhile
	}
	if err != nil {
		return readNot, "", err
	}
	s.unlisted.Store(true)
	s.log.Warn("archive file damaged: its contents changed but not its size or modified time", "path", f.RelPath, "sha256", f.SHA256, "found", found)
	return readDamaged, found, nil
}

// readContent hashes file p, which should be content want, and reads it a
// second time before it says otherwise. "" is a disk error; an error that
// says nothing about the contents is errUnreadable.
func (s *Service) readContent(ctx context.Context, p, want string) (string, error) {
	found := ""
	for range 2 {
		sum, err := s.hash(ctx, p)
		switch {
		case err == nil && sum == want:
			return want, nil
		case err == nil:
			found = sum
		case ctx.Err() != nil:
			return "", ctx.Err()
		case diskError(err):
			found = ""
		default:
			return "", fmt.Errorf("%w: %w", errUnreadable, err)
		}
	}
	return found, nil
}

// diskError reports whether err means the disk couldn't deliver a file's
// contents: an I/O error, or a file system whose checksum doesn't match.
func diskError(err error) bool {
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.EUCLEAN) || errors.Is(err, syscall.EBADMSG)
}

// quarantinedHealthy reads quarantined file q in full, records it, and
// reports whether it still holds its content. A file that can't be judged
// counts as healthy, so nothing deletes it by mistake, but isn't recorded.
func (s *Service) quarantinedHealthy(ctx context.Context, q catalog.QuarantineFile) (bool, error) {
	ok, _, err := s.readQuarantined(ctx, q)
	return ok, err
}

// readQuarantined is quarantinedHealthy, with the hash of what the file
// holds instead; "" when the disk couldn't deliver it.
func (s *Service) readQuarantined(ctx context.Context, q catalog.QuarantineFile) (healthy bool, found string, err error) {
	if present, _ := s.inQuarantine(q); !present {
		return false, "", nil
	}
	found, err = s.readContent(ctx, s.abs(q.QPath), q.SHA256)
	if errors.Is(err, errUnreadable) {
		s.log.Warn("silent damage: a quarantined file can't be read", "path", q.QPath, "err", err)
		return true, "", nil
	}
	if err != nil {
		return false, "", err
	}
	err = s.db.MarkQuarantineRead(context.WithoutCancel(ctx), q.ID, found == q.SHA256, s.now())
	if errors.Is(err, catalog.ErrNotFound) {
		err = nil // purged or restored meanwhile
	}
	return found == q.SHA256, found, err
}

// knownBad reports whether the last read of quarantined file q found it damaged.
func knownBad(q catalog.QuarantineFile) bool { return !q.CheckedAt.IsZero() && q.VerifiedAt.IsZero() }
