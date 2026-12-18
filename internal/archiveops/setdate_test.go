package archiveops_test

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
)

// Set date on Bad capture dates (MYPR-608), against the real exiftool.

const bbq = "Archive/2014-07-04 - BBQ"

// badDates runs Bad capture dates and returns its findings in state by file name.
func (e *shiftEnv) badDates(state string) map[string]checks.Finding {
	e.t.Helper()
	if ok, err := e.svc.Run(checks.CheckBadDates); err != nil || !ok {
		e.t.Fatalf("run: %v, %v", ok, err)
	}
	ctx, cancel := context.WithTimeout(e.t.Context(), time.Minute)
	defer cancel()
	if err := e.svc.Wait(ctx); err != nil {
		e.t.Fatal(err)
	}
	return e.datesIn(state)
}

func (e *shiftEnv) datesIn(state string) map[string]checks.Finding {
	e.t.Helper()
	ff, _, err := e.svc.Findings(e.t.Context(), checks.CheckBadDates, state)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]checks.Finding{}
	for _, f := range ff {
		out[path.Base(f.Members[0].RelPath)] = f
	}
	return out
}

// A bulk Set date fixes every photo's finding whose rewrite was done, each
// keeping its own key, and leaves open the one whose file changed after
// the preview; Revert brings the originals back and opens both again.
func TestSetDateFixesEveryFinding(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	names := map[string]string{
		"2000-01-01 00.03.12.JPG": "2000:01:01 00:03:12",
		"2000-01-01 00.05.00.JPG": "2000:01:01 00:05:00",
		"2000-01-01 00.07.00.JPG": "2000:01:01 00:07:00",
	}
	for name, at := range names {
		e.put(bbq+"/"+name, e.variant("gopro.JPG", at))
	}
	e.index()
	open := e.badDates(catalog.FindingOpen)
	if len(open) != 3 {
		t.Fatalf("open findings: %+v", open)
	}
	anchor := open["2000-01-01 00.03.12.JPG"]
	var ids []int64
	for _, f := range open {
		ids = append(ids, f.ID)
	}
	slices.Sort(ids)
	secs := int64(time.Date(2014, 7, 4, 0, 3, 12, 0, time.UTC).Sub(time.Date(2000, 1, 1, 0, 3, 12, 0, time.UTC)) / time.Second)
	input, _ := json.Marshal(checks.SetDateInput{IDs: ids, Seconds: &secs, Reference: anchor.Members[0].RelPath, Actual: "2014-07-04T00:03:12"})
	got, err := e.ops.Inspect(ctx, checks.ActionSetDate, anchor.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if in := got.(checks.SetDateInspect); len(in.Files) != 3 || in.Files[0].Camera != gopro || in.FolderDate != "2014-07-04" {
		t.Fatalf("inspect: %+v", in)
	}
	cs, err := e.ops.Preview(ctx, checks.ActionSetDate, anchor.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("preview: %s", cs.Title)
	for _, st := range cs.Steps {
		t.Logf("  %s -> %s  (%s), finding %d", path.Base(st.From), path.Base(st.To), st.Note, st.FindingID)
		if st.FindingID == 0 {
			t.Errorf("step %s names no finding", st.From)
		}
	}
	// The third photo is edited after the preview: its step is skipped.
	edited := bbq + "/2000-01-01 00.07.00.JPG"
	e.put(edited, e.variant("gopro.JPG", "2000:01:01 00:07:01"))
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 2 || len(res.Skipped) != 1 || res.Skipped[0].From != edited {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	for _, name := range []string{"2014-07-04 00.03.12.JPG", "2014-07-04 00.05.00.JPG", "2000-01-01 00.07.00.JPG"} {
		if !e.exists(bbq + "/" + name) {
			t.Errorf("%s isn't there: %v", name, e.paths(bbq))
		}
	}
	fixed := e.datesIn(catalog.FindingFixed)
	if len(fixed) != 2 {
		t.Fatalf("fixed: %+v", fixed)
	}
	for name, f := range fixed {
		if f.Change == nil || f.Change.ID != cs.ID || f.Key != open[name].Key {
			t.Errorf("fixed %s: change %+v, key %q (was %q)", name, f.Change, f.Key, open[name].Key)
		}
		if f.Members[0].RelPath != open[name].Members[0].RelPath {
			t.Errorf("fixed %s names %s: it keeps naming the file it found", name, f.Members[0].RelPath)
		}
	}
	if left := e.datesIn(catalog.FindingOpen); len(left) != 1 || left["2000-01-01 00.07.00.JPG"].ID != open["2000-01-01 00.07.00.JPG"].ID {
		t.Errorf("open after the apply: %+v", left)
	}
	// The originals wait in quarantine as a Set date batch.
	q, err := e.db.QuarantineFiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := slices.IndexFunc(q, func(f catalog.QuarantineFile) bool { return f.CheckID != checks.SetDateLabel }); len(q) != 2 || n >= 0 {
		t.Errorf("quarantine: %+v", q)
	}

	rres, err := e.ops.Revert(ctx, cs.ID)
	if err != nil || rres.Done != 2 {
		t.Fatalf("revert: %+v, %v", rres, err)
	}
	if fixed := e.datesIn(catalog.FindingFixed); len(fixed) != 0 {
		t.Errorf("fixed after the revert: %+v", fixed)
	}
	reopened := e.datesIn(catalog.FindingOpen)
	for name, f := range open {
		if reopened[name].ID != f.ID || reopened[name].Key != f.Key {
			t.Errorf("%s after the revert: %+v; want finding %d open under %q", name, reopened[name], f.ID, f.Key)
		}
	}
	for name := range names {
		if !e.exists(bbq + "/" + name) {
			t.Errorf("%s isn't back: %v", name, e.paths(bbq))
		}
	}
	if b, err := os.ReadFile(e.abs(bbq + "/2000-01-01 00.03.12.JPG")); err != nil || shaOf(b) != anchor.Members[0].SHA256 {
		t.Errorf("the anchor's original bytes aren't back: %v", err)
	}
	if !strings.HasPrefix(cs.Title, "Set the capture dates of 3 photos in 2014-07-04 - BBQ by ") {
		t.Errorf("title %q", cs.Title)
	}
}
