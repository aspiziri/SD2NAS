package catalog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// damagedFile is the damage of the file archivedAt(n) or putCopy put at rel.
func damagedFile(sha, rel string, size, mtime int64) ArchiveDamage {
	return ArchiveDamage{RelPath: rel, SHA256: sha, FoundSHA256: hexN(200), Size: size, Mtime: mtime}
}

func recordDamage(t *testing.T, d *DB, x ArchiveDamage, at time.Time) {
	t.Helper()
	if err := d.RecordDamage(t.Context(), x, at); err != nil {
		t.Fatal(err)
	}
}

// liveAt returns the paths with live damage, in order.
func liveAt(t *testing.T, d *DB) []string {
	t.Helper()
	xs, err := d.ArchiveDamages(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, x := range xs {
		if x.Live {
			out = append(out, x.RelPath)
		}
	}
	return out
}

func wantLive(t *testing.T, d *DB, when string, want ...string) {
	t.Helper()
	if got := liveAt(t, d); len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("%s: live damage at %v, want %v", when, got, want)
	}
}

func TestMigrateV12ToV13(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sd2nas.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := append([]string{}, migrations[:12]...)
	stmts = append(stmts, "PRAGMA user_version = 12",
		`INSERT INTO assets (sha256, size, kind, state, rel_path, mtime, updated_at, checked_at)
		 VALUES (x'`+hexN(1)+`', 5, 'image', 'archived', 'Archive/a.jpg', 7000, '2026-01-01T12:00:00.000Z', '2026-01-01T12:00:00.000Z')`,
		`INSERT INTO archive_copies (rel_path, sha256, size, mtime, checked_at)
		 VALUES ('Archive/b.jpg', x'`+hexN(1)+`', 5, 8000, '2026-01-02T12:00:00.000Z')`)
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
	fs, err := d.ArchiveFiles(t.Context())
	if err != nil || len(fs) != 2 {
		t.Fatalf("files: %+v, %v", fs, err)
	}
	// checked_at was stamped at indexing, so it is no proof that a file was read again.
	for i, want := range []string{"Archive/a.jpg", "Archive/b.jpg"} {
		if f := fs[i]; f.RelPath != want || f.Primary != (i == 0) || f.Damaged || f.CheckedAt.IsZero() || !f.VerifiedAt.IsZero() {
			t.Errorf("file %d: %+v; want %s, not verified yet", i, f, want)
		}
	}
	if files, checked, err := d.ArchiveCoverage(t.Context()); files != 2 || checked != 0 || err != nil {
		t.Errorf("coverage %d of %d, %v; want 0 of 2", checked, files, err)
	}
	if err := d.MarkVerified(t.Context(), "Archive/b.jpg", hexN(1), 5, 8000, t0); err != nil {
		t.Fatal(err)
	}
	if _, checked, _ := d.ArchiveCoverage(t.Context()); checked != 1 {
		t.Errorf("checked %d after one read, want 1", checked)
	}
}

func TestRecordDamage(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a.jpg", 0)
	x := damagedFile(sha, "Archive/a.jpg", 5, 5000)
	recordDamage(t, d, x, t0)
	// Found again, and then unreadable: the day it was first found stays.
	x.FoundSHA256 = ""
	recordDamage(t, d, x, t0.Add(time.Hour))
	xs, err := d.ArchiveDamagesOf(ctx, sha)
	if err != nil || len(xs) != 1 || !xs[0].Live || xs[0].FoundSHA256 != "" || !xs[0].FoundAt.Equal(t0) || !xs[0].CheckedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("damage: %+v, %v", xs, err)
	}
	if fs, err := d.ArchiveFilesOf(ctx, sha); err != nil || len(fs) != 1 || !fs[0].Damaged || !fs[0].CheckedAt.Equal(t0.Add(time.Hour)) || !fs[0].VerifiedAt.IsZero() {
		t.Errorf("file: %+v, %v", fs, err)
	}
	if a, err := d.AssetBySHA(ctx, sha); err != nil || a.State != StateArchived || a.RelPath != "Archive/a.jpg" {
		t.Errorf("the asset changed: %+v, %v", a, err)
	}

	for name, bad := range map[string]ArchiveDamage{
		"another size":    damagedFile(sha, "Archive/a.jpg", 6, 5000),
		"another time":    damagedFile(sha, "Archive/a.jpg", 5, 5001),
		"another content": damagedFile(hexN(9), "Archive/a.jpg", 5, 5000),
		"another path":    damagedFile(sha, "Archive/b.jpg", 5, 5000),
	} {
		if err := d.RecordDamage(ctx, bad, t0); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}
	x.FoundSHA256 = sha
	if err := d.RecordDamage(ctx, x, t0); err == nil {
		t.Error("damage that reads as the expected content was recorded")
	}

	// Reading another file than the one catalogued settles nothing; reading this one does.
	if err := d.MarkVerified(ctx, "Archive/a.jpg", sha, 5, 5001, t0); err != nil {
		t.Fatal(err)
	}
	wantLive(t, d, "after another file was read", "Archive/a.jpg")
	if err := d.MarkVerified(ctx, "Archive/a.jpg", sha, 5, 5000, t0); err != nil {
		t.Fatal(err)
	}
	wantLive(t, d, "after it matched")
}

// Damage counts only while the catalog lists the file as it was.
func TestDamageStaysLive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(ctx context.Context, d *DB, sha string) error
		live   bool
	}{
		{"nothing", func(context.Context, *DB, string) error { return nil }, true},
		{"touched", func(ctx context.Context, d *DB, sha string) error {
			return d.SetArchivePath(ctx, sha, "Archive/a.jpg", 5001, t0)
		}, false},
		{"moved without its damage", func(ctx context.Context, d *DB, sha string) error {
			return d.SetArchivePath(ctx, sha, "Archive/b.jpg", 5000, t0)
		}, false},
		{"moved with its damage", func(ctx context.Context, d *DB, sha string) error {
			return errors.Join(d.SetArchivePath(ctx, sha, "Archive/b.jpg", 5000, t0), d.MoveDamage(ctx, "Archive/a.jpg", "Archive/b.jpg"))
		}, true},
		{"missing", func(ctx context.Context, d *DB, sha string) error {
			return d.MarkMissing(ctx, sha, t0)
		}, false},
		{"other content", func(ctx context.Context, d *DB, _ string) error { return d.ClearDamage(ctx, "Archive/a.jpg") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTest(t)
			sha := archivedAt(t, d, 5, "Archive/a.jpg", 0)
			recordDamage(t, d, damagedFile(sha, "Archive/a.jpg", 5, 5000), t0)
			if err := tc.change(t.Context(), d, sha); err != nil {
				t.Fatal(err)
			}
			if got := len(liveAt(t, d)) == 1; got != tc.live {
				t.Errorf("live = %v, want %v", got, tc.live)
			}
		})
	}
}

// A folder rename takes the damage with it, over a stale row left at the new name.
func TestMovePathsCarriesDamage(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	old := archivedAt(t, d, 6, "Archive/New/a.jpg", 0)
	recordDamage(t, d, damagedFile(old, "Archive/New/a.jpg", 6, 6000), t0)
	if err := d.SetArchivePath(ctx, old, "Archive/Other/a.jpg", 6000, t0); err != nil {
		t.Fatal(err)
	}
	sha := archivedAt(t, d, 5, "Archive/Old/a.jpg", 0)
	putCopy(t, d, sha, "Archive/Old/Copy/a.jpg")
	recordDamage(t, d, damagedFile(sha, "Archive/Old/a.jpg", 5, 5000), t0)
	cs, err := d.ArchiveCopiesOf(ctx, sha)
	if err != nil || len(cs) != 1 {
		t.Fatalf("copies: %+v, %v", cs, err)
	}
	recordDamage(t, d, damagedFile(sha, cs[0].RelPath, cs[0].Size, cs[0].Mtime), t0)
	if err := d.tx(ctx, func(tx *sql.Tx) error {
		return movePaths(ctx, tx, "Archive/Old", "Archive/New", true, nil, 0)
	}); err != nil {
		t.Fatal(err)
	}
	wantLive(t, d, "after the rename", "Archive/New/Copy/a.jpg", "Archive/New/a.jpg")
	if xs, err := d.ArchiveDamagesOf(ctx, sha); err != nil || len(xs) != 2 {
		t.Errorf("damage: %+v, %v", xs, err)
	}
}

// The card holding the original of a damaged file isn't safe to format until
// the archive is known to have a healthy copy again.
func TestDamageBlocksSafeToFormat(t *testing.T) {
	type env struct {
		d    *DB
		sha  string
		copy ArchiveCopy
	}
	later := t0.Add(time.Hour)
	for _, tc := range []struct {
		name    string
		do      func(ctx context.Context, e env) error
		blocked []string
	}{
		{"a copy nobody read since", func(context.Context, env) error { return nil }, []string{"Archive/a.jpg"}},
		{"a copy read before the damage", func(ctx context.Context, e env) error {
			return e.d.MarkVerified(ctx, e.copy.RelPath, e.sha, e.copy.Size, e.copy.Mtime, t0.Add(-time.Hour))
		}, []string{"Archive/a.jpg"}},
		{"a copy that matched since", func(ctx context.Context, e env) error {
			return e.d.MarkVerified(ctx, e.copy.RelPath, e.sha, e.copy.Size, e.copy.Mtime, later)
		}, nil},
		{"a copy that is damaged too", func(ctx context.Context, e env) error {
			return e.d.RecordDamage(ctx, damagedFile(e.sha, e.copy.RelPath, e.copy.Size, e.copy.Mtime), later)
		}, []string{"Archive/a.jpg", "Archive/b/x.jpg"}},
		{"a copy that matched since, then went bad", func(ctx context.Context, e env) error {
			return errors.Join(e.d.MarkVerified(ctx, e.copy.RelPath, e.sha, e.copy.Size, e.copy.Mtime, t0.Add(time.Minute)),
				e.d.RecordDamage(ctx, damagedFile(e.sha, e.copy.RelPath, e.copy.Size, e.copy.Mtime), later))
		}, []string{"Archive/a.jpg", "Archive/b/x.jpg"}},
		{"a healthy copy moved to quarantine", func(ctx context.Context, e env) error {
			f := qfile(e.sha, e.copy.RelPath, QuarantineRoot+"2026-12-08/b/x.jpg")
			f.KeptSHA256, f.KeptRelPath = e.sha, "Archive/a.jpg"
			if err := e.d.RecordQuarantine(ctx, QuarantineMove{File: f}); err != nil {
				return err
			}
			qs, err := e.d.QuarantinedCopiesOf(ctx, e.sha)
			if err != nil || len(qs) != 1 {
				return errors.Join(err, errors.New("not in quarantine"))
			}
			return e.d.MarkQuarantineRead(ctx, qs[0].ID, true, later)
		}, []string{"Archive/a.jpg"}},
		{"dismissed", func(ctx context.Context, e env) error {
			if err := e.d.ReplaceFindings(ctx, "silent_damage", []FindingInput{{Key: "k", Data: "{}"}}, t0, t0); err != nil {
				return err
			}
			fs, _, err := e.d.Findings(ctx, "silent_damage", FindingOpen, 1)
			if err != nil {
				return err
			}
			_, err = e.d.SetFindingState(ctx, "silent_damage", []int64{fs[0].ID}, []string{FindingOpen}, FindingDismissed, later)
			return err
		}, []string{"Archive/a.jpg"}},
		{"restored", func(ctx context.Context, e env) error {
			return e.d.MarkVerified(ctx, "Archive/a.jpg", e.sha, 5, 5000, later)
		}, nil},
		{"accepted as changed", func(ctx context.Context, e env) error {
			return errors.Join(e.d.DeleteArchiveCopy(ctx, e.copy.RelPath),
				e.d.RecordArchiveChange(ctx, ArchiveEntry{SHA256: e.sha, RelPath: "Archive/a.jpg", Size: 5, Mtime: 5000, State: StateArchived}, hexN(200), "", 5, 6000, later),
				e.d.ClearDamage(ctx, "Archive/a.jpg"))
		}, nil},
		{"the damaged file deleted", func(ctx context.Context, e env) error {
			return errors.Join(e.d.DeleteArchiveCopy(ctx, e.copy.RelPath), e.d.MarkMissing(ctx, e.sha, later))
		}, []string{"Archive/a.jpg"}},
		{"deleted, then archived again elsewhere", func(ctx context.Context, e env) error {
			return errors.Join(e.d.MarkMissing(ctx, e.sha, later), e.d.SetArchivePath(ctx, e.sha, "Archive/c.jpg", 5000, later))
		}, nil},
		{"deleted, and the missing file ignored", func(ctx context.Context, e env) error {
			return errors.Join(e.d.MarkMissing(ctx, e.sha, later), e.d.IgnoreMissing(ctx, e.sha))
		}, nil},
		{"deleted, ignored, and the ignore undone", func(ctx context.Context, e env) error {
			return errors.Join(e.d.MarkMissing(ctx, e.sha, later), e.d.IgnoreMissing(ctx, e.sha), e.d.UnignoreMissing(ctx, e.sha))
		}, []string{"Archive/a.jpg"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTest(t)
			ctx := t.Context()
			in, err := d.CreateIngest(ctx, "/cards/A", "A", "", t0)
			if err != nil {
				t.Fatal(err)
			}
			sha := archivedAt(t, d, 5, "Archive/a.jpg", in.ID)
			putCopy(t, d, sha, "Archive/b/x.jpg")
			if err := d.FinishIngest(ctx, Ingest{ID: in.ID, Status: StatusDone, FinishedAt: t0, SafeToFormat: true}); err != nil {
				t.Fatal(err)
			}
			if got, err := d.Ingest(ctx, in.ID); err != nil || !got.SafeToFormat || got.Damaged != nil {
				t.Fatalf("before the damage: %+v, %v", got, err)
			}
			recordDamage(t, d, damagedFile(sha, "Archive/a.jpg", 5, 5000), t0)
			cs, err := d.ArchiveCopiesOf(ctx, sha)
			if err != nil || len(cs) != 1 {
				t.Fatalf("copies: %+v, %v", cs, err)
			}
			if err := tc.do(ctx, env{d, sha, cs[0]}); err != nil {
				t.Fatal(err)
			}
			one, err := d.Ingest(ctx, in.ID)
			if err != nil {
				t.Fatal(err)
			}
			all, err := d.Ingests(ctx, 0, 0)
			if err != nil || len(all) != 1 {
				t.Fatalf("ingests: %+v, %v", all, err)
			}
			for from, got := range map[string]Ingest{"Ingest": one, "Ingests": all[0]} {
				if gone := len(liveAt(t, d)) == 0 && tc.blocked != nil; (got.DamagedMissing == 1) != gone {
					t.Errorf("%s: %d of the damaged files missing; want missing %v", from, got.DamagedMissing, gone)
				}
				if got.Gone != 0 {
					t.Errorf("%s: %d files gone; want a damaged one counted once", from, got.Gone)
				}
				if !reflect.DeepEqual(got.Damaged, tc.blocked) || got.SafeToFormat != (tc.blocked == nil) {
					t.Errorf("%s: damaged %v, safe %v; want %v", from, got.Damaged, got.SafeToFormat, tc.blocked)
				}
			}
		})
	}
}

// The card holding a file that went missing from the archive after its import
// isn't safe to format until the file is back, or the owner ignores it.
func TestGoneFileBlocksSafeToFormat(t *testing.T) {
	later := t0.Add(time.Hour)
	for _, tc := range []struct {
		name    string
		outcome Outcome
		do      func(ctx context.Context, d *DB, sha string) error
		gone    int
	}{
		{"still there", OutcomeNew, func(context.Context, *DB, string) error { return nil }, 0},
		{"gone", OutcomeNew, func(ctx context.Context, d *DB, sha string) error { return d.MarkMissing(ctx, sha, later) }, 1},
		{"gone, known when it was imported", OutcomeInArchive, func(ctx context.Context, d *DB, sha string) error { return d.MarkMissing(ctx, sha, later) }, 1},
		{"it was missing at the import", OutcomeMissing, func(ctx context.Context, d *DB, sha string) error { return d.MarkMissing(ctx, sha, later) }, 0},
		{"gone and ignored", OutcomeNew, func(ctx context.Context, d *DB, sha string) error {
			return errors.Join(d.MarkMissing(ctx, sha, later), d.IgnoreMissing(ctx, sha))
		}, 0},
		{"the ignore undone", OutcomeNew, func(ctx context.Context, d *DB, sha string) error {
			return errors.Join(d.MarkMissing(ctx, sha, later), d.IgnoreMissing(ctx, sha), d.UnignoreMissing(ctx, sha))
		}, 1},
		{"back in the archive", OutcomeNew, func(ctx context.Context, d *DB, sha string) error {
			return errors.Join(d.MarkMissing(ctx, sha, later), d.SetArchivePath(ctx, sha, "Archive/c.jpg", 5000, later))
		}, 0},
		{"back in Staging", OutcomeNew, func(ctx context.Context, d *DB, sha string) error {
			return errors.Join(d.MarkMissing(ctx, sha, later), d.RestageAsset(ctx, sha, "Staging/2025/c.jpg", 5000, later))
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTest(t)
			ctx := t.Context()
			var ids []int64
			for range 2 { // the second card holds something else
				in, err := d.CreateIngest(ctx, "/cards/A", "A", "", t0)
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, in.ID)
			}
			sha, other := archivedAt(t, d, 5, "Archive/a.jpg", 0), archivedAt(t, d, 6, "Archive/other.jpg", 0)
			// Twice on the card: still one file.
			if err := errors.Join(d.AddIngestFiles(ctx, ids[0], []IngestFile{{CardPath: "1.JPG", Size: 5, SHA256: sha, Outcome: tc.outcome},
				{CardPath: "2.JPG", Size: 5, SHA256: sha, Outcome: tc.outcome}}),
				d.AddIngestFiles(ctx, ids[1], []IngestFile{{CardPath: "1.JPG", Size: 5, SHA256: other, Outcome: OutcomeNew}})); err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				if err := d.FinishIngest(ctx, Ingest{ID: id, Status: StatusDone, FinishedAt: t0, SafeToFormat: true}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tc.do(ctx, d, sha); err != nil {
				t.Fatal(err)
			}
			one, err := d.Ingest(ctx, ids[0])
			if err != nil {
				t.Fatal(err)
			}
			all, err := d.Ingests(ctx, 0, 0) // newest first
			if err != nil || len(all) != 2 {
				t.Fatalf("ingests: %+v, %v", all, err)
			}
			for from, got := range map[string]Ingest{"Ingest": one, "Ingests": all[1]} {
				if got.Gone != tc.gone || got.SafeToFormat != (tc.gone == 0) || got.Damaged != nil {
					t.Errorf("%s: gone %d, safe %v, damaged %v; want %d", from, got.Gone, got.SafeToFormat, got.Damaged, tc.gone)
				}
			}
			if all[0].Gone != 0 || !all[0].SafeToFormat {
				t.Errorf("the other card: %+v; want it safe", all[0])
			}
		})
	}
}

// Damage to a file that went missing is kept with its content, whatever is
// done with a quarantined file from the same path.
func TestDropQuarantineKeepsMissingDamage(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a/x.jpg", 0)
	putCopy(t, d, sha, "Archive/b/x.jpg")
	f := qfile(sha, "Archive/a/x.jpg", QuarantineRoot+"2026-12-08/a/x.jpg")
	f.KeptSHA256, f.KeptRelPath = sha, "Archive/b/x.jpg"
	cs, _ := d.ArchiveCopiesOf(ctx, sha)
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f, NewPrimary: &cs[0]}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetArchivePath(ctx, sha, "Archive/a/x.jpg", 5000, t0); err != nil { // moved by hand to where the other one was
		t.Fatal(err)
	}
	recordDamage(t, d, damagedFile(sha, "Archive/a/x.jpg", 5, 5000), t0)
	if err := d.MarkMissing(ctx, sha, t0); err != nil {
		t.Fatal(err)
	}
	qs, err := d.QuarantinedCopiesOf(ctx, sha)
	if err != nil || len(qs) != 1 {
		t.Fatalf("quarantined: %+v, %v", qs, err)
	}
	if err := d.DropQuarantine(ctx, qs[0].ID); err != nil {
		t.Fatal(err)
	}
	if xs, err := d.ArchiveDamagesOf(ctx, sha); err != nil || len(xs) != 1 || !xs[0].Missing || xs[0].Live {
		t.Errorf("damage: %+v, %v; want it kept, missing", xs, err)
	}
}

// Content still in staging is safe there: only its archive copy is damaged.
func TestStagedContentIsntBlocked(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	in, err := d.CreateIngest(ctx, "/cards/A", "A", "", t0)
	if err != nil {
		t.Fatal(err)
	}
	sha := hexN(5)
	if err := d.InsertAsset(ctx, Asset{SHA256: sha, Size: 5, Kind: "image", State: StateStaged, RelPath: "Staging/x.jpg",
		Mtime: 5000, FirstIngest: in.ID, UpdatedAt: t0}, ""); err != nil {
		t.Fatal(err)
	}
	if err := d.AddIngestFiles(ctx, in.ID, []IngestFile{{CardPath: "DCIM/x.JPG", Size: 5, SHA256: sha, Outcome: OutcomeNew}}); err != nil {
		t.Fatal(err)
	}
	if err := d.FinishIngest(ctx, Ingest{ID: in.ID, Status: StatusDone, FinishedAt: t0, SafeToFormat: true}); err != nil {
		t.Fatal(err)
	}
	putCopy(t, d, sha, "Archive/a/x.jpg")
	if m, err := d.ArchivedCopiesUnder(ctx, "Staging/"); err != nil || m[sha] != "Archive/a/x.jpg" {
		t.Fatalf("archived copies: %v, %v", m, err)
	}
	cs, _ := d.ArchiveCopiesOf(ctx, sha)
	recordDamage(t, d, damagedFile(sha, "Archive/a/x.jpg", cs[0].Size, cs[0].Mtime), t0)
	if got, err := d.Ingest(ctx, in.ID); err != nil || !got.SafeToFormat || got.Damaged != nil {
		t.Errorf("import: %+v, %v; the staged file is still good", got, err)
	}
	// Staging must not call the file a duplicate of a damaged one.
	if m, err := d.ArchivedCopiesUnder(ctx, "Staging/"); err != nil || len(m) != 0 {
		t.Errorf("archived copies: %v, %v; the only one is damaged", m, err)
	}
}

func TestDropQuarantineDropsItsDamage(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a/x.jpg", 0)
	putCopy(t, d, sha, "Archive/b/x.jpg")
	recordDamage(t, d, damagedFile(sha, "Archive/a/x.jpg", 5, 5000), t0)
	cs, _ := d.ArchiveCopiesOf(ctx, sha)
	recordDamage(t, d, damagedFile(sha, "Archive/b/x.jpg", cs[0].Size, cs[0].Mtime), t0)
	f := qfile(sha, "Archive/b/x.jpg", QuarantineRoot+"2026-12-08/b/x.jpg")
	f.KeptSHA256, f.KeptRelPath = sha, "Archive/a/x.jpg"
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f}); err != nil {
		t.Fatal(err)
	}
	wantLive(t, d, "in quarantine", "Archive/a/x.jpg")
	qs, err := d.QuarantinedCopiesOf(ctx, sha)
	if err != nil || len(qs) != 1 {
		t.Fatalf("quarantined: %+v, %v", qs, err)
	}
	if err := d.DropQuarantine(ctx, qs[0].ID); err != nil {
		t.Fatal(err)
	}
	if xs, err := d.ArchiveDamages(ctx); err != nil || len(xs) != 1 || xs[0].RelPath != "Archive/a/x.jpg" {
		t.Errorf("damage after the purge: %+v, %v; want only the archive's", xs, err)
	}
	if err := d.DropQuarantine(ctx, qs[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("dropped twice: %v, want ErrNotFound", err)
	}
}

// The copy that becomes the asset's file brings its own verified time, not the damaged file's.
func TestNewPrimaryTakesTheCopysVerifiedTime(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a/x.jpg", 0)
	putCopy(t, d, sha, "Archive/b/x.jpg")
	if err := d.MarkVerified(ctx, "Archive/a/x.jpg", sha, 5, 5000, t0); err != nil {
		t.Fatal(err)
	}
	cs, _ := d.ArchiveCopiesOf(ctx, sha)
	f := qfile(sha, "Archive/a/x.jpg", QuarantineRoot+"2026-12-08/a/x.jpg")
	f.KeptSHA256, f.KeptRelPath = sha, "Archive/b/x.jpg"
	if err := d.RecordQuarantine(ctx, QuarantineMove{File: f, NewPrimary: &cs[0]}); err != nil {
		t.Fatal(err)
	}
	fs, err := d.ArchiveFilesOf(ctx, sha)
	if err != nil || len(fs) != 1 || fs[0].RelPath != "Archive/b/x.jpg" || !fs[0].VerifiedAt.IsZero() {
		t.Errorf("files: %+v, %v; the copy was never read again", fs, err)
	}
}
