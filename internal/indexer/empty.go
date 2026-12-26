package indexer

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// EmptyFolder is a folder under Archive/ (or Archive/ itself) that is there
// but holds nothing, although the index has files below it. A share that
// isn't mounted looks just like that, so a pass leaves those files as they
// are until the owner says that they are gone (ConfirmEmpty).
type EmptyFolder struct {
	Folder string    `json:"folder"` // "Archive/2019"
	Files  int       `json:"files"`  // indexed files below it, copies included
	Since  time.Time `json:"since"`  // the pass that first found it empty
}

var (
	// ErrNotEmpty is ConfirmEmpty's answer for a folder the last pass didn't report as empty.
	ErrNotEmpty = errors.New("indexer: the last scan didn't find that folder empty")
	// ErrRunning is ConfirmEmpty's answer while a pass runs.
	ErrRunning = errors.New("indexer: a scan is running")
)

// ConfirmEmpty starts a pass that marks the files below folder missing if it
// is still empty: the owner says they are gone. folder must be one of the
// last pass's Empty. It holds for that one pass only, so the same folder
// found empty again later is asked about again.
func (s *Service) ConfirmEmpty(folder string) error {
	s.mu.Lock()
	var err error
	switch last := s.status.Last; {
	case s.closed:
		err = ErrClosed
	case s.status.Running != nil:
		err = ErrRunning
	case last == nil || !slices.ContainsFunc(last.Empty, func(e EmptyFolder) bool { return e.Folder == folder }):
		err = ErrNotEmpty
	default:
		s.confirmed = folder
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if !s.startPass(TriggerManual, false) {
		s.takeConfirmed()
		return ErrRunning
	}
	return nil
}

// takeConfirmed returns the folder the owner confirmed and forgets it.
func (s *Service) takeConfirmed() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.confirmed
	s.confirmed = ""
	return f
}

// lastEmpty is what the last pass found empty.
func (s *Service) lastEmpty() []EmptyFolder {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Last == nil {
		return nil
	}
	return s.status.Last.Empty
}

// OutOfSight reports whether archived asset a can't be found right now
// because the folder of its file, or of a copy of it, was empty at the last
// pass and still doesn't show it: the catalog keeps the asset archived, but
// an import must not call a card that holds it safe to format. The disk is
// only looked at while there are such folders.
func (s *Service) OutOfSight(ctx context.Context, a catalog.Asset) (bool, error) {
	empty := s.lastEmpty()
	if len(empty) == 0 || a.State != catalog.StateArchived {
		return false, nil
	}
	copies, err := s.db.ArchiveCopiesOf(ctx, a.SHA256)
	if err != nil {
		return false, err
	}
	rels := []string{a.RelPath}
	for _, c := range copies {
		rels = append(rels, c.RelPath)
	}
	below := false
	for _, rel := range rels {
		if fi, err := os.Lstat(filepath.Join(s.photosRoot, filepath.FromSlash(rel))); err == nil && fi.Mode().IsRegular() && fi.Size() == a.Size {
			return false, nil
		}
		below = below || slices.ContainsFunc(empty, func(e EmptyFolder) bool { return strings.HasPrefix(rel, e.Folder+"/") })
	}
	return below, nil
}

// emptyAt returns the empty folder that file rel is missing from, the
// topmost one when its parents hold nothing else either; "" when rel's
// nearest folder still on disk holds something, so that rel itself is what
// went. It looks at the disk as it is now, not at the pass's listing: a
// share can go in the middle of that. ok is false when it can't tell.
func (sc *scan) emptyAt(rel string) (folder string, ok bool) {
	for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
		switch sc.lookIn(dir) {
		case dirUnread:
			return "", false
		case dirInUse:
			return folder, true
		case dirBare:
			folder = dir
		}
		if dir == ArchiveDir {
			break
		}
	}
	return folder, true
}

// dirState is what lookIn found.
type dirState int

const (
	dirGone   dirState = iota // it doesn't exist
	dirBare                   // nothing in it, or only folders with nothing in them
	dirInUse                  // something in it
	dirUnread                 // it can't be read
)

// builtin are the skip rules no setting changes.
var builtin catalog.ArchiveSkipRules

// lookIn says what is in folder dir (a slash path from the photos root), once
// per pass. Names no setting can make the indexer look at don't count: a NAS
// writes its own into a mount point too.
func (sc *scan) lookIn(dir string) dirState {
	st, ok := sc.dirs[dir]
	if !ok {
		st = sc.readState(dir)
		sc.dirs[dir] = st
	}
	return st
}

func (sc *scan) readState(dir string) dirState {
	entries, err := sc.s.readDir(sc.abs(dir))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return dirGone
	}
	if err != nil {
		sc.r.errorf("%s: %v", dir, err)
		return dirUnread
	}
	for _, e := range entries {
		if builtin.File(e.Name()) {
			continue
		}
		if !e.IsDir() {
			return dirInUse
		}
		if st := sc.lookIn(dir + "/" + e.Name()); st == dirInUse || st == dirUnread {
			return st
		}
	}
	return dirBare
}

// holdBack finds the archived rows and copies in rows and sc.copies that
// were not seen because their folder is empty, for check to leave alone
// (heldAt, heldSHA), and lists those folders in r.Empty. Files whose folder
// can't be read are left alone too.
func (sc *scan) holdBack(rows []catalog.ArchiveEntry) {
	count := map[string]int{}
	hold := func(rel, sha string) {
		if sc.s.held(rel) {
			return // a promote writes there; check leaves it alone too
		}
		dir, ok := sc.emptyAt(rel)
		if ok && (dir == "" || dir == sc.confirmed) {
			return
		}
		if dir != "" {
			count[dir]++
		}
		sc.heldAt[rel], sc.heldSHA[sha] = true, true
	}
	for _, e := range rows {
		hold(e.RelPath, e.SHA256)
	}
	for rel, c := range sc.copies {
		// A staged file's copy isn't held back: Staging would go on offering
		// to cull that file as one that is safely in the archive.
		if sc.keepCopy[rel] || sc.unreadAt[rel] || !sc.inScope(rel) || c.AssetState != catalog.StateArchived {
			continue
		}
		hold(rel, c.SHA256)
	}
	since := map[string]time.Time{}
	for _, e := range sc.s.lastEmpty() {
		since[e.Folder] = e.Since
	}
	sc.r.Empty = nil
	for dir, n := range count {
		at, ok := since[dir]
		if !ok {
			at = sc.r.StartedAt
		}
		sc.s.log.Warn("archive folder is empty but the index has files in it; left as they are (is its share mounted?)", "folder", dir, "files", n)
		sc.r.Empty = append(sc.r.Empty, EmptyFolder{Folder: dir, Files: n, Since: at})
	}
	slices.SortFunc(sc.r.Empty, func(a, b EmptyFolder) int { return cmp.Compare(a.Folder, b.Folder) })
}
