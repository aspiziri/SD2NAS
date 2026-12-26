package indexer

import (
	"cmp"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archivefs"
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

// look is a fresh look at the archive's folders.
func (s *Service) look() archivefs.Look {
	return archivefs.Look{
		Read: func(dir string) ([]fs.DirEntry, error) {
			return s.readDir(filepath.Join(s.photosRoot, filepath.FromSlash(dir)))
		},
	}
}

// holdBack finds the archived rows and copies in rows and sc.copies that
// were not seen because their folder is empty, for check to leave alone
// (heldAt, heldSHA), and lists those folders in r.Empty. Files whose folder
// can't be read are left alone too. It looks at the disk as it is now, not at
// the pass's listing: a share can go in the middle of that.
func (sc *scan) holdBack(rows []catalog.ArchiveEntry) {
	count, unread := map[string]int{}, map[string]bool{}
	hold := func(rel, sha string) {
		if sc.s.held(rel) {
			return // a promote writes there; check leaves it alone too
		}
		dir, err := sc.look.EmptyAt(rel)
		if err == nil && (dir == "" || dir == sc.confirmed) {
			return
		}
		if err != nil && !unread[err.Error()] {
			unread[err.Error()] = true
			sc.r.errorf("can't tell whether files are gone or their share isn't mounted, so they are left as they are: %v", err)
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
