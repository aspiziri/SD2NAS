package checks

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestLockNamesCoverEveryAncestor(t *testing.T) {
	got := lockNames("Archive/2019/08/2019-08-10 - Lake/Capture/IMG_1.NEF")
	want := []string{"Archive/2019", "Archive/2019/08", "Archive/2019/08/2019-08-10 - Lake", "Archive/2019/08/2019-08-10 - Lake/Capture"}
	if !slices.Equal(got, want) {
		t.Fatalf("lockNames = %q; want %q", got, want)
	}
	if got := lockNames("Archive/x.jpg"); len(got) != 0 {
		t.Fatalf("a file right in Archive/: %q", got)
	}
}

func TestQuarantinePath(t *testing.T) {
	for q, want := range map[string]bool{
		"Management/SD2NAS/Quarantine/2026-12-08/a/x.jpg":             true,
		"Management/SD2NAS/Quarantine/../../../Archive/2019/keep.jpg": false,
		"Management/SD2NAS/Quarantine/2026-12-08/./x.jpg":             false,
		"Archive/a/x.jpg": false, "/Management/SD2NAS/Quarantine/x.jpg": false, "": false,
	} {
		if got := quarantinePath(q); got != want {
			t.Errorf("quarantinePath(%q) = %v", q, got)
		}
	}
}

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
	if err := moveNoReplace(src, dst); err != errTaken {
		t.Fatalf("onto an existing file: %v, want errTaken", err)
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
	if err := moveNoReplace(src, dst); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(dst)
	if err != nil || !fi.ModTime().Equal(mt) {
		t.Fatalf("moved file = %v, %v; want its modified time kept", fi, err)
	}
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("the source is still there: %v", err)
	}
	if err := moveNoReplace(src, dst); !os.IsNotExist(err) {
		t.Fatalf("a missing source: %v", err)
	}
}
