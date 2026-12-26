package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/staging"
)

// unmountArchive leaves Archive/ as the mount point of a share that isn't
// mounted; mount puts its files back, and fails when anything was written.
func unmountArchive(t *testing.T, f fullServer) (mount func()) {
	t.Helper()
	dir, away := filepath.Join(f.photos, "Archive"), filepath.Join(t.TempDir(), "away")
	if err := errors.Join(os.Rename(dir, away), os.Mkdir(dir, 0o755)); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := errors.Join(os.Remove(dir), os.Rename(away, dir)); err != nil {
			t.Fatal(err)
		}
	}
}

// missingFiles is how many files the archive index lists as missing.
func missingFiles(t *testing.T, f fullServer) any { return archiveStats(t, f)["missing"] }

// The Reviewer's case: with Archive/ unmounted and the scan saying so, a
// promote used to go through. The next scan then found a folder in use and
// listed every other photo as missing, and the promoted one was hidden and
// missing once the share was back.
func TestPromoteWhileArchiveIsUnmounted(t *testing.T) {
	for _, scan := range []bool{true, false} {
		t.Run(fmt.Sprintf("scanned=%v", scan), func(t *testing.T) {
			f := newFullServer(t)
			first := promotedImport(t, f)
			newSHA := stageJPEG(t, f, "Staging/2025-07-01 - Later/new.JPG", 8, 8)
			later, err := f.db.CreateStagingFolder(t.Context(), "2025-07-01 - Later", []string{"2025-07-01"}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			mount := unmountArchive(t, f)
			if scan {
				rescanNow(t, f)
			}
			if rec := send(t, f.s, http.MethodPost, "/api/staging/promote", fmt.Sprintf(`{"ids":[%d],"pattern":""}`, later.ID)); rec.Code >= 300 {
				t.Fatalf("promote: %d %s", rec.Code, rec.Body)
			}
			q := waitPromoted(t, f)
			if fo := q.Last.Folders[0]; fo.State != staging.PromoteFailed || !strings.Contains(fo.Error, "Archive is empty") {
				t.Fatalf("folder = %+v, want it refused", fo)
			}
			rescanNow(t, f)
			if n := missingFiles(t, f); n != float64(0) {
				t.Errorf("%v files listed as missing, want 0", n)
			}
			mount()
			rescanNow(t, f)
			if n := missingFiles(t, f); n != float64(0) {
				t.Errorf("once mounted: %v files listed as missing, want 0", n)
			}
			if in := importOf(t, f, first.ID); !in.SafeToFormat {
				t.Errorf("the card isn't safe to format: %s", in.Message)
			}
			if a, err := f.db.AssetBySHA(t.Context(), newSHA); err != nil || a.State != "staged" {
				t.Errorf("the promoted photo = %+v, %v; want it still staged", a, err)
			}
		})
	}
}

// The Reviewer's cases: the card goes in again while the archive copy is
// gone, which the last scan doesn't know, or knows as an empty archive.
// Nothing is copied again, and after a scan the card is safe once more.
func TestImportWhileTheCopyIsGone(t *testing.T) {
	for _, tc := range []struct {
		name string
		gone func(t *testing.T, f fullServer) (back func())
		all  bool // every file is gone, not one
	}{
		{"deleted by hand since the last scan", func(t *testing.T, f fullServer) func() {
			_, p, _ := aJPEG(t, f)
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			st, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			return func() { writeAt(t, p, b, st) }
		}, false},
		{"unmounted since the last scan", unmountArchive, true},
		{"Archive isn't there, and a scan said so", func(t *testing.T, f fullServer) func() {
			dir, away := filepath.Join(f.photos, "Archive"), filepath.Join(t.TempDir(), "away")
			if err := os.Rename(dir, away); err != nil {
				t.Fatal(err)
			}
			rescanNow(t, f)
			return func() {
				if err := os.Rename(away, dir); err != nil {
					t.Fatal(err)
				}
			}
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFullServer(t)
			first := promotedImport(t, f)
			files, err := f.db.ArchiveFiles(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if tc.all {
				want = len(files)
			}
			back := tc.gone(t, f)
			in := importOf(t, f, importCard(t, f).ID)
			if row, err := f.db.Ingest(t.Context(), in.ID); err != nil || row.Counts.Missing != want || row.Counts.New != 0 {
				t.Errorf("counts = %+v, %v; want %d missing and nothing new", row.Counts, err, want)
			}
			if in.SafeToFormat || strings.Contains(in.Message, "safe to format") || !strings.Contains(in.Message, "may have been moved: run an archive scan") {
				t.Errorf("safe %v, message %q", in.SafeToFormat, in.Message)
			}
			if got := stagedFiles(t, f); len(got) != 0 {
				t.Errorf("copied again: %v", got)
			}
			back()
			rescanNow(t, f)
			if in := importOf(t, f, importCard(t, f).ID); !in.SafeToFormat {
				t.Errorf("found again, but the card isn't safe: %s", in.Message)
			}
			if in := importOf(t, f, first.ID); !in.SafeToFormat {
				t.Errorf("the first import isn't safe: %s", in.Message)
			}
		})
	}
}

// A photo moved by hand inside the archive: missing for this import, found
// by the scan it suggests.
func TestImportAfterAMoveInTheArchive(t *testing.T) {
	f := newFullServer(t)
	promotedImport(t, f)
	_, p, _ := aJPEG(t, f)
	to := filepath.Join(f.photos, "Archive", "Best", filepath.Base(p))
	if err := errors.Join(os.Mkdir(filepath.Dir(to), 0o755), os.Rename(p, to)); err != nil {
		t.Fatal(err)
	}
	if in := importOf(t, f, importCard(t, f).ID); in.SafeToFormat {
		t.Errorf("safe to format before the scan: %s", in.Message)
	}
	rescanNow(t, f)
	if in := importOf(t, f, importCard(t, f).ID); !in.SafeToFormat {
		t.Errorf("after the scan: %s", in.Message)
	}
}
