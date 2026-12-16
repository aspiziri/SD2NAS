package catalog

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Schema 9 rebuilds check_findings for the fixed state: every finding,
// its id and its state stay, and the AUTOINCREMENT counter goes on.
func TestMigrateV8ToV9(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sd2nas.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := append([]string{}, migrations[:8]...)
	stmts = append(stmts, "PRAGMA user_version = 8",
		`INSERT INTO check_findings (id, check_id, key, state, possible, folder, data, found_at, updated_at)
		 VALUES (41, 'folder_dates', 'Archive/2015-06-21 - Lake', 'dismissed', 0, 'Archive/2015-06-21 - Lake', '{}', '2026-01-01T12:00:00.000Z', '2026-01-01T12:00:00.000Z')`)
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
	defer d.Close()
	ctx := t.Context()
	ff, err := d.FindingsByID(ctx, "folder_dates", []int64{41})
	if err != nil || ff[41].State != FindingDismissed || ff[41].Key != "Archive/2015-06-21 - Lake" {
		t.Fatalf("migrated finding: %+v, %v", ff, err)
	}
	if n, err := d.SetFindingState(ctx, "folder_dates", []int64{41}, []string{FindingDismissed}, FindingFixed, t0); err != nil || n != 1 {
		t.Fatalf("fixed: %d, %v", n, err)
	}
	if err := d.ReplaceFindings(ctx, "folder_dates", []FindingInput{{Key: "Archive/new", Data: "{}"}}, t0, t0); err != nil {
		t.Fatal(err)
	}
	ff2, _, err := d.Findings(ctx, "folder_dates", FindingOpen, 10)
	if err != nil || len(ff2) != 1 || ff2[0].ID <= 41 {
		t.Fatalf("a new finding after the rebuild: %+v, %v; want an id after 41", ff2, err)
	}
}

// A fixed finding is history: a run that no longer finds it keeps it, and
// one that finds its key again leaves it fixed with its data.
func TestReplaceFindingsKeepsFixed(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "a", Data: `{"v":1}`}, {Key: "b", Data: `{"v":1}`}}, t0, t0); err != nil {
		t.Fatal(err)
	}
	ff, _, err := d.Findings(ctx, "c", FindingOpen, 10)
	if err != nil || len(ff) != 2 {
		t.Fatal(ff, err)
	}
	if _, err := d.SetFindingState(ctx, "c", []int64{ff[0].ID, ff[1].ID}, []string{FindingOpen}, FindingFixed, t0); err != nil {
		t.Fatal(err)
	}
	t1 := t0.Add(time.Hour)
	if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "b", Data: `{"v":2}`}}, t1, t1); err != nil {
		t.Fatal(err)
	}
	fixed, _, err := d.Findings(ctx, "c", FindingFixed, 10)
	if err != nil || len(fixed) != 2 || fixed[1].Data != `{"v":1}` {
		t.Fatalf("fixed findings after a run: %+v, %v; want both, b's data unchanged", fixed, err)
	}
	counts, err := d.FindingCounts(ctx)
	if err != nil || counts["c"].Fixed != 2 || counts["c"].Open != 0 {
		t.Fatalf("counts: %+v, %v", counts, err)
	}
}

func addAsset(t *testing.T, d *DB, sha, rel string, state AssetState) {
	t.Helper()
	a := Asset{SHA256: sha, Size: 5, Kind: "image", State: state, RelPath: rel, Mtime: 7000, UpdatedAt: t0}
	if err := d.InsertAsset(t.Context(), a, ""); err != nil {
		t.Fatal(err)
	}
}

func TestMoveStepPaths(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	addAsset(t, d, hexN(1), "Archive/Lake/a.jpg", StateArchived)
	addAsset(t, d, hexN(2), "Archive/Lake/Capture/b.jpg", StateMissing)
	addAsset(t, d, hexN(3), "Archive/Lakeside/c.jpg", StateArchived) // only starts the same
	addAsset(t, d, hexN(4), "Archive/Other/d.jpg", StateArchived)
	if err := d.PutArchiveCopy(ctx, ArchiveCopy{RelPath: "Archive/Lake/d.jpg", SHA256: hexN(4), Size: 5, Mtime: 7000, CheckedAt: t0}); err != nil {
		t.Fatal(err)
	}
	id, err := d.AddChangeset(ctx, Changeset{Action: "x", CheckID: "c", Title: "t", CreatedAt: t0,
		Steps: []ChangeStep{{Op: OpRename, Dir: true, From: "Archive/Lake", To: "Archive/Lake 2"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetStepState(ctx, id, 1, StepPlanned, StepPending, ""); err != nil {
		t.Fatal(err)
	}
	rewrite := func(f Finding, from, to string, dir bool) (Finding, bool, error) {
		out := strings.ReplaceAll(f.Data, `"`+from+"/", `"`+to+"/")
		changed := out != f.Data
		f.Data = out
		return f, changed, nil
	}
	if err := d.ReplaceFindings(ctx, "dup", []FindingInput{
		{Key: "one", Data: `{"members":[{"rel_path":"Archive/Lake/d.jpg"}]}`},
		{Key: "two", Data: `{"members":[{"rel_path":"Archive/Lakeside/c.jpg"}]}`},
	}, t0, t0); err != nil {
		t.Fatal(err)
	}
	if err := d.MoveStepPaths(ctx, id, 1, "Archive/Lake", "Archive/Lake 2", true, StepPending, StepDone, rewrite, 0); err != nil {
		t.Fatal(err)
	}
	for sha, want := range map[string]string{hexN(1): "Archive/Lake 2/a.jpg", hexN(2): "Archive/Lake 2/Capture/b.jpg", hexN(3): "Archive/Lakeside/c.jpg"} {
		a, err := d.AssetBySHA(ctx, sha)
		if err != nil || a.RelPath != want || !a.UpdatedAt.Equal(t0) {
			t.Errorf("asset %s: %s (updated %v), %v; want %s, updated_at kept", sha[:4], a.RelPath, a.UpdatedAt, err, want)
		}
	}
	if cs, err := d.ArchiveCopiesOf(ctx, hexN(4)); err != nil || len(cs) != 1 || cs[0].RelPath != "Archive/Lake 2/d.jpg" {
		t.Errorf("copies: %+v, %v", cs, err)
	}
	dup, _, err := d.Findings(ctx, "dup", FindingOpen, 10)
	if err != nil || len(dup) != 2 || dup[0].Data != `{"members":[{"rel_path":"Archive/Lake 2/d.jpg"}]}` ||
		dup[1].Data != `{"members":[{"rel_path":"Archive/Lakeside/c.jpg"}]}` {
		t.Errorf("findings: %+v, %v", dup, err)
	}
	cs, err := d.Changeset(ctx, id)
	if err != nil || cs.Steps[0].State != StepDone {
		t.Errorf("step: %+v, %v", cs, err)
	}
	// Never into what the catalog already lists.
	addAsset(t, d, hexN(5), "Archive/Taken/e.jpg", StateMissing)
	if err := d.SetStepState(ctx, id, 1, StepDone, StepUndoing, ""); err != nil {
		t.Fatal(err)
	}
	err = d.MoveStepPaths(ctx, id, 1, "Archive/Lake 2", "Archive/Taken", true, StepUndoing, StepUndone, rewrite, 0)
	if !errors.Is(err, ErrPathTaken) {
		t.Fatalf("onto catalogued paths: %v, want ErrPathTaken", err)
	}
	if a, _ := d.AssetBySHA(ctx, hexN(1)); a.RelPath != "Archive/Lake 2/a.jpg" {
		t.Errorf("a refused move changed the catalog: %s", a.RelPath)
	}
	if cs, _ := d.Changeset(ctx, id); cs.Steps[0].State != StepUndoing {
		t.Errorf("a refused move changed the step: %s", cs.Steps[0].State)
	}
}

func TestFinishChangesetFixesAndReopens(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "k", Data: "{}"}}, t0, t0); err != nil {
		t.Fatal(err)
	}
	ff, _, _ := d.Findings(ctx, "c", FindingOpen, 1)
	id, err := d.AddChangeset(ctx, Changeset{Action: "x", CheckID: "c", FindingID: ff[0].ID, FindingKey: "k", Title: "t", CreatedAt: t0,
		Steps: []ChangeStep{{Op: OpRename, From: "Archive/a.jpg", To: "Archive/b.jpg"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.FinishChangeset(ctx, id, ChangePlanned, ChangeApplied, t0); err != nil {
		t.Fatal(err)
	}
	got, _ := d.FindingsByID(ctx, "c", []int64{ff[0].ID})
	if got[ff[0].ID].State != FindingFixed {
		t.Fatalf("finding after applied: %s", got[ff[0].ID].State)
	}
	byFinding, err := d.ChangesetsOfFindings(ctx, []int64{ff[0].ID})
	if err != nil || byFinding[ff[0].ID].ID != id || byFinding[ff[0].ID].AppliedAt.IsZero() {
		t.Fatalf("changeset of the finding: %+v, %v", byFinding, err)
	}
	if err := d.FinishChangeset(ctx, id, ChangePlanned, ChangeReverted, t0); !errors.Is(err, ErrWrongState) {
		t.Errorf("from the wrong state: %v", err)
	}
	if err := d.FinishChangeset(ctx, id, ChangeApplied, ChangeReverted, t0); err != nil {
		t.Fatal(err)
	}
	got, _ = d.FindingsByID(ctx, "c", []int64{ff[0].ID})
	if got[ff[0].ID].State != FindingOpen {
		t.Fatalf("finding after reverted: %s", got[ff[0].ID].State)
	}
}
