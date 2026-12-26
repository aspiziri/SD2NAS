package archiveops_test

import (
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

// minimalRaw is a TIFF of one gray pixel: enough of a RAW file for exiftool
// to write tags into.
func minimalRaw() []byte {
	b := []byte("II*\x00\x08\x00\x00\x00")
	tags := [][3]uint32{{256, 4, 1}, {257, 4, 1}, {258, 3, 8}, {259, 3, 1}, {262, 3, 1}, {273, 4, 0}, {277, 3, 1}, {278, 4, 1}, {279, 4, 1}}
	tags[5][2] = uint32(8 + 2 + 12*len(tags) + 4)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(tags)))
	for _, t := range tags {
		b = binary.LittleEndian.AppendUint16(b, uint16(t[0]))
		b = binary.LittleEndian.AppendUint16(b, uint16(t[1]))
		b = binary.LittleEndian.AppendUint32(b, 1)
		b = binary.LittleEndian.AppendUint32(b, t[2])
	}
	return append(b, 0, 0, 0, 0, 0x80, 0)
}

// A folder with everything at once: RAW and JPG pairs, photos that share a
// GPS fix, two different errors, photos without GPS time and some that are
// right. Two shifts put right all that can be, none of them moves a file
// twice, what is left is said to be RAW, and reverting both brings every
// file back.
func TestShiftClockMixedFolder(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	const folder = "Archive/2018-07-21 - Coast"
	orig := map[string][]byte{}
	add := func(id, ext, clock, gps string) { // the camera is set to +02:00
		t.Helper()
		src, b := filepath.Join(t.TempDir(), "x."+ext), fixture(t, "iphone.JPG")
		if ext == "ARW" {
			b = minimalRaw()
		}
		if err := os.WriteFile(src, b, 0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{"-q", "-m", "-overwrite_original", "-gps:all=", "-Make=Apple", "-Model=iPhone 13 Pro", "-UserComment=" + id,
			"-DateTimeOriginal=2018:07:21 " + clock, "-CreateDate=2018:07:21 " + clock, "-ModifyDate=2018:07:21 " + clock, "-OffsetTimeOriginal=+02:00"}
		if gps != "" {
			args = append(args, "-GPSDateStamp=2018:07:21", "-GPSTimeStamp="+gps)
		}
		if out, err := exec.Command("exiftool", append(args, src)...).CombinedOutput(); err != nil {
			t.Fatalf("exiftool: %v: %s", err, out)
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		rel := folder + "/2018-07-21 " + strings.ReplaceAll(clock, ":", ".") + "." + ext
		orig[rel] = b
		e.put(rel, b)
	}
	for i := range 5 { // 72 minutes ahead, as pairs
		for _, ext := range []string{"JPG", "ARW"} {
			add(fmt.Sprintf("pair%d.%s", i, ext), ext, fmt.Sprintf("15:%d:00", 12+i), fmt.Sprintf("12:0%d:00", i))
		}
	}
	for fix := range 2 { // 72 minutes ahead, four photos to a fix
		for k := range 4 {
			add(fmt.Sprintf("shared%d+%dmin.JPG", fix, 3*k), "JPG", fmt.Sprintf("15:%d:00", 32+10*fix+3*k), fmt.Sprintf("12:%d:00", 20+10*fix))
		}
	}
	for i := range 4 { // 40 minutes ahead
		add(fmt.Sprintf("second%d.JPG", i), "JPG", fmt.Sprintf("15:%d:30", 30+i), fmt.Sprintf("12:%d:30", 50+i))
	}
	add("nogps0.JPG", "JPG", "15:54:00", "")
	add("nogps1.JPG", "JPG", "15:55:00", "")
	add("right0.JPG", "JPG", "16:00:00", "14:00:00")
	add("right1.JPG", "JPG", "16:01:00", "14:01:00")
	e.index()

	// times are the capture times by photo, as exiftool reads them.
	times := func() map[string]string {
		t.Helper()
		out, err := exec.Command("exiftool", "-m", "-T", "-UserComment", "-DateTimeOriginal", e.abs(folder)).Output()
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			id, at, _ := strings.Cut(l, "\t")
			got[strings.TrimSpace(id)] = strings.TrimPrefix(strings.TrimSpace(at), "2018:07:21 ")
		}
		return got
	}
	stages := []map[string]string{times()}
	one := func(when string, secs int64, off, shift, rest int) checks.Finding {
		t.Helper()
		ff := e.clocks(catalog.FindingOpen)
		if len(ff) != 1 {
			t.Fatalf("%s: findings = %+v", when, ff)
		}
		if c := ff[0].Clock; ff[0].Possible || c.Seconds != secs || c.Off != off || c.Shift != shift || c.Rest != rest {
			t.Fatalf("%s: %+v, clock %+v", when, ff[0], c)
		}
		return ff[0]
	}
	apply := func(f checks.Finding, done int) int64 {
		t.Helper()
		got, err := e.ops.Inspect(ctx, checks.ActionShiftClock, f.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		in := got.(checks.ShiftInspect)
		if in.Suggest != -f.Clock.Seconds {
			t.Errorf("suggests %d for %+v", in.Suggest, f.Clock)
		}
		cs, err := e.ops.Preview(ctx, checks.ActionShiftClock, f.ID, shiftInput(in.Cameras[0].Camera, in.Suggest))
		if err != nil {
			t.Fatal(err)
		}
		if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != done {
			t.Fatalf("apply: %+v, %v; want %d", res, err, done)
		}
		e.scanClean()
		stages = append(stages, times())
		return cs.ID
	}

	first := apply(one("first run", 72*60, 18, 15, 0), 15)
	second := apply(one("after the first shift", 40*60, 4, 4, 5), 4)
	left := one("after the second shift", 72*60, 5, 0, 0)
	if _, err := e.ops.Preview(ctx, checks.ActionShiftClock, left.ID, shiftInput(left.Cameras[0].Camera, -72*60)); err == nil {
		t.Error("RAW files alone can be shifted")
	}
	for id, was := range stages[0] {
		want := was
		switch {
		case strings.HasPrefix(id, "second"):
			want = "14:5" + was[4:]
		case strings.HasPrefix(id, "right"), strings.HasSuffix(id, ".ARW"):
		default:
			at, err := time.Parse(time.TimeOnly, was)
			if err != nil {
				t.Fatal(err)
			}
			want = at.Add(-72 * time.Minute).Format(time.TimeOnly)
		}
		if got := stages[2][id]; got != want {
			t.Errorf("%s is at %s after both shifts; want %s", id, got, want)
		}
	}
	if n, err := e.svc.Dismiss(ctx, checks.CheckGPSClock, []int64{left.ID}); err != nil || n != 1 {
		t.Fatalf("dismiss: %d, %v", n, err)
	}
	if ff := e.clocks(catalog.FindingOpen); len(ff) != 0 {
		t.Errorf("dismissed, and listed again: %+v", ff)
	}

	revert := func(id int64, done int) {
		t.Helper()
		if res, err := e.ops.Revert(ctx, id); err != nil || res.Done != done {
			t.Fatalf("revert: %+v, %v", res, err)
		}
		e.scanClean()
		stages = append(stages, times())
	}
	revert(second, 4)
	one("the second reverted", 40*60, 4, 4, 5)
	revert(first, 15)
	one("both reverted", 72*60, 18, 15, 0)
	for rel, b := range orig {
		if !e.exists(rel) || sha(t, e.abs(rel)) != shaOf(b) {
			t.Errorf("%s isn't its original", rel)
		}
	}
	var table strings.Builder
	for _, id := range slices.Sorted(maps.Keys(stages[0])) {
		fmt.Fprintf(&table, "\n%-18s", id)
		for _, st := range stages {
			fmt.Fprintf(&table, " %s", st[id])
		}
	}
	t.Log("before, first shift, second shift, second reverted, both reverted" + table.String())
}

// The Reviewer's cases of MYPR-652 with real files: photos that were right
// (corrected copies, one taken after the clock was put right) keep their
// bytes, and a photo without GPS time that another program edited after a
// shift isn't shifted again.
func TestShiftClockLeavesRightPhotos(t *testing.T) {
	const folder = "Archive/2018-07-21 - Coast"
	setup := func(t *testing.T) (e *shiftEnv, add func(name, clock, gps string), shift func(secs int64, moved ...string), at func(name string) string) {
		e = newShiftEnv(t)
		add = func(name, clock, gps string) { // the camera is set to +02:00
			t.Helper()
			src, b := filepath.Join(t.TempDir(), "x"+filepath.Ext(name)), fixture(t, "iphone.JPG")
			if strings.HasSuffix(name, ".ARW") {
				b = minimalRaw()
			}
			if err := os.WriteFile(src, b, 0o644); err != nil {
				t.Fatal(err)
			}
			args := []string{"-q", "-m", "-overwrite_original", "-gps:all=", "-Make=Apple", "-Model=iPhone 13 Pro", "-UserComment=" + name,
				"-DateTimeOriginal=2018:07:21 " + clock, "-CreateDate=2018:07:21 " + clock, "-ModifyDate=2018:07:21 " + clock, "-OffsetTimeOriginal=+02:00"}
			if gps != "" {
				args = append(args, "-GPSDateStamp=2018:07:21", "-GPSTimeStamp="+gps)
			}
			if out, err := exec.Command("exiftool", append(args, src)...).CombinedOutput(); err != nil {
				t.Fatalf("exiftool: %v: %s", err, out)
			}
			b, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			e.put(folder+"/"+name, b)
		}
		at = func(name string) string {
			t.Helper()
			out, err := exec.Command("exiftool", "-m", "-T", "-DateTimeOriginal", e.abs(folder+"/"+name)).Output()
			if err != nil {
				t.Fatal(err)
			}
			return strings.TrimPrefix(strings.TrimSpace(string(out)), "2018:07:21 ")
		}
		shift = func(secs int64, moved ...string) {
			t.Helper()
			ff := e.clocks(catalog.FindingOpen)
			if len(ff) != 1 || ff[0].Clock.Seconds != -secs || ff[0].Clock.Shift != len(moved) {
				t.Fatalf("findings = %+v", ff)
			}
			cs, err := e.ops.Preview(t.Context(), checks.ActionShiftClock, ff[0].ID, shiftInput(ff[0].Cameras[0].Camera, secs))
			if len(moved) == 0 {
				if err == nil {
					t.Error("there is something to shift")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res, err := e.ops.Apply(t.Context(), cs.ID); err != nil || res.Done != len(moved) {
				t.Fatalf("apply: %+v, %v", res, err)
			}
			var got []string
			for _, st := range e.steps(cs.ID) {
				got = append(got, filepath.Base(st.From))
			}
			slices.Sort(got)
			slices.Sort(moved)
			if !slices.Equal(got, moved) {
				t.Errorf("moved %v; want %v", got, moved)
			}
			e.scanClean()
		}
		return e, add, shift, at
	}
	clock := func(min int) string { return fmt.Sprintf("%02d:%02d:00", min/60, min%60) }
	const noon = 14 * 60 // 12:00 GPS time, in +02:00
	names := func(format string, n int) (out []string) {
		for i := range n {
			out = append(out, fmt.Sprintf(format, i))
		}
		return out
	}
	for name, c := range map[string]struct {
		n, off int // photos, and how many minutes ahead
		ext    string
		right  []string // by fix, in order: these agree with GPS time
		first  int      // the fix of right[0]
		after  int      // findings left
	}{
		"RAW files with corrected JPGs":   {5, -20, "ARW", names("p%d.JPG", 5), 0, 1},
		"corrected copies, behind":        {5, -20, "JPG", names("p%d-edit.JPG", 3), 0, 0},
		"a clock put right on an old fix": {5, -20, "JPG", []string{"right.JPG"}, 4, 0},
		"corrected copies, ahead":         {8, 72, "JPG", names("p%d-edit.JPG", 3), 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			e, add, shift, at := setup(t)
			wrong := names("p%d."+c.ext, c.n)
			for i, n := range wrong {
				add(n, clock(noon+i+c.off), fmt.Sprintf("12:%02d:00", i))
			}
			keep := map[string]string{}
			for i, n := range c.right {
				add(n, clock(noon+c.first+i), fmt.Sprintf("12:%02d:00", c.first+i))
				keep[n] = sha(t, e.abs(folder+"/"+n))
			}
			e.index()
			if c.ext == "ARW" {
				shift(int64(-c.off * 60))
			} else {
				shift(int64(-c.off*60), wrong...)
				for i, n := range wrong {
					if got := at(n); got != clock(noon+i) {
						t.Errorf("%s is at %s; want %s", n, got, clock(noon+i))
					}
				}
			}
			for n, was := range keep {
				if sha(t, e.abs(folder+"/"+n)) != was {
					t.Errorf("%s was right, and changed: it is at %s", n, at(n))
				}
			}
			if ff := e.clocks(catalog.FindingOpen); len(ff) != c.after {
				t.Errorf("afterwards: %+v", ff)
			}
		})
	}
	t.Run("edited after the shift", func(t *testing.T) {
		e, add, shift, at := setup(t)
		add("x.JPG", "15:42:00", "")
		first := names("a%d.JPG", 5)
		for i, n := range first {
			add(n, clock(noon+72+i), fmt.Sprintf("12:%02d:00", i))
		}
		e.index()
		shift(-72*60, append(first, "x.JPG")...)
		if out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-Artist=Somebody", e.abs(folder+"/x.JPG")).CombinedOutput(); err != nil {
			t.Fatalf("exiftool: %v: %s", err, out)
		}
		later := names("b%d.JPG", 5)
		for i, n := range later {
			add(n, clock(noon+20+72+i), fmt.Sprintf("12:%02d:00", 20+i))
		}
		e.index()
		shift(-72*60, later...)
		if got := at("x.JPG"); got != "14:30:00" {
			t.Errorf("x is at %s; want 14:30:00, where the first shift put it", got)
		}
	})
}
