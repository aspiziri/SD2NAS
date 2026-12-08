package catalog

import (
	"errors"
	"testing"
	"time"
)

func qfile(sha, rel, qpath string) QuarantineFile {
	return QuarantineFile{CheckID: "duplicates", Day: "2026-12-08", SHA256: sha, RelPath: rel, QPath: qpath,
		Size: 5, Mtime: 5000, At: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}
}

func putCopy(t *testing.T, d *DB, sha, rel string) {
	t.Helper()
	if err := d.PutArchiveCopy(t.Context(), ArchiveCopy{RelPath: rel, SHA256: sha, Size: 5, Mtime: 7000, CheckedAt: t0}); err != nil {
		t.Fatal(err)
	}
}

func TestRecordQuarantineOfACopy(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a/x.jpg", 0)
	putCopy(t, d, sha, "Archive/b/x.jpg")
	f := qfile(sha, "Archive/b/x.jpg", QuarantineRoot+"2026-12-08/b/x.jpg")
	f.KeptSHA256, f.KeptRelPath = sha, "Archive/a/x.jpg"
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f}); err != nil {
		t.Fatal(err)
	}
	if cc, err := d.ArchiveCopiesOf(ctx, sha); err != nil || len(cc) != 0 {
		t.Fatalf("copies = %+v, %v; want none", cc, err)
	}
	a, err := d.AssetBySHA(ctx, sha)
	if err != nil || a.State != StateArchived || a.RelPath != "Archive/a/x.jpg" {
		t.Fatalf("asset = %+v, %v", a, err)
	}
	files, err := d.QuarantineFiles(ctx)
	if err != nil || len(files) != 1 || files[0].KeptRelPath != "Archive/a/x.jpg" || files[0].AssetCulled || files[0].Kind != "image" {
		t.Fatalf("quarantine = %+v, %v", files, err)
	}
	if p, err := d.QuarantinePathOf(ctx, sha); err != nil || p != f.QPath {
		t.Fatalf("path = %q, %v", p, err)
	}
	n, b, err := d.QuarantineTotals(ctx)
	if err != nil || n != 1 || b != 5 {
		t.Fatalf("totals = %d, %d, %v", n, b, err)
	}

	// Restore: the path is an archive copy again.
	if err := d.RecordRestore(ctx, files[0].ID, 8000, t0); err != nil {
		t.Fatal(err)
	}
	cc, err := d.ArchiveCopiesOf(ctx, sha)
	if err != nil || len(cc) != 1 || cc[0].RelPath != "Archive/b/x.jpg" || cc[0].Mtime != 8000 {
		t.Fatalf("copies after restore = %+v, %v", cc, err)
	}
	if n, _, _ := d.QuarantineTotals(ctx); n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

func TestRecordQuarantineOfAPrimaryPath(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a/x.jpg", 0)
	putCopy(t, d, sha, "Archive/b/x.jpg")
	f := qfile(sha, "Archive/a/x.jpg", QuarantineRoot+"2026-12-08/a/x.jpg")
	stale := ArchiveCopy{RelPath: "Archive/c/x.jpg", SHA256: sha, Mtime: 7000}
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f, NewPrimary: &stale}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a new primary that isn't a copy: %v, want ErrNotFound", err)
	}
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f, NewPrimary: &ArchiveCopy{RelPath: "Archive/b/x.jpg", Mtime: 7000}}); err != nil {
		t.Fatal(err)
	}
	a, err := d.AssetBySHA(ctx, sha)
	if err != nil || a.State != StateArchived || a.RelPath != "Archive/b/x.jpg" || a.Mtime != 7000 {
		t.Fatalf("asset = %+v, %v", a, err)
	}
	if cc, _ := d.ArchiveCopiesOf(ctx, sha); len(cc) != 0 {
		t.Fatalf("copies = %+v; the new primary is no longer a copy", cc)
	}
	// The same path again: it is no longer the asset's.
	f.QPath += "-1"
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second record: %v, want ErrNotFound", err)
	}
}

func TestRecordQuarantineCulls(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a/x.jpg", 0)
	f := qfile(sha, "Archive/a/x.jpg", QuarantineRoot+"2026-12-08/a/x.jpg")
	f.CheckID = "broken"
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f, Cull: true}); err != nil {
		t.Fatal(err)
	}
	a, err := d.AssetBySHA(ctx, sha)
	if err != nil || a.State != StateCulled || a.RelPath != "" || a.Ignored() {
		t.Fatalf("asset = %+v, %v; want culled without a path", a, err)
	}
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f, Cull: true}); !errors.Is(err, ErrWrongState) {
		t.Fatalf("culling twice: %v, want ErrWrongState", err)
	}
	files, err := d.QuarantineFiles(ctx)
	if err != nil || len(files) != 1 || !files[0].AssetCulled {
		t.Fatalf("quarantine = %+v, %v", files, err)
	}
	if err := d.RecordRestore(ctx, files[0].ID, 9000, t0); err != nil {
		t.Fatal(err)
	}
	a, err = d.AssetBySHA(ctx, sha)
	if err != nil || a.State != StateArchived || a.RelPath != "Archive/a/x.jpg" || a.Mtime != 9000 {
		t.Fatalf("asset after restore = %+v, %v", a, err)
	}
	if err := d.RecordRestore(ctx, files[0].ID, 9000, t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("restoring twice: %v, want ErrNotFound", err)
	}
}

func TestRestoreOfForgottenContentDropsTheRow(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a/x.jpg", 0)
	f := qfile(sha, "Archive/a/x.jpg", QuarantineRoot+"2026-12-08/a/x.jpg")
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f, Cull: true}); err != nil {
		t.Fatal(err)
	}
	b, _ := hexToBlob(sha)
	for _, q := range []string{"DELETE FROM fingerprints WHERE sha256 = ?", "DELETE FROM assets WHERE sha256 = ?"} {
		if _, err := d.db.ExecContext(ctx, q, b); err != nil {
			t.Fatal(err)
		}
	}
	files, err := d.QuarantineFiles(ctx)
	if err != nil || len(files) != 1 || files[0].Kind != "" {
		t.Fatalf("quarantine = %+v, %v", files, err)
	}
	if err := d.RecordRestore(ctx, files[0].ID, 9000, t0); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := d.QuarantineTotals(ctx); n != 0 {
		t.Fatalf("%d rows left", n)
	}
	if err := d.DropQuarantine(ctx, files[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("drop of a gone row: %v", err)
	}
}
