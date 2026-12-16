//go:build linux && (amd64 || arm64)

package archiveops

import (
	"os"
	"syscall"
	"unsafe"
)

const flagNoReplace = 1 // RENAME_NOREPLACE

// atFDCWD is AT_FDCWD (-100) as the kernel reads it.
var atFDCWD = func() uintptr { fd := -100; return uintptr(fd) }()

// renameNoReplace is renameat2(AT_FDCWD, src, AT_FDCWD, dst, RENAME_NOREPLACE).
func renameNoReplace(src, dst string) error {
	s, err := syscall.BytePtrFromString(src)
	if err != nil {
		return err
	}
	d, err := syscall.BytePtrFromString(dst)
	if err != nil {
		return err
	}
	_, _, e := syscall.Syscall6(sysRenameat2, atFDCWD, uintptr(unsafe.Pointer(s)), atFDCWD,
		uintptr(unsafe.Pointer(d)), flagNoReplace, 0)
	if e != 0 {
		return &os.LinkError{Op: "renameat2", Old: src, New: dst, Err: e}
	}
	return nil
}
