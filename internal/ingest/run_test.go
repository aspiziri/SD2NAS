package ingest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
	mt "github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

const (
	sonyJPEG = "Staging/2025-05-30/2025-05-31 01.30.12.JPG"
	sonyARW  = "Staging/2025-05-30/Capture/2025-05-31 01.30.12.ARW"

	cardJPG = "DCIM/100MSDCF/DSC00001.JPG"
	cardARW = "DCIM/100MSDCF/DSC00001.ARW"
)

func cardPath(card, rel string) string { return filepath.Join(card, filepath.FromSlash(rel)) }

func mustHash(t *testing.T, p string) string {
	t.Helper()
	h, err := media.HashFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func mustFP(t *testing.T, p string) string {
	t.Helper()
	fp, err := media.QuickFingerprint(p)
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

func mustSize(t *testing.T, p string) int64 {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func wantStaged(t *testing.T, e *env, want ...string) {
	t.Helper()
	got := e.staged(t)
	if len(want) == 0 {
		want = nil
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("staged = %q, want %q", got, want)
	}
}

func wantDone(t *testing.T, out catalog.Ingest, counts catalog.Counts, safe bool) {
	t.Helper()
	if out.Status != catalog.StatusDone {
		t.Fatalf("status = %q (error %q), want done", out.Status, out.Error)
	}
	if out.Counts != counts {
		t.Errorf("counts = %+v, want %+v", out.Counts, counts)
	}
	if out.SafeToFormat != safe {
		t.Errorf("safe_to_format = %v, want %v", out.SafeToFormat, safe)
	}
}

func TestRunFixtureCard(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "SONY_A7IV")
	jpg, arw := cardPath(card, cardJPG), cardPath(card, cardARW)
	fpJ, fpA := mustFP(t, jpg), mustFP(t, arw)
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 2, New: 2}, true)
	if out.ClockWarnings != 0 || out.FinishedAt.IsZero() || out.Error != "" {
		t.Errorf("ingest = %+v", out)
	}
	if want := mustSize(t, jpg) + mustSize(t, arw); out.CardSize != want {
		t.Errorf("card size = %d, want %d", out.CardSize, want)
	}
	wantStaged(t, e, sonyJPEG, sonyARW)
	for rel, src := range map[string]string{sonyJPEG: jpg, sonyARW: arw} {
		got, err := os.ReadFile(filepath.Join(e.photos, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from its source", rel)
		}
	}
	folders, err := e.cat.StagingFolders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 1 || folders[0].Name != "2025-05-30" || !reflect.DeepEqual(folders[0].Dates, []string{"2025-05-30"}) {
		t.Errorf("staging folders = %+v", folders)
	}
	a, err := e.cat.AssetBySHA(t.Context(), mustHash(t, jpg))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(e.photos, filepath.FromSlash(sonyJPEG)))
	if err != nil {
		t.Fatal(err)
	}
	if a.State != catalog.StateStaged || a.RelPath != sonyJPEG || a.TZOffset != "+02:00" || a.Kind != media.KindImage ||
		a.FirstIngest != out.ID || a.CaptureTime.Format(catalog.CaptureLayout) != "2025-05-31T01:30:12" ||
		a.Mtime != info.ModTime().UnixNano() {
		t.Errorf("asset = %+v", a)
	}
	files := e.files(t, out.ID)
	if len(files) != 2 {
		t.Fatalf("ingest files = %+v", files)
	}
	for cp, f := range files {
		if f.Outcome != catalog.OutcomeNew || f.RelPath == "" {
			t.Errorf("%s row = %+v", cp, f)
		}
	}
	if got := mustFP(t, jpg); got != fpJ {
		t.Errorf("card JPG fingerprint changed")
	}
	if got := mustFP(t, arw); got != fpA {
		t.Errorf("card ARW fingerprint changed")
	}
}

func TestRunGoProCard(t *testing.T) {
	e := newEnv(t)
	out := e.run(t, e.fixtureCard(t, "GOPRO"))
	wantDone(t, out, catalog.Counts{Seen: 1, New: 1}, true)
	local := time.Date(2025, 5, 31, 8, 30, 12, 0, time.UTC).In(time.Local)
	wantStaged(t, e, path.Join("Staging", media.FolderDate(local, media.DefaultDayStartsAt), "Videos",
		local.Format("2006-01-02 15.04.05")+" - 3840w - 29.970 - 12sec.MP4"))
}

func TestRunRerunImportsNothing(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "SONY_A7IV")
	e.run(t, card)
	foldersBefore, err := e.cat.StagingFolders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 2, InStaging: 2}, true)
	wantStaged(t, e, sonyJPEG, sonyARW)
	foldersAfter, err := e.cat.StagingFolders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(foldersBefore, foldersAfter) {
		t.Errorf("staging folders changed: %+v -> %+v", foldersBefore, foldersAfter)
	}
	files := e.files(t, out.ID)
	for cp, want := range map[string]string{cardJPG: sonyJPEG, cardARW: sonyARW} {
		if f := files[cp]; f.Outcome != catalog.OutcomeInStaging || f.RelPath != want {
			t.Errorf("%s row = %+v, want in_staging at %s", cp, f, want)
		}
	}
}

func TestRunKnownOutcomes(t *testing.T) {
	e := newEnv(t)
	card := e.cards
	specs := []struct {
		rel, dto string
		state    catalog.AssetState
		relPath  string
	}{
		{"DCIM/100MSDCF/DSC00001.JPG", "2025:06:01 10:00:00", catalog.StateArchived, "Archive/2025-06-01 - Hike/2025-06-01 10.00.00.JPG"},
		{"DCIM/100MSDCF/DSC00002.JPG", "2025:06:01 10:00:01", catalog.StateCulled, ""},
		{"DCIM/100MSDCF/DSC00003.JPG", "2025:06:01 10:00:02", catalog.StateMissing, ""},
	}
	var archivedSHA string
	for _, s := range specs {
		p := writeJPEG(t, card, s.rel, mt.ExifSpec{DateTimeOriginal: s.dto})
		sha := mustHash(t, p)
		a := catalog.Asset{SHA256: sha, Size: mustSize(t, p), Kind: media.KindImage, State: s.state, RelPath: s.relPath, UpdatedAt: testNow}
		if err := e.cat.InsertAsset(t.Context(), a, mustFP(t, p)); err != nil {
			t.Fatal(err)
		}
		if s.state == catalog.StateArchived {
			archivedSHA = sha
			e.keep(t, p, s.relPath)
		}
	}
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 3, InArchive: 1, SeenBefore: 1, Missing: 1}, false)
	wantStaged(t, e)
	f := e.files(t, out.ID)["DCIM/100MSDCF/DSC00001.JPG"]
	if f.Outcome != catalog.OutcomeInArchive || f.SHA256 != archivedSHA || f.RelPath != specs[0].relPath {
		t.Errorf("archived row = %+v", f)
	}
	if m := e.files(t, out.ID)["DCIM/100MSDCF/DSC00003.JPG"]; m.Outcome != catalog.OutcomeMissing {
		t.Errorf("missing row = %+v, want outcome missing", m)
	}
}

func TestRunMissingBlocksSafeToFormat(t *testing.T) {
	seed := func(t *testing.T, e *env, card string, states ...catalog.AssetState) {
		t.Helper()
		p := cardPath(card, cardJPG)
		for i, st := range states {
			a := catalog.Asset{SHA256: strings.Repeat(string(rune('a'+i)), 64), Size: mustSize(t, p), Kind: media.KindImage,
				State: st, RelPath: "Archive/2025-06-01 - Hike/x.JPG", UpdatedAt: testNow}
			if err := e.cat.InsertAsset(t.Context(), a, mustFP(t, p)); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Run("missing only", func(t *testing.T) {
		e := newEnv(t)
		card := e.cards
		writeJPEG(t, card, "DCIM/100MSDCF/DSC00001.JPG", mt.ExifSpec{DateTimeOriginal: "2025:06:01 10:00:00"})
		p := cardPath(card, "DCIM/100MSDCF/DSC00001.JPG")
		a := catalog.Asset{SHA256: mustHash(t, p), Size: mustSize(t, p), Kind: media.KindImage, State: catalog.StateMissing,
			RelPath: "Archive/2025-06-01 - Hike/x.JPG", UpdatedAt: testNow}
		if err := e.cat.InsertAsset(t.Context(), a, mustFP(t, p)); err != nil {
			t.Fatal(err)
		}
		out := e.run(t, card)
		wantDone(t, out, catalog.Counts{Seen: 1, Missing: 1}, false)
		_, msg := Describe(out)
		if !strings.HasSuffix(msg, "1 file's archive copy is missing. Do not format the card. The missing copy may have been moved: run an archive scan, then import the card again.") {
			t.Errorf("message = %q", msg)
		}
	})
	t.Run("ignored", func(t *testing.T) {
		// Ignored on the Archive page: deleted on purpose, so seen before, like a cull.
		e := newEnv(t)
		card := e.cards
		writeJPEG(t, card, "DCIM/100MSDCF/DSC00001.JPG", mt.ExifSpec{DateTimeOriginal: "2025:06:01 10:00:00"})
		p := cardPath(card, "DCIM/100MSDCF/DSC00001.JPG")
		a := catalog.Asset{SHA256: mustHash(t, p), Size: mustSize(t, p), Kind: media.KindImage, State: catalog.StateMissing,
			RelPath: "Archive/2025-06-01 - Hike/x.JPG", UpdatedAt: testNow}
		if err := e.cat.InsertAsset(t.Context(), a, mustFP(t, p)); err != nil {
			t.Fatal(err)
		}
		if err := e.cat.IgnoreMissing(t.Context(), a.SHA256); err != nil {
			t.Fatal(err)
		}
		out := e.run(t, card)
		wantDone(t, out, catalog.Counts{Seen: 1, SeenBefore: 1}, true)
		wantStaged(t, e)
	})
	t.Run("archived wins", func(t *testing.T) {
		e := newEnv(t)
		card := e.fixtureCard(t, "SONY_A7IV")
		seed(t, e, card, catalog.StateMissing, catalog.StateArchived)
		e.keep(t, cardPath(card, cardJPG), "Archive/2025-06-01 - Hike/x.JPG")
		out := e.run(t, card)
		if out.Counts.Missing != 0 || out.Counts.InArchive != 1 || !out.SafeToFormat {
			t.Errorf("ingest = %+v, want in_archive and safe", out)
		}
	})
}

// The catalog only knows what the last scan saw, so an import looks for the
// archive copy of every file it knows. One it doesn't find isn't copied
// again, and the card isn't safe to format.
func TestRunLooksForTheArchiveCopy(t *testing.T) {
	const gone, stays, dup = "Archive/Share/1.JPG", "Archive/2.JPG", "Archive/Other/1.JPG"
	for _, tc := range []struct {
		name    string
		change  func(t *testing.T, e *env, abs func(string) string) error
		missing int
	}{
		{"nothing changed", func(*testing.T, *env, func(string) string) error { return nil }, 0},
		{"deleted since the scan", func(_ *testing.T, _ *env, abs func(string) string) error { return os.Remove(abs(gone)) }, 1},
		{"moved since the scan", func(_ *testing.T, _ *env, abs func(string) string) error {
			return os.Rename(abs(gone), abs("Archive/moved.JPG"))
		}, 1},
		{"cut short since the scan", func(_ *testing.T, _ *env, abs func(string) string) error { return os.Truncate(abs(gone), 0) }, 1},
		{"a folder has its name now", func(_ *testing.T, _ *env, abs func(string) string) error {
			return errors.Join(os.Remove(abs(gone)), os.Mkdir(abs(gone), 0o755))
		}, 1},
		{"its share isn't mounted", func(t *testing.T, _ *env, abs func(string) string) error {
			return errors.Join(os.Rename(abs("Archive/Share"), filepath.Join(t.TempDir(), "away")), os.Mkdir(abs("Archive/Share"), 0o755))
		}, 1},
		{"no Archive/ at all", func(t *testing.T, _ *env, abs func(string) string) error {
			return os.Rename(abs("Archive"), filepath.Join(t.TempDir(), "away"))
		}, 2},
		{"deleted, but there is a copy", func(t *testing.T, e *env, abs func(string) string) error {
			a, err := e.cat.AssetsByFingerprint(t.Context(), mustFP(t, abs(gone)))
			if err != nil {
				return err
			}
			e.keep(t, abs(gone), dup)
			return errors.Join(e.cat.PutArchiveCopy(t.Context(), catalog.ArchiveCopy{RelPath: dup, SHA256: a[0].SHA256, Size: a[0].Size, CheckedAt: testNow}), os.Remove(abs(gone)))
		}, 0},
	} {
		for _, verify := range []string{"quick", "full"} {
			t.Run(tc.name+", "+verify, func(t *testing.T) {
				e := newEnv(t)
				if err := e.cat.SetSetting(t.Context(), catalog.KeyVerifyKnown, verify); err != nil {
					t.Fatal(err)
				}
				for i, rel := range []string{gone, stays} {
					p := writeJPEG(t, e.cards, fmt.Sprintf("DCIM/100MSDCF/DSC0000%d.JPG", i+1), mt.ExifSpec{DateTimeOriginal: fmt.Sprintf("2025:06:01 10:00:0%d", i)})
					a := catalog.Asset{SHA256: mustHash(t, p), Size: mustSize(t, p), Kind: media.KindImage, State: catalog.StateArchived,
						RelPath: rel, UpdatedAt: testNow}
					if err := e.cat.InsertAsset(t.Context(), a, mustFP(t, p)); err != nil {
						t.Fatal(err)
					}
					e.keep(t, p, rel)
				}
				if err := tc.change(t, e, func(rel string) string { return filepath.Join(e.photos, filepath.FromSlash(rel)) }); err != nil {
					t.Fatal(err)
				}
				out := e.run(t, e.cards)
				wantDone(t, out, catalog.Counts{Seen: 2, InArchive: 2 - tc.missing, Missing: tc.missing}, tc.missing == 0)
				wantStaged(t, e) // known, so not copied again
				if f := e.files(t, out.ID)["DCIM/100MSDCF/DSC00001.JPG"]; tc.missing > 0 && (f.Outcome != catalog.OutcomeMissing || f.RelPath != gone) {
					t.Errorf("row = %+v; want missing from %s", f, gone)
				}
				if _, msg := Describe(out); strings.Contains(msg, "may have been moved: run an archive scan") != (tc.missing > 0) {
					t.Errorf("message = %q", msg)
				}
			})
		}
	}
}

// A disk error while looking for the archived file isn't a missing file: the
// import says that it couldn't check. A copy that can be seen settles it.
func TestRunCannotLookForTheArchiveCopy(t *testing.T) {
	const at, dup = "Archive/2025/1.JPG", "Archive/Other/1.JPG"
	for _, tc := range []struct {
		name    string
		copied  bool   // the archive has a copy of the file
		badDisk string // looking below it fails
		gone    string // deleted
		failed  bool
	}{
		{"the file's disk", false, "2025", "", true},
		{"the file's disk, a copy elsewhere", true, "2025", "", false},
		{"the copy's disk, the file is fine", true, "Other", "", false},
		{"the copy's disk, the file is gone", true, "Other", at, true},
		{"the file's disk, the copy is gone", true, "2025", dup, true},
		{"both", true, "Archive", "", true},
	} {
		for _, verify := range []string{"quick", "full"} {
			t.Run(tc.name+", "+verify, func(t *testing.T) {
				e := newEnv(t)
				if err := e.cat.SetSetting(t.Context(), catalog.KeyVerifyKnown, verify); err != nil {
					t.Fatal(err)
				}
				p := writeJPEG(t, e.cards, "DCIM/100MSDCF/DSC00001.JPG", mt.ExifSpec{DateTimeOriginal: "2025:06:01 10:00:00"})
				a := catalog.Asset{SHA256: mustHash(t, p), Size: mustSize(t, p), Kind: media.KindImage, State: catalog.StateArchived, RelPath: at, UpdatedAt: testNow}
				if err := e.cat.InsertAsset(t.Context(), a, mustFP(t, p)); err != nil {
					t.Fatal(err)
				}
				e.keep(t, p, at)
				if tc.copied {
					e.keep(t, p, dup)
					if err := e.cat.PutArchiveCopy(t.Context(), catalog.ArchiveCopy{RelPath: dup, SHA256: a.SHA256, Size: a.Size, CheckedAt: testNow}); err != nil {
						t.Fatal(err)
					}
				}
				var back []byte
				if tc.gone != "" {
					abs := filepath.Join(e.photos, tc.gone)
					back, _ = os.ReadFile(abs)
					if err := os.Remove(abs); err != nil {
						t.Fatal(err)
					}
				}
				lstat := e.r.lstat
				e.r.lstat = func(p string) (fs.FileInfo, error) {
					if strings.Contains(p, "/"+tc.badDisk+"/") {
						return nil, &fs.PathError{Op: "lstat", Path: p, Err: syscall.EIO}
					}
					return lstat(p)
				}
				out := e.run(t, e.cards)
				wantStaged(t, e) // known, so not copied again
				if !tc.failed {
					wantDone(t, out, catalog.Counts{Seen: 1, InArchive: 1}, true)
					return
				}
				wantDone(t, out, catalog.Counts{Seen: 1, Failed: 1}, false)
				f := e.files(t, out.ID)["DCIM/100MSDCF/DSC00001.JPG"]
				if f.Outcome != catalog.OutcomeFailed || !strings.Contains(f.Error, "couldn't check that it is still in the archive, because of a disk error at Archive/") ||
					!strings.Contains(f.Error, "input/output error") || strings.Contains(f.Error, e.photos) {
					t.Errorf("row = %+v; want the disk error", f)
				}
				if _, msg := Describe(out); strings.Contains(msg, "missing") || strings.Contains(msg, "moved") || !strings.Contains(msg, "Do not format the card.") {
					t.Errorf("message = %q", msg)
				}

				e.r.lstat = lstat // the disk is fine again
				if back != nil {
					writeFile(t, e.photos, tc.gone, back)
				}
				wantDone(t, e.run(t, e.cards), catalog.Counts{Seen: 1, InArchive: 1}, true)
				wantStaged(t, e)
			})
		}
	}
}

func TestRunVerifyFull(t *testing.T) {
	seed := func(t *testing.T, e *env, card string) {
		t.Helper()
		a := catalog.Asset{SHA256: strings.Repeat("bb", 32), Size: 1, Kind: media.KindImage, State: catalog.StateArchived,
			RelPath: "Archive/x.JPG", UpdatedAt: testNow}
		if err := e.cat.InsertAsset(t.Context(), a, mustFP(t, cardPath(card, cardJPG))); err != nil {
			t.Fatal(err)
		}
		writeFile(t, e.photos, a.RelPath, []byte("x"))
	}
	t.Run("quick", func(t *testing.T) {
		e := newEnv(t)
		card := e.fixtureCard(t, "SONY_A7IV")
		seed(t, e, card)
		out := e.run(t, card)
		wantDone(t, out, catalog.Counts{Seen: 2, New: 1, InArchive: 1}, true)
		wantStaged(t, e, sonyARW)
	})
	t.Run("full", func(t *testing.T) {
		e := newEnv(t)
		if err := e.cat.SetSetting(t.Context(), catalog.KeyVerifyKnown, "full"); err != nil {
			t.Fatal(err)
		}
		card := e.fixtureCard(t, "SONY_A7IV")
		seed(t, e, card)
		out := e.run(t, card)
		wantDone(t, out, catalog.Counts{Seen: 2, New: 2}, true)
		wantStaged(t, e, sonyJPEG, sonyARW)
	})
}

func TestRunDuplicateOnCard(t *testing.T) {
	e := newEnv(t)
	data, err := mt.JPEG(mt.SonyExif)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, e.cards, "DCIM/100MSDCF/DSC00001.JPG", data)
	writeFile(t, e.cards, "DCIM/101MSDCF/DSC00001.JPG", data)
	out := e.run(t, e.cards)
	wantDone(t, out, catalog.Counts{Seen: 2, New: 1, InStaging: 1}, true)
	wantStaged(t, e, sonyJPEG)
}

func TestRunCopyMatchesExistingAsset(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "SONY_A7IV")
	jpg := cardPath(card, cardJPG)
	sha := mustHash(t, jpg)
	a := catalog.Asset{SHA256: sha, Size: mustSize(t, jpg), Kind: media.KindImage, State: catalog.StateArchived,
		RelPath: "Archive/a.JPG", UpdatedAt: testNow}
	if err := e.cat.InsertAsset(t.Context(), a, strings.Repeat("aa", 32)); err != nil {
		t.Fatal(err)
	}
	e.keep(t, jpg, a.RelPath)
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 2, New: 1, InArchive: 1}, true)
	wantStaged(t, e, sonyARW)
	got, err := e.cat.AssetsByFingerprint(t.Context(), mustFP(t, jpg))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].SHA256 != sha || got[0].State != catalog.StateArchived {
		t.Errorf("assets by fingerprint = %+v", got)
	}
}

func TestRunBurstOrder(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ file, model string }{{"DSC00003.JPG", "A"}, {"DSC00001.JPG", "B"}, {"DSC00002.JPG", "C"}} {
		writeJPEG(t, e.cards, "DCIM/100MSDCF/"+c.file, mt.ExifSpec{Model: c.model, DateTimeOriginal: "2025:06:01 10:00:00"})
	}
	out := e.run(t, e.cards)
	wantDone(t, out, catalog.Counts{Seen: 3, New: 3}, true)
	files := e.files(t, out.ID)
	for file, want := range map[string]string{
		"DSC00001.JPG": "Staging/2025-06-01/2025-06-01 10.00.00.JPG",
		"DSC00002.JPG": "Staging/2025-06-01/2025-06-01 10.00.00-1.JPG",
		"DSC00003.JPG": "Staging/2025-06-01/2025-06-01 10.00.00-2.JPG",
	} {
		if got := files["DCIM/100MSDCF/"+file].RelPath; got != want {
			t.Errorf("%s -> %q, want %q", file, got, want)
		}
	}
}

func TestRunDayCutoffSetting(t *testing.T) {
	e := newEnv(t)
	if err := e.cat.SetSetting(t.Context(), catalog.KeyDayStartsAt, "00:00"); err != nil {
		t.Fatal(err)
	}
	out := e.run(t, e.fixtureCard(t, "SONY_A7IV"))
	wantDone(t, out, catalog.Counts{Seen: 2, New: 2}, true)
	if got := e.files(t, out.ID)[cardJPG].RelPath; got != "Staging/2025-05-31/2025-05-31 01.30.12.JPG" {
		t.Errorf("JPG staged at %q", got)
	}
}

func TestRunRefusedBelowReserve(t *testing.T) {
	e := newEnv(t)
	e.free = 50e9 + 100
	card := e.fixtureCard(t, "SONY_A7IV")
	out := e.run(t, card)
	if out.Status != catalog.StatusRefused || out.Counts != (catalog.Counts{}) || out.SafeToFormat {
		t.Errorf("ingest = %+v", out)
	}
	const want = "staging would drop below the 50.0 GB free-space reserve (2 new files need 0.0 GB, 50.0 GB free)"
	if out.Error != want {
		t.Errorf("error = %q, want %q", out.Error, want)
	}
	wantStaged(t, e)
	if err := e.cat.SetSetting(t.Context(), catalog.KeyFreeSpaceReserveGB, "0"); err != nil {
		t.Fatal(err)
	}
	out = e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 2, New: 2}, true)
}

func TestRunNoSpaceCheckWithoutNewFiles(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "SONY_A7IV")
	e.run(t, card)
	e.free = 0
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 2, InStaging: 2}, true)
}

func TestRunUnsupportedFormatsNotSafe(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "SONY_A7IV")
	raf := writeFile(t, card, "DCIM/100MSDCF/DSCF0002.RAF", []byte("raf data"))
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 2, New: 2, Unsupported: 1}, false)
	f := e.files(t, out.ID)["DCIM/100MSDCF/DSCF0002.RAF"]
	if f.Outcome != catalog.OutcomeUnsupported || f.Size != mustSize(t, raf) {
		t.Errorf("unsupported row = %+v", f)
	}
}

// An iPhone HEIC (as the OneDrive camera roll brings it) is imported, filed
// with the JPEGs by its EXIF capture date (Dec 3 local, not the Dec 4 UTC
// date in its name), and doesn't stop the card being safe to format.
func TestRunImportsHEIC(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "SONY_A7IV")
	heic, err := os.ReadFile(filepath.Join("..", "..", "testdata", filepath.FromSlash(mt.IPhoneHEIC)))
	if err != nil {
		t.Fatal(err)
	}
	const rel = "DCIM/101APPLE/20261204_032517000_iOS.heic"
	writeFile(t, card, rel, heic)
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 3, New: 3}, true)
	f := e.files(t, out.ID)[rel]
	if f.Outcome != catalog.OutcomeNew || f.RelPath != "Staging/2026-12-03/2026-12-03 19.25.17.heic" {
		t.Errorf("HEIC row = %+v, want new at Staging/2026-12-03/2026-12-03 19.25.17.heic", f)
	}
	wantStaged(t, e, sonyJPEG, sonyARW, "Staging/2026-12-03/2026-12-03 19.25.17.heic")
}

func TestRunUnknownFormatsNotSafe(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "SONY_A7IV")
	writeFile(t, card, "PRIVATE/M4ROOT/MEDIAPRO.XML", []byte("<xml/>")) // ignored sidecar
	writeFile(t, card, "DCIM/100MSDCF/DSC00002.360", []byte("spherical"))
	writeFile(t, card, "DCIM/100MSDCF/DSC00003.MKV", []byte("matroska"))
	writeFile(t, card, "DCIM/100MSDCF/DSC00004.mkv", []byte("matroska"))
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 2, New: 2, Unsupported: 3}, false)
	if want := []string{".360", ".mkv"}; !reflect.DeepEqual(out.UnsupportedExts, want) {
		t.Errorf("UnsupportedExts = %q, want %q", out.UnsupportedExts, want)
	}
	files := e.files(t, out.ID)
	if f := files["DCIM/100MSDCF/DSC00002.360"]; f.Outcome != catalog.OutcomeUnsupported {
		t.Errorf(".360 row = %+v", f)
	}
	if f, ok := files["PRIVATE/M4ROOT/MEDIAPRO.XML"]; ok {
		t.Errorf("ignored sidecar recorded: %+v", f)
	}
	level, msg := Describe(out)
	if want := "SONY_A7IV: 2 new, 0 already known, 3 files not imported (.360, .mkv). Do not format the card."; level != LevelWarning || msg != want {
		t.Errorf("Describe = %q, %q, want %q, %q", level, msg, LevelWarning, want)
	}
}

func TestRunSidecarsStillSafe(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "SONY_A7IV")
	for _, rel := range []string{
		"PRIVATE/M4ROOT/MEDIAPRO.XML", "PRIVATE/M4ROOT/STATUS.BIN", "PRIVATE/M4ROOT/CLIP/C0001M01.XML",
		"PRIVATE/SONY/SONYCARD.IND", "AVF_INFO/AVIN0001.BNP", "DCIM/100GOPRO/GL010001.LRV", "DCIM/100GOPRO/GX010001.THM",
		"Get_started_with_GoPro.url",
	} {
		writeFile(t, card, rel, []byte("x"))
	}
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 2, New: 2}, true)
	if out.UnsupportedExts != nil {
		t.Errorf("UnsupportedExts = %q, want nil", out.UnsupportedExts)
	}
}

func TestRunEmptyCardNotSafe(t *testing.T) {
	e := newEnv(t)
	writeFile(t, e.cards, "DCIM/100MSDCF/._DSC00001.JPG", []byte("junk"))
	out := e.run(t, e.cards)
	wantDone(t, out, catalog.Counts{}, false)
}

func TestRunClockWarnings(t *testing.T) {
	e := newEnv(t)
	reset := writeJPEG(t, e.cards, "DCIM/100MSDCF/DSC00001.JPG", mt.ExifSpec{DateTimeOriginal: "2000:01:01 00:00:00"})
	future := writeJPEG(t, e.cards, "DCIM/100MSDCF/DSC00002.JPG", mt.ExifSpec{DateTimeOriginal: "2099:01:01 12:00:00"})
	gps := writeJPEG(t, e.cards, "DCIM/100MSDCF/DSC00003.JPG", mt.ExifSpec{
		DateTimeOriginal: "2025:05:31 01:30:12", OffsetTimeOriginal: "+02:00",
		GPSDate: "2025:05:30", GPSTime: [3][2]uint32{{22, 1}, {30, 1}, {12, 1}}})
	out := e.run(t, e.cards)
	wantDone(t, out, catalog.Counts{Seen: 3, New: 3}, true)
	if out.ClockWarnings != 3 {
		t.Fatalf("clock warnings = %d, want 3", out.ClockWarnings)
	}
	ws, err := e.cat.ClockWarnings(t.Context(), out.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[catalog.ClockWarningKind]catalog.ClockWarning{}
	for _, w := range ws {
		got[w.Kind] = w
	}
	for kind, c := range map[catalog.ClockWarningKind]struct{ rel, file string }{
		catalog.ClockResetDefault: {"DCIM/100MSDCF/DSC00001.JPG", reset},
		catalog.ClockFuture:       {"DCIM/100MSDCF/DSC00002.JPG", future},
		catalog.ClockGPSMismatch:  {"DCIM/100MSDCF/DSC00003.JPG", gps},
	} {
		w, ok := got[kind]
		if !ok {
			t.Errorf("no %s warning in %+v", kind, ws)
			continue
		}
		if w.CardPath != c.rel || w.SHA256 != mustHash(t, c.file) {
			t.Errorf("%s warning = %+v", kind, w)
		}
	}
}

func TestRunMissingCard(t *testing.T) {
	e := newEnv(t)
	out := e.run(t, filepath.Join(e.cards, "nope"))
	if out.Status != catalog.StatusFailed || !strings.HasPrefix(out.Error, "scan card: ") || out.SafeToFormat {
		t.Errorf("ingest = %+v", out)
	}
}

func TestKnownOutcomeRefusesUnknownState(t *testing.T) {
	for state, want := range map[catalog.AssetState]catalog.Outcome{
		catalog.StateArchived: catalog.OutcomeInArchive,
		catalog.StateStaged:   catalog.OutcomeInStaging,
		catalog.StateCulled:   catalog.OutcomeSeenBefore,
		catalog.StateMissing:  catalog.OutcomeMissing,
	} {
		if got, err := knownOutcome(state); err != nil || got != want {
			t.Errorf("knownOutcome(%q) = %q, %v; want %q", state, got, err, want)
		}
		if _, err := stateRank(state); err != nil {
			t.Errorf("stateRank(%q): %v", state, err)
		}
	}
	if o, err := knownOutcome("bogus"); err == nil || o != "" || !strings.Contains(err.Error(), `"bogus"`) {
		t.Errorf("knownOutcome(bogus) = %q, %v; want an error naming the state", o, err)
	}
	if _, err := stateRank("bogus"); err == nil {
		t.Error("stateRank(bogus) succeeded")
	}
	f := newFile{CardFile: CardFile{Rel: "x.JPG", Size: 1}, fp: "ab"}
	if _, err := knownRow(f, catalog.Asset{State: "bogus"}); err == nil {
		t.Error("knownRow accepted an unknown state")
	}
}

func TestRelRefusesPathOutsidePhotosRoot(t *testing.T) {
	e := newEnv(t)
	j := &ingestRun{r: e.r}
	if got, err := j.rel(filepath.Join(e.photos, "Staging", "a b.JPG")); err != nil || got != "Staging/a b.JPG" {
		t.Errorf("rel inside = %q, %v", got, err)
	}
	for _, dst := range []string{filepath.Join(e.photos, "..", "elsewhere.JPG"), filepath.Dir(e.photos)} {
		if got, err := j.rel(dst); err == nil {
			t.Errorf("rel(%s) = %q, want an error", dst, got)
		}
	}
}

// A failed clock-warning write must not hide the error that failed the run.
func TestFinishKeepsPipelineErrorWhenWarningsFail(t *testing.T) {
	e := newEnv(t)
	bad := []catalog.ClockWarning{{CardPath: "a.JPG", SHA256: "not hex", Kind: catalog.ClockFuture}}
	for name, tc := range map[string]struct{ errText, want string }{
		"earlier error": {"scan card: boom", "scan card: boom; record clock warnings: "},
		"no error":      {"", "record clock warnings: "},
	} {
		t.Run(name, func(t *testing.T) {
			// A fresh row per case: finish can only run once per ingest.
			in, err := e.cat.CreateIngest(t.Context(), e.cards, "card", "1234-ABCD", testNow)
			if err != nil {
				t.Fatal(err)
			}
			j := &ingestRun{r: e.r, ctx: t.Context(), dbctx: t.Context(), id: in.ID, p: NewProgress(),
				log: e.r.log(), warnings: bad}
			out, err := j.finish(catalog.StatusDone, tc.errText)
			if err != nil {
				t.Fatal(err)
			}
			if out.Status != catalog.StatusFailed || !strings.HasPrefix(out.Error, tc.want) || out.SafeToFormat {
				t.Errorf("ingest = %+v, want failed with error starting %q", out, tc.want)
			}
		})
	}
}

// A card imported when .tiff and .m4v weren't supported was never safe to
// format, and still isn't after the update: its import says what it left out.
// The card's next import brings those files in, dated and filed like .tif and
// .mp4, and is the one that says safe.
func TestRunImportsTIFFAndM4V(t *testing.T) {
	e := newEnv(t)
	card := e.fixtureCard(t, "GOPRO")
	const scan, clip = "DCIM/100GOPRO/scan.TIFF", "DCIM/100GOPRO/clip.m4v"
	writeFile(t, card, scan, mt.TIFF(binary.LittleEndian, mt.SonyExif))
	mp4, err := os.ReadFile(cardPath(card, "DCIM/100GOPRO/GX010001.MP4"))
	if err != nil {
		t.Fatal(err)
	}
	copy(mp4[8:], "M4V ")
	writeFile(t, card, clip, mp4)
	rules := e.r.rules
	drop := func(in []string, ext string) []string {
		return slices.DeleteFunc(slices.Clone(in), func(x string) bool { return x == ext })
	}
	e.r.rules.ImageFormats, e.r.rules.VideoFormats = drop(rules.ImageFormats, "tiff"), drop(rules.VideoFormats, "m4v")
	old := e.run(t, card)
	wantDone(t, old, catalog.Counts{Seen: 1, New: 1, Unsupported: 2}, false)

	e.r.rules = rules // the update
	past := func(when string) {
		t.Helper()
		in, err := e.cat.Ingest(t.Context(), old.ID)
		if err != nil || in.SafeToFormat {
			t.Errorf("%s the old import: safe %v, %v", when, in.SafeToFormat, err)
		}
		if _, msg := Describe(in); !strings.Contains(msg, "2 files not imported (.m4v, .tiff). Do not format the card.") {
			t.Errorf("%s the old import says %q", when, msg)
		}
	}
	past("after the update")
	out := e.run(t, card)
	wantDone(t, out, catalog.Counts{Seen: 3, New: 2, InStaging: 1}, true)
	past("after the next import")
	files := e.files(t, out.ID)
	if f := files[scan]; f.Outcome != catalog.OutcomeNew || f.RelPath != "Staging/2025-05-30/2025-05-31 01.30.12.TIFF" {
		t.Errorf("TIFF row = %+v", f)
	}
	if f := files[clip]; f.Outcome != catalog.OutcomeNew || !strings.Contains(f.RelPath, "/Videos/2025-05-3") || !strings.HasSuffix(f.RelPath, "sec.m4v") {
		t.Errorf("M4V row = %+v", f)
	}
}
