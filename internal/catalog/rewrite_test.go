package catalog

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// rewriteStep stores a planned changeset with one rewrite step of
// Archive/s/a.ARW (to name to) and journals it as pending with qpath and
// the new content b.
func rewriteStep(t *testing.T, d *DB, a, b, to string) int64 {
	t.Helper()
	ctx := t.Context()
	id, err := d.AddChangeset(ctx, Changeset{Action: "shift_times", CheckID: "folder_dates", Title: "t", CreatedAt: t0,
		Steps: []ChangeStep{{Op: OpRewrite, From: "Archive/s/a.ARW", To: to, SHA256: a, Size: 10, Files: 1, Note: "n"}},
		Left:  []LeftOut{{Path: "Archive/s/b.ARW", Reason: "RAW"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetRewriteJournal(ctx, id, 1, StepPlanned, StepPending, QuarantineRoot+"d/s/a.ARW", b, 20, ""); err != nil {
		t.Fatal(err)
	}
	return id
}

// A rewrite is the indexer's in-place change without the "changed since
// indexed" entry: the new content is the asset at the new name with the
// shifted capture time and its header data, the old content's
// fingerprints, ingest history and warnings follow it (the original from
// a card still counts as imported), and the original is listed in
// quarantine, tied to the change. Unrewrite puts it all back.
func TestRecordRewriteAndUnrewrite(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	in, a, _ := changeSetup(t, d)
	b, to := hexN(2), "Archive/s/b.ARW"
	id := rewriteStep(t, d, a, b, to)
	cs, err := d.Changeset(ctx, id)
	if err != nil || len(cs.Left) != 1 || cs.Steps[0].Note != "n" || cs.Steps[0].QPath != QuarantineRoot+"d/s/a.ARW" || cs.Steps[0].NewSHA256 != b {
		t.Fatalf("changeset: %+v, %v", cs, err)
	}
	shifted := time.Date(2025, 5, 30, 13, 0, 0, 0, time.UTC)
	rw := Rewritten{Changeset: id, Seq: 1, Label: "shift_times", From: "Archive/s/a.ARW", To: to, SHA256: a, Size: 10,
		NewSHA256: b, NewSize: 20, Mtime: 111, QPath: QuarantineRoot + "d/s/a.ARW", Capture: shifted,
		Meta: AssetMeta{SHA256: b, Reader: 3, ReadAt: t1, Camera: "GoPro", DHash: "00ff00ff00ff00ff"}, At: t2}
	if err := d.RecordRewrite(ctx, rw, nil, 0); err != nil {
		t.Fatal(err)
	}
	nb, err := d.AssetBySHA(ctx, a) // through the alias
	if err != nil || nb.SHA256 != b || nb.RelPath != to || nb.Size != 20 || nb.Mtime != 111 || nb.FirstIngest != in.ID ||
		nb.CaptureTime.Format(CaptureLayout) != "2025-05-30T13:00:00" || nb.TZOffset != "+02:00" {
		t.Errorf("after the rewrite: %+v, %v", nb, err)
	}
	if fp, err := d.AssetsByFingerprint(ctx, hexN(101)); err != nil || len(fp) != 1 || fp[0].SHA256 != b {
		t.Errorf("the original's fingerprint finds %+v, %v; want the new content", fp, err)
	}
	if m, err := d.AssetMetaOf(ctx, b); err != nil || m.Camera != "GoPro" || m.DHash != "00ff00ff00ff00ff" {
		t.Errorf("header data: %+v, %v", m, err)
	}
	if _, n, _, _ := d.ArchiveChanges(ctx, 10); n != 0 {
		t.Errorf("a rewrite is listed as changed since indexed (%d)", n)
	}
	qs, err := d.QuarantineFiles(ctx)
	if err != nil || len(qs) != 1 || qs[0].SHA256 != a || qs[0].RelPath != "Archive/s/a.ARW" || qs[0].KeptSHA256 != b ||
		qs[0].KeptRelPath != to || qs[0].ChangesetID != id || qs[0].CheckID != "shift_times" {
		t.Errorf("quarantine: %+v, %v", qs, err)
	}
	if ok, err := d.QuarantinedBy(ctx, id, QuarantineRoot+"d/s/a.ARW"); !ok || err != nil {
		t.Errorf("QuarantinedBy: %v, %v", ok, err)
	}
	cs, _ = d.Changeset(ctx, id)
	if st := cs.Steps[0]; st.State != StepDone || st.CaptureBefore != "2025-05-30T10:00:00" {
		t.Errorf("step: %+v", st)
	}
	// Recording it twice fails: the step is no longer pending.
	if err := d.RecordRewrite(ctx, rw, nil, 0); err == nil {
		t.Error("recorded twice")
	}

	if err := d.SetRewriteJournal(ctx, id, 1, StepDone, StepUndoing, rw.QPath, b, 20, QuarantineRoot+"e/s/b.ARW"); err != nil {
		t.Fatal(err)
	}
	u := Unrewritten{Changeset: id, Seq: 1, Label: "shift_times", From: "Archive/s/a.ARW", To: to, SHA256: a, Size: 10, Mtime: 111,
		NewSHA256: b, NewSize: 20, NewMtime: 111, QPath: rw.QPath, BackQPath: QuarantineRoot + "e/s/b.ARW", At: t2}
	if err := d.RecordUnrewrite(ctx, u, nil, 0); err != nil {
		t.Fatal(err)
	}
	na, err := d.AssetBySHA(ctx, a)
	if err != nil || na.SHA256 != a || na.RelPath != "Archive/s/a.ARW" || na.Size != 10 || na.CaptureTime.Format(CaptureLayout) != "2025-05-30T10:00:00" {
		t.Errorf("after the revert: %+v, %v", na, err)
	}
	if fp, _ := d.AssetsByFingerprint(ctx, hexN(101)); len(fp) != 1 || fp[0].SHA256 != a {
		t.Errorf("fingerprint after the revert: %+v", fp)
	}
	qs, _ = d.QuarantineFiles(ctx)
	if len(qs) != 1 || qs[0].SHA256 != b || qs[0].RelPath != to || qs[0].QPath != u.BackQPath || qs[0].KeptSHA256 != a || qs[0].ChangesetID != id {
		t.Errorf("quarantine after the revert: %+v", qs)
	}
	cs, _ = d.Changeset(ctx, id)
	if cs.Steps[0].State != StepUndone {
		t.Errorf("step after the revert: %+v", cs.Steps[0])
	}
}

// RecordRewrite refuses when the old content isn't the archived asset at
// From any more, and leaves everything as it was.
func TestRecordRewriteRefusesAMovedFile(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	_, a, _ := changeSetup(t, d)
	id := rewriteStep(t, d, a, hexN(2), "Archive/s/a.ARW")
	err := d.RecordRewrite(ctx, Rewritten{Changeset: id, Seq: 1, Label: "shift_times", From: "Archive/s/other.ARW", To: "Archive/s/other.ARW",
		SHA256: a, Size: 10, NewSHA256: hexN(2), NewSize: 20, QPath: QuarantineRoot + "d/s/a.ARW", At: t2}, nil, 0)
	if !errors.Is(err, ErrWrongState) {
		t.Errorf("RecordRewrite: %v", err)
	}
	if got, err := d.AssetBySHA(ctx, a); err != nil || got.SHA256 != a {
		t.Errorf("asset: %+v, %v", got, err)
	}
	if qs, _ := d.QuarantineFiles(ctx); len(qs) != 0 {
		t.Errorf("quarantine: %+v", qs)
	}
}

// Past steps are the renames that are done, and the rewrites that are done,
// were skipped or were undone: only the last two leave the file as it was.
func TestPastSteps(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	var steps []ChangeStep
	for i, op := range []string{OpRename, OpRename, OpRename, OpRewrite, OpRewrite, OpRewrite, OpRewrite, OpRewrite} {
		steps = append(steps, ChangeStep{Op: op, From: fmt.Sprintf("Archive/s/%d.jpg", i+1), To: fmt.Sprintf("Archive/s/n%d.jpg", i+1), SHA256: hexN(byte(i + 1)), Size: 1, Files: 1})
	}
	id, err := d.AddChangeset(ctx, Changeset{Action: "a", CheckID: "c", Title: "t", CreatedAt: t0, Steps: steps})
	if err != nil {
		t.Fatal(err)
	}
	for i, state := range []string{StepDone, StepSkipped, StepUndone, StepDone, StepSkipped, StepUndone, StepPending} { // the last stays planned
		if err := d.SetStepState(ctx, id, i+1, StepPlanned, state, ""); err != nil {
			t.Fatal(err)
		}
	}
	past, err := d.PastSteps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range past {
		if p.Changeset != id || p.Action != "a" {
			t.Errorf("step of changeset %d, action %q", p.Changeset, p.Action)
		}
		got = append(got, fmt.Sprintf("%s %s %v", p.Op, p.From, p.Done))
	}
	want := []string{OpRename + " Archive/s/1.jpg true", OpRewrite + " Archive/s/4.jpg true", OpRewrite + " Archive/s/5.jpg false", OpRewrite + " Archive/s/6.jpg false"}
	if !slices.Equal(got, want) {
		t.Errorf("past steps = %q, want %q", got, want)
	}
}
