package checks

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

func TestDuplicatesQuarantineAndRestoreACopy(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/2019-08-10 - Lake/DSC_0412.JPG", pic, 0)
	e.copyOf(sha, "Archive/2019-08 - misc/DSC_0412.JPG", pic)
	e.archive("Archive/2019-08-10 - Lake/DSC_0413.JPG", append(testJPEG(t), 1), 0)

	sum := e.run(CheckDuplicates)
	if sum.Open != 1 || sum.Last == nil || sum.Last.Found != 1 || sum.Last.Checked != 2 || sum.Last.Error != "" {
		t.Fatalf("summary = %+v, last %+v", sum, sum.Last)
	}
	ff := e.findings(CheckDuplicates, catalog.FindingOpen)
	f := ff[0]
	if f.Key != sha || len(f.Members) != 2 || !f.Members[0].Keep || f.Members[1].Keep || f.Possible ||
		f.Folder != "Archive/2019-08 - misc\nArchive/2019-08-10 - Lake" || f.Bytes != int64(len(pic)) {
		t.Fatalf("finding = %+v", f)
	}

	res, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/2019-08 - misc/DSC_0412.JPG"}}})
	if err != nil || res.Done != 1 || len(res.Left) != 0 || res.Bytes != int64(len(pic)) {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	q := "Management/SD2NAS/Quarantine/2026-12-08/2019-08 - misc/DSC_0412.JPG"
	if e.exists("Archive/2019-08 - misc/DSC_0412.JPG") || !e.exists(q) {
		t.Fatal("the copy wasn't moved into quarantine")
	}
	if a := e.asset(sha); a.State != catalog.StateArchived || a.RelPath != "Archive/2019-08-10 - Lake/DSC_0412.JPG" {
		t.Fatalf("asset = %+v", a)
	}
	if cc, _ := e.db.ArchiveCopiesOf(ctx, sha); len(cc) != 0 {
		t.Fatalf("copies = %+v", cc)
	}
	if sum, _ := e.s.Summary(CheckDuplicates); sum.Open != 0 || sum.Resolved != 1 {
		t.Fatalf("summary after = %+v", sum)
	}
	if st := e.s.Status(); st.Quarantine.Files != 1 || st.Quarantine.Bytes != int64(len(pic)) {
		t.Fatalf("quarantine totals = %+v", st.Quarantine)
	}
	// The same finding again: handled.
	res, err = e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/2019-08 - misc/DSC_0412.JPG"}}})
	if err != nil || res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyHandled {
		t.Fatalf("second quarantine = %+v, %v", res, err)
	}

	list, err := e.s.Quarantined(ctx)
	if err != nil || len(list.Batches) != 1 || list.Batches[0].CheckID != CheckDuplicates || list.Batches[0].Day != "2026-12-08" ||
		len(list.Batches[0].Files) != 1 || list.Batches[0].Files[0].QPath != q {
		t.Fatalf("quarantine list = %+v, %v", list, err)
	}
	res, err = e.s.Restore(ctx, []int64{list.Batches[0].Files[0].ID})
	if err != nil || res.Done != 1 {
		t.Fatalf("restore = %+v, %v", res, err)
	}
	if !e.exists("Archive/2019-08 - misc/DSC_0412.JPG") || e.exists("Management/SD2NAS/Quarantine/2026-12-08") {
		t.Fatal("the copy isn't back, or the empty quarantine folders are left")
	}
	if !e.exists("Management/SD2NAS/Quarantine") {
		t.Fatal("the quarantine folder itself was removed")
	}
	if cc, _ := e.db.ArchiveCopiesOf(ctx, sha); len(cc) != 1 || cc[0].RelPath != "Archive/2019-08 - misc/DSC_0412.JPG" {
		t.Fatalf("copies after restore = %+v", cc)
	}
	// The next run finds the pair again, open.
	if sum := e.run(CheckDuplicates); sum.Open != 1 || sum.Resolved != 0 {
		t.Fatalf("summary after the next run = %+v", sum)
	}
}

// TestDuplicatesCarryCaptureTimes: each copy carries the file's capture time
// for the viewer (MYPR-616), from the header pass another check ran, else
// from the catalog (an imported file); none before either.
func TestDuplicatesCarryCaptureTimes(t *testing.T) {
	e := newEnv(t)
	pic := testJPEG(t) // EXIF 2017:06:18 10:00:00
	sha := e.archive("Archive/2017-06-18 - Park/IMG_1.JPG", pic, 0)
	e.copyOf(sha, "Archive/2017-06 - misc/IMG_1.JPG", pic)
	imported := []byte("an imported file")
	e.copyOf(e.imported("Archive/2016-05-04/IMG_2.JPG", imported, time.Date(2016, 5, 4, 3, 2, 1, 0, time.Local)),
		"Archive/2016-05 - misc/IMG_2.JPG", imported)

	captures := func() map[string]string {
		t.Helper()
		e.run(CheckDuplicates)
		out := map[string]string{}
		for _, f := range e.findings(CheckDuplicates, catalog.FindingOpen) {
			for _, m := range f.Members {
				out[m.RelPath] = m.Capture
			}
		}
		return out
	}
	want := map[string]string{
		"Archive/2017-06-18 - Park/IMG_1.JPG": "", "Archive/2017-06 - misc/IMG_1.JPG": "",
		"Archive/2016-05-04/IMG_2.JPG": "2016-05-04T03:02:01", "Archive/2016-05 - misc/IMG_2.JPG": "2016-05-04T03:02:01",
	}
	if got := captures(); !maps.Equal(got, want) {
		t.Fatalf("before a header pass: %v; want %v", got, want)
	}
	e.run(CheckBroken) // reads the headers
	want["Archive/2017-06-18 - Park/IMG_1.JPG"], want["Archive/2017-06 - misc/IMG_1.JPG"] = "2017-06-18T10:00:00", "2017-06-18T10:00:00"
	if got := captures(); !maps.Equal(got, want) {
		t.Fatalf("after a header pass: %v; want %v", got, want)
	}
}

// imported archives content at rel as a file SD2NAS imported, with the
// capture time the import recorded in the catalog.
func (e *env) imported(rel string, content []byte, at time.Time) string {
	e.t.Helper()
	e.write(rel, content)
	a := catalog.Asset{SHA256: shaOf(content), Size: int64(len(content)), Kind: media.KindImage, CaptureTime: at, State: catalog.StateArchived,
		RelPath: rel, Mtime: e.mtime(rel), UpdatedAt: e.now}
	if err := e.db.IndexAsset(e.t.Context(), a, "", e.now); err != nil {
		e.t.Fatal(err)
	}
	return a.SHA256
}

// TestBrokenFileCarriesItsImportedCaptureTime: the header pass reads no
// metadata from a broken file, so the viewer gets the capture time its
// import recorded, if any (MYPR-616).
func TestBrokenFileCarriesItsImportedCaptureTime(t *testing.T) {
	e := newEnv(t)
	pic := testJPEG(t)
	cut := e.imported("Archive/a/cut.jpg", pic[:len(pic)-2], time.Date(2017, 6, 18, 10, 0, 0, 0, time.Local))
	empty := e.archive("Archive/a/empty.jpg", []byte{}, 0)
	e.run(CheckBroken)
	got := map[string]string{}
	for _, f := range e.findings(CheckBroken, catalog.FindingOpen) {
		got[f.Key] = f.Members[0].Capture
	}
	if want := map[string]string{cut: "2017-06-18T10:00:00", empty: ""}; !maps.Equal(got, want) {
		t.Fatalf("captures = %v; want %v", got, want)
	}
}

func TestDuplicatesQuarantineThePrimaryPath(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/b/x.jpg", pic)
	e.copyOf(sha, "Archive/c/x.jpg", pic)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	res, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/a/x.jpg", "Archive/c/x.jpg"}}})
	if err != nil || res.Done != 2 {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	if a := e.asset(sha); a.State != catalog.StateArchived || a.RelPath != "Archive/b/x.jpg" || a.Mtime != e.mtime("Archive/b/x.jpg") {
		t.Fatalf("asset = %+v; want it moved to the copy kept", a)
	}
	if cc, _ := e.db.ArchiveCopiesOf(ctx, sha); len(cc) != 0 {
		t.Fatalf("copies = %+v", cc)
	}
	files, _ := e.db.QuarantineFiles(ctx)
	for _, f := range files {
		if f.KeptRelPath != "Archive/b/x.jpg" || f.AssetCulled {
			t.Fatalf("quarantine row = %+v", f)
		}
	}
	// Restoring the old primary makes it a copy of the asset at b.
	var ids []int64
	for _, f := range files {
		ids = append(ids, f.ID)
	}
	if res, err := e.s.Restore(ctx, ids); err != nil || res.Done != 2 {
		t.Fatalf("restore = %+v, %v", res, err)
	}
	cc, _ := e.db.ArchiveCopiesOf(ctx, sha)
	if len(cc) != 2 || e.asset(sha).RelPath != "Archive/b/x.jpg" {
		t.Fatalf("copies after restore = %+v", cc)
	}
}

func TestQuarantineSafetyRules(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/b/x.jpg", pic)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	item := func(paths ...string) []Item { return []Item{{ID: f.ID, Remove: paths}} }

	if _, err := e.s.Quarantine(ctx, CheckDuplicates, item("Archive/a/x.jpg", "Archive/b/x.jpg")); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("removing every copy: %v, want ErrBadRequest", err)
	}
	if _, err := e.s.Quarantine(ctx, CheckDuplicates, item("Archive/z/x.jpg")); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("a path that isn't a member: %v, want ErrBadRequest", err)
	}
	if _, err := e.s.Quarantine(ctx, CheckDuplicates, item()); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("nothing to remove: %v, want ErrBadRequest", err)
	}
	if _, err := e.s.Quarantine(ctx, "nope", item("Archive/b/x.jpg")); !errors.Is(err, ErrUnknownCheck) {
		t.Fatalf("unknown check: %v", err)
	}

	// A promote holds the folder: left in place.
	e.held.Store("Archive/b")
	res, err := e.s.Quarantine(ctx, CheckDuplicates, item("Archive/b/x.jpg"))
	if err != nil || res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyBusy || !e.exists("Archive/b/x.jpg") {
		t.Fatalf("held: %+v, %v", res, err)
	}
	e.held.Store("")

	// The file changed since the check ran: left in place.
	mt := time.Unix(e.now.Unix(), 0)
	if err := os.Chtimes(filepath.Join(e.photos, "Archive/b/x.jpg"), mt, mt); err != nil {
		t.Fatal(err)
	}
	res, err = e.s.Quarantine(ctx, CheckDuplicates, item("Archive/b/x.jpg"))
	if err != nil || res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyChanged || !e.exists("Archive/b/x.jpg") {
		t.Fatalf("changed: %+v, %v", res, err)
	}

	// The copy to keep is gone from the disk: never the last copy.
	if err := os.Remove(filepath.Join(e.photos, "Archive/a/x.jpg")); err != nil {
		t.Fatal(err)
	}
	mt = time.Unix(e.now.Add(-time.Hour).Unix(), 0)
	if err := os.Chtimes(filepath.Join(e.photos, "Archive/b/x.jpg"), mt, mt); err != nil {
		t.Fatal(err)
	}
	res, err = e.s.Quarantine(ctx, CheckDuplicates, item("Archive/b/x.jpg"))
	if err != nil || res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyKeptGone || !e.exists("Archive/b/x.jpg") {
		t.Fatalf("kept gone: %+v, %v", res, err)
	}
	if st := e.s.Status(); st.Quarantine.Files != 0 {
		t.Fatalf("quarantine = %+v", st.Quarantine)
	}
}

func TestDuplicateWhoseKeptCopyLeftTheCatalogStays(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/b/x.jpg", pic)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	// The copy to keep is no longer catalogued: a is the last copy.
	if err := e.db.DeleteArchiveCopy(ctx, "Archive/b/x.jpg"); err != nil {
		t.Fatal(err)
	}
	res, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/a/x.jpg"}}})
	if err != nil || res.Done != 0 || len(res.Left) != 1 || !e.exists("Archive/a/x.jpg") {
		t.Fatalf("quarantine = %+v, %v; want it left in place", res, err)
	}
	if a := e.asset(sha); a.State != catalog.StateArchived {
		t.Fatalf("asset = %+v", a)
	}
}

func TestBrokenFilesQuarantineAndPurge(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	in, err := e.db.CreateIngest(ctx, "/cards/EOS_DIGITAL", "EOS_DIGITAL", "", e.now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	pic := testJPEG(t)
	e.archive("Archive/a/good.jpg", pic, 0)
	empty := e.archive("Archive/a/empty.jpg", []byte{}, 0)
	cut := e.archive("Archive/b/cut.jpg", pic[:len(pic)-2], in.ID)

	sum := e.run(CheckBroken)
	if sum.Open != 2 || sum.Last.Read != 3 || sum.Last.Checked != 3 {
		t.Fatalf("summary = %+v, last %+v", sum, sum.Last)
	}
	ff := e.findings(CheckBroken, catalog.FindingOpen)
	byKey := map[string]Finding{}
	for _, f := range ff {
		byKey[f.Key] = f
	}
	if f := byKey[empty]; f.Reason != catalog.ProblemEmpty || f.Folder != "Archive/a" || f.Ingest != nil {
		t.Fatalf("empty = %+v", f)
	}
	if f := byKey[cut]; f.Reason != catalog.ProblemTruncated || f.Ingest == nil || f.Ingest.Card != "EOS_DIGITAL" || f.Ingest.ID != in.ID {
		t.Fatalf("cut = %+v", f)
	}
	if n, err := e.s.Dismiss(ctx, CheckBroken, []int64{byKey[empty].ID}); err != nil || n != 1 {
		t.Fatalf("dismiss = %d, %v", n, err)
	}
	// A second run reads nothing again and keeps the dismissal.
	sum = e.run(CheckBroken)
	if sum.Open != 1 || sum.Dismissed != 1 || sum.Last.Read != 0 {
		t.Fatalf("second run = %+v, last %+v", sum, sum.Last)
	}

	res, err := e.s.Quarantine(ctx, CheckBroken, []Item{{ID: byKey[cut].ID, Remove: []string{"Archive/b/cut.jpg"}}})
	if err != nil || res.Done != 1 {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	if a := e.asset(cut); a.State != catalog.StateCulled || a.RelPath != "" {
		t.Fatalf("asset = %+v; want culled without a path", a)
	}
	files, _ := e.db.QuarantineFiles(ctx)
	if len(files) != 1 || !files[0].AssetCulled || files[0].KeptSHA256 != "" {
		t.Fatalf("quarantine = %+v", files)
	}
	plan, err := e.s.PurgePreview(ctx, []int64{files[0].ID})
	if err != nil || plan.Purgeable != 1 || len(plan.KeptGone) != 0 || plan.Bytes != int64(len(pic)-2) {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	res, err = e.s.Purge(ctx, []int64{files[0].ID})
	if err != nil || res.Done != 1 || len(res.Left) != 0 {
		t.Fatalf("purge = %+v, %v", res, err)
	}
	if e.exists(files[0].QPath) || !slices.Equal(e.gone, []string{cut}) {
		t.Fatalf("the file is still there, or its thumbnails weren't dropped (%v)", e.gone)
	}
	if a := e.asset(cut); a.State != catalog.StateCulled {
		t.Fatalf("asset after purge = %+v; want it remembered as culled", a)
	}
	if st := e.s.Status(); st.Quarantine.Files != 0 {
		t.Fatalf("quarantine = %+v", st.Quarantine)
	}
	// Undismiss: open again.
	if n, err := e.s.Undismiss(ctx, CheckBroken, []int64{byKey[empty].ID}); err != nil || n != 1 {
		t.Fatalf("undismiss = %d, %v", n, err)
	}
}

func TestPurgeLeavesOutFilesWhoseKeptCopyIsGone(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/b/x.jpg", pic)
	other := append(testJPEG(t), 7)
	sha2 := e.archive("Archive/a/y.jpg", other, 0)
	e.copyOf(sha2, "Archive/b/y.jpg", other)
	e.run(CheckDuplicates)
	var items []Item
	for _, f := range e.findings(CheckDuplicates, catalog.FindingOpen) {
		items = append(items, Item{ID: f.ID, Remove: []string{f.Members[1].RelPath}})
	}
	if res, err := e.s.Quarantine(ctx, CheckDuplicates, items); err != nil || res.Done != 2 {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	if err := os.Remove(filepath.Join(e.photos, "Archive/a/x.jpg")); err != nil {
		t.Fatal(err)
	}
	files, _ := e.db.QuarantineFiles(ctx)
	ids := []int64{files[0].ID, files[1].ID}
	plan, err := e.s.PurgePreview(ctx, ids)
	if err != nil || plan.Purgeable != 1 || len(plan.KeptGone) != 1 || plan.KeptGone[0].SHA256 != sha {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	res, err := e.s.Purge(ctx, ids)
	if err != nil || res.Done != 1 || len(res.Left) != 1 || res.Left[0].Reason != whyKeptGone {
		t.Fatalf("purge = %+v, %v", res, err)
	}
	left, _ := e.db.QuarantineFiles(ctx)
	if len(left) != 1 || left[0].SHA256 != sha || !e.exists(left[0].QPath) {
		t.Fatalf("left = %+v", left)
	}
	if len(e.gone) != 0 {
		t.Fatalf("thumbnails dropped for %v; the content is still archived", e.gone)
	}
}

func TestRestoreRefusesATakenPath(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/b/x.jpg", pic)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if _, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/b/x.jpg"}}}); err != nil {
		t.Fatal(err)
	}
	e.write("Archive/b/x.jpg", []byte("something else"))
	files, _ := e.db.QuarantineFiles(ctx)
	res, err := e.s.Restore(ctx, []int64{files[0].ID})
	if err != nil || res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyTaken {
		t.Fatalf("restore = %+v, %v", res, err)
	}
	if !e.exists(files[0].QPath) {
		t.Fatal("the quarantined file was lost")
	}
	// A second quarantine of the same name on the same day gets -1.
	if err := os.Remove(filepath.Join(e.photos, "Archive/b/x.jpg")); err != nil {
		t.Fatal(err)
	}
	p, n, err := e.s.freeQuarantinePath("2026-12-08", "Archive/b/x.jpg", 0)
	if err != nil || p != "Management/SD2NAS/Quarantine/2026-12-08/b/x-1.jpg" || n != 1 {
		t.Fatalf("free path = %q, %v", p, err)
	}
}

func TestRunFailsWithoutArchiveAndKeepsFindings(t *testing.T) {
	e := newEnv(t)
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/b/x.jpg", pic)
	e.run(CheckDuplicates)
	if err := os.RemoveAll(filepath.Join(e.photos, "Archive")); err != nil {
		t.Fatal(err)
	}
	sum := e.run(CheckDuplicates)
	if sum.Last.Error == "" || sum.Open != 1 {
		t.Fatalf("summary = %+v, last %+v; want an error and the old finding", sum, sum.Last)
	}
}

func TestSettingsQueueCancelAndPause(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.archive("Archive/a/x.jpg", testJPEG(t), 0)
	for _, s := range e.s.Status().Checks {
		if s.Nightly {
			t.Fatalf("%s runs nightly by default", s.ID)
		}
	}
	on := true
	sum, err := e.s.SetSettings(ctx, CheckBroken, Settings{Nightly: &on})
	if err != nil || !sum.Nightly {
		t.Fatalf("settings = %+v, %v", sum, err)
	}
	if _, err := e.s.SetSettings(ctx, CheckBroken, Settings{Options: map[string]any{"nope": true}}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("an unknown option: %v", err)
	}
	if _, err := e.s.SetSettings(ctx, "nope", Settings{}); !errors.Is(err, ErrUnknownCheck) {
		t.Fatalf("an unknown check: %v", err)
	}

	// Busy: the broken check waits in its header pass; duplicates queue behind it.
	e.busy.Store(true)
	e.s.AfterNightly()
	if ok, err := e.s.Run(CheckDuplicates); err != nil || !ok {
		t.Fatalf("run = %v, %v", ok, err)
	}
	if ok, _ := e.s.Run(CheckDuplicates); ok {
		t.Fatal("a queued check was queued twice")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := e.s.Status()
		if st.Running != nil && st.Running.PausedBy == "busy" {
			if st.Running.Check != CheckBroken || st.Running.Trigger != TriggerNightly || !slices.Equal(st.Queued, []string{CheckDuplicates}) ||
				!slices.Equal(st.Running.Phases, []string{PhaseIndex, PhaseHeaders, PhaseChecking}) {
				t.Fatalf("status = %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the check never waited: %+v", st.Running)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st, err := e.s.Pause(); err != nil || st.Running.PausedBy != "user" {
		t.Fatalf("pause = %+v, %v", st.Running, err)
	}
	if err := e.s.Cancel(CheckDuplicates); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Cancel(CheckDuplicates); !errors.Is(err, ErrNotQueued) {
		t.Fatalf("cancel twice: %v", err)
	}
	// Cancel the running one: stopped, no findings stored.
	if err := e.s.Cancel(CheckBroken); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	sum, _ = e.s.Summary(CheckBroken)
	if sum.Last == nil || !sum.Last.Stopped || sum.Last.Trigger != TriggerNightly {
		t.Fatalf("last = %+v", sum.Last)
	}
	if _, err := e.s.Pause(); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("pause with nothing running: %v", err)
	}
	e.busy.Store(false)
	if sum := e.run(CheckBroken); sum.Last.Stopped || sum.Last.Read != 1 {
		t.Fatalf("after: %+v", sum.Last)
	}
}

func TestUnfinishedRunsAreClosedAtStartup(t *testing.T) {
	e := newEnv(t)
	if _, err := e.db.StartCheckRun(t.Context(), CheckBroken, TriggerManual, e.now); err != nil {
		t.Fatal(err)
	}
	s := e.service()
	sum, _ := s.Summary(CheckBroken)
	if sum.Last == nil || !sum.Last.Stopped || sum.Last.Error != msgInterrupted {
		t.Fatalf("last = %+v", sum.Last)
	}
}

func TestArchivePath(t *testing.T) {
	for p, want := range map[string]bool{
		"Archive/a/x.jpg": true, "Archive/x.jpg": true, "Archive/../x.jpg": false, "Staging/a/x.jpg": false,
		"/Archive/a.jpg": false, "Archive/a/../../etc/passwd": false, "": false,
	} {
		if got := archivePath(p); got != want {
			t.Errorf("archivePath(%q) = %v", p, got)
		}
	}
}

// A stop between the move into quarantine and its record leaves a pending
// row; the next start moves the file back (review #2).
func TestPendingQuarantineIsMovedBackAtStartup(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	q := catalog.QuarantineFile{CheckID: CheckBroken, Day: "2026-12-08", SHA256: sha, RelPath: "Archive/a/x.jpg",
		QPath: "Management/SD2NAS/Quarantine/2026-12-08/a/x.jpg", Size: int64(len(pic)), Mtime: e.mtime("Archive/a/x.jpg"), At: e.now}
	id, err := e.db.AddQuarantineIntent(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.photos, "Management/SD2NAS/Quarantine/2026-12-08/a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(e.photos, "Archive/a/x.jpg"), filepath.Join(e.photos, filepath.FromSlash(q.QPath))); err != nil {
		t.Fatal(err)
	}
	// A second intent whose move never happened.
	q2 := q
	q2.QPath += "-never"
	if _, err := e.db.AddQuarantineIntent(ctx, q2); err != nil {
		t.Fatal(err)
	}
	if st := e.s.Status(); st.Quarantine.Files != 0 {
		t.Fatalf("a pending row is listed: %+v", st.Quarantine)
	}
	e.service() // the restart
	if !e.exists("Archive/a/x.jpg") || e.exists(q.QPath) || e.exists("Management/SD2NAS/Quarantine/2026-12-08") {
		t.Fatal("the file wasn't moved back, or the empty quarantine folders stayed")
	}
	if rows, err := e.db.PendingQuarantine(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("pending rows = %+v, %v", rows, err)
	}
	if a := e.asset(sha); a.State != catalog.StateArchived || a.RelPath != "Archive/a/x.jpg" {
		t.Fatalf("asset = %+v", a)
	}
	if err := e.db.RecordQuarantine(ctx, catalog.QuarantineMove{File: catalog.QuarantineFile{ID: id, SHA256: sha, RelPath: q.RelPath, QPath: q.QPath}, Cull: true}); err == nil {
		t.Fatal("a dropped intent was confirmed")
	}
}

// A normal quarantine leaves no pending row behind.
func TestQuarantineConfirmsItsIntent(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/b/x.jpg", pic)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if res, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/b/x.jpg"}}}); err != nil || res.Done != 1 {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	if rows, _ := e.db.PendingQuarantine(ctx); len(rows) != 0 {
		t.Fatalf("pending = %+v", rows)
	}
	if files, _ := e.db.QuarantineFiles(ctx); len(files) != 1 {
		t.Fatalf("files = %+v", files)
	}
}

// pendingIntent writes a pending row for archived file rel, as Quarantine
// does before it moves the file, and returns the row and both absolute paths.
func pendingIntent(t *testing.T, e *env, rel string, content []byte) (catalog.QuarantineFile, string, string) {
	t.Helper()
	sha := e.archive(rel, content, 0)
	q := catalog.QuarantineFile{CheckID: CheckBroken, Day: "2026-12-08", SHA256: sha, RelPath: rel,
		QPath: "Management/SD2NAS/Quarantine/2026-12-08/" + strings.TrimPrefix(rel, "Archive/"), Size: int64(len(content)),
		Mtime: e.mtime(rel), At: e.now}
	id, err := e.db.AddQuarantineIntent(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.ID = id
	qabs := filepath.Join(e.photos, filepath.FromSlash(q.QPath))
	if err := os.MkdirAll(filepath.Dir(qabs), 0o755); err != nil {
		t.Fatal(err)
	}
	return q, filepath.Join(e.photos, filepath.FromSlash(rel)), qabs
}

func wantRecovered(t *testing.T, e *env, q catalog.QuarantineFile, content []byte) {
	t.Helper()
	if b, err := os.ReadFile(filepath.Join(e.photos, filepath.FromSlash(q.RelPath))); err != nil || string(b) != string(content) {
		t.Fatalf("archive file after recovery: %v", err)
	}
	if e.exists(q.QPath) || e.exists("Management/SD2NAS/Quarantine/2026-12-08") {
		t.Fatal("the quarantine name or its empty folders are left")
	}
	if rows, err := e.db.PendingQuarantine(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("pending rows = %+v, %v", rows, err)
	}
}

// Re-review #1: the archive folder was removed after the move (it was
// empty); recovery makes it again and moves the file back.
func TestPendingRecoveryRemakesTheArchiveFolder(t *testing.T) {
	e := newEnv(t)
	pic := testJPEG(t)
	q, a, qabs := pendingIntent(t, e, "Archive/a/x.jpg", pic)
	if err := os.Rename(a, qabs); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(a)); err != nil {
		t.Fatal(err)
	}
	e.service() // the restart
	wantRecovered(t, e, q, pic)
}

// Re-review #2: a stop between moveNoReplace's link and remove leaves the
// file under both names; recovery drops the quarantine name.
func TestPendingRecoveryOfAFileUnderBothNames(t *testing.T) {
	e := newEnv(t)
	pic := testJPEG(t)
	q, a, qabs := pendingIntent(t, e, "Archive/a/x.jpg", pic)
	if err := os.Link(a, qabs); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	e.service()
	wantRecovered(t, e, q, pic)
}

// Re-review #2: a restore stopped between its link and remove; the next
// restore finishes it instead of reporting the path taken.
func TestRestoreFinishesAFileUnderBothNames(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	pic := testJPEG(t)
	sha := e.archive("Archive/a/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/b/x.jpg", pic)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if res, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/b/x.jpg"}}}); err != nil || res.Done != 1 {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	files, _ := e.db.QuarantineFiles(ctx)
	qabs := filepath.Join(e.photos, filepath.FromSlash(files[0].QPath))
	if err := os.Link(qabs, filepath.Join(e.photos, "Archive/b/x.jpg")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	res, err := e.s.Restore(ctx, []int64{files[0].ID})
	if err != nil || res.Done != 1 || len(res.Left) != 0 {
		t.Fatalf("restore = %+v, %v", res, err)
	}
	if e.exists(files[0].QPath) || !e.exists("Archive/b/x.jpg") {
		t.Fatal("the quarantine name is left, or the archive file is gone")
	}
	if cc, _ := e.db.ArchiveCopiesOf(ctx, sha); len(cc) != 1 || cc[0].RelPath != "Archive/b/x.jpg" {
		t.Fatalf("copies = %+v", cc)
	}
	// A different file at the path is still refused: TestRestoreRefusesATakenPath.
}
