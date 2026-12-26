package checks

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// strays runs Stray photos and returns its open findings by file name.
func (e *env) strays() map[string]Finding {
	e.t.Helper()
	e.run(CheckStrayPhotos)
	out := map[string]Finding{}
	for _, f := range e.findings(CheckStrayPhotos, catalog.FindingOpen) {
		out[fileOf(f.Members[0].RelPath)] = f
	}
	return out
}

func fileOf(rel string) string { return rel[strings.LastIndex(rel, "/")+1:] }

const (
	lake19 = "Archive/2019/2019-08-10 - Lake"
	bday   = "Archive/2017/2017-03-11 - Birthday"
)

// The two gaps Folder/date mismatch leaves (MYPR-652): a few photos in a
// folder that is otherwise right, and a folder of too few files to judge.
func TestStrayPhotos(t *testing.T) {
	e := newEnv(t) // now is 2026-12-08
	for i := range 9 {
		e.putDated(fmt.Sprintf("%s/ok%d.jpg", lake19, i), "", fmt.Sprintf("2019-08-1%d 12:00:00", i))
	}
	for i := range 4 {
		e.putDated(fmt.Sprintf("%s/Capture/old%d.jpg", lake19, i), "", fmt.Sprintf("2015-07-04 14:0%d:00", i))
		e.putDated(fmt.Sprintf("%s/b%d.jpg", bday, i), "", fmt.Sprintf("2016-03-11 15:0%d:00", i))
	}
	got := e.strays()
	if len(got) != 8 {
		t.Fatalf("findings = %+v", got)
	}
	if e.run(CheckFolderDates).Open != 0 {
		t.Fatal("Folder/date mismatch lists one of these: the test no longer covers its gap")
	}
	f := got["old2.jpg"]
	sha := f.Members[0].SHA256
	if f.Key != lake19+"\n"+sha || f.Folder != lake19 || f.FolderDate != "2019-08-10" || f.From != "2015-07-04" ||
		f.Outside != 4 || f.Total != 13 || f.OffsetDays != 1498 || f.Members[0].Capture != "2015-07-04T14:02:00" || f.Fits != nil {
		t.Errorf("a stray = %+v", f)
	}
	if f := got["b0.jpg"]; f.Outside != 4 || f.Total != 4 || f.Folder != bday {
		t.Errorf("a folder with every file off = %+v", f)
	}
	// Checked again: the same findings, and a dismissal stays.
	if _, err := e.s.Dismiss(t.Context(), CheckStrayPhotos, []int64{f.ID}); err != nil {
		t.Fatal(err)
	}
	if sum := e.run(CheckStrayPhotos); sum.Open != 7 || sum.Dismissed != 1 || sum.Last.Checked != 17 {
		t.Errorf("after a dismissal: %+v, %+v", sum, sum.Last)
	}
	if _, err := e.s.Quarantine(t.Context(), CheckStrayPhotos, []Item{{ID: f.ID, Remove: []string{f.Members[0].RelPath}}}); err == nil {
		t.Error("a stray photo can be quarantined")
	}
}

func TestStrayPhotosNotListed(t *testing.T) {
	e := newEnv(t)
	// Within the folder's dates: a trip, the day before, a photo past midnight, a month folder's grace days.
	e.putDated(lake19+"/trip.jpg", "", "2019-09-10 12:00:00")
	e.putDated(lake19+"/before.jpg", "", "2019-08-09 12:00:00")
	e.putDated("Archive/2019-06-01 - Night/late.jpg", "", "2019-07-03 02:00:00") // 07-02 by the day cutoff: the last day covered
	e.putDated("Archive/2020-12 - Phone/newyear.jpg", "", "2021-01-01 12:00:00")
	// No date to compare: the folder's, or the file's.
	e.putDated("Archive/Scans/x.jpg", "", "1999-01-01 12:00:00")
	e.archive(lake19+"/undated.png", png("IEND"), 0)
	e.putDated("Archive/2021-22 - Season/team.jpg", "", "2015-11-01 12:00:00") // a range of years
	// Bad capture dates lists these.
	e.putDated(lake19+"/reset.jpg", "", "2000-01-01 00:03:00")
	e.putDated(lake19+"/future.jpg", "", "2032-01-01 12:00:00")
	// Folder/date mismatch lists these folders: the wrong year, and a date that can't exist.
	for i := range 5 {
		e.putDated(fmt.Sprintf("Archive/2014-07-04 - BBQ/%d.jpg", i), "", "2015-07-04 12:00:00")
	}
	e.putDated("Archive/2019-13-01 - Typo/x.jpg", "", "2019-01-13 12:00:00")
	if got := e.strays(); len(got) != 0 {
		t.Fatalf("findings = %+v", got)
	}
	if e.run(CheckBadDates).Open != 3 || e.run(CheckFolderDates).Open != 2 { // Scans/x.jpg reads as a reset too
		t.Errorf("the other checks: %+v, %+v", e.findings(CheckBadDates, catalog.FindingOpen), e.findings(CheckFolderDates, catalog.FindingOpen))
	}
	// The window is Folder/date mismatch's setting.
	if _, err := e.s.SetSettings(t.Context(), CheckFolderDates, Settings{Options: map[string]any{"span_days": float64(10)}}); err != nil {
		t.Fatal(err)
	}
	if got := e.strays(); len(got) != 2 || got["trip.jpg"].ID == 0 || got["late.jpg"].ID == 0 {
		t.Errorf("with a 10-day window: %+v", got)
	}
}

// A dated folder inside a season's (2021-22) is checked like any other, by
// both folder checks.
func TestSeasonFolders(t *testing.T) {
	e := newEnv(t)
	const season = "Archive/2021-22 - Season"
	e.putDated(season+"/2021-11-03 - Game/ok.jpg", "", "2021-11-03 12:00:00")
	e.putDated(season+"/2021-11-03 - Game/stray.jpg", "", "2020-02-02 12:00:00")
	for i := range 5 {
		e.putDated(fmt.Sprintf(season+"/2021-01-09 - Final/%d.jpg", i), "", "2022-01-09 12:00:00")
	}
	if got := e.strays(); len(got) != 1 || got["stray.jpg"].Folder != season+"/2021-11-03 - Game" {
		t.Errorf("strays = %+v", got)
	}
	e.run(CheckFolderDates)
	if ff := e.findings(CheckFolderDates, catalog.FindingOpen); len(ff) != 1 || ff[0].Folder != season+"/2021-01-09 - Final" || ff[0].Suggest != "2022-01-09 - Final" {
		t.Errorf("mismatches = %+v", ff)
	}
}

// Duplicate copies count, and copies of one file within a folder share its finding.
func TestStrayPhotosCopies(t *testing.T) {
	e := newEnv(t)
	e.putDated("Archive/2015-07-04 - BBQ/a.jpg", "", "2015-07-04 12:00:00")
	content := []byte("content of Archive/2015-07-04 - BBQ/a.jpg")
	sha := shaOf(content)
	e.copyOf(sha, lake19+"/Capture/a.jpg", content)
	e.copyOf(sha, lake19+"/a again.jpg", content)
	e.copyOf(sha, bday+"/a.jpg", content)
	e.run(CheckStrayPhotos)
	ff := e.findings(CheckStrayPhotos, catalog.FindingOpen)
	if len(ff) != 2 || ff[0].Folder != bday || ff[1].Folder != lake19 || ff[0].Key == ff[1].Key {
		t.Fatalf("findings = %+v", ff)
	}
	if f := ff[1]; len(f.Members) != 2 || f.Members[0].RelPath != lake19+"/Capture/a.jpg" || f.Members[1].RelPath != lake19+"/a again.jpg" ||
		f.Outside != 2 || f.Total != 2 || !slices.Equal(f.Fits, []string{"Archive/2015-07-04 - BBQ"}) {
		t.Errorf("two copies in one folder = %+v", f)
	}
}

func TestStrayPhotosSuggestedFolder(t *testing.T) {
	e := newEnv(t)
	put := func(folder, name, day string) { e.putDated("Archive/"+folder+"/"+name, "", day+" 12:00:00") }
	const wrong = "2010-01-01 - Wrong"
	// Named for the day; a month folder and a trip that hold photos from it.
	put("2015-07-04 - BBQ", "a.jpg", "2015-07-04")
	put("2015-07 - misc", "a.jpg", "2015-07-04")
	put("2015-07-01 - Trip", "a.jpg", "2015-07-04")
	put(wrong, "named.jpg", "2015-07-04")
	// Covered by BBQ and Trip, but neither is named for it or has a photo from it.
	put(wrong, "covered.jpg", "2015-07-20")
	// Only the month folder has photos from that day.
	put("2015-07 - misc", "b.jpg", "2015-07-25")
	put(wrong, "month.jpg", "2015-07-25")
	// Another folder with a stray from the same day doesn't cover it.
	put("2012-01-01 - Also wrong", "same.jpg", "2016-05-05")
	put(wrong, "nowhere.jpg", "2016-05-05")
	got := e.strays()
	for name, want := range map[string][]string{
		"named.jpg":   {"Archive/2015-07-04 - BBQ", "Archive/2015-07-01 - Trip", "Archive/2015-07 - misc"},
		"covered.jpg": nil,
		"month.jpg":   {"Archive/2015-07 - misc"},
		"nowhere.jpg": nil,
	} {
		if f, ok := got[name]; !ok || !slices.Equal(f.Fits, want) {
			t.Errorf("%s fits %q; want %q", name, f.Fits, want)
		}
	}
}

// Renaming a folder keeps its strays' dismissals (the key names the
// folder) and moves the folder others' suggestions name.
func TestStrayPhotosFollowARename(t *testing.T) {
	e := newEnv(t)
	const typo, right = "Archive/2019-08-10 - Trip", "Archive/2016-01-01 - Trip"
	for i := range 2 {
		e.putDated(fmt.Sprintf("%s/a%d.jpg", typo, i), "", "2016-01-01 12:00:00")
		e.putDated(fmt.Sprintf("%s/b%d.jpg", typo, i), "", "2018-05-05 12:00:00")
	}
	first := e.strays()
	if len(first) != 4 {
		t.Fatalf("findings = %+v", first)
	}
	if _, err := e.s.Dismiss(t.Context(), CheckStrayPhotos, []int64{first["b0.jpg"].ID, first["b1.jpg"].ID}); err != nil {
		t.Fatal(err)
	}
	e.putDated(typo+"/a2.jpg", "", "2016-01-01 13:00:00") // a fifth dated file: Folder/date mismatch judges the folder now
	e.run(CheckFolderDates)
	mm := findingOf(t, e.findings(CheckFolderDates, catalog.FindingOpen), typo)
	ops := e.engine()
	in, _ := json.Marshal(RenameFolderInput{Date: "2016-01-01", Title: "Trip"})
	cs, err := ops.Preview(t.Context(), ActionRenameFolder, mm.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := ops.Apply(t.Context(), cs.ID); err != nil || res.Done != 1 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	if got := e.strays(); len(got) != 0 {
		t.Errorf("open after the rename: %+v", got)
	}
	ff := e.findings(CheckStrayPhotos, catalog.FindingDismissed)
	if len(ff) != 2 || ff[0].Folder != right || ff[0].ID != first["b0.jpg"].ID && ff[0].ID != first["b1.jpg"].ID {
		t.Errorf("dismissed after the rename: %+v", ff)
	}
}
