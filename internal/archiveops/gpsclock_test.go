package archiveops_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
)

// clocks runs GPS clock mismatch and returns its findings in state.
func (e *shiftEnv) clocks(state string) []checks.Finding {
	e.t.Helper()
	ctx := e.t.Context()
	if ok, err := e.svc.Run(checks.CheckGPSClock); err != nil || !ok {
		e.t.Fatalf("run: %v, %v", ok, err)
	}
	if err := e.svc.Wait(ctx); err != nil {
		e.t.Fatal(err)
	}
	ff, _, err := e.svc.Findings(ctx, checks.CheckGPSClock, state)
	if err != nil {
		e.t.Fatal(err)
	}
	return ff
}

// The end-to-end run: a camera 1 h 12 min ahead of its GPS time is listed;
// Shift times by what the check suggests moves every date but the GPS's, in
// EXIF and in XMP, and leaves the same camera's photos that were right as
// they are; the next run lists it no more; Revert brings the files and the
// finding back.
func TestShiftClockEndToEnd(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	const folder = "Archive/Coast" // no date in its name: this check needs none
	orig, right := map[string][]byte{}, map[string][]byte{}
	for i := range 7 {
		hour, files := 15, orig
		if i >= 4 { // somebody set the clock right
			hour, files = 13, right
		}
		rel := fmt.Sprintf("%s/2018-07-21 %d.%d.00.JPG", folder, hour, 12+i)
		gps := fmt.Sprintf("12:0%d:00", i)
		if i >= 4 {
			gps = fmt.Sprintf("11:%d:00", 12+i)
		}
		src := filepath.Join(t.TempDir(), "x.JPG")
		if err := os.WriteFile(src, fixture(t, "iphone.JPG"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("exiftool", "-q", "-overwrite_original", fmt.Sprintf("-AllDates=2018:07:21 %d:%d:00", hour, 12+i),
			"-OffsetTime*=+02:00", "-GPSDateStamp=2018:07:21", "-GPSTimeStamp="+gps, "-XMP-exif:GPSDateTime=2018:07:21 "+gps+"Z", src).CombinedOutput(); err != nil {
			t.Fatalf("exiftool: %v: %s", err, out)
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		files[rel] = b
		e.put(rel, b)
	}
	e.index()
	ff := e.clocks(catalog.FindingOpen)
	if len(ff) != 1 || ff[0].Possible || ff[0].Clock.Seconds != 72*60 || ff[0].Clock.Off != 4 || ff[0].Clock.GPS != 7 {
		t.Fatalf("findings = %+v", ff)
	}
	f := ff[0]
	if acts, err := e.ops.Actions(ctx, checks.CheckGPSClock); err != nil || len(acts) != 1 || acts[0].ID != checks.ActionShiftClock || acts[0].Title != "Shift times" {
		t.Fatalf("actions = %+v, %v", acts, err)
	}
	got, err := e.ops.Inspect(ctx, checks.ActionShiftClock, f.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	in := got.(checks.ShiftInspect)
	cs, err := e.ops.Preview(ctx, checks.ActionShiftClock, f.ID, shiftInput(in.Cameras[0].Camera, in.Suggest))
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	for _, st := range e.steps(cs.ID) {
		before := filepath.Join(t.TempDir(), "before.JPG")
		if err := os.WriteFile(before, orig[st.From], 0o644); err != nil {
			t.Fatal(err)
		}
		was, now := tags(t, before), tags(t, e.abs(st.To))
		for _, k := range []string{"GPS:GPSDateStamp", "GPS:GPSTimeStamp", "XMP-exif:GPSDateTime"} {
			if was[k] == nil || now[k] != was[k] {
				t.Errorf("%s: %s is %v, was %v", st.To, k, now[k], was[k])
			}
			delete(was, k)
			delete(now, k)
		}
		delete(was, "Composite:GPSDateTime")
		delete(now, "Composite:GPSDateTime")
		t.Log("\n" + compareShifted(t, st.To, was, now, -72*60))
	}
	stay := func(when string) {
		t.Helper()
		for rel, b := range right {
			if !e.exists(rel) || sha(t, e.abs(rel)) != shaOf(b) {
				t.Errorf("%s: %s was right, and changed", when, rel)
			}
		}
	}
	stay("after the shift")
	if !e.exists(folder + "/2018-07-21 14.00.00.JPG") {
		t.Errorf("not renamed to the new time: %v", e.paths(folder))
	}
	e.scanClean()
	if ff := e.clocks(catalog.FindingOpen); len(ff) != 0 {
		t.Errorf("after the shift: %+v", ff)
	}
	if ff := e.clocks(catalog.FindingFixed); len(ff) != 1 || ff[0].ID != f.ID || ff[0].Change == nil {
		t.Errorf("fixed: %+v", ff)
	}

	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 4 {
		t.Fatalf("revert: %+v, %v", res, err)
	}
	stay("after the revert")
	for rel, b := range orig {
		if !e.exists(rel) || sha(t, e.abs(rel)) != shaOf(b) {
			t.Errorf("%s isn't its original", rel)
		}
	}
	if ff, _, _ := e.svc.Findings(ctx, checks.CheckGPSClock, catalog.FindingOpen); len(ff) != 1 || ff[0].ID != f.ID {
		t.Errorf("reverted: %+v", ff)
	}
	if ff := e.clocks(catalog.FindingOpen); len(ff) != 1 || ff[0].Clock.Seconds != 72*60 {
		t.Errorf("the run after the revert: %+v", ff)
	}
	e.scanClean()
}
