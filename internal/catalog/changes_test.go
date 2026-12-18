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

// fix marks finding key of check c fixed the way an applied changeset does,
// and returns the changeset's id.
// Schema 10 rebuilds changeset_steps for the redoing state and the group
// column: every step stays, in group 0, and redoing is a state a step can have.
func TestMigrateV9ToV10(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sd2nas.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := append([]string{}, migrations[:9]...)
	stmts = append(stmts, "PRAGMA user_version = 9",
		`INSERT INTO changesets (id, action, check_id, title, state, created_at) VALUES (3, 'rename_folder', 'folder_dates', 't', 'applied', '2026-01-01T12:00:00.000Z')`,
		`INSERT INTO changeset_steps (changeset_id, seq, op, dir, from_path, to_path, sha256, size, files, state, reason)
		 VALUES (3, 1, 'rename', 1, 'Archive/a', 'Archive/b', 'abc', 5, 2, 'done', 'r')`)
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
	ctx := t.Context()
	cs, err := d.Changeset(ctx, 3)
	if err != nil || len(cs.Steps) != 1 {
		t.Fatalf("changeset after the migration: %+v, %v", cs, err)
	}
	if s := cs.Steps[0]; !s.Dir || s.From != "Archive/a" || s.SHA256 != "abc" || s.Files != 2 || s.Group != 0 || s.State != StepDone || s.Reason != "r" {
		t.Errorf("step: %+v", s)
	}
	if err := d.SetStepState(ctx, 3, 1, StepDone, StepRedoing, ""); err != nil {
		t.Errorf("redoing: %v", err)
	}
}

// fix applies a changeset to finding key of check c: a folder rename, or
// with files a file rename.
func fix(t *testing.T, d *DB, c, key string, files ...bool) int64 {
	t.Helper()
	step := ChangeStep{Op: OpRename, Dir: true, From: "Archive/a", To: "Archive/b"}
	if len(files) > 0 && files[0] {
		step = ChangeStep{Op: OpRename, From: "Archive/a/IMG_0001.HEIC", To: "Archive/a/2024-11-14 01.04.22.HEIC", Group: 1}
	}
	ctx := t.Context()
	ff, _, err := d.Findings(ctx, c, FindingOpen, 100)
	if err != nil {
		t.Fatal(err)
	}
	var fid int64
	for _, f := range ff {
		if f.Key == key {
			fid = f.ID
		}
	}
	id, err := d.AddChangeset(ctx, Changeset{Action: "x", CheckID: c, FindingID: fid, FindingKey: key, Title: "t", CreatedAt: t0,
		Steps: []ChangeStep{step}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetChangesetState(ctx, id, ChangePlanned, ChangeApplying); err != nil {
		t.Fatal(err)
	}
	if err := d.FinishChangeset(ctx, id, ChangeApplying, ChangeApplied, t0); err != nil {
		t.Fatal(err)
	}
	return id
}

// A fixed finding is history, off its live key: a run that no longer finds
// it keeps it, and one that finds the same key again opens a new finding
// beside it (the problem came back).
func TestReplaceFindingsKeepsFixed(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "a", Data: `{"v":1}`}, {Key: "b", Data: `{"v":1}`}}, t0, t0); err != nil {
		t.Fatal(err)
	}
	fix(t, d, "c", "a")
	csB := fix(t, d, "c", "b")
	t1 := t0.Add(time.Hour)
	if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "b", Data: `{"v":2}`}}, t1, t1); err != nil {
		t.Fatal(err)
	}
	fixed, _, err := d.Findings(ctx, "c", FindingFixed, 10)
	if err != nil || len(fixed) != 2 || fixed[1].Data != `{"v":1}` || fixed[1].Key != FixedKey("b", csB) {
		t.Fatalf("fixed findings after a run: %+v, %v; want both kept, b's data unchanged, off its key", fixed, err)
	}
	open, _, err := d.Findings(ctx, "c", FindingOpen, 10)
	if err != nil || len(open) != 1 || open[0].Key != "b" || open[0].Data != `{"v":2}` {
		t.Fatalf("open findings: %+v, %v; want b found again as a new finding", open, err)
	}
	counts, err := d.FindingCounts(ctx)
	if err != nil || counts["c"].Fixed != 2 || counts["c"].Open != 1 {
		t.Fatalf("counts: %+v, %v; want 2 fixed, 1 open", counts, err)
	}
	// Reverting b (a folder rename) while the new b holds the key: the original b opens again, with its id; the newer one goes.
	if err := d.SetChangesetState(ctx, csB, ChangeApplied, ChangeReverting); err != nil {
		t.Fatal(err)
	}
	if err := d.FinishChangeset(ctx, csB, ChangeReverting, ChangeReverted, t1); err != nil {
		t.Fatal(err)
	}
	counts, err = d.FindingCounts(ctx)
	if err != nil || counts["c"].Fixed != 1 || counts["c"].Open != 1 {
		t.Fatalf("after reverting b: %+v, %v; want 1 fixed (a), 1 open (b)", counts, err)
	}
	if open, _, _ := d.Findings(ctx, "c", FindingOpen, 10); open[0].ID != fixed[1].ID || open[0].Key != "b" || open[0].Data != `{"v":1}` {
		t.Errorf("the open b: %+v; want the original finding (id %d) back under its key", open, fixed[1].ID)
	}
}

// MYPR-587: reverting a change that renamed files only (the folder, and so
// the key, stayed) keeps the newer finding a later run stored under the
// key, with its id and the owner's decision on it (open or dismissed), and
// gives it the reverted finding's data: the files the revert put back. The
// reverted finding goes. With nobody holding the key, it opens again.
func TestFinishChangesetRevertOfFileRenames(t *testing.T) {
	for _, state := range []string{FindingOpen, FindingDismissed} {
		t.Run(state, func(t *testing.T) {
			d := openTest(t)
			ctx := t.Context()
			if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "Archive/a", Folder: "Archive/a", Data: `{"iphone":3,"decide":2}`}}, t0, t0); err != nil {
				t.Fatal(err)
			}
			cs := fix(t, d, "c", "Archive/a", true)
			t1 := t0.Add(time.Hour)
			// The next run finds the files still waiting on the owner.
			if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "Archive/a", Folder: "Archive/a", Data: `{"decide":2}`}}, t1, t1); err != nil {
				t.Fatal(err)
			}
			open, _, _ := d.Findings(ctx, "c", FindingOpen, 10)
			if len(open) != 1 {
				t.Fatalf("open after the run: %+v", open)
			}
			newer := open[0].ID
			if state == FindingDismissed {
				if n, err := d.SetFindingState(ctx, "c", []int64{newer}, []string{FindingOpen}, FindingDismissed, t1); err != nil || n != 1 {
					t.Fatalf("dismiss: %d, %v", n, err)
				}
			}
			if err := d.SetChangesetState(ctx, cs, ChangeApplied, ChangeReverting); err != nil {
				t.Fatal(err)
			}
			if err := d.FinishChangeset(ctx, cs, ChangeReverting, ChangeReverted, t1); err != nil {
				t.Fatal(err)
			}
			var all []Finding
			for _, st := range []string{FindingOpen, FindingDismissed, FindingFixed} {
				ff, _, _ := d.Findings(ctx, "c", st, 10)
				all = append(all, ff...)
			}
			if len(all) != 1 || all[0].ID != newer || all[0].State != state || all[0].Key != "Archive/a" || all[0].Data != `{"iphone":3,"decide":2}` {
				t.Fatalf("after the revert: %+v; want only the newer finding (id %d), still %s, with the reverted finding's data", all, newer, state)
			}
		})
	}
	t.Run("nobody holds the key", func(t *testing.T) {
		d := openTest(t)
		ctx := t.Context()
		if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "Archive/a", Data: `{"v":1}`}}, t0, t0); err != nil {
			t.Fatal(err)
		}
		open, _, _ := d.Findings(ctx, "c", FindingOpen, 10)
		cs := fix(t, d, "c", "Archive/a", true)
		if err := d.SetChangesetState(ctx, cs, ChangeApplied, ChangeReverting); err != nil {
			t.Fatal(err)
		}
		if err := d.FinishChangeset(ctx, cs, ChangeReverting, ChangeReverted, t0); err != nil {
			t.Fatal(err)
		}
		got, _, _ := d.Findings(ctx, "c", FindingOpen, 10)
		if len(got) != 1 || got[0].ID != open[0].ID || got[0].Key != "Archive/a" {
			t.Fatalf("after the revert: %+v; want the original finding open again", got)
		}
	})
}

// The owner's "never rename files here" is kept outside the findings and
// follows its folder (and a folder below a renamed one).
func TestRenameNeverFollowsFolder(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	for _, f := range []string{"Archive/Lake", "Archive/Lake/Day 1", "Archive/Lakeside"} {
		if err := d.SetRenameNever(ctx, f, true, t0); err != nil {
			t.Fatal(err)
		}
	}
	id, err := d.AddChangeset(ctx, Changeset{Action: "x", CheckID: "c", Title: "t", CreatedAt: t0,
		Steps: []ChangeStep{{Op: OpRename, Dir: true, From: "Archive/Lake", To: "Archive/Lake 2"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetStepState(ctx, id, 1, StepPlanned, StepPending, ""); err != nil {
		t.Fatal(err)
	}
	if err := d.MoveStepPaths(ctx, id, 1, "Archive/Lake", "Archive/Lake 2", true, StepPending, StepDone, nil, 0); err != nil {
		t.Fatal(err)
	}
	got, err := d.RenameNever(ctx)
	if err != nil || len(got) != 3 || !got["Archive/Lake 2"] || !got["Archive/Lake 2/Day 1"] || !got["Archive/Lakeside"] {
		t.Fatalf("never after the folder rename: %v, %v", got, err)
	}
	if err := d.SetRenameNever(ctx, "Archive/Lakeside", false, t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.RenameNever(ctx); got["Archive/Lakeside"] || len(got) != 2 {
		t.Errorf("after forgetting one: %v", got)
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
	if got[ff[0].ID].State != FindingFixed || got[ff[0].ID].Key != FixedKey("k", id) {
		t.Fatalf("finding after applied: %s %q", got[ff[0].ID].State, got[ff[0].ID].Key)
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
	if got[ff[0].ID].State != FindingOpen || got[ff[0].ID].Key != "k" {
		t.Fatalf("finding after reverted: %s %q; want open under its key again", got[ff[0].ID].State, got[ff[0].ID].Key)
	}
}

// A change that fixes several findings (MYPR-608: Set date on many
// photos, one finding each) fixes every finding whose step is done, each
// under its own key, and leaves the one whose step was skipped open; a
// revert opens every one it fixed again, but not one a later change fixed.
func TestFinishChangesetFixesEachStepsFinding(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	in := []FindingInput{{Key: "a", Data: "{}"}, {Key: "b", Data: "{}"}, {Key: "c", Data: "{}"}}
	if err := d.ReplaceFindings(ctx, "c", in, t0, t0); err != nil {
		t.Fatal(err)
	}
	ff, _, _ := d.Findings(ctx, "c", FindingOpen, 10)
	ids := map[string]int64{}
	for _, f := range ff {
		ids[f.Key] = f.ID
	}
	id, err := d.AddChangeset(ctx, Changeset{Action: "x", CheckID: "c", FindingID: ids["a"], FindingKey: "a", Title: "t", CreatedAt: t0,
		Steps: []ChangeStep{
			{Op: OpRewrite, From: "Archive/f/a.jpg", To: "Archive/f/a.jpg", FindingID: ids["a"]},
			{Op: OpRewrite, From: "Archive/f/b.jpg", To: "Archive/f/b.jpg", FindingID: ids["b"]},
			{Op: OpRewrite, From: "Archive/f/c.jpg", To: "Archive/f/c.jpg", FindingID: ids["c"]},
		}})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := d.Changeset(ctx, id)
	if err != nil || cs.Steps[1].FindingID != ids["b"] {
		t.Fatalf("steps keep their findings: %+v, %v", cs.Steps, err)
	}
	if err := d.SetChangesetState(ctx, id, ChangePlanned, ChangeApplying); err != nil {
		t.Fatal(err)
	}
	for seq, to := range map[int]string{1: StepDone, 2: StepDone, 3: StepSkipped} {
		if err := d.SetStepState(ctx, id, seq, StepPlanned, to, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.FinishChangeset(ctx, id, ChangeApplying, ChangeApplied, t0); err != nil {
		t.Fatal(err)
	}
	got, _ := d.FindingsByID(ctx, "c", []int64{ids["a"], ids["b"], ids["c"]})
	for _, k := range []string{"a", "b"} {
		if f := got[ids[k]]; f.State != FindingFixed || f.Key != FixedKey(k, id) {
			t.Errorf("finding %s after applied: %s %q; want fixed under its own key", k, f.State, f.Key)
		}
	}
	if f := got[ids["c"]]; f.State != FindingOpen || f.Key != "c" {
		t.Errorf("finding c, its step skipped: %s %q; want open", f.State, f.Key)
	}
	byFinding, err := d.ChangesetsOfFindings(ctx, []int64{ids["a"], ids["b"], ids["c"]})
	if err != nil || byFinding[ids["a"]].ID != id || byFinding[ids["b"]].ID != id {
		t.Fatalf("changesets of the findings: %+v, %v", byFinding, err)
	}
	if _, ok := byFinding[ids["c"]]; !ok {
		t.Errorf("finding c names the change too (its step was in it): %+v", byFinding)
	}

	// A later change fixes c on its own; reverting the first leaves c fixed.
	later, err := d.AddChangeset(ctx, Changeset{Action: "x", CheckID: "c", FindingID: ids["c"], FindingKey: "c", Title: "t2", CreatedAt: t0,
		Steps: []ChangeStep{{Op: OpRewrite, From: "Archive/f/c.jpg", To: "Archive/f/c.jpg"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.FinishChangeset(ctx, later, ChangePlanned, ChangeApplied, t0); err != nil {
		t.Fatal(err)
	}
	if byFinding, _ = d.ChangesetsOfFindings(ctx, []int64{ids["c"]}); byFinding[ids["c"]].ID != later {
		t.Errorf("finding c's change is the newest: %+v", byFinding[ids["c"]])
	}
	if err := d.FinishChangeset(ctx, id, ChangeApplied, ChangeReverted, t0); err != nil {
		t.Fatal(err)
	}
	got, _ = d.FindingsByID(ctx, "c", []int64{ids["a"], ids["b"], ids["c"]})
	for _, k := range []string{"a", "b"} {
		if f := got[ids[k]]; f.State != FindingOpen || f.Key != k {
			t.Errorf("finding %s after reverted: %s %q; want open under its key again", k, f.State, f.Key)
		}
	}
	if f := got[ids["c"]]; f.State != FindingFixed || f.Key != FixedKey("c", later) {
		t.Errorf("finding c, fixed by the later change: %s %q; want it left alone", f.State, f.Key)
	}
}

func TestLiveKey(t *testing.T) {
	if got := LiveKey(FixedKey("Archive/x", 7), 7); got != "Archive/x" {
		t.Errorf("LiveKey = %q", got)
	}
	if got := LiveKey(FixedKey("Archive/x", 7), 8); got != "" {
		t.Errorf("another change's key: %q", got)
	}
	if got := LiveKey("Archive/x", 7); got != "" {
		t.Errorf("a live key: %q", got)
	}
}

// A revert that leaves some steps of a change of several findings done
// (MYPR-608) opens again each finding whose step went back, under its own
// key, and keeps the rest fixed; a change whose finding is its own keeps it
// fixed, since that finding stands for the whole change.
func TestRevertedPart(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	if err := d.ReplaceFindings(ctx, "c", []FindingInput{{Key: "a", Data: "{}"}, {Key: "b", Data: "{}"}, {Key: "own", Data: "{}"}}, t0, t0); err != nil {
		t.Fatal(err)
	}
	ff, _, _ := d.Findings(ctx, "c", FindingOpen, 10)
	ids := map[string]int64{}
	for _, f := range ff {
		ids[f.Key] = f.ID
	}
	apply := func(c Changeset) int64 {
		t.Helper()
		id, err := d.AddChangeset(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.SetChangesetState(ctx, id, ChangePlanned, ChangeApplying); err != nil {
			t.Fatal(err)
		}
		for i := range c.Steps {
			if err := d.SetStepState(ctx, id, i+1, StepPlanned, StepDone, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.FinishChangeset(ctx, id, ChangeApplying, ChangeApplied, t0); err != nil {
			t.Fatal(err)
		}
		if err := d.SetChangesetState(ctx, id, ChangeApplied, ChangeReverting); err != nil {
			t.Fatal(err)
		}
		if err := d.SetStepState(ctx, id, 1, StepDone, StepUndone, ""); err != nil {
			t.Fatal(err)
		}
		return id
	}
	several := apply(Changeset{Action: "x", CheckID: "c", FindingID: ids["a"], FindingKey: "a", Title: "t", CreatedAt: t0,
		Steps: []ChangeStep{
			{Op: OpRewrite, From: "Archive/f/a.jpg", To: "Archive/f/a.jpg", FindingID: ids["a"]},
			{Op: OpRewrite, From: "Archive/f/b.jpg", To: "Archive/f/b.jpg", FindingID: ids["b"]},
		}})
	own := apply(Changeset{Action: "x", CheckID: "c", FindingID: ids["own"], FindingKey: "own", Title: "t", CreatedAt: t0,
		Steps: []ChangeStep{{Op: OpRewrite, From: "Archive/f/c.jpg", To: "Archive/f/c.jpg"}, {Op: OpRewrite, From: "Archive/f/d.jpg", To: "Archive/f/d.jpg"}}})
	for _, id := range []int64{several, own} {
		if err := d.RevertedPart(ctx, id, t0); err != nil {
			t.Fatal(err)
		}
		if cs, _ := d.Changeset(ctx, id); cs.State != ChangeApplied {
			t.Errorf("changeset %d: %s, want applied", id, cs.State)
		}
	}
	got, _ := d.FindingsByID(ctx, "c", []int64{ids["a"], ids["b"], ids["own"]})
	if f := got[ids["a"]]; f.State != FindingOpen || f.Key != "a" {
		t.Errorf("a, its step undone: %s %q; want open under its key", f.State, f.Key)
	}
	if f := got[ids["b"]]; f.State != FindingFixed || f.Key != FixedKey("b", several) {
		t.Errorf("b, its step still done: %s %q; want fixed", f.State, f.Key)
	}
	if f := got[ids["own"]]; f.State != FindingFixed || f.Key != FixedKey("own", own) {
		t.Errorf("own, a change's own finding: %s %q; want fixed", f.State, f.Key)
	}
	if err := d.RevertedPart(ctx, several, t0); !errors.Is(err, ErrWrongState) {
		t.Errorf("from applied: %v", err)
	}
}
