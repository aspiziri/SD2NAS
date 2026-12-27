// Package archivefs is the one way SD2NAS makes folders and moves files in
// the photos share. Every write that ends up in Archive/ passes its check: a
// share that isn't mounted looks like an empty folder, and what is written
// there is hidden once the share is back. internal/archiveops's
// TestOneWritePathIntoArchive keeps other packages from writing around it.
package archivefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// FS writes below one photos root. Paths are absolute; those outside
// Archive/ (Staging/, the quarantine folder) are never refused.
type FS struct {
	db   *catalog.DB
	root string

	mu    sync.Mutex
	known map[string]knownDir // by path
}

// knownDir is an archive folder FS just made, or moved a file out of. It may
// be empty although the index has files in it: the owner deleted the old
// folder of that name, or the move isn't recorded yet and may be undone.
type knownDir struct {
	info fs.FileInfo // the folder itself: a mount point underneath is another
	at   time.Time
}

// knownFor is how long a knownDir counts.
const knownFor = time.Minute

func New(db *catalog.DB, photosRoot string) *FS {
	return &FS{db: db, root: photosRoot, known: map[string]knownDir{}}
}

// EmptyError refuses a write into Archive/: its folder is empty, or Archive/
// isn't there, although the index has files in it.
type EmptyError struct {
	Folder string // "Archive/2019"
	Files  int    // indexed files below it, copies included
	Gone   bool   // Archive/ itself isn't there
}

// Error is a sentence for the owner.
func (e *EmptyError) Error() string {
	files := "files"
	if e.Files == 1 {
		files = "file"
	}
	if e.Gone {
		return fmt.Sprintf("%s/ isn't there, but SD2NAS indexed %d %s in it. Is its share mounted? Nothing was written.", e.Folder, e.Files, files)
	}
	return fmt.Sprintf("%s is empty, but SD2NAS indexed %d %s there. Is its share mounted? Nothing was written. If you deleted the files yourself, run an archive scan and mark them as missing on the Archive index page, then try again.",
		e.Folder, e.Files, files)
}

// CanWrite says why no file may be written at dst (an EmptyError, or that it
// can't tell); nil when it may. It looks at the disk as it is now. A new
// archive, with nothing indexed, may be written to whatever is in it, and so
// may a folder that doesn't exist yet.
func (f *FS) CanWrite(dst string) error { return f.check(dst, "") }

// MkdirAll makes folder dir and its parents, for a file to be written there.
func (f *FS) MkdirAll(dir string) error {
	if err := f.check(filepath.Join(dir, "x"), ""); err != nil {
		return err
	}
	return f.mkdir(dir)
}

func (f *FS) mkdir(dir string) error {
	var made []string
	for d := dir; d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		}
		made = append(made, d)
	}
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	f.know(made...)
	return nil
}

// Rename is os.Rename. For the never-overwrite moves, see Move and MoveDir.
func (f *FS) Rename(src, dst string) error {
	if err := f.check(dst, ""); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// Move renames file src to dst, never over anything (moveNoReplace). What the
// index lists at dst itself is no reason to refuse: that is a file put back.
func (f *FS) Move(src, dst string) error {
	if err := f.check(dst, dst); err != nil {
		return err
	}
	f.know(filepath.Dir(src))
	return moveNoReplace(src, dst)
}

// MoveInto is Move, making dst's folder first.
func (f *FS) MoveInto(src, dst string) error {
	if err := f.check(dst, dst); err != nil {
		return err
	}
	f.know(filepath.Dir(src))
	if err := f.mkdir(filepath.Dir(dst)); err != nil {
		return err
	}
	return moveNoReplace(src, dst)
}

// MoveDir renames folder src to dst, never over anything (renameDirNoReplace).
func (f *FS) MoveDir(src, dst string) error {
	if err := f.check(dst, ""); err != nil {
		return err
	}
	return renameDirNoReplace(src, dst)
}

// below is p as a slash path from the photos root; false outside Archive/.
func (f *FS) below(p string) (string, bool) {
	rel, err := filepath.Rel(f.root, p)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	return rel, strings.HasPrefix(rel, Dir+"/")
}

// check is CanWrite; what the index lists at except (if set) doesn't count.
// A move is never cut short by a stop, so neither is its check.
func (f *FS) check(dst, except string) error {
	rel, ok := f.below(dst)
	if !ok {
		return nil
	}
	look := Look{Read: f.list, Known: f.isKnown}
	if except != "" {
		except, _ = f.below(except)
	}
	folder, lookErr := look.EmptyAt(rel)
	e := EmptyError{Folder: folder}
	if lookErr != nil {
		e.Folder = Dir
	} else if folder == "" {
		if look.In(Dir) != Gone {
			return nil
		}
		e.Folder, e.Gone = Dir, true
	}
	n, err := f.db.ArchivedUnder(context.Background(), e.Folder, except)
	if err != nil || n == 0 {
		return err
	}
	if lookErr != nil {
		return fmt.Errorf("look at the archive before writing there: %w", lookErr)
	}
	e.Files = n
	return &e
}

// list reads folder dir up to the first entries that settle that it's in use.
func (f *FS) list(dir string) (out []fs.DirEntry, err error) {
	d, err := os.Open(filepath.Join(f.root, filepath.FromSlash(dir)))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	for {
		entries, err := d.ReadDir(256)
		out = append(out, entries...)
		for _, e := range entries {
			if Settles(e) {
				return out, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}

// know remembers folders dirs that are in Archive/ (knownDir).
func (f *FS) know(dirs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	maps.DeleteFunc(f.known, func(_ string, k knownDir) bool { return time.Since(k.at) > knownFor })
	for _, dir := range dirs {
		rel, ok := f.below(dir)
		if !ok && rel != Dir {
			continue
		}
		if info, err := os.Stat(dir); err == nil { // else the write says so itself
			f.known[rel] = knownDir{info: info, at: time.Now()}
		}
	}
}

// isKnown reports whether folder dir is still the very one f knows.
func (f *FS) isKnown(dir string) bool {
	f.mu.Lock()
	k, ok := f.known[dir]
	f.mu.Unlock()
	if !ok || time.Since(k.at) > knownFor {
		return false
	}
	info, err := os.Stat(filepath.Join(f.root, filepath.FromSlash(dir)))
	return err == nil && os.SameFile(info, k.info)
}

// IsGone reports whether err means that a file or folder doesn't exist, not
// that it couldn't be looked at.
func IsGone(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) }
