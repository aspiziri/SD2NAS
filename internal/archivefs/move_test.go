package archivefs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestMoveNoReplace(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a.jpg"), filepath.Join(dir, "b.jpg")
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(src, "keep me")
	mt := time.Unix(1_600_000_000, 0)
	if err := os.Chtimes(src, mt, mt); err != nil {
		t.Fatal(err)
	}
	write(dst, "already here")
	if err := moveNoReplace(src, dst, func() error { return nil }); err != ErrTaken {
		t.Fatalf("onto an existing file: %v, want ErrTaken", err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "already here" {
		t.Fatalf("the existing file was replaced: %q", b)
	}
	if b, _ := os.ReadFile(src); string(b) != "keep me" {
		t.Fatalf("the source changed: %q", b)
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := moveNoReplace(src, dst, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(dst)
	if err != nil || !fi.ModTime().Equal(mt) {
		t.Fatalf("moved file = %v, %v; want its modified time kept", fi, err)
	}
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("the source is still there: %v", err)
	}
	if err := moveNoReplace(src, dst, func() error { return nil }); !os.IsNotExist(err) {
		t.Fatalf("a missing source: %v", err)
	}
}

func TestRenameDirNoReplace(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "2015-06-21 - Lake"), filepath.Join(dir, "2015-06-18 - Lake")
	if err := os.MkdirAll(filepath.Join(src, "Capture"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "Capture", "a.jpg"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	// rename(2) would replace an empty folder: never here.
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := renameDirNoReplace(src, dst); err != ErrTaken {
		t.Fatalf("onto an empty folder: %v, want ErrTaken", err)
	}
	if _, err := os.Stat(filepath.Join(src, "Capture", "a.jpg")); err != nil {
		t.Fatalf("the source moved: %v", err)
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := renameDirNoReplace(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "Capture", "a.jpg")); err != nil || string(b) != "a" {
		t.Fatalf("after the rename: %q, %v", b, err)
	}
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("the source is still there: %v", err)
	}
}

// Where renameat2 refuses RENAME_NOREPLACE (an Unraid user share is FUSE:
// EINVAL; an old kernel: ENOSYS), the folder move falls back to checking
// and renaming, and still never moves onto anything, not even an empty
// folder, which rename(2) alone would replace.
func TestRenameDirNoReplaceFallback(t *testing.T) {
	for _, refusal := range []error{syscall.EINVAL, syscall.ENOSYS, errNoRenameat2} {
		t.Run(refusal.Error(), func(t *testing.T) {
			calls := 0
			was := renameAt2
			renameAt2 = func(src, dst string) error {
				calls++
				return &os.LinkError{Op: "renameat2", Old: src, New: dst, Err: refusal}
			}
			t.Cleanup(func() { renameAt2 = was })
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "2015-06-21 - Lake"), filepath.Join(dir, "2015-06-18 - Lake")
			if err := os.MkdirAll(filepath.Join(src, "Capture"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "Capture", "a.jpg"), []byte("a"), 0o644); err != nil {
				t.Fatal(err)
			}
			for name, put := range map[string]func() error{
				"an empty folder": func() error { return os.Mkdir(dst, 0o755) },
				"a file":          func() error { return os.WriteFile(dst, []byte("x"), 0o644) },
			} {
				if err := put(); err != nil {
					t.Fatal(err)
				}
				if err := renameDirNoReplace(src, dst); !errors.Is(err, ErrTaken) {
					t.Fatalf("onto %s: %v, want ErrTaken", name, err)
				}
				if _, err := os.Stat(filepath.Join(src, "Capture", "a.jpg")); err != nil {
					t.Fatalf("onto %s: the source moved: %v", name, err)
				}
				if err := os.Remove(dst); err != nil {
					t.Fatal(err)
				}
			}
			if err := renameDirNoReplace(src, dst); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(filepath.Join(dst, "Capture", "a.jpg")); err != nil || string(b) != "a" {
				t.Fatalf("after the fallback rename: %q, %v", b, err)
			}
			if calls != 3 {
				t.Errorf("renameat2 asked %d times, want 3 (each try goes to it first)", calls)
			}
		})
	}
	// Any other error from renameat2 is passed on, not retried another way.
	was := renameAt2
	renameAt2 = func(src, dst string) error {
		return &os.LinkError{Op: "renameat2", Old: src, New: dst, Err: syscall.EXDEV}
	}
	t.Cleanup(func() { renameAt2 = was })
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := renameDirNoReplace(filepath.Join(dir, "a"), filepath.Join(dir, "b")); !errors.Is(err, syscall.EXDEV) {
		t.Errorf("EXDEV: %v", err)
	}
}
