package checks

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

// dated is a JPEG taken at when ("2006:01:02 15:04:05"; "" = no date), made unique by n.
func dated(t *testing.T, when string, n int) []byte {
	t.Helper()
	b, err := mediatest.JPEG(mediatest.ExifSpec{Make: "Canon", Model: "EOS 5D", DateTimeOriginal: when})
	if err != nil {
		t.Fatal(err)
	}
	return append(b, []byte(fmt.Sprint(n))...)
}

func TestFolderOf(t *testing.T) {
	for _, c := range []struct {
		rel, path, prefix string
		day               int
		ok                bool
	}{
		{"Archive/2014-07-04 - BBQ/IMG_1.jpg", "Archive/2014-07-04 - BBQ", "2014-07-04", 4, true},
		{"Archive/2019/2019-08-10 - Lake/Capture/a.NEF", "Archive/2019/2019-08-10 - Lake", "2019-08-10", 10, true},
		{"Archive/2020-12 - Phone/a.jpg", "Archive/2020-12 - Phone", "2020-12", 0, true},
		{"Archive/2020-12-00/a.jpg", "Archive/2020-12-00", "2020-12-00", 0, true},
		{"Archive/2007-09-31 - Random Party/a.jpg", "Archive/2007-09-31 - Random Party", "2007-09-31", 31, true},
		{"Archive/Scans/a.jpg", "", "", 0, false},
		{"Archive/2019-13-01 - x/a.jpg", "", "", 0, false},
		{"Archive/2021-22 - Season/2021-11-03 - Game/a.jpg", "Archive/2021-22 - Season/2021-11-03 - Game", "2021-11-03", 3, true},
		{"Archive/a.jpg", "", "", 0, false},
	} {
		df, ok := folderOf(c.rel)
		if ok != c.ok || df.path != c.path || df.prefix != c.prefix || df.day != c.day {
			t.Errorf("folderOf(%q) = %+v, %v", c.rel, df, ok)
		}
	}
	for rel, impossible := range map[string]bool{"Archive/2019-13-01 - x/a.jpg": true, "Archive/2019-05-32/a.jpg": true, "Archive/2019-13/a.jpg": true,
		"Archive/2007-09-31 - x/a.jpg": false, "Archive/2020-12-00/a.jpg": false} {
		if df, ok := anyFolderOf(rel); !ok || df.impossible != impossible {
			t.Errorf("anyFolderOf(%q) = %+v, %v", rel, df, ok)
		}
	}
	for _, rel := range []string{"Archive/2019-00-15 - x/a.jpg", // month 00
		"Archive/2019-20 - Season/a.jpg", "Archive/2012-13 - Hockey/a.jpg", "Archive/2015-18 - College/a.jpg"} { // ranges of years
		if df, ok := anyFolderOf(rel); ok {
			t.Errorf("anyFolderOf(%q) = %+v; want no date", rel, df)
		}
	}
	df, _ := folderOf("Archive/2007-09-31 - Random Party/a.jpg")
	if from, to := df.covers(31); from != "2007-09-30" || to != "2007-11-01" {
		t.Errorf("covers = %s..%s", from, to)
	}
	df, _ = folderOf("Archive/2020-12 - Phone/a.jpg")
	if from, to := df.covers(31); from != "2020-11-30" || to != "2021-01-01" {
		t.Errorf("month covers = %s..%s", from, to)
	}
	if s := df.suggest("2021-01-05"); s != "2021-01 - Phone" {
		t.Errorf("suggest = %q", s)
	}
	df, _ = folderOf("Archive/2020-12-00/a.jpg")
	if s := df.suggest("2021-01-05"); s != "2021-01-00" {
		t.Errorf("suggest month-00 = %q", s)
	}
}

func TestBadDates(t *testing.T) {
	e := newEnv(t) // now is 2026-12-08
	good := e.archive("Archive/2009-07-12 - Cabin/ok.jpg", dated(t, "2009:07:12 10:00:00", 1), 0)
	reset := e.archive("Archive/2009-07-12 - Cabin/P1010042.JPG", dated(t, "2000:01:01 00:00:14", 2), 0)
	old := e.archive("Archive/2003-05-01 - Old/scan.jpg", dated(t, "2003:05:01 10:00:00", 3), 0)
	future := e.archive("Archive/2022-10-08 - Wedding/_DSC8812.jpg", dated(t, "2032:10:08 16:41:09", 4), 0)
	none := e.archive("Archive/2018-03 - Scans/scan_001.jpg", dated(t, "", 5), 0)
	e.archive("Archive/2018-03 - Scans/shot.png", png("IEND"), 0)

	sum := e.run(CheckBadDates)
	got := map[string]string{}
	for _, f := range e.findings(CheckBadDates, catalog.FindingOpen) {
		got[f.Key] = f.Reason
	}
	want := map[string]string{reset: dateReset, future: dateFuture, none: dateNone}
	if len(got) != len(want) || got[reset] != dateReset || got[future] != dateFuture || got[none] != dateNone {
		t.Fatalf("findings = %v; want %v (good %s, old %s)", got, want, good[:6], old[:6])
	}
	if sum.Last.Checked != 5 {
		t.Fatalf("checked %d; the PNG can't carry a date", sum.Last.Checked)
	}
	off := false
	if _, err := e.s.SetSettings(t.Context(), CheckBadDates, Settings{Options: map[string]any{"no_date": off}}); err != nil {
		t.Fatal(err)
	}
	if sum := e.run(CheckBadDates); sum.Open != 2 {
		t.Fatalf("without no-date: %+v", sum)
	}
	if _, err := e.s.Quarantine(t.Context(), CheckBadDates, []Item{{ID: 1, Remove: []string{"x"}}}); err == nil {
		t.Fatal("bad dates can be quarantined")
	}
}

func TestFolderDates(t *testing.T) {
	e := newEnv(t)
	n := 0
	put := func(folder, when string, count int) {
		for i := range count {
			n++
			e.archive(fmt.Sprintf("Archive/%s/IMG_%04d.jpg", folder, n), dated(t, fmt.Sprintf(when, i%2+4), n), 0)
		}
	}
	put("2014-07-04 - BBQ", "2015:07:%02d 12:00:00", 4)  // 4 of 5 a year later
	put("2014-07-04 - BBQ", "2014:07:%02d 12:00:00", 1)  //
	put("2025-05-30 - Trip", "2025:06:%02d 12:00:00", 6) // a trip within 31 days: fine
	put("2020-12 - Phone", "2021:01:%02d 12:00:00", 5)   // a month folder, all in the next month
	put("2020-12 - Phone", "2020:12:%02d 12:00:00", 4)   // 5 of 9 outside
	put("2019-01-01 - Few", "2020:01:%02d 12:00:00", 4)  // too few to judge
	put("2019-02-01 - Half", "2019:02:%02d 12:00:00", 3) // only half outside: fine
	put("2019-02-01 - Half", "2021:02:%02d 12:00:00", 3) //
	put("Unsorted", "2019:02:%02d 12:00:00", 6)          // no date in the name
	sum := e.run(CheckFolderDates)
	ff := e.findings(CheckFolderDates, catalog.FindingOpen)
	if sum.Open != 2 || len(ff) != 2 {
		t.Fatalf("findings = %+v", ff)
	}
	bbq, phone := ff[0], ff[1]
	if bbq.Key != "Archive/2014-07-04 - BBQ" || bbq.Outside != 4 || bbq.Total != 5 || bbq.From != "2015-07-04" || bbq.To != "2015-07-05" ||
		bbq.Suggest != "2015-07-04 - BBQ" || len(bbq.Samples) != 4 || bbq.FolderDate != "2014-07-04" {
		t.Fatalf("BBQ = %+v", bbq)
	}
	if phone.Key != "Archive/2020-12 - Phone" || phone.Outside != 5 || phone.Total != 9 || phone.Suggest != "2021-01 - Phone" {
		t.Fatalf("Phone = %+v", phone)
	}
	// Each sample carries its capture time, for the viewer (MYPR-616).
	for _, m := range bbq.Samples {
		if m.Capture != "2015-07-04T12:00:00" && m.Capture != "2015-07-05T12:00:00" {
			t.Fatalf("BBQ sample %s capture = %q", m.RelPath, m.Capture)
		}
	}
	if bbq.Samples[0].Capture != "2015-07-04T12:00:00" {
		t.Fatalf("BBQ first sample = %+v", bbq.Samples[0])
	}
	if bbq.Reason != folderMismatch || bbq.OffsetDays != 365 || bbq.Group != groupYear || phone.OffsetDays != 34 || phone.Group != groupMonth {
		t.Fatalf("offsets: BBQ %s %d %s, Phone %d %s", bbq.Reason, bbq.OffsetDays, bbq.Group, phone.OffsetDays, phone.Group)
	}
	if want := map[string]int{groupYear: 1, groupMonth: 1}; !maps.Equal(sum.Groups, want) {
		t.Fatalf("groups = %v; want %v", sum.Groups, want)
	}
	// A wider span lets nothing new in, a dismissal stays.
	if _, err := e.s.Dismiss(t.Context(), CheckFolderDates, []int64{bbq.ID}); err != nil {
		t.Fatal(err)
	}
	if sum := e.run(CheckFolderDates); sum.Open != 1 || sum.Dismissed != 1 || !maps.Equal(sum.Groups, map[string]int{groupMonth: 1}) {
		t.Fatalf("after dismiss: %+v", sum)
	}
	if _, err := e.s.SetSettings(t.Context(), CheckFolderDates, Settings{Options: map[string]any{"span_days": 0}}); err == nil {
		t.Fatal("span_days 0 accepted")
	}
}

func TestFolderOffset(t *testing.T) {
	for _, c := range []struct {
		rel, from, group string
		days             int
	}{
		{"Archive/2014-07-04 - BBQ/a.jpg", "2015-07-04", groupYear, 365},
		{"Archive/2014-07-04 - BBQ/a.jpg", "2014-06-01", groupMonth, 33},
		{"Archive/2014-07-04 - BBQ/a.jpg", "2014-08-05", groupMonth, 32},
		{"Archive/2014-07-04 - BBQ/a.jpg", "2014-07-02", groupDays, 2},
		{"Archive/2014-07-04 - BBQ/a.jpg", "2015-07-03", groupYear, 364},  // a year typo, a day early
		{"Archive/2014-07-04 - BBQ/a.jpg", "2015-06-04", groupYear, 335},  // 11 months: "a year after", as the page says
		{"Archive/2014-07-31 - BBQ/a.jpg", "2015-06-01", groupYear, 305},  //
		{"Archive/2014-07-04 - BBQ/a.jpg", "2015-05-31", groupMonth, 331}, // 10 months
		{"Archive/2020-12 - Phone/a.jpg", "2021-11-30", groupYear, 364},   // a month folder 11 months off
		{"Archive/2020-12 - Phone/a.jpg", "2021-10-31", groupMonth, 334},  // 10 months
		{"Archive/2007-09-31 - Party/a.jpg", "2007-10-03", groupDays, 2},  // 09-31 reads as 10-01
		{"Archive/2020-12 - Phone/a.jpg", "2021-01-02", groupMonth, 32},
		{"Archive/2020-12-00/a.jpg", "2020-11-29", groupMonth, 2}, // a month off, though only days before
		{"Archive/2020-12 - Phone/a.jpg", "2021-12-05", groupYear, 369},
	} {
		df, _ := folderOf(c.rel)
		if days, group := df.offset(c.from); days != c.days || group != c.group {
			t.Errorf("%s offset(%s) = %d %s; want %d %s", c.rel, c.from, days, group, c.days, c.group)
		}
	}
}

// TestUTCFinding: the UTC rule on either side of UTC, without a catalog.
func TestUTCFinding(t *testing.T) {
	sydney := time.FixedZone("AEST", 10*3600)
	files := func(loc *time.Location, whens ...string) []datedFile {
		var out []datedFile
		for i, w := range whens {
			tm, err := time.ParseInLocation("2006-01-02 15:04", w, loc)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, datedOf(catalog.Asset{SHA256: fmt.Sprint(i), RelPath: fmt.Sprintf("a/%d.jpg", i)}, tm, 4*time.Hour))
		}
		return out
	}
	// Ahead of UTC: a morning in Sydney is the day before in UTC, so the folder is a day early.
	df, _ := folderOf("Archive/2019-07-04 - Harbour/a.jpg")
	f, ok := utcFinding(df, files(sydney, "2019-07-05 07:00", "2019-07-05 08:30", "2019-07-05 15:00"))
	if !ok || f.Reason != folderUTC || f.Group != groupUTC || f.OffsetDays != 1 || f.Outside != 3 || f.Total != 3 ||
		f.From != "2019-07-05" || f.Suggest != "2019-07-05 - Harbour" {
		t.Fatalf("Sydney = %+v, %v", f, ok)
	}
	// An afternoon in Sydney is the same day in UTC: a day early isn't explained by UTC.
	if f, ok := utcFinding(df, files(sydney, "2019-07-05 13:00", "2019-07-05 15:00")); ok {
		t.Fatalf("afternoon = %+v", f)
	}
	// A month folder is never judged by this rule.
	df, _ = folderOf("Archive/2019-07 - Phone/a.jpg")
	if f, ok := utcFinding(df, files(sydney, "2019-06-30 07:00", "2019-06-30 08:00")); ok {
		t.Fatalf("month folder = %+v", f)
	}
}

// TestFolderDatesUTC runs the check in a zone behind UTC (US Eastern in summer).
func TestFolderDatesUTC(t *testing.T) {
	was := time.Local
	time.Local = time.FixedZone("EDT", -4*3600)
	t.Cleanup(func() { time.Local = was })
	e := newEnv(t)
	n := 0
	put := func(folder string, whens ...string) {
		for _, w := range whens {
			n++
			e.archive(fmt.Sprintf("Archive/%s/IMG_%04d.jpg", folder, n), dated(t, w, n), 0)
		}
	}
	put("2019-07-05 - Party", "2019:07:04 19:00:00", "2019:07:04 21:00:00", "2019:07:04 22:30:00") // 21:00 is 07-05 in UTC
	put("2019-07-05 - Lake trip", "2019:07:04 21:00:00", "2019:07:04 21:30:00",                    // the evening before
		"2019:07:05 10:00:00", "2019:07:06 10:00:00", "2019:07:07 10:00:00", "2019:07:08 10:00:00")
	put("2019-07-05 - Stray", "2019:07:04 22:00:00", "2019:07:05 10:00:00", "2019:07:05 11:00:00") // one photo the day before
	put("2019-07-05 - Afternoon", "2019:07:04 12:00:00", "2019:07:04 13:00:00")                    // 07-04 in UTC too
	put("2019-07-05 - Late", "2019:07:05 00:30:00", "2019:07:05 01:30:00")                         // past midnight: named by the calendar
	put("2019-07-04 - Right", "2019:07:04 21:00:00", "2019:07:04 22:00:00")
	put("2019-07-06 - Two days", "2019:07:04 21:00:00", "2019:07:04 22:00:00") // 07-05 in UTC: not this folder's date
	put("2018-07-05 - Year", "2019:07:04 21:00:00", "2019:07:04 22:00:00", "2019:07:04 22:10:00",
		"2019:07:04 22:20:00", "2019:07:04 22:30:00") // a year off: the mismatch wins

	sum := e.run(CheckFolderDates)
	got := map[string]Finding{}
	for _, f := range e.findings(CheckFolderDates, catalog.FindingOpen) {
		got[leafOf(f.Key)] = f
	}
	if len(got) != 3 {
		t.Fatalf("findings = %v", slices.Sorted(maps.Keys(got)))
	}
	party, trip, year := got["2019-07-05 - Party"], got["2019-07-05 - Lake trip"], got["2018-07-05 - Year"]
	if party.Reason != folderUTC || party.Group != groupUTC || party.OffsetDays != 1 || party.Outside != 3 || party.Total != 3 ||
		party.From != "2019-07-04" || party.To != "2019-07-04" || party.Suggest != "2019-07-04 - Party" || len(party.Samples) != 3 {
		t.Fatalf("Party = %+v", party)
	}
	if trip.Reason != folderUTC || trip.Outside != 2 || trip.Total != 6 || trip.Suggest != "2019-07-04 - Lake trip" || len(trip.Samples) != 2 {
		t.Fatalf("Lake trip = %+v", trip)
	}
	if year.Reason != folderMismatch || year.Group != groupYear || year.OffsetDays != 364 {
		t.Fatalf("Year = %+v", year)
	}
	if want := map[string]int{groupUTC: 2, groupYear: 1}; !maps.Equal(sum.Groups, want) {
		t.Fatalf("groups = %v; want %v", sum.Groups, want)
	}
}

func leafOf(p string) string {
	df, _ := folderOf(p + "/x.jpg")
	return df.name
}

func TestFolderDatesImpossible(t *testing.T) {
	e := newEnv(t)
	e.putDated("Archive/2019-13-01 - Typo/a.jpg", "Canon", "2019-01-13 12:00:00") // one file is enough
	e.putDated("Archive/2019-13-01 - Typo/b.jpg", "Canon", "2019-01-14 12:00:00")
	e.putDated("Archive/2020/2020-15 - Month/a.jpg", "", "2020-05-02 12:00:00")
	e.archive("Archive/2018-05-32 - Scans/a.png", png("IEND"), 0) // no date in any of its files
	// Handled on purpose, or no date at all.
	e.putDated("Archive/2007-09-31 - Party/a.jpg", "", "2007-10-01 12:00:00")
	e.putDated("Archive/2020-12-00/a.jpg", "", "2020-12-05 12:00:00")
	e.putDated("Archive/2019-00 - Unknown/a.jpg", "", "2019-03-05 12:00:00")
	e.putDated("Archive/2019-00-15 - Unknown/a.jpg", "", "2019-03-05 12:00:00")
	e.putDated("Archive/2019-20 - Season/a.jpg", "", "2019-11-05 12:00:00")
	e.putDated("Archive/2012-13 - Hockey/a.jpg", "", "2012-11-05 12:00:00")
	e.putDated("Archive/2015-18 - College/a.jpg", "", "2015-11-05 12:00:00")
	sum := e.run(CheckFolderDates)
	got := map[string]Finding{}
	for _, f := range e.findings(CheckFolderDates, catalog.FindingOpen) {
		got[fileOf(f.Key)] = f
	}
	if len(got) != 3 || sum.Groups[groupImpossible] != 3 || sum.Last.Checked != 6 {
		t.Fatalf("findings = %+v, groups %v, checked %d", got, sum.Groups, sum.Last.Checked)
	}
	f := got["2019-13-01 - Typo"]
	if f.Reason != folderImpossible || f.Group != groupImpossible || f.FolderDate != "2019-13-01" || f.Suggest != "2019-01-13 - Typo" ||
		f.From != "2019-01-13" || f.To != "2019-01-14" || f.Total != 2 || len(f.Samples) != 2 || len(f.Cameras) != 1 {
		t.Errorf("month 13 = %+v", f)
	}
	if f := got["2020-15 - Month"]; f.Suggest != "2020-05 - Month" {
		t.Errorf("a month folder suggests %q", f.Suggest)
	}
	if f := got["2018-05-32 - Scans"]; f.Suggest != "" || f.From != "" || f.Total != 0 || len(f.Samples) != 1 {
		t.Errorf("no dated file = %+v", f)
	}
	// Rename folder takes it, and a revert brings it back.
	ops := e.engine()
	in, _ := json.Marshal(RenameFolderInput{Date: "2019-01-13", Title: "Typo"})
	cs, err := ops.Preview(t.Context(), ActionRenameFolder, f.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := ops.Apply(t.Context(), cs.ID); err != nil || res.Done != 1 || !e.exists("Archive/2019-01-13 - Typo/a.jpg") {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	if sum := e.run(CheckFolderDates); sum.Open != 2 || sum.Fixed != 1 {
		t.Errorf("after the rename: %+v", sum)
	}
	if res, err := ops.Revert(t.Context(), cs.ID); err != nil || res.Done != 1 || !e.exists("Archive/2019-13-01 - Typo/a.jpg") {
		t.Errorf("revert: %+v, %v", res, err)
	}
	// The new name still has to be a real date.
	bad, _ := json.Marshal(RenameFolderInput{Date: "2019-13-02", Title: "Typo"})
	if _, err := ops.Preview(t.Context(), ActionRenameFolder, f.ID, bad); err == nil {
		t.Error("renamed to another date that can't exist")
	}
}

// videoAt is an MP4 whose header says at (zero: no date).
func videoAt(t *testing.T, at time.Time) []byte {
	t.Helper()
	s := mediatest.VideoSpec{Timescale: 1000, Duration: 2000, Width: 64, Height: 48, MediaTimescale: 30, SampleCount: 60, SampleDelta: 1}
	if !at.IsZero() {
		s.CreationTime = uint64(at.Unix() + 2082844800) // seconds since 1904
	}
	b, err := mediatest.MP4(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBadDatesVideos(t *testing.T) {
	e := newEnv(t)
	at := func(y int) time.Time { return time.Date(y, 7, 4, 12, 0, 0, 0, time.Local) }
	future := e.archive(lake19+"/future.mp4", videoAt(t, at(2031)), 0)
	reset := e.archive(lake19+"/reset.MOV", videoAt(t, at(2001)), 0)
	e.archive(lake19+"/fine.mp4", videoAt(t, at(2019)), 0)
	e.archive("Archive/2002-07-04 - Old/old.mp4", videoAt(t, at(2002)), 0)
	e.archive(lake19+"/undated.mp4", videoAt(t, time.Time{}), 0) // never listed
	sum := e.run(CheckBadDates)
	got := map[string]Finding{}
	for _, f := range e.findings(CheckBadDates, catalog.FindingOpen) {
		got[f.Key] = f
	}
	if len(got) != 2 || got[future].Reason != dateFuture || got[reset].Reason != dateReset || got[reset].Members[0].Capture != "2001-07-04T12:00:00" {
		t.Fatalf("findings = %+v", got)
	}
	if sum.Last.Checked != 4 {
		t.Errorf("checked %d; the undated video has no date to judge", sum.Last.Checked)
	}
}
