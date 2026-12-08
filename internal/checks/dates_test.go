package checks

import (
	"fmt"
	"testing"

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
		{"Archive/a.jpg", "", "", 0, false},
	} {
		df, ok := folderOf(c.rel)
		if ok != c.ok || df.path != c.path || df.prefix != c.prefix || df.day != c.day {
			t.Errorf("folderOf(%q) = %+v, %v", c.rel, df, ok)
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
	// A wider span lets nothing new in, a dismissal stays.
	if _, err := e.s.Dismiss(t.Context(), CheckFolderDates, []int64{bbq.ID}); err != nil {
		t.Fatal(err)
	}
	if sum := e.run(CheckFolderDates); sum.Open != 1 || sum.Dismissed != 1 {
		t.Fatalf("after dismiss: %+v", sum)
	}
	if _, err := e.s.SetSettings(t.Context(), CheckFolderDates, Settings{Options: map[string]any{"span_days": 0}}); err == nil {
		t.Fatal("span_days 0 accepted")
	}
}
