package archiveops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The session runs many commands through one process; a command that
// doesn't answer in time kills it, and the next command starts another.
func TestExifSession(t *testing.T) {
	if _, err := exec.LookPath("exiftool"); err != nil {
		if os.Getenv("SD2NAS_REQUIRE_TOOLS") == "1" {
			t.Fatalf("exiftool is required: %v", err)
		}
		t.Skip("exiftool is not installed")
	}
	s := &exifSession{cmd: "exiftool"}
	defer s.close()
	ctx := t.Context()
	for range 3 {
		out, _, err := s.run(ctx, []string{"-ver"})
		if err != nil || len(strings.TrimSpace(string(out))) == 0 {
			t.Fatalf("-ver: %q, %v", out, err)
		}
	}
	if s.starts != 1 {
		t.Errorf("started %d times for 3 commands", s.starts)
	}
	// What exiftool says about a missing file comes back on stderr, and the process lives on.
	if _, stderr, err := s.run(ctx, []string{"-j", filepath.Join(t.TempDir(), "missing.jpg")}); err != nil || !strings.Contains(stderr, "not found") {
		t.Errorf("a missing file: %q, %v", stderr, err)
	}
	if _, _, err := s.run(ctx, []string{"-ver", "a\nb"}); err == nil {
		t.Error("an argument with a line break was sent")
	}
	if s.starts != 1 {
		t.Errorf("restarted after a refused command: %d", s.starts)
	}
}

func TestExifSessionTimeout(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	hang := filepath.Join(t.TempDir(), "exiftool")
	if err := os.WriteFile(hang, []byte("#!"+sh+"\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &exifSession{cmd: hang}
	defer s.close()
	for i := range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		start := time.Now()
		_, _, err := s.run(ctx, []string{"-ver"})
		cancel()
		if err == nil || !strings.Contains(err.Error(), "didn't answer in time") || time.Since(start) > 5*time.Second {
			t.Fatalf("a hung exiftool: %v after %v", err, time.Since(start))
		}
		if s.proc != nil || s.starts != i+1 {
			t.Errorf("after the timeout: proc %v, starts %d", s.proc, s.starts)
		}
	}
}

// A command's time limit grows with the file: a 4 GB GoPro chapter gets 10 minutes.
func TestExifTimeout(t *testing.T) {
	for size, want := range map[int64]time.Duration{0: 2 * time.Minute, 2_200_000: 2 * time.Minute, 4_000_000_000: 10 * time.Minute} {
		if got := exifTimeout(size); got != want {
			t.Errorf("exifTimeout(%d) = %v, want %v", size, got, want)
		}
	}
}
