package archivefs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// ErrTaken: a never-overwrite move found something at the destination already.
var ErrTaken = errors.New("archivefs: the destination is taken")

// ErrBothNames: a move failed half way, and the file may be left under both
// its names (its share dropped, say).
var ErrBothNames = errors.New("archivefs: the file may be left under both names")

// moveNoReplace renames file src to dst but never replaces a file at dst
// (one a promote or an SMB client put there): it hard-links dst to src,
// which fails when dst exists, then removes src. On a filesystem without
// hard links it checks dst and renames, which leaves only a tiny window.
// ErrTaken when dst exists; a move across filesystems is syscall.EXDEV.
// landed runs once the file is at dst; its error takes the move back.
func moveNoReplace(src, dst string, landed func() error) error {
	err := link(src, dst)
	switch {
	case err == nil:
		err := landed()
		if err == nil {
			err = os.Remove(src)
		}
		if err != nil {
			// Both names point at the file: take the new one away again.
			if derr := os.Remove(dst); derr != nil {
				return fmt.Errorf("%w: %w", ErrBothNames, errors.Join(err, derr))
			}
		}
		return err
	case errors.Is(err, fs.ErrExist):
		return ErrTaken
	case errors.Is(err, syscall.EXDEV), errors.Is(err, fs.ErrNotExist):
		return err
	}
	if _, lerr := os.Lstat(dst); lerr == nil {
		return ErrTaken
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return lerr
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	if err := landed(); err != nil {
		if _, lerr := os.Lstat(dst); IsGone(lerr) {
			return nil // it had moved before the share dropped
		}
		return errors.Join(err, os.Rename(dst, src))
	}
	return nil
}

// link is os.Link; tests replace it to take the fallback, as a filesystem
// without hard links would.
var link = os.Link

// renameDirNoReplace renames folder src to dst but never replaces anything
// at dst: rename(2) would replace an empty folder there. It asks the kernel
// for RENAME_NOREPLACE; where that isn't supported (another OS, a FUSE
// filesystem that refuses the flag) it checks dst and renames, which leaves
// only a tiny window, closed for SD2NAS's own writers by the folder locks.
// ErrTaken when dst exists; a move across filesystems is syscall.EXDEV.
func renameDirNoReplace(src, dst string) error {
	err := renameAt2(src, dst)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist), errors.Is(err, syscall.ENOTEMPTY):
		return ErrTaken
	case !errors.Is(err, errNoRenameat2) && !errors.Is(err, syscall.ENOSYS) && !errors.Is(err, syscall.EINVAL):
		return err
	}
	if _, lerr := os.Lstat(dst); lerr == nil {
		return ErrTaken
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return lerr
	}
	return os.Rename(src, dst)
}

// renameAt2 is renameNoReplace; tests replace it to take the fallback,
// as an Unraid user share (FUSE, EINVAL for the flag) would.
var renameAt2 = renameNoReplace

// errNoRenameat2: this build can't ask for RENAME_NOREPLACE.
var errNoRenameat2 = errors.New("archivefs: renameat2 is not available")
