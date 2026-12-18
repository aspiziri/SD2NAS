package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

const bbq = "Archive/2014-07-04 - BBQ"

// bbqDates archives a folder whose camera's clock was reset (its photos
// say 2000-01-01), with a RAW, a photo with no date, and a reset photo in
// another folder, then runs Bad capture dates. It returns the open
// findings by file name.
func (e *env) bbqDates() map[string]Finding {
	e.t.Helper()
	e.putDated(bbq+"/2000-01-01 00.03.12.jpg", "Canon EOS 80D", "2000-01-01 00:03:12")
	e.putDated(bbq+"/2000-01-01 00.05.00.jpg", "Canon EOS 80D", "2000-01-01 00:05:00")
	e.putDated(bbq+"/DSC0001.ARW", "Canon EOS 80D", "2000-01-01 00:04:00")
	sha := e.archive(bbq+"/nodate.jpg", []byte("a photo with no date"), 0)
	if err := e.db.PutAssetMeta(e.t.Context(), catalog.AssetMeta{SHA256: sha, Reader: headerReader, ReadAt: e.now}); err != nil {
		e.t.Fatal(err)
	}
	e.putDated("Archive/2013-05-01 - Other/2000-01-01 00.09.00.jpg", "Canon EOS 80D", "2000-01-01 00:09:00")
	e.run(CheckBadDates)
	out := map[string]Finding{}
	for _, f := range e.findings(CheckBadDates, catalog.FindingOpen) {
		out[path.Base(f.Members[0].RelPath)] = f
	}
	if len(out) != 5 {
		e.t.Fatalf("findings: %+v", out)
	}
	return out
}

func setDateIn(ids []int64, secs int64, ref, actual string) json.RawMessage {
	b, _ := json.Marshal(SetDateInput{IDs: ids, Seconds: &secs, Reference: ref, Actual: actual})
	return b
}

func TestSetDatePlan(t *testing.T) {
	e := newEnv(t)
	ff := e.bbqDates()
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
	ctx := t.Context()
	anchor := ff["2000-01-01 00.03.12.jpg"]
	fin := catalog.Finding{ID: anchor.ID, Key: anchor.Key, Folder: anchor.Folder}
	ids := []int64{anchor.ID, ff["2000-01-01 00.05.00.jpg"].ID, ff["DSC0001.ARW"].ID, ff["nodate.jpg"].ID}
	idsIn, _ := json.Marshal(SetDateInput{IDs: ids})

	got, err := d.inspectSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: idsIn})
	if err != nil {
		t.Fatal(err)
	}
	in := got.(SetDateInspect)
	if in.Folder != bbq || in.FolderDate != "2014-07-04" || len(in.Files) != 4 {
		t.Fatalf("inspect: %+v", in)
	}
	left := map[string]string{}
	for _, f := range in.Files {
		left[path.Base(f.RelPath)] = f.Left
		if f.Finding == 0 {
			t.Errorf("%s: no finding", f.RelPath)
		}
	}
	if left["2000-01-01 00.03.12.jpg"] != "" || left["DSC0001.ARW"] != "RAW files are never rewritten." || left["nodate.jpg"] != whyNoDate {
		t.Errorf("left: %v", left)
	}
	if f := in.Files[1]; f.Camera != "Canon EOS 80D" || f.Capture != "2000-01-01T00:03:12" || f.Reason != dateReset {
		t.Errorf("earliest dated photo first: %+v", in.Files)
	}

	// Bulk: every photo that can be set moves by the anchor's shift, each
	// step fixing its own finding; the RAW and the undated photo are left alone.
	secs := int64(time.Date(2014, 7, 4, 0, 3, 12, 0, time.UTC).Sub(time.Date(2000, 1, 1, 0, 3, 12, 0, time.UTC)) / time.Second)
	plan, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: setDateIn(ids, secs, anchor.Members[0].RelPath, "2014-07-04T00:03:12")})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct {
		to      string
		finding int64
	}{
		"2000-01-01 00.03.12.jpg": {"2014-07-04 00.03.12.jpg", anchor.ID},
		"2000-01-01 00.05.00.jpg": {"2014-07-04 00.05.00.jpg", ff["2000-01-01 00.05.00.jpg"].ID},
	}
	if len(plan.Steps) != len(want) {
		t.Fatalf("steps: %+v", plan.Steps)
	}
	for _, s := range plan.Steps {
		w := want[path.Base(s.From)]
		if s.Op != catalog.OpRewrite || path.Base(s.To) != w.to || s.Finding != w.finding {
			t.Errorf("step %s -> %s, finding %d; want %s, finding %d", s.From, s.To, s.Finding, w.to, w.finding)
		}
	}
	if len(plan.Left) != 2 {
		t.Errorf("left: %+v", plan.Left)
	}
	if want := "Set the capture dates of 2 photos in 2014-07-04 - BBQ by " + FormatShift(secs); plan.Title != want {
		t.Errorf("title %q, want %q", plan.Title, want)
	}

	// One photo: the request's finding alone.
	one, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: setDateIn(nil, secs, "", "")})
	if err != nil || len(one.Steps) != 1 || one.Steps[0].Finding != anchor.ID {
		t.Fatalf("one photo: %+v, %v", one, err)
	}
	if one.Title != "Set the capture date of 2000-01-01 00.03.12.jpg to 2014-07-04 00:03:12" {
		t.Errorf("title %q", one.Title)
	}

	other := ff["2000-01-01 00.09.00.jpg"].ID
	raw := ff["DSC0001.ARW"]
	for name, c := range map[string]struct {
		req  archiveops.PlanRequest
		want error
		says string
	}{
		"spans folders":   {archiveops.PlanRequest{Finding: fin, Input: setDateIn([]int64{anchor.ID, other}, secs, "", "")}, archiveops.ErrBadRequest, "one folder at a time"},
		"not the finding": {archiveops.PlanRequest{Finding: fin, Input: setDateIn([]int64{ff["2000-01-01 00.05.00.jpg"].ID}, secs, "", "")}, archiveops.ErrBadRequest, "isn't in the selection"},
		"zero":            {archiveops.PlanRequest{Finding: fin, Input: setDateIn(ids, 0, "", "")}, archiveops.ErrBadRequest, "already reads"},
		"wrong anchor":    {archiveops.PlanRequest{Finding: fin, Input: setDateIn(ids, secs+60, anchor.Members[0].RelPath, "2014-07-04T00:03:12")}, archiveops.ErrBadRequest, "doesn't match"},
		"RAW anchor":      {archiveops.PlanRequest{Finding: fin, Input: setDateIn(ids, secs, raw.Members[0].RelPath, "2014-07-04T00:04:00")}, archiveops.ErrBadRequest, "can't be set here"},
		"before 1970":     {archiveops.PlanRequest{Finding: fin, Input: setDateIn(ids, -40*365*86400, "", "")}, archiveops.ErrBadRequest, "between 1970 and 2099"},
		"only a RAW": {archiveops.PlanRequest{Finding: catalog.Finding{ID: raw.ID, Folder: raw.Folder}, Input: setDateIn(nil, secs, "", "")},
			archiveops.ErrRefused, "This photo's date can't be set here. RAW files are never rewritten."},
	} {
		_, err := d.planSetDate(ctx, c.req)
		if !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want %v saying %q", name, err, c.want, c.says)
		}
	}

	// A photo dismissed since the dialog opened is refused.
	if _, err := e.db.SetFindingState(ctx, CheckBadDates, []int64{ff["2000-01-01 00.05.00.jpg"].ID}, []string{catalog.FindingOpen}, catalog.FindingDismissed, e.now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: setDateIn(ids, secs, "", "")}); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("a dismissed photo: %v", err)
	}
}

// Set date is offered on Bad capture dates, with Shift times' rewrite and
// its own quarantine batch.
func TestSetDateAction(t *testing.T) {
	for _, a := range Actions(nil, "", nil) {
		if a.ID != ActionSetDate {
			continue
		}
		if a.CheckID != CheckBadDates || a.Title != "Set date" || a.Rewrite == nil || a.Rewrite.Label != SetDateLabel || a.Inspect == nil {
			t.Errorf("set date: %+v", a)
		}
		if got := changeName(catalog.QuarantineFile{CheckID: SetDateLabel}); got != "Set date" {
			t.Errorf("its batch is named %q", got)
		}
		return
	}
	t.Error("no Set date action")
}

// The photos the dialog lists are the selection's files as the catalog has
// them: a photo that moved since the check ran is left alone.
func TestSetDateLeavesAMovedPhoto(t *testing.T) {
	e := newEnv(t)
	ff := e.bbqDates()
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
	f := ff["2000-01-01 00.05.00.jpg"]
	sha := f.Members[0].SHA256
	if err := e.db.SetArchivePath(t.Context(), sha, bbq+"/elsewhere.jpg", e.asset(sha).Mtime, e.now); err != nil {
		t.Fatal(err)
	}
	got, err := d.inspectSetDate(t.Context(), archiveops.PlanRequest{Finding: catalog.Finding{ID: f.ID, Folder: f.Folder}})
	if err != nil {
		t.Fatal(err)
	}
	if files := got.(SetDateInspect).Files; len(files) != 1 || files[0].Left != whyMoved || files[0].Kind != media.KindImage {
		t.Errorf("a moved photo: %+v", files)
	}
}

// fixedBulk stores n Bad capture dates findings in folder bbq, fixed by one
// applied change whose steps name them (as a Set date of n photos leaves
// them), and returns the change's id.
func (e *env) fixedBulk(n int) int64 {
	e.t.Helper()
	ctx := e.t.Context()
	var in []catalog.FindingInput
	for i := range n {
		rel := fmt.Sprintf("%s/2000-01-01 00.%02d.%02d.jpg", bbq, i/60, i%60)
		sha := shaOf([]byte(rel))
		b, err := json.Marshal(Finding{Folder: bbq, Reason: dateReset, Detail: "Camera reset date",
			Members: []Member{{SHA256: sha, RelPath: rel, Size: 4 << 20, Kind: media.KindImage, Capture: "2000-01-01T00:00:00"}}})
		if err != nil {
			e.t.Fatal(err)
		}
		in = append(in, catalog.FindingInput{Key: sha, Folder: bbq, Data: string(b)})
	}
	if err := e.db.ReplaceFindings(ctx, CheckBadDates, in, e.now, e.now); err != nil {
		e.t.Fatal(err)
	}
	rows, _, err := e.db.Findings(ctx, CheckBadDates, catalog.FindingOpen, n)
	if err != nil || len(rows) != n {
		e.t.Fatalf("findings: %d, %v", len(rows), err)
	}
	cs := catalog.Changeset{Action: ActionSetDate, CheckID: CheckBadDates, FindingID: rows[0].ID, FindingKey: rows[0].Key,
		Title: "Set the capture dates", CreatedAt: e.now}
	for _, r := range rows {
		f, err := decodeFinding(r)
		if err != nil {
			e.t.Fatal(err)
		}
		from := f.Members[0].RelPath
		cs.Steps = append(cs.Steps, catalog.ChangeStep{Op: catalog.OpRewrite, From: from, To: strings.Replace(from, "2000-01-01", "2014-07-04", 1),
			SHA256: f.Members[0].SHA256, Size: 4 << 20, Note: "2000-01-01 00:00:00 → 2014-07-04 00:00:00", FindingID: r.ID})
	}
	id, err := e.db.AddChangeset(ctx, cs)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.db.SetChangesetState(ctx, id, catalog.ChangePlanned, catalog.ChangeApplying); err != nil {
		e.t.Fatal(err)
	}
	for i := range cs.Steps {
		if err := e.db.SetStepState(ctx, id, i+1, catalog.StepPlanned, catalog.StepDone, ""); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := e.db.FinishChangeset(ctx, id, catalog.ChangeApplying, catalog.ChangeApplied, e.now); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// The Fixed tab lists each finding a change of several fixed with its own
// step and how many the change fixed, never every step of the change: its
// response grows with the photos, not with their square (MYPR-608: 1,000
// photos made 347 MB).
func TestFixedFindingsOfABulkChangeStayFlat(t *testing.T) {
	perFinding := map[int]float64{}
	for _, n := range []int{10, 400} {
		e := newEnv(t)
		id := e.fixedBulk(n)
		ff := e.findings(CheckBadDates, catalog.FindingFixed)
		if len(ff) != n {
			t.Fatalf("n=%d: %d fixed", n, len(ff))
		}
		for _, f := range ff {
			c := f.Change
			if c == nil || c.ID != id || c.Findings != n || len(c.Steps) != 1 || c.Steps[0].FindingID != f.ID || f.Key != f.Members[0].SHA256 {
				t.Fatalf("n=%d: finding %d: key %q, change %+v", n, f.ID, f.Key, c)
			}
		}
		b, err := json.Marshal(map[string]any{"findings": ff})
		if err != nil {
			t.Fatal(err)
		}
		perFinding[n] = float64(len(b)) / float64(n)
		t.Logf("n=%d: %d bytes, %.0f a finding", n, len(b), perFinding[n])
	}
	if perFinding[400] > 1.2*perFinding[10] {
		t.Errorf("a finding takes %.0f bytes in a change of 400, %.0f in one of 10: the response grows faster than the change", perFinding[400], perFinding[10])
	}
}
