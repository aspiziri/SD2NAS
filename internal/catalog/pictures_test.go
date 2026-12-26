package catalog

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/media"
)

func TestMigrateV13ToV14(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sd2nas.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := append([]string{}, migrations[:13]...)
	stmts = append(stmts, "PRAGMA user_version = 13",
		`INSERT INTO assets (sha256, size, kind, state, rel_path, mtime, updated_at, verified_at)
		 VALUES (x'`+hexN(1)+`', 5, 'image', 'archived', 'Archive/a.jpg', 7000, '2026-01-01T12:00:00.000Z', '2026-01-01T12:00:00.000Z')`)
	for _, q := range stmts {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if fs, err := d.ArchiveFiles(t.Context()); err != nil || len(fs) != 1 || fs[0].VerifiedAt.IsZero() {
		t.Errorf("files after the migration: %+v, %v; want the one from before, still verified", fs, err)
	}
	if n, err := d.PictureCoverage(t.Context(), 1); n != (PictureCount{Photos: 1}) || err != nil {
		t.Errorf("coverage: %+v, %v; want one photo, not checked yet", n, err)
	}
}

func TestPictureChecks(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	put := func(sha string, decoder int, verdict, detail string) {
		t.Helper()
		if err := d.PutPictureCheck(ctx, PictureCheck{SHA256: sha, Decoder: decoder, CheckedAt: t0, Verdict: verdict, Detail: detail}); err != nil {
			t.Fatal(err)
		}
	}
	paths := func(ps []Picture, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, p := range ps {
			out = append(out, p.RelPath)
		}
		return out
	}
	want := func(when string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", when, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: %v, want %v", when, got, want)
			}
		}
	}
	a := archivedAt(t, d, 1, "Archive/a.jpg", 0)
	b := archivedAt(t, d, 2, "Archive/b.jpg", 0)
	broken := archivedAt(t, d, 3, "Archive/broken.jpg", 0)
	if err := d.PutAssetMeta(ctx, AssetMeta{SHA256: broken, Reader: 1, ReadAt: t0, Problem: ProblemTruncated}); err != nil {
		t.Fatal(err)
	}
	archivedAt(t, d, 4, "Photos/elsewhere.jpg", 0)
	video := Asset{SHA256: hexN(6), Size: 6, Kind: media.KindVideo, State: StateArchived, RelPath: "Archive/v.mp4", UpdatedAt: t0}
	if err := d.InsertAsset(ctx, video, hexN(106)); err != nil {
		t.Fatal(err)
	}
	want("at first", paths(d.PicturesToCheck(ctx, 1)), "Archive/a.jpg", "Archive/b.jpg")

	put(a, 1, PictureDamaged, "decode")
	put(b, 1, PictureUnchecked, "timeout")
	put(broken, 1, PictureDamaged, "decode") // from before Broken files read it
	want("once checked", paths(d.PicturesToCheck(ctx, 1)))
	bad, err := d.PictureProblems(ctx)
	want("problems", paths(bad, err), "Archive/a.jpg")
	if c := bad[0].Check; c.SHA256 != a || c.Verdict != PictureDamaged || c.Detail != "decode" || c.Decoder != 1 || !c.CheckedAt.Equal(t0) || bad[0].State != StateArchived {
		t.Errorf("problem: %+v", bad[0])
	}
	if n, err := d.PictureCoverage(ctx, 1); n != (PictureCount{Photos: 2, Checked: 2, Unchecked: 1}) || err != nil {
		t.Errorf("coverage: %+v, %v; want 2 photos, 2 checked, 1 it can't tell", n, err)
	}

	// A newer version of the check redoes all; the old result stands until then.
	want("with a newer decoder", paths(d.PicturesToCheck(ctx, 2)), "Archive/a.jpg", "Archive/b.jpg")
	want("problems from the older one", paths(d.PictureProblems(ctx)), "Archive/a.jpg")
	if n, _ := d.PictureCoverage(ctx, 2); n != (PictureCount{Photos: 2}) {
		t.Errorf("coverage with a newer decoder: %+v; want none checked", n)
	}
	put(a, 2, PictureOK, "")
	want("problems once redone", paths(d.PictureProblems(ctx)))

	if err := d.PutPictureCheck(ctx, PictureCheck{SHA256: a, Decoder: 1, CheckedAt: t0, Verdict: "fine"}); err == nil {
		t.Error("a verdict nobody knows was stored")
	}
}

// TestPicturesSkipDamagedFiles: a photo with no file known to hold its
// content belongs to Silent damage; one healthy copy is enough to check it.
func TestPicturesSkipDamagedFiles(t *testing.T) {
	d := openTest(t)
	sha := archivedAt(t, d, 5, "Archive/a.jpg", 0)
	recordDamage(t, d, damagedFile(sha, "Archive/a.jpg", 5, 5000), t0)
	if ps, err := d.PicturesToCheck(t.Context(), 1); err != nil || len(ps) != 0 {
		t.Fatalf("to check: %+v, %v; want nothing", ps, err)
	}
	if err := d.PutArchiveCopy(t.Context(), ArchiveCopy{RelPath: "Archive/copy/a.jpg", SHA256: sha, Size: 5, Mtime: 6000, CheckedAt: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if ps, err := d.PicturesToCheck(t.Context(), 1); err != nil || len(ps) != 1 {
		t.Fatalf("to check: %+v, %v; want the photo, for its copy", ps, err)
	}
}

// TestPicturesToTryAgain: a photo skipped because of an error, or whose
// decoder was stopped, comes after those never tried, longest ago first.
func TestPicturesToTryAgain(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	var shas []string
	for i, name := range []string{"a", "b", "c", "d"} {
		shas = append(shas, archivedAt(t, d, byte(i+1), "Archive/"+name+".jpg", 0))
	}
	want := func(when string, names ...string) {
		t.Helper()
		ps, err := d.PicturesToCheck(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, p := range ps {
			got = append(got, p.RelPath[len("Archive/"):len("Archive/")+1])
		}
		if !slices.Equal(got, names) {
			t.Errorf("%s: %v, want %v", when, got, names)
		}
	}
	skip := func(i, hours int) {
		t.Helper()
		if err := d.SkipPicture(ctx, shas[i], t0.Add(time.Duration(hours)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	put := func(i, hours int, verdict string, stopped bool) {
		t.Helper()
		if err := d.PutPictureCheck(ctx, PictureCheck{SHA256: shas[i], Decoder: 1, CheckedAt: t0.Add(time.Duration(hours) * time.Hour), Verdict: verdict, Stopped: stopped}); err != nil {
			t.Fatal(err)
		}
	}
	skip(0, 2)
	put(1, 1, PictureUnchecked, true)
	want("one skipped, one stopped", "c", "d", "b", "a")
	if n, err := d.PictureCoverage(ctx, 1); n != (PictureCount{Photos: 4, Checked: 1, Unchecked: 1, Skipped: 1}) || err != nil {
		t.Errorf("coverage: %+v, %v", n, err)
	}

	// Damage found earlier stays listed when a later try is skipped.
	put(2, 3, PicturePossible, true)
	skip(2, 4)
	if ps, err := d.PictureProblems(ctx); err != nil || len(ps) != 1 || ps[0].SHA256 != shas[2] {
		t.Errorf("problems: %+v, %v; want the one found before it was skipped", ps, err)
	}
	if n, err := d.PictureCoverage(ctx, 1); n != (PictureCount{Photos: 4, Checked: 1, Unchecked: 1, Skipped: 2}) || err != nil {
		t.Errorf("coverage: %+v, %v; want the skipped one no longer counted as checked", n, err)
	}
	put(0, 5, PictureOK, false)
	put(1, 5, PictureOK, false)
	want("two settled", "d", "c")

	// The disk can't read a photo's only file: Silent damage's to try again,
	// but still skipped here.
	diskError := func(i int, rel string) {
		t.Helper()
		x := damagedFile(shas[i], rel, int64(i+1), int64(i+1)*1000)
		x.FoundSHA256 = ""
		recordDamage(t, d, x, t0)
	}
	diskError(2, "Archive/c.jpg")
	want("a disk error", "d")
	if n, err := d.PictureCoverage(ctx, 1); n != (PictureCount{Photos: 4, Checked: 2, Skipped: 1, Disk: 1}) || err != nil {
		t.Errorf("coverage after a disk error: %+v, %v; want the photo still in the total", n, err)
	}

	// So is one Silent damage couldn't read before this check ever tried it.
	diskError(3, "Archive/d.jpg")
	if n, err := d.PictureCoverage(ctx, 1); n != (PictureCount{Photos: 4, Checked: 2, Skipped: 2, Disk: 2}) || err != nil {
		t.Errorf("coverage after another: %+v, %v", n, err)
	}

	// Silent damage could read it, and its contents changed: no error, and
	// nothing left to check.
	changed := damagedFile(shas[2], "Archive/c.jpg", 3, 3000)
	changed.FoundSHA256 = hexN(99)
	recordDamage(t, d, changed, t0)
	if n, err := d.PictureCoverage(ctx, 1); n != (PictureCount{Photos: 3, Checked: 2, Skipped: 1, Disk: 1}) || err != nil {
		t.Errorf("coverage once its contents changed: %+v, %v", n, err)
	}

	// Its copy is fine, so this check comes to it again.
	if err := d.PutArchiveCopy(ctx, ArchiveCopy{RelPath: "Archive/copy/c.jpg", SHA256: shas[2], Size: 3, Mtime: 6000, CheckedAt: t0}); err != nil {
		t.Fatal(err)
	}
	want("with a copy", "c")
	if n, err := d.PictureCoverage(ctx, 1); n != (PictureCount{Photos: 4, Checked: 2, Skipped: 2, Disk: 1}) || err != nil {
		t.Errorf("coverage with a copy: %+v, %v", n, err)
	}
}

// TestKeepPictureChecks: a newer version repeats only the results it may
// judge differently, before the photos never read.
func TestKeepPictureChecks(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	for i, c := range []PictureCheck{
		{Decoder: 1, Verdict: PictureOK},
		{Decoder: 1, Verdict: PictureUnchecked, Detail: "unsupported"},
		{Decoder: 1, Verdict: PicturePossible, Detail: "gap"},
		{}, // never read
		{Decoder: 1, Verdict: PicturePossible, Detail: "decode"},
		{Decoder: 1, Verdict: PictureDamaged, Detail: "decode,gap"},
		{Decoder: 2, Verdict: PictureDamaged, Detail: "decode"},
	} {
		c.SHA256, c.CheckedAt = archivedAt(t, d, byte(i+1), fmt.Sprintf("Archive/%d.jpg", i), 0), t0
		if c.Decoder == 0 {
			continue
		}
		if err := d.PutPictureCheck(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // at every start
		if err := d.KeepPictureChecks(ctx, 1, 2, "decode"); err != nil {
			t.Fatal(err)
		}
		todo, err := d.PicturesToCheck(ctx, 2)
		var got []string
		for _, p := range todo {
			got = append(got, p.RelPath)
		}
		if err != nil || !slices.Equal(got, []string{"Archive/4.jpg", "Archive/5.jpg", "Archive/3.jpg"}) {
			t.Errorf("to check: %v, %v", got, err)
		}
	}
	if ps, err := d.PictureProblems(ctx); err != nil || len(ps) != 4 {
		t.Errorf("%d listed until then, %v; want all 4", len(ps), err)
	}
}
