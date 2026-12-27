package archivefs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// drop is unmount, with mount to put the share back; it fails when anything
// was written under the mount point.
func (e *env) drop(rel string) (mount func()) {
	e.t.Helper()
	dir, away := e.abs(rel), filepath.Join(e.t.TempDir(), "away")
	e.must(os.Rename(dir, away), os.Mkdir(dir, 0o755))
	return func() {
		e.t.Helper()
		e.must(os.Remove(dir), os.Rename(away, dir))
	}
}

// A share drops just before, during or just after a move, out of Archive/
// and into it. The file is still there afterwards, nothing is under the mount
// point, and no mount point counts as a folder in use.
func TestMoveWhenTheShareDrops(t *testing.T) {
	const in, out = "Archive/2019/a.JPG", "Quarantine/a.JPG"
	for _, share := range []string{"", "Archive", "Archive/2019"} {
		for _, stage := range []string{"earlier", "before", "landed", "after"} {
			for _, into := range []bool{false, true} {
				name := map[string]string{"": "the whole share"}[share] + share + ", " + stage + map[bool]string{false: ", out", true: ", in"}[into]
				t.Run(name, func(t *testing.T) {
					e := newEnv(t)
					src, dst := in, out
					if into {
						src, dst = out, in
					}
					e.index(in, catalog.StateArchived)
					e.index("Archive/2019/b.JPG", catalog.StateArchived)
					e.write("Archive/2019/b.JPG")
					e.write(src)
					var mount func()
					if stage == "earlier" {
						mount = e.drop(share)
					}
					e.fs.AtMove = func(at, _, _ string) {
						if at == stage {
							mount = e.drop(share)
						}
					}
					err := e.fs.MoveInto(e.abs(src), e.abs(dst))
					t.Log(err)
					if mount == nil {
						t.Fatal("the share never dropped")
					}
					if (stage == "before" || stage == "earlier") && err == nil && (into || share == "") {
						t.Error("no error, though the share was gone")
					}
					var empty *EmptyError
					if err := e.fs.CanWrite(e.abs("Archive/2019/c.JPG")); !errors.As(err, &empty) {
						t.Errorf("CanWrite under the mount point = %v, want EmptyError", err)
					}
					mount()
					if !e.exists(src) && !e.exists(dst) {
						t.Error("the file is lost")
					}
					if err == nil && !e.exists(dst) {
						t.Error("the move succeeded, but the file isn't there")
					}
					if err != nil && !errors.Is(err, ErrBothNames) && (!e.exists(src) || e.exists(dst)) {
						t.Errorf("the move failed (%v), but the file moved", err)
					}
				})
			}
		}
	}
}

// The Reviewer's case: a move out of a folder whose share dropped already
// fails, and doesn't make its mount point a folder in use for a minute.
func TestAFailedMoveDoesNotOpenItsFolder(t *testing.T) {
	for name, move := range map[string]func(f *FS, src, dst string) error{"Move": (*FS).Move, "MoveInto": (*FS).MoveInto} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.index("Archive/2019/a.JPG", catalog.StateArchived)
			e.write("Archive/2019/a.JPG")
			e.write("Quarantine/b.JPG")
			mount := e.drop("Archive/2019")
			if err := move(e.fs, e.abs("Archive/2019/a.JPG"), e.abs("Quarantine/a.JPG")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the move: %v, want that the file isn't there", err)
			}
			var empty *EmptyError
			if err := e.fs.Move(e.abs("Quarantine/b.JPG"), e.abs("Archive/2019/b.JPG")); !errors.As(err, &empty) {
				t.Errorf("a move under the mount point: %v, want EmptyError", err)
			}
			mount()
		})
	}
}

// Without hard links (the rename fallback), a file that landed under the
// mount point goes back too.
func TestMoveTakenBackWithoutHardLinks(t *testing.T) {
	was := link
	link = func(string, string) error { return syscall.EPERM }
	t.Cleanup(func() { link = was })
	e := newEnv(t)
	e.index("Archive/2019/b.JPG", catalog.StateArchived)
	e.write("Archive/2019/b.JPG")
	e.write("Quarantine/a.JPG")
	src, dst := e.abs("Quarantine/a.JPG"), e.abs("Archive/2019/a.JPG")
	mounted := e.abs("mounted")
	e.fs.AtMove = func(at, _, _ string) {
		if at == "before" { // between the check and the rename
			e.must(os.Rename(e.abs("Archive/2019"), mounted), os.Mkdir(e.abs("Archive/2019"), 0o755))
		}
	}
	if err := e.fs.Move(src, dst); !errors.Is(err, errDropped) {
		t.Fatalf("Move = %v, want errDropped", err)
	}
	if !e.exists("Quarantine/a.JPG") || e.exists("Archive/2019/a.JPG") {
		t.Error("the file isn't back where it was")
	}
}

// A folder whose identity changed but that still holds its files (a network
// filesystem that doesn't keep one) isn't a dropped share.
func TestMoveIntoAFolderWithANewIdentity(t *testing.T) {
	e := newEnv(t)
	e.index("Archive/2019/b.JPG", catalog.StateArchived)
	e.write("Archive/2019/b.JPG")
	e.write("Quarantine/a.JPG")
	e.fs.AtMove = func(at, _, _ string) {
		if at == "before" {
			e.must(os.Rename(e.abs("Archive/2019"), e.abs("old")), os.Mkdir(e.abs("Archive/2019"), 0o755),
				os.Rename(e.abs("old/b.JPG"), e.abs("Archive/2019/b.JPG")))
		}
	}
	e.must(e.fs.Move(e.abs("Quarantine/a.JPG"), e.abs("Archive/2019/a.JPG")))
	if _, err := os.Lstat(e.abs("Quarantine/a.JPG")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the source: %v, want it gone", err)
	}
}
