package catalog

import (
	"database/sql"
	"path/filepath"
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
	if photos, checked, unchecked, err := d.PictureCoverage(t.Context(), 1); photos != 1 || checked != 0 || unchecked != 0 || err != nil {
		t.Errorf("coverage: %d photos, %d checked, %d unchecked, %v; want one photo, not checked yet", photos, checked, unchecked, err)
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
	if photos, checked, unchecked, err := d.PictureCoverage(ctx, 1); photos != 2 || checked != 2 || unchecked != 1 || err != nil {
		t.Errorf("coverage: %d, %d, %d, %v; want 2 photos, 2 checked, 1 it can't tell", photos, checked, unchecked, err)
	}

	// A newer version of the check redoes all; the old result stands until then.
	want("with a newer decoder", paths(d.PicturesToCheck(ctx, 2)), "Archive/a.jpg", "Archive/b.jpg")
	want("problems from the older one", paths(d.PictureProblems(ctx)), "Archive/a.jpg")
	if _, checked, unchecked, _ := d.PictureCoverage(ctx, 2); checked != 0 || unchecked != 0 {
		t.Errorf("coverage with a newer decoder: %d checked, %d unchecked; want none", checked, unchecked)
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
