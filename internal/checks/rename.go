package checks

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// errTaken: moveNoReplace found something at the destination already.
var errTaken = errors.New("checks: the destination is taken")

// moveNoReplace renames src to dst but never replaces a file at dst (one a
// promote or an SMB client put there): it hard-links dst to src, which
// fails when dst exists, then removes src. On a filesystem without hard
// links it checks dst and renames, which leaves only a tiny window.
// errTaken when dst exists; a move across filesystems is syscall.EXDEV.
func moveNoReplace(src, dst string) error {
	err := os.Link(src, dst)
	switch {
	case err == nil:
		if rerr := os.Remove(src); rerr != nil {
			// Both names point at the file: take the new one away again.
			return errors.Join(rerr, os.Remove(dst))
		}
		return nil
	case errors.Is(err, fs.ErrExist):
		return errTaken
	case errors.Is(err, syscall.EXDEV), errors.Is(err, fs.ErrNotExist):
		return err
	}
	if _, lerr := os.Lstat(dst); lerr == nil {
		return errTaken
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return lerr
	}
	return os.Rename(src, dst)
}
