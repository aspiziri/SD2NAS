package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

func TestRenamedFolder(t *testing.T) {
	for _, c := range []struct{ name, prefix, date, title, want, sep, oldTitle string }{
		{"2015-06-21 - Lake Chelan", "2015-06-21", "2015-06-18", "Lake Chelan", "2015-06-18 - Lake Chelan", " - ", "Lake Chelan"},
		{"2015-06-21 - Lake Chelan", "2015-06-21", "2015-06-18", "Chelan", "2015-06-18 - Chelan", " - ", "Lake Chelan"},
		{"2015-06-21 - Lake Chelan", "2015-06-21", "2015-06-18", "", "2015-06-18", " - ", "Lake Chelan"},
		{"2015-06-21_Lake", "2015-06-21", "2015-06-18", "Lake", "2015-06-18_Lake", "_", "Lake"},
		{"2015-06-21", "2015-06-21", "2015-06-18", "Lake", "2015-06-18 - Lake", "", ""},
		{"2020-12 - Phone", "2020-12", "2021-01", "Phone", "2021-01 - Phone", " - ", "Phone"},
		{"2020-12-00 Phone", "2020-12-00", "2021-01-00", "Phone", "2021-01-00 Phone", " ", "Phone"},
	} {
		sep, title := SplitFolderName(c.name, c.prefix)
		if sep != c.sep || title != c.oldTitle {
			t.Errorf("SplitFolderName(%q) = %q, %q; want %q, %q", c.name, sep, title, c.sep, c.oldTitle)
		}
		if got := RenamedFolder(c.name, c.prefix, c.date, c.title); got != c.want {
			t.Errorf("RenamedFolder(%q, %q, %q) = %q; want %q", c.name, c.date, c.title, got, c.want)
		}
	}
}

func TestValidFolderDate(t *testing.T) {
	for d, want := range map[string]bool{
		"2015-06-18": true, "2015-06": true, "2015-06-00": true, "2016-02-29": true,
		"2015-02-29": false, "2015-06-31": false, "2015-13": false, "2015-00-01": false, "15-06-18": false,
		"2015-6-18": false, "2015-06-18 ": false, "": false, "1899-01-01": false,
	} {
		if got := validFolderDate(d); got != want {
			t.Errorf("validFolderDate(%q) = %v", d, got)
		}
	}
}

func TestRewriteFinding(t *testing.T) {
	const from, to = "Archive/2015-06-21 - Lake", "Archive/2015-06-18 - Lake"
	data := Finding{Key: "abc", Folder: "Archive/Other\n" + from, Reason: "copies", Members: []Member{
		{SHA256: "abc", RelPath: "Archive/Other/a.jpg", Keep: true}, {SHA256: "abc", RelPath: from + "/Capture/a.jpg"},
		{SHA256: "abc", RelPath: "Archive/2015-06-21 - Lakeside/a.jpg"}}}
	b, _ := json.Marshal(data)
	f := catalog.Finding{ID: 7, CheckID: CheckDuplicates, Key: "abc", Folder: data.Folder, Data: string(b)}
	out, changed, err := RewriteFinding(f, from, to, true)
	if err != nil || !changed {
		t.Fatalf("RewriteFinding: %v, %v", changed, err)
	}
	var got Finding
	if err := json.Unmarshal([]byte(out.Data), &got); err != nil {
		t.Fatal(err)
	}
	paths := []string{got.Members[0].RelPath, got.Members[1].RelPath, got.Members[2].RelPath}
	if want := []string{"Archive/Other/a.jpg", to + "/Capture/a.jpg", "Archive/2015-06-21 - Lakeside/a.jpg"}; !slices.Equal(paths, want) {
		t.Errorf("members = %q; want %q (a folder whose name only starts the same stays)", paths, want)
	}
	if out.Folder != "Archive/Other\n"+to || got.Folder != out.Folder || out.Key != "abc" || !got.Members[0].Keep {
		t.Errorf("folder %q / %q, key %q", out.Folder, got.Folder, out.Key)
	}
	// A folder finding keyed by its path follows too; one naming nothing stays.
	ff := Finding{Key: from, Folder: from, Samples: []Member{{RelPath: from + "/a.jpg"}}}
	b, _ = json.Marshal(ff)
	out, changed, err = RewriteFinding(catalog.Finding{Key: from, Folder: from, Data: string(b)}, from, to, true)
	if err != nil || !changed || out.Key != to || !strings.Contains(out.Data, `"`+to+`/a.jpg"`) || strings.Contains(out.Data, from) {
		t.Errorf("folder finding: %+v, %v, %v", out, changed, err)
	}
	// A key of several parts (a stray photo's folder and content), and the folders it suggests.
	sf := Finding{Key: from + "\nabc", Folder: from, Members: []Member{{RelPath: from + "/a.jpg"}}, Fits: []string{"Archive/Other", from}}
	b, _ = json.Marshal(sf)
	out, changed, err = RewriteFinding(catalog.Finding{Key: sf.Key, Folder: from, Data: string(b)}, from, to, true)
	if err != nil || !changed || out.Key != to+"\nabc" || strings.Contains(out.Data, from) || !strings.Contains(out.Data, `"fits":["Archive/Other","`+to+`"]`) {
		t.Errorf("a stray photo: %+v, %v, %v", out, changed, err)
	}
	other := Finding{Key: "Archive/X\nabc", Folder: "Archive/X", Fits: []string{from}}
	b, _ = json.Marshal(other)
	out, changed, err = RewriteFinding(catalog.Finding{Key: other.Key, Folder: other.Folder, Data: string(b)}, from, to, true)
	if err != nil || !changed || out.Key != other.Key || !strings.Contains(out.Data, `"fits":["`+to+`"]`) {
		t.Errorf("only its suggestion moved: %+v, %v, %v", out, changed, err)
	}
	// A folder's name may hold a newline: its key and folder still move whole.
	const odd = "Archive/2015-06-21\nLake"
	b, _ = json.Marshal(Finding{Key: odd, Folder: odd})
	out, changed, err = RewriteFinding(catalog.Finding{Key: odd, Folder: odd, Data: string(b)}, odd, to, true)
	if err != nil || !changed || out.Key != to || out.Folder != to {
		t.Errorf("a newline in the name: %+v, %v, %v", out, changed, err)
	}
	if _, changed, err := RewriteFinding(catalog.Finding{Key: "x", Folder: "Archive/X", Data: `{"members":[]}`}, from, to, true); changed || err != nil {
		t.Errorf("a finding naming nothing: %v, %v", changed, err)
	}
	// A file move moves that file only.
	out, changed, err = RewriteFinding(f, from+"/Capture/a.jpg", from+"/Capture/b.jpg", false)
	if err != nil || !changed || !strings.Contains(out.Data, from+"/Capture/b.jpg") || out.Folder != f.Folder {
		t.Errorf("a file move: %+v, %v, %v", out, changed, err)
	}
}

// A folder/date finding lists the folder's dated files by camera, and
// survives as fixed when the next run no longer finds it.
func TestFolderDatesCamerasAndFixed(t *testing.T) {
	e := newEnv(t)
	n := 0
	put := func(folder, model, when string, count int) {
		for i := range count {
			n++
			b, err := mediatest.JPEG(mediatest.ExifSpec{Make: "GoPro", Model: model, DateTimeOriginal: fmt.Sprintf(when, 21+i%3)})
			if err != nil {
				t.Fatal(err)
			}
			e.archive(fmt.Sprintf("Archive/%s/IMG_%04d.jpg", folder, n), append(b, fmt.Sprint(n)...), 0)
		}
	}
	put("2015-06-21 - Lake Chelan", "HERO3", "2010:01:%02d 12:00:00", 6)
	put("2015-06-21 - Lake Chelan", "HERO4", "2015:06:%02d 09:00:00", 2)
	e.run(CheckFolderDates)
	ff := e.findings(CheckFolderDates, catalog.FindingOpen)
	if len(ff) != 1 {
		t.Fatalf("findings = %+v", ff)
	}
	want := []Camera{{Camera: "GoPro HERO3", Files: 6, From: "2010-01-21", To: "2010-01-23"}, {Camera: "GoPro HERO4", Files: 2, From: "2015-06-21", To: "2015-06-22"}}
	if !slices.Equal(ff[0].Cameras, want) {
		t.Fatalf("cameras = %+v; want %+v", ff[0].Cameras, want)
	}
	// Fixed the way an applied change marks it, while the folder is still
	// there with the same mismatch (a fix that didn't take, or the problem
	// came back): the next run lists it again as a new open finding, and
	// the fixed one stays with its change.
	ctx := t.Context()
	cs, err := e.db.AddChangeset(ctx, catalog.Changeset{Action: ActionRenameFolder, CheckID: CheckFolderDates, FindingID: ff[0].ID,
		FindingKey: ff[0].Key, Title: "Renamed folder", CreatedAt: e.now,
		Steps: []catalog.ChangeStep{{Op: catalog.OpRename, Dir: true, From: ff[0].Key, To: "Archive/2015-06-18 - Lake Chelan"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetChangesetState(ctx, cs, catalog.ChangePlanned, catalog.ChangeApplying); err != nil {
		t.Fatal(err)
	}
	if err := e.db.FinishChangeset(ctx, cs, catalog.ChangeApplying, catalog.ChangeApplied, e.now); err != nil {
		t.Fatal(err)
	}
	if sum := e.run(CheckFolderDates); sum.Fixed != 1 || sum.Open != 1 {
		t.Fatalf("after a run: %+v; want one fixed and one open", sum)
	}
	fixed, _, err := e.s.Findings(ctx, CheckFolderDates, catalog.FindingFixed)
	if err != nil || len(fixed) != 1 || fixed[0].ID != ff[0].ID || fixed[0].Change == nil || fixed[0].Change.ID != cs || fixed[0].Key != ff[0].Key {
		t.Fatalf("fixed findings: %+v, %v; want the old one, with its change and its own key shown", fixed, err)
	}
	open := e.findings(CheckFolderDates, catalog.FindingOpen)
	if len(open) != 1 || open[0].ID == ff[0].ID || open[0].Key != ff[0].Key {
		t.Fatalf("open findings: %+v; want a new finding for the same folder", open)
	}
}

// A run waits before it reads the catalog while a change to the archive is
// being applied (Busy), so it never stores findings with the paths the
// change is moving.
func TestRunWaitsBeforeReadingWhileBusy(t *testing.T) {
	e := newEnv(t)
	b, err := mediatest.JPEG(mediatest.ExifSpec{Make: "Apple", Model: "iPhone 6", DateTimeOriginal: "2015:06:18 10:00:00"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		e.archive(fmt.Sprintf("Archive/2015-06-21 - Lake/IMG_%04d.jpg", i), append(slices.Clone(b), fmt.Sprint(i)...), 0)
	}
	e.busy.Store(true)
	if ok, err := e.s.Run(CheckFolderDates); err != nil || !ok {
		t.Fatalf("run: %v, %v", ok, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := e.s.Status()
		if st.Running != nil && st.Running.PausedBy == "busy" {
			if st.Running.Phase != PhaseIndex || st.Running.Done != 0 {
				t.Fatalf("waiting in %s with %d done; want it to wait before reading anything", st.Running.Phase, st.Running.Done)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run never waited: %+v", st.Running)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if metas, err := e.db.AssetMetas(t.Context()); err != nil || len(metas) != 0 {
		t.Fatalf("headers read while waiting: %d, %v", len(metas), err)
	}
	e.busy.Store(false)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := e.s.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if sum, _ := e.s.Summary(CheckFolderDates); sum.Open != 1 {
		t.Errorf("after the wait: %+v", sum)
	}
}
