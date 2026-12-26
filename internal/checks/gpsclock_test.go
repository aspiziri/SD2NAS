package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

// gpsPhoto archives a photo at rel with its header already read: taken at
// noon plus min minutes GPS time on 2018-07-21, with the camera's clock
// ahead of UTC by ahead. zone is its EXIF offset ("" = none).
func (e *env) gpsPhoto(rel, camera string, min int, ahead time.Duration, zone string) string {
	e.t.Helper()
	gps := time.Date(2018, 7, 21, 12, min, 0, 0, time.UTC)
	e.putDated(rel, camera, gps.Add(ahead).Format(noteLayout))
	sha := shaOf([]byte("content of " + rel))
	m, err := e.db.AssetMetaOf(e.t.Context(), sha)
	if err != nil {
		e.t.Fatal(err)
	}
	m.GPSTime, m.TZOffset = gps, zone
	if err := e.db.PutAssetMeta(e.t.Context(), m); err != nil {
		e.t.Fatal(err)
	}
	return sha
}

// gpsClocks runs GPS clock mismatch and returns its open findings by key.
func (e *env) gpsClocks() map[string]Finding {
	e.t.Helper()
	if sum := e.run(CheckGPSClock); sum.Last.Error != "" {
		e.t.Fatalf("run failed: %s", sum.Last.Error)
	}
	out := map[string]Finding{}
	for _, f := range e.findings(CheckGPSClock, catalog.FindingOpen) {
		out[f.Key] = f
	}
	return out
}

const h, mn = time.Hour, time.Minute

// What a camera's clock is judged by: its photos' wall clock against UTC,
// with or without the zone they say it was set to.
func TestJudgeClock(t *testing.T) {
	type photo struct {
		ahead time.Duration
		zone  string
	}
	same := func(n int, ahead time.Duration, zone string) []photo {
		return slices.Repeat([]photo{{ahead, zone}}, n)
	}
	each := func(zone string, ahead ...time.Duration) (out []photo) {
		for _, d := range ahead {
			out = append(out, photo{d, zone})
		}
		return out
	}
	for name, c := range map[string]struct {
		photos []photo
		reason string // "" = nothing to list
		off    ClockOff
	}{
		"right, in its zone":             {same(5, 2*h, "+02:00"), "", ClockOff{}},
		"five minutes off":               {same(5, 2*h+5*mn, "+02:00"), "", ClockOff{}},
		"over five minutes off":          {same(5, 2*h+5*mn+time.Second, "+02:00"), clockWrong, ClockOff{Seconds: 301}},
		"ahead by 1 h 12 min":            {same(5, 3*h+12*mn, "+02:00"), clockWrong, ClockOff{Seconds: 72 * 60}},
		"behind by years":                {same(5, -1974*24*h-10*h, "-07:00"), clockWrong, ClockOff{Seconds: -1974*86400 - 3*3600}},
		"another zone":                   {same(5, h, "+02:00"), clockZone, ClockOff{Seconds: -3600}},
		"another zone, and 4 min fast":   {same(5, h+4*mn, "+02:00"), clockZone, ClockOff{Seconds: -56 * 60}},
		"a half-hour zone":               {same(5, 5*h+30*mn, "+02:00"), clockZone, ClockOff{Seconds: 210 * 60}},
		"a 45-minute zone":               {same(5, 5*h+45*mn, "+02:00"), clockZone, ClockOff{Seconds: 225 * 60}},
		"whole hours no zone is":         {same(5, 20*h, "+02:00"), clockWrong, ClockOff{Seconds: 18 * 3600}},
		"a day":                          {same(5, 26*h, "+02:00"), clockDay, ClockOff{Seconds: 86400}},
		"a day behind, and 4 min":        {same(5, -22*h-4*mn, "+02:00"), clockDay, ClockOff{Seconds: -86400 - 4*60}},
		"a day and six minutes":          {same(5, 26*h+6*mn, "+02:00"), clockWrong, ClockOff{Seconds: 86400 + 6*60}},
		"two days":                       {same(5, 50*h, "+02:00"), clockWrong, ClockOff{Seconds: 2 * 86400}},
		"old fixes, loosely alike":       {each("+02:00", 2*h+11*mn, 2*h+13*mn, 2*h+15*mn), clockLoose, ClockOff{Seconds: 13 * 60}},
		"old fixes, two of them close":   {each("+02:00", 2*h+11*mn, 2*h+11*mn+30*time.Second, 2*h+14*mn), clockLoose, ClockOff{Seconds: 11*60 + 30}},
		"old fixes among right ones":     {each("+02:00", 2*h, 2*h+12*mn, 2*h+15*mn), clockLoose, ClockOff{Seconds: 15 * 60}},
		"three close, two a little off":  {each("+02:00", 3*h+12*mn, 3*h+12*mn+30*time.Second, 3*h+13*mn, 3*h+15*mn, 3*h+16*mn+50*time.Second), clockWrong, ClockOff{Seconds: 72*60 + 30}},
		"no zone given, right in one":    {same(5, 2*h, ""), "", ClockOff{}},
		"no zone given, half an hour":    {same(5, -3*h-30*mn-2*mn, ""), "", ClockOff{}},
		"no zone given, 45 minutes":      {same(5, 5*h+45*mn, ""), "", ClockOff{}},
		"no zone given, none fits":       {same(5, h+12*mn, ""), clockNoZone, ClockOff{Seconds: 72 * 60, Least: 12 * 60}},
		"no zone given, years":           {same(5, -100*24*h, ""), clockNoZone, ClockOff{Seconds: -100 * 86400, Least: 100*86400 - 12*3600}},
		"a zone that isn't one":          {same(5, 2*h, "+99:00"), "", ClockOff{}},
		"two photos":                     {same(2, 3*h+12*mn, "+02:00"), "", ClockOff{}},
		"three photos":                   {same(3, 3*h+12*mn, "+02:00"), clockWrong, ClockOff{Seconds: 72 * 60}},
		"half of them off":               {append(same(3, 3*h+12*mn, "+02:00"), same(3, 2*h, "+02:00")...), "", ClockOff{}},
		"most of them off":               {append(same(4, 3*h+12*mn, "+02:00"), same(3, 2*h, "+02:00")...), clockWrong, ClockOff{Seconds: 72 * 60}},
		"off, each by another amount":    {[]photo{{2*h + 10*mn, "+02:00"}, {2*h + 20*mn, "+02:00"}, {2*h + 31*mn, "+02:00"}, {2*h + 44*mn, "+02:00"}}, "", ClockOff{}},
		"a receiver 1,024 weeks behind":  {same(5, 1024*7*24*h+2*h, "+02:00"), "", ClockOff{}},
		"a receiver that never had one":  {same(5, 38*365*24*h, ""), "", ClockOff{}},
		"off for two different reasons":  {append(same(3, h, "+02:00"), same(3, h+12*mn, "")...), "", ClockOff{}},
		"one amount, the zones' own way": {append(same(3, 3*h+12*mn, "+02:00"), same(3, 4*h+12*mn, "+03:00")...), clockWrong, ClockOff{Seconds: 72 * 60}},
	} {
		var times []clockTime
		for i, p := range c.photos {
			gps := time.Date(2018, 7, 21, 12, i, 0, 0, time.UTC)
			at, _ := time.ParseInLocation(noteLayout, gps.Add(p.ahead).Format(noteLayout), time.Local)
			if ct, ok := clockTimeOf(catalog.AssetMeta{GPSTime: gps, CaptureTime: at, TZOffset: p.zone}); ok {
				times = append(times, ct)
			}
		}
		reason, off, ok := judgeClock(times, false)
		if reason != c.reason || !reflect.DeepEqual(off, c.off) || ok != (c.reason != "") {
			t.Errorf("%s: %q %+v; want %q %+v", name, reason, off, c.reason, c.off)
		}
	}
}

// A phone writes its last fix into every photo until it has a new one. A
// few photos taken long after it are all off by about the same amount.
func TestJudgeClockCountsAFixOnce(t *testing.T) {
	fix := time.Date(2018, 7, 21, 12, 0, 0, 0, time.UTC)
	var ff []shiftFile
	photo := func(gps time.Time, ahead time.Duration) {
		at, _ := time.ParseInLocation(noteLayout, gps.Add(ahead).Format(noteLayout), time.Local)
		ff = append(ff, shiftFile{a: catalog.Asset{Kind: media.KindImage}, meta: catalog.AssetMeta{GPSTime: gps, CaptureTime: at, TZOffset: "+00:00"}})
	}
	judged := func() (string, bool) {
		var times []clockTime
		for _, c := range (shiftHistory{}).clockFiles(ff) {
			if t, ok := c.counted(); ok {
				times = append(times, t)
			}
		}
		reason, _, ok := judgeClock(times, false)
		return reason, ok
	}
	for i := range 6 {
		photo(fix, 20*mn+time.Duration(i)*10*time.Second)
	}
	if reason, ok := judged(); ok {
		t.Errorf("one old fix in six photos is listed: %s", reason)
	}
	for i := range 3 { // each new fix read at once, and then again half an hour later
		at := fix.Add(time.Duration(i+1) * h)
		photo(at, 30*mn)
		photo(at, 0)
	}
	if reason, ok := judged(); ok {
		t.Errorf("fixes used again later are listed: %s", reason)
	}
}

// zones holds every UTC offset the time zone database has had since 1998.
func TestZones(t *testing.T) {
	const dir = "/usr/share/zoneinfo"
	if _, err := os.Stat(dir); err != nil {
		t.Skip("no time zone database here")
	}
	seen := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, _ := filepath.Rel(dir, p)
		if strings.HasPrefix(name, "right/") { // these count leap seconds
			return nil
		}
		loc, err := time.LoadLocation(name)
		if err != nil {
			return nil // a table, not a zone
		}
		seen++
		for at := time.Date(1998, 1, 1, 0, 0, 0, 0, time.UTC); at.Year() < 2027; at = at.AddDate(0, 0, 20) {
			if _, secs := at.In(loc).Zone(); zoneMiss(time.Duration(secs)*time.Second) != 0 {
				t.Errorf("%s: %ds from UTC on %s isn't in zones", name, secs, at.Format(dateLayout))
				break
			}
		}
		return nil
	})
	if err != nil || seen < 300 {
		t.Errorf("walked %d zones: %v", seen, err)
	}
}

func TestGPSClock(t *testing.T) {
	e := newEnv(t)
	const coast, canon, phone = "Archive/2018/2018-07-21 - Coast", "Canon EOS 6D", "Apple iPhone 7"
	for i := range 4 {
		// Two cameras in one folder, one of them wrong; its files are in Capture One's folders too.
		dir := []string{"", "/Capture"}[i%2]
		e.gpsPhoto(fmt.Sprintf("%s%s/c%d.JPG", coast, dir, i), canon, i, 3*h+12*mn, "+02:00")
		e.gpsPhoto(fmt.Sprintf("%s/p%d.HEIC", coast, i), phone, i, 2*h, "+02:00")
		// The same camera in another folder, right there. Then in one without a date.
		e.gpsPhoto(fmt.Sprintf("Archive/2018-08-01 - Home/h%d.JPG", i), canon, i, 2*h, "+02:00")
		e.gpsPhoto(fmt.Sprintf("Archive/Phone/%d.JPG", i), "", i, h, "+02:00")
		e.gpsPhoto(fmt.Sprintf("Archive/Old/%d.JPG", i), canon, i, h+12*mn, "")
	}
	e.putDated(coast+"/nogps.JPG", canon, "2018-07-23 09:00:00")
	e.putDated(coast+"/clip.MP4", canon, "2018-07-23 09:00:00") // videos aren't looked at
	dup := []byte("content of " + coast + "/c0.JPG")
	e.copyOf(shaOf(dup), coast+"/c0 copy.JPG", dup) // a copy adds nothing, and no second finding

	got := e.gpsClocks()
	if len(got) != 3 {
		t.Fatalf("findings = %+v", got)
	}
	f := got[coast+"\n"+canon]
	if f.Possible || f.Reason != clockWrong || f.Folder != coast || f.Clock == nil || !reflect.DeepEqual(*f.Clock, ClockOff{Seconds: 72 * 60, GPS: 4, Off: 4, Photos: 5, Shift: 6}) ||
		len(f.Cameras) != 1 || f.Cameras[0] != (Camera{Camera: canon, Files: 4, From: "2018-07-21", To: "2018-07-21"}) || len(f.Samples) != 4 {
		t.Errorf("the wrong clock = %+v, %+v", f, f.Clock)
	}
	if f := got["Archive/Phone\n"]; !f.Possible || f.Reason != clockZone || f.Clock.Seconds != -3600 {
		t.Errorf("another time zone = %+v, %+v", f, f.Clock)
	}
	if f := got["Archive/Old\n"+canon]; !f.Possible || f.Reason != clockNoZone || f.Clock.Least != 12*60 {
		t.Errorf("no zone given = %+v, %+v", f, f.Clock)
	}
	sum, _ := e.s.Summary(CheckGPSClock)
	if sum.Open != 3 || sum.Possible != 2 || sum.Last.Checked != 20 || *sum.Coverage != (Coverage{Files: 21, Checked: 21}) {
		t.Errorf("summary = %+v, last %+v, coverage %+v", sum, sum.Last, sum.Coverage)
	}
	// A dismissal stays, also after the folder is renamed.
	if _, err := e.s.Dismiss(t.Context(), CheckGPSClock, []int64{f.ID}); err != nil {
		t.Fatal(err)
	}
	if sum := e.run(CheckGPSClock); sum.Open != 2 || sum.Dismissed != 1 {
		t.Errorf("after a dismissal: %+v", sum)
	}
	b, _ := json.Marshal(f)
	row, changed, err := RewriteFinding(catalog.Finding{Key: f.Key, Folder: f.Folder, Data: string(b)}, coast, coast+" 2", true)
	if err != nil || !changed || row.Key != coast+" 2\n"+canon || row.Folder != coast+" 2" {
		t.Errorf("renamed: %+v, %v, %v", row, changed, err)
	}
}

// Shift times from a GPS clock finding: its folder's one camera, wherever
// the folder is, with the amount GPS time asks for.
func TestShiftClockPlan(t *testing.T) {
	e := newEnv(t)
	const folder, canon = "Archive/Coast", "Canon EOS 6D"
	for i := range 3 {
		e.gpsPhoto(fmt.Sprintf("%s/c%d.JPG", folder, i), canon, i, 3*h+12*mn, "+02:00")
		e.gpsPhoto(fmt.Sprintf("%s/p%d.JPG", folder, i), "Apple iPhone 7", i, 2*h, "+02:00")
		e.gpsPhoto(fmt.Sprintf("%s/2018-07-22 - Trip/t%d.JPG", folder, i), canon, i, 2*h, "+02:00") // its own folder
		e.gpsPhoto(fmt.Sprintf("Archive/Old/%d.JPG", i), canon, i, h+12*mn, "")
	}
	e.putDated(folder+"/raw.ARW", canon, "2018-07-23 09:00:00")
	e.putDated(folder+"/nogps.JPG", canon, "2018-07-23 09:00:00")
	got := e.gpsClocks()
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }, clock: true}
	ask := func(key string, input json.RawMessage) archiveops.PlanRequest {
		rows, err := e.db.FindingsByID(t.Context(), CheckGPSClock, []int64{got[key].ID})
		if err != nil {
			t.Fatal(err)
		}
		return archiveops.PlanRequest{Finding: rows[got[key].ID], Input: input}
	}
	key := folder + "\n" + canon
	x, err := d.inspect(t.Context(), ask(key, nil))
	if err != nil {
		t.Fatal(err)
	}
	if in := x.(ShiftInspect); in.Folder != folder || in.Suggest != -72*60 || len(in.Cameras) != 1 || in.Cameras[0].Camera != canon ||
		len(in.Cameras[0].Files) != 5 || in.Cameras[0].Shiftable != 4 {
		t.Errorf("inspect = %+v", in)
	}
	if x, err = d.inspect(t.Context(), ask("Archive/Old\n"+canon, nil)); err != nil || x.(ShiftInspect).Suggest != 0 {
		t.Errorf("a suggestion without a time zone: %+v, %v", x, err)
	}
	plan, err := d.plan(t.Context(), ask(key, shiftIn(canon, -72*60, "", "")))
	if err != nil {
		t.Fatal(err)
	}
	var from []string
	for _, s := range plan.Steps {
		from = append(from, strings.TrimPrefix(s.From, folder+"/"))
	}
	slices.Sort(from)
	if !slices.Equal(from, []string{"c0.JPG", "c1.JPG", "c2.JPG", "nogps.JPG"}) || len(plan.Left) != 1 {
		t.Errorf("plan shifts %v, leaves %+v", from, plan.Left)
	}
	if _, err := d.plan(t.Context(), ask(key, shiftIn("Apple iPhone 7", -72*60, "", ""))); !errors.Is(err, archiveops.ErrBadRequest) {
		t.Errorf("another camera: %v", err)
	}
}

// XMP can hold GPS time too: a shift leaves it alone, and a copy where it
// moved with the rest is refused.
func TestShiftKeepsGPSTime(t *testing.T) {
	tag := func(group, v string) archiveops.Tag { return archiveops.Tag{Group0: group, Group2: "Time", Value: v} }
	args, err := shiftArgs(3600, archiveops.Tags{
		"EXIF:ExifIFD:DateTimeOriginal": tag("EXIF", "2018:07:21 15:12:00"),
		"EXIF:GPS:GPSDateStamp":         tag("EXIF", "2018:07:21"),
		"XMP:XMP-exif:GPSDateTime":      tag("XMP", "2018:07:21 12:00:00Z"),
	})
	if err != nil || strings.Contains(strings.Join(args, " "), "GPS") || !slices.Contains(args, "-ExifIFD:DateTimeOriginal+=0:0:0 1:0:0") {
		t.Errorf("args = %v, %v", args, err)
	}
	before := map[string]any{"XMP:XMP-exif:GPSDateTime": "2018:07:21 12:00:00Z", "EXIF:GPS:GPSDateStamp": "2018:07:21", "EXIF:GPS:GPSLatitude": "1"}
	if got := gpsMoved(before, before); got != nil {
		t.Errorf("unchanged: %v", got)
	}
	after := map[string]any{"XMP:XMP-exif:GPSDateTime": "2018:07:21 13:00:00Z", "EXIF:GPS:GPSDateStamp": "2018:07:21", "EXIF:GPS:GPSLatitude": "1"}
	if got := gpsMoved(before, after); len(got) != 1 || !strings.Contains(got[0], "XMP-exif:GPSDateTime") {
		t.Errorf("moved: %v", got)
	}
}

// Shift times corrects only the photos that show the finding's difference:
// one whose own GPS time agrees, or is off by another amount, stays. One
// with no GPS time to go by is shifted, and marked.
func TestShiftClockLeavesTheRest(t *testing.T) {
	const canon = "Canon EOS 6D"
	type photo struct {
		ahead time.Duration
		zone  string
		left  string // "" = shifted
	}
	most := func(ahead time.Duration, zone string) []photo { return slices.Repeat([]photo{{ahead, zone, ""}}, 9) }
	for name, c := range map[string]struct {
		reason string
		secs   int64
		photos []photo
	}{
		"definite": {clockWrong, 72 * 60, append(most(3*h+12*mn, "+02:00"), []photo{
			{3*h + 12*mn, "+02:00", ""}, {3*h + 12*mn, "+02:00", ""}, {3*h + 12*mn, "+02:00", ""}, {3*h + 16*mn, "+02:00", ""}, {4*h + 12*mn, "+03:00", ""},
			{2 * h, "+02:00", leftAgrees}, {2*h + 5*mn, "+02:00", leftAgrees}, {3*h + 30*mn, "+02:00", leftOther},
			{h + 12*mn, "", ""}, {2 * h, "", leftFits}, {h + 40*mn, "", leftOther}}...)},
		"another zone": {clockZone, -3600, append(most(h, "+02:00"), []photo{
			{h, "+02:00", ""}, {h, "+02:00", ""}, {h, "+02:00", ""}, {2 * h, "+02:00", leftAgrees}, {3 * h, "+02:00", leftOther}, {h, "", leftFits}}...)},
		"no zone": {clockNoZone, 72 * 60, append(most(h+12*mn, ""), []photo{
			{h + 12*mn, "", ""}, {h + 12*mn, "", ""}, {h + 12*mn, "", ""}, {h + 12*mn, "", ""}, {h, "", leftFits}, {2*h + 12*mn, "", leftOther}, {h, "+01:00", leftAgrees}}...)},
		"loose": {clockLoose, 14 * 60, []photo{
			{2*h + 11*mn, "+02:00", ""}, {2*h + 12*mn + 30*time.Second, "+02:00", ""}, {2*h + 14*mn, "+02:00", ""}, {2*h + 15*mn + 30*time.Second, "+02:00", ""}, {2*h + 40*mn, "+02:00", leftOther}, {2 * h, "+02:00", leftAgrees}}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			const folder = "Archive/Coast"
			var shifted []string
			left := map[string]string{}
			for i, p := range c.photos {
				rel := fmt.Sprintf("%s/c%02d.JPG", folder, i)
				e.gpsPhoto(rel, canon, i, p.ahead, p.zone)
				if p.left == "" {
					shifted = append(shifted, rel)
				} else {
					left[rel] = p.left
				}
			}
			off := len(shifted)
			e.gpsPhoto(folder+"/raw.ARW", canon, 50, 2*h, "+02:00")
			left[folder+"/raw.ARW"] = "RAW files are never rewritten."
			e.putDated(folder+"/x.JPG", canon, "2018-07-23 09:00:00") // no GPS time
			e.gpsPhoto(folder+"/y.JPG", canon, 51, 1024*7*24*h, "")   // one that can't be used
			noGPS := []string{folder + "/x.JPG", folder + "/y.JPG"}
			shifted = append(shifted, noGPS...)

			f := e.gpsClocks()[folder+"\n"+canon]
			if f.Reason != c.reason || f.Clock.Seconds != c.secs || f.Clock.Off != off {
				t.Fatalf("finding = %s %+v; want %s, %d off by %d", f.Reason, f.Clock, c.reason, off, c.secs)
			}
			for _, s := range f.Samples {
				if !slices.Contains(shifted, s.RelPath) {
					t.Errorf("%s is shown, and isn't off", s.RelPath)
				}
			}
			rows, err := e.db.FindingsByID(t.Context(), CheckGPSClock, []int64{f.ID})
			if err != nil {
				t.Fatal(err)
			}
			d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }, clock: true}
			x, err := d.inspect(t.Context(), archiveops.PlanRequest{Finding: rows[f.ID]})
			if err != nil {
				t.Fatal(err)
			}
			in := x.(ShiftInspect)
			if (in.Suggest != 0) != (c.reason == clockWrong) || in.Cameras[0].Shiftable != len(shifted) {
				t.Errorf("suggests %d, %d shiftable", in.Suggest, in.Cameras[0].Shiftable)
			}
			for _, sf := range in.Cameras[0].Files {
				if sf.Left != left[sf.RelPath] || sf.NoGPS != slices.Contains(noGPS, sf.RelPath) {
					t.Errorf("%s: left %q, no GPS %v; want %q", sf.RelPath, sf.Left, sf.NoGPS, left[sf.RelPath])
				}
			}
			plan, err := d.plan(t.Context(), archiveops.PlanRequest{Finding: rows[f.ID], Input: shiftIn(canon, -72*60, "", "")})
			if err != nil {
				t.Fatal(err)
			}
			var from []string
			for _, s := range plan.Steps {
				from = append(from, s.From)
			}
			slices.Sort(from)
			slices.Sort(shifted)
			got := map[string]string{}
			for _, l := range plan.Left {
				got[l.Path] = l.Reason
			}
			if !slices.Equal(from, shifted) || !maps.Equal(got, left) {
				t.Errorf("shifts %v, want %v; leaves %v, want %v", from, shifted, got, left)
			}
		})
	}
}

// SD2NAS reads no camera from a video, so a finding on photos that name none
// must not take the folder's videos for theirs.
func TestShiftClockNoCameraLeavesVideos(t *testing.T) {
	e := newEnv(t)
	const folder = "Archive/Coast"
	for i := range 3 {
		e.gpsPhoto(fmt.Sprintf("%s/c%d.JPG", folder, i), "", i, 3*h+12*mn, "+02:00")
	}
	e.putDated(folder+"/IMG_1.MOV", "", "2018-07-21 15:00:00")
	e.putDated(folder+"/nogps.JPG", "", "2018-07-21 15:00:00")
	f := e.gpsClocks()[folder+"\n"]
	rows, err := e.db.FindingsByID(t.Context(), CheckGPSClock, []int64{f.ID})
	if err != nil {
		t.Fatal(err)
	}
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }, clock: true}
	plan, err := d.plan(t.Context(), archiveops.PlanRequest{Finding: rows[f.ID], Input: shiftIn("", -72*60, "", "")})
	if err != nil || len(plan.Steps) != 4 || len(plan.Left) != 0 {
		t.Errorf("plan = %+v, %v", plan, err)
	}
	for _, s := range plan.Steps {
		if strings.HasSuffix(s.From, ".MOV") {
			t.Errorf("shifts the video %s", s.From)
		}
	}
}

// The header pass reads GPS time and the zone from the file itself.
func TestMetadataPassReadsGPS(t *testing.T) {
	e := newEnv(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "shift", "iphone.JPG"))
	if err != nil {
		t.Fatal(err)
	}
	sha := e.archive("Archive/a/IMG_1.JPG", b, 0)
	odd := e.archive("Archive/a/IMG_2.JPG", exifPhoto(t, 1, "2019:08:10 12:00:00", "somewhere"), 0)
	e.run(CheckBroken)
	m, err := e.db.AssetMetaOf(t.Context(), sha)
	if err != nil || !m.GPSTime.Equal(time.Date(2015, 6, 18, 21, 22, 0, 0, time.UTC)) || m.TZOffset != "-07:00" {
		t.Errorf("meta = %+v, %v", m, err)
	}
	if m, err = e.db.AssetMetaOf(t.Context(), odd); err != nil || m.TZOffset != "" || m.GPSTime.IsZero() {
		t.Errorf("a zone that isn't one: %+v, %v", m, err)
	}
}

// exifPhoto is a JPEG with GPS time 10:0n:00 UTC, taken at the wall clock at.
func exifPhoto(t *testing.T, n int, at, zone string) []byte {
	t.Helper()
	b, err := mediatest.JPEG(mediatest.ExifSpec{Make: "NIKON", Model: "D750", DateTimeOriginal: at, OffsetTimeOriginal: zone,
		GPSDate: at[:10], GPSTime: [3][2]uint32{{10, 1}, {uint32(n), 1}, {0, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An upgrade reads every header once more. Until that is through, what is
// known stays in use, the summary says how far it is, and nothing stored
// about the files is lost.
func TestHeadersReadAgainKeepWhatIsKnown(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	const dir = "Archive/2019/2019-08-10 - Lake"
	name := func(i int) string { return fmt.Sprintf("%s/DSC_%d.JPG", dir, i) }
	var shas []string
	for i := range 6 { // the camera's clock is 1 h 12 min ahead
		shas = append(shas, e.archive(name(i), exifPhoto(t, i, fmt.Sprintf("2019:08:10 13:%d:00", 12+i), "+02:00"), 0))
	}
	stray := e.archive(dir+"/old.JPG", exifPhoto(t, 7, "2015:01:01 12:00:00", "+02:00"), 0)
	e.run(CheckBroken)
	e.run(CheckStrayPhotos)
	ff := e.findings(CheckStrayPhotos, catalog.FindingOpen)
	if len(ff) != 1 {
		t.Fatalf("strays = %+v", ff)
	}
	if _, err := e.s.Dismiss(ctx, CheckStrayPhotos, []int64{ff[0].ID}); err != nil {
		t.Fatal(err)
	}
	for _, sha := range append(slices.Clone(shas), stray) {
		if err := errors.Join(e.db.PutPictureCheck(ctx, catalog.PictureCheck{SHA256: sha, Decoder: pictureDecoder, CheckedAt: e.now, Verdict: catalog.PicturePossible}),
			e.db.SetAssetDHash(ctx, sha, "0123456789abcdef")); err != nil {
			t.Fatal(err)
		}
	}
	// As the version before left it: an older reader's rows, without GPS.
	for _, sha := range append(slices.Clone(shas), stray) {
		m, err := e.db.AssetMetaOf(ctx, sha)
		if err != nil {
			t.Fatal(err)
		}
		m.Reader, m.GPSTime, m.TZOffset = 3, time.Time{}, "" // 3: the last one that didn't read GPS time
		if err := e.db.PutAssetMeta(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	// One file is known to be damaged, its header gone. One can't be opened. One lost its date to a failing disk.
	bad := make([]byte, len(exifPhoto(t, 0, "2019:08:10 13:12:00", "+02:00")))
	e.damage(name(0), bad)
	if err := e.db.RecordDamage(ctx, catalog.ArchiveDamage{RelPath: name(0), SHA256: shas[0], FoundSHA256: shaOf(bad), Size: int64(len(bad)), Mtime: e.mtime(name(0))}, e.now); err != nil {
		t.Fatal(err)
	}
	p1 := filepath.Join(e.photos, name(1))
	if err := os.Chmod(p1, 0); err != nil {
		t.Fatal(err)
	}
	nodate := []byte(strings.Replace(string(exifPhoto(t, 2, "2019:08:10 13:14:00", "+02:00")), "2019:08:10 13:14:00", "xxxx:xx:xx xx:xx:xx", 1))
	whole, _ := os.ReadFile(filepath.Join(e.photos, name(2)))
	e.damage(name(2), nodate)
	canOpen := false
	if f, err := os.Open(p1); err == nil {
		canOpen = true // root
		f.Close()
	}

	coverage := func() Coverage { sum, _ := e.s.Summary(CheckGPSClock); return *sum.Coverage }
	if err := e.s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if c := coverage(); c != (Coverage{Files: 6}) {
		t.Fatalf("before the re-read: %+v; want none of the six it can read", c)
	}
	known := func(when string, damaged int) {
		t.Helper()
		for i, sha := range append(slices.Clone(shas), stray) {
			m, err := e.db.AssetMetaOf(ctx, sha)
			if err != nil || m.Problem != "" || !hasCapture(m) || m.Camera != "NIKON D750" || m.DHash != "0123456789abcdef" {
				t.Errorf("%s: file %d = %+v, %v", when, i, m, err)
			}
		}
		if pp, err := e.db.PictureProblems(ctx); err != nil || len(pp) != 7-damaged { // the damaged files are Silent damage's
			t.Errorf("%s: %d picture results, %v", when, len(pp), err)
		}
		if dd, err := e.db.ArchiveDamages(ctx); err != nil || len(dd) != damaged {
			t.Errorf("%s: damage %+v, %v", when, dd, err)
		}
		if sum := e.run(CheckStrayPhotos); sum.Dismissed != 1 || sum.Open != 0 {
			t.Errorf("%s: strays %+v", when, sum)
		}
	}

	sum := e.run(CheckGPSClock)
	// The one that lost its date is damaged, which is recorded right away: it
	// isn't waited for.
	want := Coverage{Files: 5, Checked: 4}
	if canOpen {
		want.Checked = 5
	}
	if sum.Open != 1 || *sum.Coverage != want {
		t.Errorf("after the re-read: %+v, coverage %+v; want %+v", sum, sum.Coverage, want)
	}
	known("after the re-read", 2)

	// The one that couldn't be opened is read by the next run, and only that.
	if err := os.Chmod(p1, 0o644); err != nil {
		t.Fatal(err)
	}
	e.damage(name(2), whole)
	sum = e.run(CheckGPSClock)
	if *sum.Coverage != (Coverage{Files: 5, Checked: 5}) || sum.Last.Read != 5-want.Checked {
		t.Errorf("the next run: read %d, coverage %+v", sum.Last.Read, sum.Coverage)
	}
	known("the next run", 2)
	// Silent damage sees that the other has its bytes back, and it is read too.
	if got := e.silent(1); len(got) != 1 || got[name(0)].ID == 0 {
		t.Errorf("silent damage = %+v", got)
	}
	sum = e.run(CheckGPSClock)
	if *sum.Coverage != (Coverage{Files: 6, Checked: 6}) || sum.Last.Read != 1 {
		t.Errorf("with its bytes back: read %d, coverage %+v", sum.Last.Read, sum.Coverage)
	}
	known("with its bytes back", 1)
}

// older gives e's archived files the rows of the reader before this one.
func (e *env) older(shas ...string) {
	e.t.Helper()
	for _, sha := range shas {
		m, err := e.db.AssetMetaOf(e.t.Context(), sha)
		if err != nil {
			e.t.Fatal(err)
		}
		m.Reader = headerReader - 1
		if err := e.db.PutAssetMeta(e.t.Context(), m); err != nil {
			e.t.Fatal(err)
		}
	}
}

// A file that was read whole before and now reads as broken went bad on the
// disk: the run reads it in full and says so under Silent damage at once.
// Broken files doesn't list it, since it would offer it for quarantine, and
// the GPS check doesn't wait for it.
func TestHeadersReadAgainFindDamage(t *testing.T) {
	e := newEnv(t)
	const rel = "Archive/T/1.JPG"
	whole := exifPhoto(t, 1, "2019:08:10 13:12:00", "+02:00")
	sha := e.archive(rel, whole, 0)
	good := e.archive("Archive/T/0.JPG", exifPhoto(t, 0, "2019:08:10 13:11:00", "+02:00"), 0)
	e.run(CheckBroken)
	e.older(sha, good)
	e.damage(rel, make([]byte, len(whole)))
	sum := e.run(CheckGPSClock)
	if sum.Last.Error != "" || sum.Open != 0 || *sum.Coverage != (Coverage{Files: 1, Checked: 1}) {
		t.Errorf("GPS clock: %+v, coverage %+v", sum, sum.Coverage)
	}
	if ff := e.findings(CheckSilentDamage, catalog.FindingOpen); len(ff) != 1 || ff[0].Members[0].RelPath != rel {
		t.Errorf("silent damage right after it: %+v", ff)
	}
	reads := 0
	inner := e.s.hash
	e.s.hash = func(ctx context.Context, p string) (string, error) { reads++; return inner(ctx, p) }
	if sum := e.run(CheckBroken); sum.Open != 0 || sum.Last.Read != 0 || reads != 0 {
		t.Errorf("broken files: %+v, %+v, %d read in full", sum, sum.Last, reads)
	}
	if m, err := e.db.AssetMetaOf(t.Context(), sha); err != nil || m.Problem != "" || m.Reader != headerReader-1 || !hasCapture(m) {
		t.Errorf("its row = %+v, %v", m, err)
	}
	e.damage(rel, whole)
	if got := e.silent(1); len(got) != 0 {
		t.Errorf("with the right bytes back: %+v", got)
	}
	if sum := e.run(CheckBroken); sum.Open != 0 || sum.Last.Read != 1 {
		t.Errorf("with the right bytes back: %+v, %+v", sum, sum.Last)
	}
	if m, err := e.db.AssetMetaOf(t.Context(), sha); err != nil || m.Reader != headerReader || m.GPSTime.IsZero() {
		t.Errorf("read again: %+v, %v", m, err)
	}
}

// A file that reads as broken but still holds its content really is broken,
// whatever an older reader said: Broken files lists it, and nothing is
// wrong with the disk.
func TestHeadersReadAgainListAMalformedFile(t *testing.T) {
	e := newEnv(t)
	const rel = "Archive/T/1.JPG"
	sha := e.archive(rel, []byte("not a JPEG at all"), 0)
	if err := e.db.PutAssetMeta(t.Context(), catalog.AssetMeta{SHA256: sha, Reader: headerReader - 1, ReadAt: e.now}); err != nil {
		t.Fatal(err)
	}
	sum := e.run(CheckBroken)
	if ff := e.findings(CheckBroken, catalog.FindingOpen); len(ff) != 1 || ff[0].Members[0].RelPath != rel || sum.Last.Read != 1 {
		t.Errorf("broken files = %+v", ff)
	}
	if dd, err := e.db.ArchiveDamages(t.Context()); err != nil || len(dd) != 0 {
		t.Errorf("damage = %+v, %v", dd, err)
	}
	if sum = e.run(CheckBroken); sum.Open != 1 || sum.Last.Read != 0 {
		t.Errorf("the next run: %+v", sum)
	}
}

// A file the disk can't deliver any more is damaged too. A disk that fails
// for every file is probably gone: that isn't read in full each time, and
// isn't recorded for file after file. An error that isn't the disk's, or a
// file an import holds, is for the next run.
func TestHeadersReadAgainDiskErrors(t *testing.T) {
	setup := func(t *testing.T, n int) (*env, []string) {
		e := newEnv(t)
		var shas []string
		for i := range n {
			shas = append(shas, e.archive(fmt.Sprintf("Archive/T/%02d.JPG", i), exifPhoto(t, i, "2019:08:10 13:12:00", "+02:00"), 0))
		}
		e.run(CheckBroken)
		e.older(shas...)
		return e, shas
	}
	fail := func(e *env, name string, err error, full bool) *int { // name "" = every file
		read, reads := e.s.header, 0
		e.s.header = func(p string) (header, error) {
			if name == "" || filepath.Base(p) == name {
				return failed("It can't be read: %v", err), nil
			}
			return read(p)
		}
		inner := e.s.hash
		e.s.hash = func(ctx context.Context, p string) (string, error) {
			reads++
			if full && (name == "" || filepath.Base(p) == name) {
				return "", err
			}
			return inner(ctx, p)
		}
		return &reads
	}
	state := func(t *testing.T, e *env, damaged, left int) {
		t.Helper()
		if ff := e.findings(CheckSilentDamage, catalog.FindingOpen); len(ff) != damaged {
			t.Errorf("silent damage lists %d; want %d", len(ff), damaged)
		}
		if ff := e.findings(CheckBroken, catalog.FindingOpen); len(ff) != 0 {
			t.Errorf("broken files = %+v", ff)
		}
		if todo, err := e.db.MetaToRead(t.Context(), headerReader); err != nil || len(todo) != left {
			t.Errorf("the next run reads %d, %v; want %d", len(todo), err, left)
		}
	}
	t.Run("one file", func(t *testing.T) {
		e, _ := setup(t, 3)
		fail(e, "01.JPG", syscall.EIO, true)
		e.run(CheckBroken)
		state(t, e, 1, 0)
	})
	t.Run("only once", func(t *testing.T) { // in full it reads fine
		e, _ := setup(t, 3)
		fail(e, "01.JPG", syscall.EIO, false)
		e.run(CheckBroken)
		state(t, e, 0, 1)
	})
	t.Run("the whole disk", func(t *testing.T) {
		e, _ := setup(t, maxFailed+4)
		reads := fail(e, "", syscall.EIO, true)
		e.run(CheckBroken)
		if *reads != 2*maxFailed { // each twice, as Silent damage does it
			t.Errorf("read in full %d times", *reads)
		}
		state(t, e, maxFailed, 4)
	})
	t.Run("not the disk", func(t *testing.T) {
		e, _ := setup(t, 3)
		reads := fail(e, "", syscall.EMFILE, true)
		e.run(CheckBroken)
		if *reads != 0 {
			t.Errorf("read in full %d times", *reads)
		}
		state(t, e, 0, 3)
	})
	t.Run("held", func(t *testing.T) {
		e, _ := setup(t, 1)
		reads := fail(e, "", syscall.EIO, true)
		e.held.Store("Archive/T")
		e.run(CheckBroken)
		if *reads != 0 {
			t.Errorf("read in full %d times", *reads)
		}
		state(t, e, 0, 1)
	})
}

// A run stopped during the re-read keeps what it read, and says it isn't through.
func TestHeadersReadAgainStopped(t *testing.T) {
	e := newEnv(t)
	for i := range 8 {
		sha := e.archive(fmt.Sprintf("Archive/T/%d.JPG", i), exifPhoto(t, i, fmt.Sprintf("2019:08:10 13:%d:00", 12+i), "+02:00"), 0)
		if err := e.db.PutAssetMeta(t.Context(), catalog.AssetMeta{SHA256: sha, Reader: headerReader - 1, ReadAt: e.now, Camera: "NIKON D750",
			CaptureTime: time.Date(2019, 8, 10, 13, 12+i, 0, 0, time.Local), CaptureSource: string(media.SourceExif)}); err != nil {
			t.Fatal(err)
		}
	}
	files := 0
	e.s.busy = func() bool { // asked before the run, then before each file
		if files++; files == 4 {
			_ = e.s.Cancel(CheckGPSClock)
		}
		return false
	}
	sum := e.run(CheckGPSClock)
	if !sum.Last.Stopped || sum.Open != 0 || *sum.Coverage != (Coverage{Files: 8, Checked: 3}) {
		t.Fatalf("stopped: %+v, coverage %+v", sum.Last, sum.Coverage)
	}
	if sum = e.run(CheckGPSClock); sum.Last.Read != 5 || sum.Open != 1 || sum.Coverage.Checked != 8 {
		t.Errorf("the next run: %+v, coverage %+v", sum.Last, sum.Coverage)
	}
}
