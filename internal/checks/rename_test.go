package checks

import (
	"slices"
	"testing"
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
