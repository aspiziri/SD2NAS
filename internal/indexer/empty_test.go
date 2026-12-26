package indexer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// unmount makes folder rel look like the mount point of a share that isn't
// mounted: there, but empty. mount puts its files back.
func unmount(t *testing.T, photos, rel string) (mount func()) {
	t.Helper()
	dir, away := filepath.Join(photos, filepath.FromSlash(rel)), filepath.Join(t.TempDir(), "away")
	if err := errors.Join(os.Rename(dir, away), os.Mkdir(dir, 0o755)); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := errors.Join(os.RemoveAll(dir), os.Rename(away, dir)); err != nil {
			t.Fatal(err)
		}
	}
}

// wantEmpty checks the empty folders r lists, as folder: files.
func wantEmpty(t *testing.T, r ScanResult, want map[string]int) {
	t.Helper()
	got := map[string]int{}
	for _, e := range r.Empty {
		got[e.Folder] = e.Files
		if e.Since.IsZero() {
			t.Errorf("%s: Since is zero", e.Folder)
		}
	}
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("empty folders = %v; want %v", got, want)
	}
}

// confirm calls ConfirmEmpty and waits for its pass.
func confirm(t *testing.T, s *Service, folder string) ScanResult {
	t.Helper()
	if err := s.ConfirmEmpty(folder); err != nil {
		t.Fatalf("confirm %s: %v", folder, err)
	}
	s.wg.Wait()
	return *s.Status().Last
}

func TestUnmountedShareMarksNothingMissing(t *testing.T) {
	for _, tc := range []struct {
		name, share string
		files       int
	}{
		{"a share inside Archive", "Archive/2019", 2},
		{"Archive itself", "Archive", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, photos := setup(t)
			files := map[string]string{"Archive/2019/A/a.JPG": "alpha", "Archive/2019/B/Capture/b.ARW": "bravo", "Archive/2020/c.JPG": "charlie"}
			for rel, c := range files {
				put(t, photos, rel, c, t0)
			}
			rescan(t, s)
			mount := unmount(t, photos, tc.share)
			put(t, photos, tc.share+"/@eaDir/x.JPG", "the NAS's own", t0)
			put(t, photos, tc.share+"/.DS_Store", "the Mac's own", t0)

			r := rescan(t, s)
			noErrors(t, r)
			wantEmpty(t, r, map[string]int{tc.share: tc.files})
			since := r.Empty[0].Since
			r = fullRescan(t, s) // nor does a re-index, and it is still the same event
			wantEmpty(t, r, map[string]int{tc.share: tc.files})
			if r.Missing != 0 || !r.Empty[0].Since.Equal(since) {
				t.Errorf("second pass: missing %d, since %v; want 0, %v", r.Missing, r.Empty[0].Since, since)
			}
			for rel, c := range files {
				wantAsset(t, db, c, catalog.StateArchived, rel)
			}

			mount()
			n := countHashes(s)
			r = rescan(t, s)
			wantCounts(t, r, ScanResult{Listed: 3, Unchanged: 3})
			wantEmpty(t, r, nil)
			if n.Load() != 0 {
				t.Errorf("read %d files again after the share came back; want none", n.Load())
			}
		})
	}
}

// What is gone from a folder that still holds something, or with its folder, is missing at once.
func TestDeletedFilesAreStillMissing(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/S/a.JPG", "alpha", t0)
	put(t, photos, "Archive/S/b.JPG", "bravo", t0)
	put(t, photos, "Archive/Gone/Capture/c.JPG", "charlie", t0)
	put(t, photos, "Archive/Session/Capture/d.JPG", "delta", t0)
	put(t, photos, "Archive/Session/Session.cosessiondb", "not indexed", t0)
	rescan(t, s)
	remove(t, photos, "Archive/S/a.JPG")
	if err := errors.Join(os.RemoveAll(filepath.Join(photos, "Archive", "Gone")), os.RemoveAll(filepath.Join(photos, "Archive", "Session", "Capture"))); err != nil {
		t.Fatal(err)
	}
	r := rescan(t, s)
	wantCounts(t, r, ScanResult{Listed: 1, Unchanged: 1, Missing: 3})
	wantEmpty(t, r, nil)
	wantAsset(t, db, "charlie", catalog.StateMissing, "Archive/Gone/Capture/c.JPG")
}

// A folder emptied by moving its files elsewhere in the archive isn't asked about.
func TestFolderEmptiedByAMove(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/S/Capture/a.JPG", "alpha", t0)
	rescan(t, s)
	rename(t, photos, "Archive/S/Capture/a.JPG", "Archive/S/Selects/a.JPG")
	r := rescan(t, s)
	wantCounts(t, r, ScanResult{Listed: 1, Moved: 1})
	wantEmpty(t, r, nil)
	wantAsset(t, db, "alpha", catalog.StateArchived, "Archive/S/Selects/a.JPG")
}

func TestUnmountedShareKeepsCopies(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/A/a.JPG", "alpha", t0)
	put(t, photos, "Archive/Share/a.JPG", "alpha", t0) // its copy
	put(t, photos, "Archive/Share/s.JPG", "staged", t0)
	if err := db.InsertAsset(t.Context(), catalog.Asset{SHA256: sum("staged"), Size: 6, Kind: media.KindImage,
		State: catalog.StateStaged, RelPath: "Staging/2025-05-30/s.JPG", Mtime: t0.UnixNano(), UpdatedAt: t0}, ""); err != nil {
		t.Fatal(err)
	}
	rescan(t, s)
	if n := len(copyRows(t, db)); n != 2 {
		t.Fatalf("%d copies; want 2", n)
	}
	mount := unmount(t, photos, "Archive/Share")

	r := rescan(t, s)
	wantEmpty(t, r, map[string]int{"Archive/Share": 1})
	// The staged file's copy goes, or Staging would go on offering to cull that file.
	if c := copyRows(t, db); len(c) != 1 || c[0].RelPath != "Archive/Share/a.JPG" {
		t.Errorf("copy rows = %+v; want only the archived file's", c)
	}

	// Its own file goes meanwhile: the copy may be all there is, so it isn't missing yet.
	notEmpty(t, photos, "Archive/A")
	remove(t, photos, "Archive/A/a.JPG")
	r = rescan(t, s)
	wantCounts(t, r, ScanResult{})
	wantAsset(t, db, "alpha", catalog.StateArchived, "Archive/A/a.JPG")

	mount()
	r = rescan(t, s)
	wantEmpty(t, r, nil)
	wantAsset(t, db, "alpha", catalog.StateArchived, "Archive/Share/a.JPG")
}

// A share that goes while its folder is being listed: the names were read, the files are gone.
func TestShareDropsDuringTheListing(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/Share/a.JPG", "alpha", t0)
	put(t, photos, "Archive/T/b.JPG", "bravo", t0)
	rescan(t, s)
	dropped := false
	s.readDir = func(dir string) ([]os.DirEntry, error) {
		entries, err := os.ReadDir(dir)
		if filepath.Base(dir) == "Share" && !dropped {
			dropped = true
			remove(t, photos, "Archive/Share/a.JPG")
		}
		return entries, err
	}
	r := rescan(t, s)
	wantCounts(t, r, ScanResult{Listed: 1, Unchanged: 1})
	wantEmpty(t, r, map[string]int{"Archive/Share": 1})
	wantAsset(t, db, "alpha", catalog.StateArchived, "Archive/Share/a.JPG")
}

// A folder that can't be read when the pass wants to know whether it is empty: it can't tell, so nothing is marked.
func TestFolderUnreadableWhenChecked(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/T/a.JPG", "alpha", t0)
	put(t, photos, "Archive/T/b.JPG", "bravo", t0)
	rescan(t, s)
	remove(t, photos, "Archive/T/a.JPG")
	calls := 0
	s.readDir = func(dir string) ([]os.DirEntry, error) {
		if filepath.Base(dir) == "T" {
			if calls++; calls > 1 {
				return nil, errors.New("input/output error")
			}
		}
		return os.ReadDir(dir)
	}
	r := rescan(t, s)
	if r.Missing != 0 || len(r.Errors) != 1 || !strings.Contains(r.Errors[0], "input/output error") {
		t.Errorf("missing %d, errors %q; want 0 and the read error", r.Missing, r.Errors)
	}
	wantAsset(t, db, "alpha", catalog.StateArchived, "Archive/T/a.JPG")
}

func TestConfirmEmpty(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/A/a.JPG", "alpha", t0)
	put(t, photos, "Archive/B/b.JPG", "bravo", t0)
	put(t, photos, "Archive/B/copy.JPG", "charlie", t0)
	put(t, photos, "Archive/C/c.JPG", "charlie", t0)
	rescan(t, s)
	for _, f := range []string{"Archive/A", "Archive/B"} {
		if err := s.ConfirmEmpty(f); !errors.Is(err, ErrNotEmpty) {
			t.Errorf("confirm %s before it was found empty: %v; want ErrNotEmpty", f, err)
		}
	}
	unmount(t, photos, "Archive/A")
	unmount(t, photos, "Archive/B")
	r := rescan(t, s)
	wantEmpty(t, r, map[string]int{"Archive/A": 1, "Archive/B": 2})
	if err := s.ConfirmEmpty("Archive"); !errors.Is(err, ErrNotEmpty) {
		t.Errorf("confirm the parent: %v; want ErrNotEmpty", err)
	}

	// Only the folder the owner confirmed.
	r = confirm(t, s, "Archive/B")
	if r.Missing != 1 {
		t.Errorf("missing = %d; want 1", r.Missing)
	}
	wantEmpty(t, r, map[string]int{"Archive/A": 1})
	wantAsset(t, db, "alpha", catalog.StateArchived, "Archive/A/a.JPG")
	wantAsset(t, db, "bravo", catalog.StateMissing, "Archive/B/b.JPG")
	wantAsset(t, db, "charlie", catalog.StateArchived, "Archive/C/c.JPG")
	if c := copyRows(t, db); len(c) != 0 {
		t.Errorf("copy rows = %+v; want none", c)
	}

	// And only that once: the next time, the owner is asked again.
	put(t, photos, "Archive/B/b.JPG", "bravo", t0)
	rescan(t, s)
	wantAsset(t, db, "bravo", catalog.StateArchived, "Archive/B/b.JPG")
	remove(t, photos, "Archive/B/b.JPG")
	r = rescan(t, s)
	wantEmpty(t, r, map[string]int{"Archive/A": 1, "Archive/B": 1})
	wantAsset(t, db, "bravo", catalog.StateArchived, "Archive/B/b.JPG")
}

// Confirming a folder whose share is back, or that is part of a bigger empty folder by now, marks nothing.
func TestConfirmEmptyLooksAgain(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/A/a.JPG", "alpha", t0)
	put(t, photos, "Archive/B/b.JPG", "bravo", t0)
	rescan(t, s)
	mount := unmount(t, photos, "Archive/A")
	rescan(t, s)
	mount()
	r := confirm(t, s, "Archive/A")
	wantCounts(t, r, ScanResult{Listed: 2, Unchanged: 2})
	wantEmpty(t, r, nil)

	unmount(t, photos, "Archive/A")
	rescan(t, s)
	unmount(t, photos, "Archive")
	r = confirm(t, s, "Archive/A")
	wantCounts(t, r, ScanResult{})
	wantEmpty(t, r, map[string]int{"Archive": 2})
	wantAsset(t, db, "alpha", catalog.StateArchived, "Archive/A/a.JPG")
}

func TestConfirmEmptyWhileAPassRuns(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/A/a.JPG", "alpha", t0)
	put(t, photos, "Archive/B/b.JPG", "bravo", t0)
	rescan(t, s)
	unmount(t, photos, "Archive/A")
	rescan(t, s)
	put(t, photos, "Archive/B/new.JPG", "new", t0)
	reading, release := make(chan struct{}), make(chan struct{})
	s.beforeRead = func(context.Context, string) { close(reading); <-release }
	if !s.StartRescan(false) {
		t.Fatal("no pass started")
	}
	<-reading
	if err := s.ConfirmEmpty("Archive/A"); !errors.Is(err, ErrRunning) {
		t.Errorf("confirm while a pass runs: %v; want ErrRunning", err)
	}
	close(release)
	s.wg.Wait()
	s.beforeRead = nil
	rescan(t, s) // nor does the refused one linger until the next pass
	wantAsset(t, db, "alpha", catalog.StateArchived, "Archive/A/a.JPG")
	s.Close()
	if err := s.ConfirmEmpty("Archive/A"); !errors.Is(err, ErrClosed) {
		t.Errorf("confirm after Close: %v; want ErrClosed", err)
	}
}

// A pass that never got to look, and a restart, keep what the last one found.
func TestEmptyFoldersOutliveAnUnfinishedPass(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/A/a.JPG", "alpha", t0)
	put(t, photos, "Archive/B/b.JPG", "bravo", t0)
	rescan(t, s)
	unmount(t, photos, "Archive/A")
	since := rescan(t, s).Empty[0].Since
	want := map[string]int{"Archive/A": 1}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r, err := s.Rescan(ctx, TriggerManual, false)
	if err != nil || !r.Stopped {
		t.Fatalf("stopped pass: %+v, %v", r, err)
	}
	wantEmpty(t, r, want)

	mount := unmount(t, photos, "Archive")
	remove(t, photos, "Archive")
	r = rescan(t, s)
	if r.Skipped == "" {
		t.Fatal("a pass without Archive/ wasn't skipped")
	}
	wantEmpty(t, r, want)
	if err := os.Mkdir(filepath.Join(photos, "Archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	mount()

	// A pass a crash cut short: closed as stopped by the next start.
	if _, err := db.StartArchiveScan(t.Context(), TriggerNightly, time.Time{}, t0); err != nil {
		t.Fatal(err)
	}
	again, err := New(Config{DB: db, PhotosRoot: photos})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(again.Close)
	last := *again.Status().Last
	if !last.Stopped {
		t.Errorf("last = %+v; want the interrupted pass", last)
	}
	wantEmpty(t, last, want)
	if r := rescan(t, again); !r.Empty[0].Since.Equal(since) {
		t.Errorf("since = %v; want %v", r.Empty[0].Since, since)
	}
}

func TestOutOfSight(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/Share/a.JPG", "alpha", t0)
	put(t, photos, "Archive/Share/both.JPG", "both", t0)
	put(t, photos, "Archive/T/both.JPG", "both", t0)
	put(t, photos, "Archive/T/b.JPG", "bravo", t0)
	put(t, photos, "Archive/T/c.JPG", "charlie", t0)
	rescan(t, s)
	check := func(when string, want map[string]bool) {
		t.Helper()
		for c, w := range want {
			if got, err := s.OutOfSight(t.Context(), asset(t, db, c)); err != nil || got != w {
				t.Errorf("%s: OutOfSight(%s) = %v, %v; want %v", when, c, got, err, w)
			}
		}
	}
	check("all there", map[string]bool{"alpha": false, "both": false, "bravo": false})
	mount := unmount(t, photos, "Archive/Share")
	rescan(t, s)
	remove(t, photos, "Archive/T/c.JPG") // since the scan: that is for the next one
	check("unmounted", map[string]bool{"alpha": true, "both": false, "bravo": false, "charlie": false})
	mount()
	check("mounted again, before a scan", map[string]bool{"alpha": false, "both": false})
}
