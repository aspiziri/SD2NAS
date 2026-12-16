package archiveops

import (
	"os"
	"path/filepath"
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
	if err := MoveNoReplace(src, dst); err != ErrTaken {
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
	if err := MoveNoReplace(src, dst); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(dst)
	if err != nil || !fi.ModTime().Equal(mt) {
		t.Fatalf("moved file = %v, %v; want its modified time kept", fi, err)
	}
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("the source is still there: %v", err)
	}
	if err := MoveNoReplace(src, dst); !os.IsNotExist(err) {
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
