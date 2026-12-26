package checks

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

func TestFormatShift(t *testing.T) {
	for secs, want := range map[int64]string{
		1974*86400 + 3*3600: "+1974 days 3:00:00", -5: "-0:00:05", 86400 + 61: "+1 day 0:01:01", -(2*86400 + 3600): "-2 days 1:00:00",
	} {
		if got := FormatShift(secs); got != want {
			t.Errorf("FormatShift(%d) = %q, want %q", secs, got, want)
		}
	}
	if got := exifShift(-(1974*86400 + 3*3600 + 61)); got != "0:0:1974 3:1:1" {
		t.Errorf("exifShift = %q", got)
	}
}

// A date and a time stored apart (IPTC's DateCreated and TimeCreated) are
// each moved by exiftool's rule; together they must move by the shift, so
// a shift that takes the time past midnight is refused.
// A refusal names every difference, never "and N others" (MYPR-588: the
// owner's log said "and 1 other difference" without saying which).
func TestCompareTagsListsEveryDifference(t *testing.T) {
	before := map[string]any{"Casio:PreviewImageStart": json.Number("2286"), "IFD0:Make": "CASIO COMPUTER CO.,LTD.",
		"IFD0:Model": "EX-Z750", "ExifIFD:DateTimeOriginal": "2005:01:01 10:00:00"}
	after := map[string]any{"Casio:PreviewImageStart": json.Number("2286"), "IFD0:Make": "x", "IFD0:Model": "y",
		"ExifIFD:DateTimeOriginal": "2005:01:01 10:00:00"}
	want := "IFD0:Make changed from CASIO COMPUTER CO.,LTD. to x; IFD0:Model changed from EX-Z750 to y."
	if got := compareTags(before, after, 3600); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestCompareTagsPairs(t *testing.T) {
	before := map[string]any{"IPTC:DateCreated": "2004:02:26", "IPTC:TimeCreated": "22:30:00+01:00"}
	ok := map[string]any{"IPTC:DateCreated": "2004:02:26", "IPTC:TimeCreated": "23:30:00+01:00"}
	if got := compareTags(before, ok, 3600); got != "" {
		t.Errorf("+1:00:00: %q", got)
	}
	past := map[string]any{"IPTC:DateCreated": "2004:02:26", "IPTC:TimeCreated": "00:30:00+01:00"}
	if got := compareTags(before, past, 2*3600); !strings.Contains(got, "IPTC:DateCreated and IPTC:TimeCreated would end up a day apart") {
		t.Errorf("+2:00:00 past midnight: %q", got)
	}
	days := map[string]any{"IPTC:DateCreated": "2008:04:05", "IPTC:TimeCreated": "22:30:00+01:00"}
	if got := compareTags(before, days, 1500*86400); got != "" {
		t.Errorf("+1500 days: %q", got)
	}
}

func TestCompareTags(t *testing.T) {
	const hour = 3600
	before := map[string]any{
		"ExifIFD:DateTimeOriginal": "2010:01:21 10:05:33", "XMP-xmp:CreateDate": "2010:01:21 10:05:33.12+02:00",
		"IFD0:Make": "GoPro", "GPS:GPSDateStamp": "2010:01:21", "ExifTool:ExifToolVersion": json.Number("13.30"),
		"ICC_Profile:ProfileDateTime": "2017:07:07 13:22:32",
	}
	shifted := func(over map[string]any) map[string]any {
		out := map[string]any{"ExifIFD:DateTimeOriginal": "2010:01:21 13:05:33", "XMP-xmp:CreateDate": "2010:01:21 13:05:33.12+02:00",
			"IFD0:Make": "GoPro", "GPS:GPSDateStamp": "2010:01:21", "ExifTool:ExifToolVersion": json.Number("12.76"),
			"ICC_Profile:ProfileDateTime": "2017:07:07 13:22:32"}
		for k, v := range over {
			if v == nil {
				delete(out, k)
				continue
			}
			out[k] = v
		}
		return out
	}
	for name, c := range map[string]struct {
		after map[string]any
		secs  int64
		want  string // "" = accepted; else a part of the reason
	}{
		"shifted":              {shifted(nil), 3 * hour, ""},
		"wrong amount":         {shifted(nil), 2 * hour, "not by +2:00:00"},
		"zone changed":         {shifted(map[string]any{"XMP-xmp:CreateDate": "2010:01:21 13:05:33.12+03:00"}), 3 * hour, "XMP-xmp:CreateDate changed"},
		"other tag changed":    {shifted(map[string]any{"IFD0:Make": "Tampered"}), 3 * hour, "IFD0:Make changed from GoPro to Tampered"},
		"tag added":            {shifted(map[string]any{"IFD0:Software": "x"}), 3 * hour, "IFD0:Software was added"},
		"tag gone":             {shifted(map[string]any{"IFD0:Make": nil}), 3 * hour, "IFD0:Make is gone"},
		"date only, part day":  {shifted(map[string]any{"GPS:GPSDateStamp": "2010:01:22"}), 3 * hour, "not as a shift of +3:00:00 moves it"},
		"date only, whole day": {shifted(map[string]any{"ExifIFD:DateTimeOriginal": "2010:01:22 10:05:33", "XMP-xmp:CreateDate": "2010:01:22 10:05:33.12+02:00", "GPS:GPSDateStamp": "2010:01:22"}), 86400, ""},
	} {
		got := compareTags(before, c.after, c.secs)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// putDated archives a file at rel with its header already read: its
// capture time (wall clock) and camera.
func (e *env) putDated(rel, camera, at string) {
	e.t.Helper()
	sha := e.archive(rel, []byte("content of "+rel), 0)
	ct, err := time.ParseInLocation("2006-01-02 15:04:05", at, time.Local)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.db.PutAssetMeta(e.t.Context(), catalog.AssetMeta{SHA256: sha, Reader: headerReader, ReadAt: e.now,
		CaptureTime: ct, CaptureSource: string(media.SourceExif), Camera: camera}); err != nil {
		e.t.Fatal(err)
	}
}

// lakeShift archives a Lake Chelan-shaped folder with its headers read:
// GoPro files whose clock was reset, a RAW from it, and an iPhone photo.
func (e *env) lakeShift() (folder string, finding Finding) {
	e.t.Helper()
	folder = "Archive/2015-06-21 - Lake Chelan"
	put := func(name, camera, at string) { e.putDated(folder+"/"+name, camera, at) }
	put("2010-01-21 10.05.33.JPG", "GoPro HERO3", "2010-01-21 10:05:33")
	put("2010-01-21 10.05.33.ARW", "GoPro HERO3", "2010-01-21 10:05:33") // stands in for a RAW of that camera
	put("2010-01-21 10.06.00.JPG", "GoPro HERO3", "2010-01-21 10:06:00")
	put("GOPR0009.JPG", "GoPro HERO3", "2010-01-21 10:07:00")
	put("2010-01-21 10.08.00.JPG", "GoPro HERO3", "2010-01-21 10:08:00") // a pair, both shifted: neither renamed
	put("2010-01-21 10.08.00.MP4", "GoPro HERO3", "2010-01-21 10:08:00")
	// Its new stem is a Live Photo's (catalogued HEIC, MOV on disk only): it takes -1, never a false pair.
	put("2010-01-21 10.11.00.JPG", "GoPro HERO3", "2010-01-21 10:11:00")
	put("2015-06-18 13.11.00.HEIC", "Apple iPhone 6", "2015-06-18 13:11:00")
	e.write(folder+"/2015-06-18 13.11.00.MOV", []byte("a Live Photo's MOV the index doesn't list yet"))
	// A file the index doesn't list yet holds its new name: -1, not a refused preview.
	put("2010-01-21 10.12.00.JPG", "GoPro HERO3", "2010-01-21 10:12:00")
	e.write(folder+"/2015-06-18 13.12.00.JPG", []byte("copied in over SMB since the last scan"))
	put("2010-01-21 10.09.00.JPG", "GoPro HERO3", "2010-01-21 10:09:00")
	e.write(folder+"/2010-01-21 10.09.00.xmp", []byte("a sidecar the index doesn't list"))
	put("IMG_0001.JPG", "Apple iPhone 6", "2015-06-18 14:22:01")
	// A file already named the new time of a GoPro photo: its new name takes -1.
	put("2015-06-18 13.06.00.JPG", "Apple iPhone 6", "2015-06-18 13:06:00")
	e.run(CheckFolderDates)
	return folder, findingOf(e.t, e.findings(CheckFolderDates, catalog.FindingOpen), folder)
}

func shiftIn(camera string, secs int64, ref, actual string) json.RawMessage {
	b, _ := json.Marshal(ShiftTimesInput{Camera: &camera, Seconds: &secs, Reference: ref, Actual: actual})
	return b
}

func TestShiftTimesPlan(t *testing.T) {
	e := newEnv(t)
	folder, f := e.lakeShift()
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
	ctx := t.Context()
	fin := catalog.Finding{ID: f.ID, Key: f.Key}
	got, err := d.inspect(ctx, archiveops.PlanRequest{Finding: fin})
	if err != nil {
		t.Fatal(err)
	}
	in := got.(ShiftInspect)
	if len(in.Cameras) != 2 || in.Cameras[0].Camera != "GoPro HERO3" || len(in.Cameras[0].Files) != 9 || in.Cameras[0].Shiftable != 8 {
		t.Fatalf("inspect: %+v", in)
	}
	const secs = 1974*86400 + 3*3600
	plan, err := d.plan(ctx, archiveops.PlanRequest{Finding: fin, Input: shiftIn("GoPro HERO3", secs, folder+"/2010-01-21 10.05.33.JPG", "2015-06-18T13:05:33")})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"2010-01-21 10.05.33.JPG": "2010-01-21 10.05.33.JPG",   // its RAW isn't rewritten: neither half is renamed alone
		"2010-01-21 10.06.00.JPG": "2015-06-18 13.06.00-1.JPG", // the new name is taken by the iPhone photo
		"GOPR0009.JPG":            "GOPR0009.JPG",
		"2010-01-21 10.08.00.JPG": "2010-01-21 10.08.00.JPG", // a pair is never renamed: the engine shifts each half on its own
		"2010-01-21 10.08.00.MP4": "2010-01-21 10.08.00.MP4",
		"2010-01-21 10.09.00.JPG": "2010-01-21 10.09.00.JPG",   // its sidecar would be left behind
		"2010-01-21 10.11.00.JPG": "2015-06-18 13.11.00-1.JPG", // 13.11.00 is a Live Photo's stem
		"2010-01-21 10.12.00.JPG": "2015-06-18 13.12.00-1.JPG", // 13.12.00.JPG is on disk, not yet indexed
	}
	if len(plan.Steps) != len(want) {
		t.Fatalf("steps: %+v", plan.Steps)
	}
	for _, s := range plan.Steps {
		if s.Op != catalog.OpRewrite || want[path.Base(s.From)] != path.Base(s.To) {
			t.Errorf("step %s -> %s (%s)", s.From, s.To, s.Op)
		}
	}
	notes := map[string]string{}
	for _, s := range plan.Steps {
		notes[path.Base(s.From)] = s.Note
	}
	if n := notes["2010-01-21 10.05.33.JPG"]; n != "2010-01-21 10:05:33 → 2015-06-18 13:05:33 · name kept: it has a partner with the same name (2010-01-21 10.05.33.ARW)" {
		t.Errorf("note: %q", n)
	}
	if n := notes["2010-01-21 10.09.00.JPG"]; !strings.Contains(n, "name kept: it has a partner with the same name (2010-01-21 10.09.00.xmp)") {
		t.Errorf("sidecar note: %q", n)
	}
	if n := notes["2010-01-21 10.08.00.MP4"]; !strings.Contains(n, "name kept: it has a partner with the same name (2010-01-21 10.08.00.JPG)") {
		t.Errorf("pair note: %q", n)
	}
	if n := notes["2010-01-21 10.06.00.JPG"]; strings.Contains(n, "name kept") {
		t.Errorf("renamed note: %q", n)
	}
	if len(plan.Left) != 1 || !strings.HasSuffix(plan.Left[0].Path, ".ARW") || !strings.Contains(plan.Left[0].Reason, "RAW") {
		t.Errorf("left: %+v; want the RAW", plan.Left)
	}
	if !strings.Contains(plan.Title, "8 files from GoPro HERO3 by +1974 days 3:00:00") {
		t.Errorf("title: %q", plan.Title)
	}
	for name, input := range map[string]json.RawMessage{
		"no camera":        json.RawMessage(`{"seconds": 5}`),
		"unknown camera":   shiftIn("Nikon", secs, "", ""),
		"zero":             shiftIn("GoPro HERO3", 0, "", ""),
		"too far":          shiftIn("GoPro HERO3", 101*366*86400, "", ""),
		"past 2099":        shiftIn("GoPro HERO3", 95*366*86400, "", ""),
		"reference off":    shiftIn("GoPro HERO3", secs+1, folder+"/2010-01-21 10.05.33.JPG", "2015-06-18T13:05:33"),
		"other camera ref": shiftIn("GoPro HERO3", secs, folder+"/IMG_0001.JPG", "2015-06-18T13:05:33"),
	} {
		if _, err := d.plan(ctx, archiveops.PlanRequest{Finding: fin, Input: input}); !errors.Is(err, archiveops.ErrBadRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// In a folder with Capture One traces, or one the owner said never to
// rename files in, Shift times still shifts the contents but keeps every
// name, as phase 2's renames would ask first (MYPR-587).
func TestShiftTimesKeepsNamesWhereRenamesAsk(t *testing.T) {
	for name, set := range map[string]func(e *env, folder string){
		"Capture One": func(e *env, folder string) { e.write(folder+"/Capture/Session.cosessiondb", []byte("db")) },
		"never":       func(e *env, folder string) { _ = e.db.SetRenameNever(e.t.Context(), folder, true, e.now) },
	} {
		name := name
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			folder, f := e.lakeShift()
			set(e, folder)
			d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
			plan, err := d.plan(t.Context(), archiveops.PlanRequest{Finding: catalog.Finding{ID: f.ID, Key: f.Key},
				Input: shiftIn("GoPro HERO3", 1974*86400+3*3600, "", "")})
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range plan.Steps {
				want := map[string]string{"Capture One": "Capture One files", "never": "never to rename"}[name]
				stamped := strings.HasPrefix(path.Base(s.From), "2010-")
				if s.To != s.From || stamped && !strings.Contains(s.Note, want) && !strings.Contains(s.Note, "has a partner") {
					t.Errorf("%s -> %s (%s)", s.From, s.To, s.Note)
				}
			}
			if len(plan.Steps) != 8 {
				t.Errorf("steps: %d; want the contents still shifted", len(plan.Steps))
			}
		})
	}
	// A sub-folder that is a session of its own (sessionFolder) is decided
	// on its own: its Capture One traces, or the owner's "never", keep its
	// names while the outer folder's files are renamed.
	t.Run("sub-folders", func(t *testing.T) {
		e := newEnv(t)
		folder, f := e.lakeShift()
		e.putDated(folder+"/GoPro/2010-01-21 10.20.00.JPG", "GoPro HERO3", "2010-01-21 10:20:00")
		e.write(folder+"/GoPro/GoPro.cosessiondb", []byte("db"))
		e.putDated(folder+"/Nikon/2010-01-21 10.21.00.JPG", "GoPro HERO3", "2010-01-21 10:21:00")
		if err := e.db.SetRenameNever(t.Context(), folder+"/Nikon", true, e.now); err != nil {
			t.Fatal(err)
		}
		e.putDated(folder+"/Free/2010-01-21 10.22.00.JPG", "GoPro HERO3", "2010-01-21 10:22:00")
		d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
		plan, err := d.plan(t.Context(), archiveops.PlanRequest{Finding: catalog.Finding{ID: f.ID, Key: f.Key},
			Input: shiftIn("GoPro HERO3", 1974*86400+3*3600, "", "")})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]archiveops.Step{}
		for _, s := range plan.Steps {
			got[strings.TrimPrefix(s.From, folder+"/")] = s
		}
		if s := got["GoPro/2010-01-21 10.20.00.JPG"]; s.To != s.From || !strings.Contains(s.Note, "Capture One files (2015-06-21 - Lake Chelan/GoPro/GoPro.cosessiondb)") {
			t.Errorf("GoPro/: %s (%s)", s.To, s.Note)
		}
		if s := got["Nikon/2010-01-21 10.21.00.JPG"]; s.To != s.From || !strings.Contains(s.Note, "never to rename") {
			t.Errorf("Nikon/: %s (%s)", s.To, s.Note)
		}
		if s := got["Free/2010-01-21 10.22.00.JPG"]; s.To != folder+"/Free/2015-06-18 13.22.00.JPG" {
			t.Errorf("Free/: %s (%s)", s.To, s.Note)
		}
		if s := got["2010-01-21 10.06.00.JPG"]; s.To == s.From {
			t.Errorf("the outer folder's files keep their names too: %s", s.Note)
		}
	})
}

// A copy whose picture differs from the original's is refused, even when
// its tags are right; the same picture passes and its dHash is recorded.
func TestShiftVerifyComparesPictures(t *testing.T) {
	needExiftool(t)
	e := newEnv(t)
	ctx := t.Context()
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "shift", "gopro.JPG"))
	if err != nil {
		t.Fatal(err)
	}
	rel := "Archive/2015-06-21 - Lake Chelan/2010-01-21 10.05.33.JPG"
	oldSHA := e.archive(rel, src, 0)
	const secs = 3600
	d := shiftDeps{db: e.db, now: func() time.Time { return e.now }}
	cs := catalog.Changeset{ID: 1, Input: string(shiftIn("GoPro HERO3+ Black Edition", secs, "", ""))}
	st := catalog.ChangeStep{Seq: 1, From: rel, To: rel, SHA256: oldSHA}
	args, err := d.args(cs, st, readTags(t, filepath.Join(e.photos, rel)))
	if err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(t.TempDir(), "copy.JPG")
	if out, err := exec.Command("exiftool", append(args, "-o", cp, filepath.Join(e.photos, rel))...).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v %s", err, out)
	}
	b, _ := os.ReadFile(cp)
	newSHA := shaOf(b)
	tagsOf := func(p string) map[string]any {
		out, err := exec.Command("exiftool", "-j", "-a", "-G1", "-n", p).Output()
		if err != nil {
			t.Fatal(err)
		}
		var all []map[string]any
		if err := json.Unmarshal(out, &all); err != nil {
			t.Fatal(err)
		}
		for k := range all[0] {
			if strings.HasPrefix(k, "System:") || k == "SourceFile" {
				delete(all[0], k)
			}
		}
		return all[0]
	}
	req := archiveops.VerifyRequest{Changeset: cs, Step: st, Original: filepath.Join(e.photos, rel), Copy: cp, NewSHA256: newSHA,
		Before: tagsOf(filepath.Join(e.photos, rel)), After: tagsOf(cp), Tags: readTags(t, filepath.Join(e.photos, rel))}
	stripes := image.NewGray(image.Rect(0, 0, 90, 80))
	for x := range 90 {
		for y := range 80 {
			stripes.SetGray(x, y, color.Gray{Y: uint8(x * 255 / 90)})
		}
	}
	same, other := encode(t, scene(10, 10), 90), encode(t, stripes, 90)
	for name, c := range map[string]struct {
		pics map[string][]byte
		want string
	}{
		"same picture":      {map[string][]byte{oldSHA: same, newSHA: same}, ""},
		"different picture": {map[string][]byte{oldSHA: same, newSHA: other}, "its picture changed"},
		"no thumbnail":      {map[string][]byte{oldSHA: same}, "can't be compared"},
	} {
		d.thumbs = &fakeThumbs{dir: t.TempDir(), pics: c.pics}
		v, err := d.verify(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.want == "" && (v.Why != "" || v.Meta.DHash == "" || v.Meta.Camera != "GoPro HERO3+ Black Edition") ||
			c.want != "" && !strings.Contains(v.Why, c.want) {
			t.Errorf("%s: %+v", name, v)
		}
	}
	d.thumbs = nil
	if v, _ := d.verify(ctx, req); !strings.Contains(v.Why, "can't render thumbnails") {
		t.Errorf("without a renderer: %+v", v)
	}
	// So is one whose GPS time moved with the rest.
	gps := req
	gps.Before, gps.After = maps.Clone(req.Before), maps.Clone(req.After)
	gps.Before["XMP-exif:GPSDateTime"], gps.After["XMP-exif:GPSDateTime"] = "2010:01:21 18:05:33Z", "2010:01:21 19:05:33Z"
	d.thumbs = &fakeThumbs{dir: t.TempDir(), pics: map[string][]byte{oldSHA: same, newSHA: same}}
	if v, _ := d.verify(ctx, gps); !strings.Contains(v.Why, "GPS time must stay") {
		t.Errorf("GPS time moved: %+v", v)
	}
	// A copy whose capture time didn't move by the shift is refused.
	cs.Input = string(shiftIn("GoPro HERO3+ Black Edition", 2*secs, "", ""))
	req.Changeset = cs
	d.thumbs = &fakeThumbs{dir: t.TempDir(), pics: map[string][]byte{oldSHA: same, newSHA: same}}
	if v, _ := d.verify(ctx, req); !strings.Contains(v.Why, "not by") {
		t.Errorf("wrong shift: %+v", v)
	}
}

func needExiftool(t *testing.T) {
	t.Helper()
	needTool(t, "exiftool")
}

func needTool(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		if os.Getenv("SD2NAS_REQUIRE_TOOLS") == "1" {
			t.Fatalf("%s is required (SD2NAS_REQUIRE_TOOLS=1): %v", name, err)
		}
		t.Skipf("%s is not installed: %v", name, err)
	}
}

// A rewrite's original in quarantine is restored only by its change's Revert.
func TestRestoreRefusesAChangesOriginal(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	q := catalog.QuarantineRoot + "2026-12-08/x/a.jpg"
	e.write(q, []byte("original"))
	e.archive("Archive/x/a.jpg", []byte("edited"), 0)
	f := catalog.QuarantineFile{ID: 7, CheckID: ShiftTimesLabel, RelPath: "Archive/x/a.jpg", QPath: q, SHA256: shaOf([]byte("original")),
		Size: 8, ChangesetID: 3}
	why, err := e.s.restoreFile(ctx, f)
	if err != nil || !strings.Contains(why, "Shift times change") || !strings.Contains(why, "Revert") {
		t.Errorf("restore: %q, %v", why, err)
	}
	if !e.exists(q) {
		t.Error("the original left quarantine")
	}
}

// A video's copy must carry the same media data (mdat) as its original:
// a copy whose samples differ is refused, even with every tag right.
func TestShiftVerifyComparesVideoData(t *testing.T) {
	needExiftool(t)
	e := newEnv(t)
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "shift", "gopro.MP4"))
	if err != nil {
		t.Fatal(err)
	}
	rel := "Archive/2015-06-21 - Lake Chelan/GOPR0003.MP4"
	oldSHA := e.archive(rel, src, 0)
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
	cs := catalog.Changeset{ID: 1, Input: string(shiftIn("GoPro HERO3+ Black Edition", 3600, "", ""))}
	st := catalog.ChangeStep{Seq: 1, From: rel, To: rel, SHA256: oldSHA}
	args, err := d.args(cs, st, readTags(t, filepath.Join(e.photos, rel)))
	if err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(t.TempDir(), "copy.MP4")
	if out, err := exec.Command("exiftool", append(args, "-o", cp, filepath.Join(e.photos, rel))...).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v %s", err, out)
	}
	orig, err1 := mdatHash(filepath.Join(e.photos, rel))
	got, err2 := mdatHash(cp)
	if err := errors.Join(err1, err2); err != nil || orig != got {
		t.Fatalf("mdat of the shifted copy: %s, original %s, %v", got, orig, err)
	}
	tagsOf := func(p string) map[string]any {
		out, err := exec.Command("exiftool", "-j", "-a", "-G1", "-n", p).Output()
		if err != nil {
			t.Fatal(err)
		}
		var all []map[string]any
		if err := json.Unmarshal(out, &all); err != nil {
			t.Fatal(err)
		}
		for k := range all[0] {
			if strings.HasPrefix(k, "System:") || k == "SourceFile" {
				delete(all[0], k)
			}
		}
		return all[0]
	}
	verify := func() archiveops.Verified {
		b, _ := os.ReadFile(cp)
		v, err := d.verify(t.Context(), archiveops.VerifyRequest{Changeset: cs, Step: st, Original: filepath.Join(e.photos, rel), Copy: cp,
			NewSHA256: shaOf(b), Before: tagsOf(filepath.Join(e.photos, rel)), After: tagsOf(cp), Tags: readTags(t, filepath.Join(e.photos, rel))})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := verify(); v.Why != "" {
		t.Fatalf("a good copy: %+v", v)
	}
	// One byte of the samples changes: the tags are all still right.
	b, _ := os.ReadFile(cp)
	i := strings.Index(string(b), "mdat")
	if i < 0 {
		t.Fatal("no mdat")
	}
	b[i+4+100] ^= 0xff
	if err := os.WriteFile(cp, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if v := verify(); !strings.Contains(v.Why, "video data (mdat) changed") {
		t.Errorf("a copy with other samples: %+v", v)
	}
	// Not an MP4 at all.
	if _, err := mdatHash(filepath.Join("..", "..", "testdata", "shift", "gopro.JPG")); err == nil {
		t.Error("mdatHash of a JPEG")
	}
}

// readTags reads p's tags as the engine does (archiveops.TagArgs).
func readTags(t *testing.T, p string) archiveops.Tags {
	t.Helper()
	out, err := exec.Command("exiftool", append(append([]string{}, archiveops.TagArgs...), p)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	tags, err := archiveops.ParseTags(out)
	if err != nil || len(tags) != 1 {
		t.Fatalf("tags of %s: %v", p, err)
	}
	return tags[0]
}

// Shift times names each date and time tag it moves (no "time:all"
// wildcard, which exiftool expands again for every file: seconds a file on
// a NAS), GPS and the other kept groups left out.
func TestShiftArgsNameTheTags(t *testing.T) {
	needExiftool(t)
	d := shiftDeps{}
	cs := catalog.Changeset{ID: 1, Input: string(shiftIn("Apple iPhone 6", -3600, "", ""))}
	args, err := d.args(cs, catalog.ChangeStep{}, readTags(t, filepath.Join("..", "..", "testdata", "shift", "iphone.JPG")))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-q", "-P", "-wm", "w", "-api", "LargeFileSupport=1",
		"-ExifIFD:CreateDate-=0:0:0 1:0:0", "-ExifIFD:DateTimeOriginal-=0:0:0 1:0:0", "-IFD0:ModifyDate-=0:0:0 1:0:0",
		"-XMP-photoshop:DateCreated-=0:0:0 1:0:0", "-XMP-xmp:CreateDate-=0:0:0 1:0:0", "-XMP-x:XMPToolkit<XMP-x:XMPToolkit"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Errorf("args:\n%q\nwant\n%q", args, want)
	}
	mov, err := d.args(cs, catalog.ChangeStep{}, readTags(t, filepath.Join("..", "..", "testdata", "shift", "iphone.MOV")))
	if err != nil || !slices.Contains(mov, "-Keys:CreationDate-=0:0:0 1:0:0") || !slices.Contains(mov, "-Track1:TrackCreateDate-=0:0:0 1:0:0") ||
		slices.ContainsFunc(mov, func(a string) bool { return strings.Contains(a, "time:all") }) {
		t.Errorf("MOV args: %q, %v", mov, err)
	}
	if _, err := d.args(cs, catalog.ChangeStep{}, archiveops.Tags{"IFD0:Make": {Group0: "EXIF", Group2: "Camera", Value: "Apple"}}); err == nil {
		t.Error("a file with no date to shift got arguments")
	}
}

// Every date tag args named must have moved: exiftool can skip one it was
// asked to shift (a second IPTC block isn't writable), and an unchanged
// tag would pass compareTags. A time without a date may stay under a shift
// of whole days.
func TestUnshifted(t *testing.T) {
	before := archiveops.Tags{
		"ExifIFD:DateTimeOriginal": {Group0: "EXIF", Group2: "Time", Value: "2010:01:21 10:05:33"},
		"IPTC2:DateCreated":        {Group0: "IPTC", Group2: "Time", Value: "2010:01:21"},
		"IPTC:TimeCreated":         {Group0: "IPTC", Group2: "Time", Value: "10:05:33+00:00"},
		"GPS:GPSDateStamp":         {Group0: "EXIF", Group2: "Time", Value: "2010:01:21"}, // kept on purpose
		"IFD0:Make":                {Group0: "EXIF", Group2: "Camera", Value: "GoPro"},
	}
	const days = 1500 * 86400
	after := map[string]any{"ExifIFD:DateTimeOriginal": "2014:03:01 10:05:33", "IPTC2:DateCreated": "2010:01:21",
		"IPTC:TimeCreated": "10:05:33+00:00", "GPS:GPSDateStamp": "2010:01:21", "IFD0:Make": "GoPro"}
	if got := unshifted(before, after, days); got != "IPTC2:DateCreated wasn't shifted." {
		t.Errorf("a skipped IPTC2 date: %q", got)
	}
	after["IPTC2:DateCreated"] = "2014:03:01"
	if got := unshifted(before, after, days); got != "" {
		t.Errorf("everything moved (the time-only tag may stay under whole days): %q", got)
	}
	if got := unshifted(before, after, days+3600); got != "IPTC:TimeCreated wasn't shifted." {
		t.Errorf("a time that should have moved: %q", got)
	}
	after["ExifIFD:DateTimeOriginal"] = "2010:01:21 10:05:33"
	if got := unshifted(before, after, days+3600); got != "ExifIFD:DateTimeOriginal wasn't shifted; IPTC:TimeCreated wasn't shifted." {
		t.Errorf("two missed: %q", got)
	}
	// A date without a time stays under a shift of part of a day (IPTC.jpg at -2:00:01).
	iptc := archiveops.Tags{"IPTC:DateCreated": {Group0: "IPTC", Group2: "Time", Value: "2000:12:14"}}
	if got := unshifted(iptc, map[string]any{"IPTC:DateCreated": "2000:12:14"}, -7201); got != "" {
		t.Errorf("a date without a time under -2:00:01: %q", got)
	}
	// Maker notes' dates exiftool can't write or shift (Casio, Ricoh) aren't missed ones.
	maker := archiveops.Tags{
		"Casio:DateTimeOriginal": {Group0: "MakerNotes", Group2: "Time", Value: "2002:04:23 14:16:12"},
		"Ricoh:ManufactureDate1": {Group0: "MakerNotes", Group2: "Time", Value: "2004:01:01 00:00:00"},
	}
	if got := unshifted(maker, map[string]any{"Casio:DateTimeOriginal": "2002:04:23 14:16:12", "Ricoh:ManufactureDate1": "2004:01:01 00:00:00"}, days); got != "" {
		t.Errorf("maker note dates: %q", got)
	}
	// A standard date exiftool couldn't write is refused, whatever it said
	// ("Sorry, XMP-xmp:CreateDate doesn't exist or isn't writable").
	xmp := archiveops.Tags{"XMP-xmp:CreateDate": {Group0: "XMP", Group2: "Time", Value: "2015:06:18 14:22:01.123-07:00"}}
	if got := unshifted(xmp, map[string]any{"XMP-xmp:CreateDate": "2015:06:18 14:22:01.123-07:00"}, days); got != "XMP-xmp:CreateDate wasn't shifted." {
		t.Errorf("an XMP date exiftool couldn't write: %q", got)
	}
}

// IPTC dates are named by the main group, once: "-IPTC:DateCreated" shifts
// a second block's too, while its "IPTC2" group can't be written to.
func TestShiftArgsNameIPTCByItsMainGroup(t *testing.T) {
	cs := catalog.Changeset{ID: 1, Input: string(shiftIn("x", 86400, "", ""))}
	args, err := shiftDeps{}.args(cs, catalog.ChangeStep{}, archiveops.Tags{
		"IPTC:DateCreated":  {Group0: "IPTC", Group2: "Time", Value: "2005:12:23"},
		"IPTC2:DateCreated": {Group0: "IPTC", Group2: "Time", Value: "2005:12:23"},
	})
	if err != nil || len(args) != 7 || args[6] != "-IPTC:DateCreated+=0:0:1 0:0:0" {
		t.Errorf("args: %q, %v", args, err)
	}
}

// Real camera files (testdata/exiftool: ExifTool's own test images, see its
// README) are shifted by exiftool with the plan's arguments, and the tag
// checks of verify accept every copy: a repacked EXIF block's moved
// thumbnail offset, a rewritten IPTC digest, maker note dates exiftool
// can't write, an IPTC date under a shift of hours (MYPR-588: the
// owner's Nikon D1H shift was refused file by file). SD2NAS_SHIFT_SURVEY
// names another folder of files to run as well.
func TestShiftTagChecksOnCameraFiles(t *testing.T) {
	needExiftool(t)
	files, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "exiftool", "*"))
	if dir := os.Getenv("SD2NAS_SHIFT_SURVEY"); dir != "" {
		more, _ := filepath.Glob(filepath.Join(dir, "*"))
		files = append(files, more...)
	}
	n := 0
	for _, src := range files {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(src), "."))
		if !shiftExts[ext] {
			continue
		}
		n++
		for _, secs := range []int64{1500*86400 + 3*3600 + 4*60 + 5, 1500 * 86400, -(2*3600 + 1)} {
			name := filepath.Base(src) + " " + FormatShift(secs)
			before := readTags(t, src)
			cs := catalog.Changeset{ID: 1, Input: string(shiftIn("x", secs, "", ""))}
			args, err := shiftDeps{}.args(cs, catalog.ChangeStep{}, before)
			if err != nil {
				t.Logf("%s: %v", name, err)
				break
			}
			cp := filepath.Join(t.TempDir(), "copy."+ext)
			out, err := exec.Command("exiftool", append(args, "-o", cp, src)...).CombinedOutput()
			if err != nil {
				t.Errorf("%s: exiftool: %v %s", name, err, out)
				continue
			}
			after := readTags(t, cp)
			if why := compareTags(before.Values(), after.Values(), secs); why != "" {
				t.Errorf("%s: %s", name, why)
			}
			if why := unshifted(before, after.Values(), secs); why != "" {
				t.Errorf("%s: %s", name, why)
			}
		}
	}
	if n == 0 {
		t.Fatal("no camera files")
	}
	t.Logf("%d files", n)
}

// Two tags with one family 1 group and one name, under two family 0 groups
// (FLIR.jpg's Emissivity in its maker notes and in its APP1 segment), are
// both kept and both compared, the same way every run.
func TestTagsKeepSameNamesApart(t *testing.T) {
	read := func(makerNotes, app1 string) archiveops.Tags {
		t.Helper()
		tags, err := archiveops.ParseTags([]byte(`[{"SourceFile":"x.jpg","MakerNotes:FLIR:Camera:Emissivity":` + makerNotes +
			`,"APP1:FLIR:Camera:Emissivity":` + app1 + `,"EXIF:IFD0:Time:ModifyDate":"2010:01:21 10:05:33"}]`))
		if err != nil || len(tags) != 1 {
			t.Fatal(err)
		}
		return tags[0]
	}
	before := read("0.8", "0.800000011920929")
	if len(before) != 3 || before["MakerNotes:FLIR:Emissivity"].Value == nil || before["APP1:FLIR:Emissivity"].Value == nil {
		t.Fatalf("tags: %v", before)
	}
	for range 20 { // map order must not decide it
		if got := compareTags(before.Values(), read("0.8", "0.800000011920929").Values(), 3600); got != "" {
			t.Fatalf("unchanged: %q", got)
		}
		if got := compareTags(before.Values(), read("0.8", "0.9").Values(), 3600); got != "FLIR:Emissivity changed from 0.800000011920929 to 0.9." {
			t.Fatalf("APP1's changed: %q", got)
		}
		if got := compareTags(before.Values(), read("0.7", "0.800000011920929").Values(), 3600); got != "FLIR:Emissivity changed from 0.8 to 0.7." {
			t.Fatalf("the maker notes' changed: %q", got)
		}
	}
}

// Values are worded for people: binary ones by size, long ones cut.
func TestValue(t *testing.T) {
	for in, want := range map[any]string{
		"base64:" + strings.Repeat("A", 4000): "2.9 KB of binary data",
		"base64:AAAA":                         "3 bytes of binary data",
		strings.Repeat("x", 100):              strings.Repeat("x", 80) + "…",
		json.Number("0.8"):                    "0.8",
	} {
		if got := value(in); got != want {
			t.Errorf("value(%.20v…) = %q, want %q", in, got, want)
		}
	}
	long := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"}
	if got := listCapped(long, 10); got != "a; b; c; d; e; f; g; h; i; j; and 2 more (SD2NAS's log lists them all: on Unraid, Docker → SD2NAS → Logs)." {
		t.Errorf("listCapped: %q", got)
	}
	if got := listCapped(long[:3], 10); got != "a; b; c." {
		t.Errorf("listCapped short: %q", got)
	}
}

// mp4Box is a box of an MP4 held in memory: where it starts, its size and
// header size, and its type.
type mp4Box struct {
	off, size, head int
	typ             string
}

// boxesOf lists the boxes of b[from:to] (32-bit and 64-bit sizes).
func boxesOf(t *testing.T, b []byte, from, to int) []mp4Box {
	t.Helper()
	var out []mp4Box
	for off := from; off < to; {
		n, head := int(binary.BigEndian.Uint32(b[off:])), 8
		if n == 1 {
			n, head = int(binary.BigEndian.Uint64(b[off+8:])), 16
		}
		if n < head || off+n > to {
			t.Fatalf("box at %d: bad size %d", off, n)
		}
		out = append(out, mp4Box{off: off, size: n, head: head, typ: string(b[off+4 : off+8])})
		off += n
	}
	return out
}

// patchChunks rewrites, in place, every chunk offset (stco, co64) of the
// moov box: f is given the track and chunk (from 0) and the
// offset, and returns the new one.
func patchChunks(t *testing.T, b []byte, moov mp4Box, f func(track, chunk int, off uint64) uint64) {
	t.Helper()
	track := -1
	var walk func(from, to int)
	walk = func(from, to int) {
		for _, x := range boxesOf(t, b, from, to) {
			switch x.typ {
			case "trak":
				track++
				walk(x.off+x.head, x.off+x.size)
			case "mdia", "minf", "stbl":
				walk(x.off+x.head, x.off+x.size)
			case "stco", "co64":
				p := x.off + x.head + 4 // version and flags
				n := int(binary.BigEndian.Uint32(b[p:]))
				for c := range n {
					if x.typ == "stco" {
						at := p + 4 + 4*c
						binary.BigEndian.PutUint32(b[at:], uint32(f(track, c, uint64(binary.BigEndian.Uint32(b[at:])))))
					} else {
						at := p + 4 + 8*c
						binary.BigEndian.PutUint64(b[at:], f(track, c, binary.BigEndian.Uint64(b[at:])))
					}
				}
			}
		}
	}
	walk(moov.off+moov.head, moov.off+moov.size)
}

// relaid builds an MP4 from src (one mdat), with the same samples and
// chunk offsets that still point at them: its ftyp, then its media data,
// split into one mdat box per part at cuts (offsets into the payload),
// and its moov after the media data, as a GoPro writes it, or before it
// (moovFirst), as exiftool rewrites it. Any other top-level box is dropped.
func relaid(t *testing.T, src []byte, moovFirst bool, cuts ...int) []byte {
	t.Helper()
	var ftyp, moov, mdat mp4Box
	for _, x := range boxesOf(t, src, 0, len(src)) {
		switch x.typ {
		case "ftyp":
			ftyp = x
		case "moov":
			moov = x
		case "mdat":
			mdat = x
		}
	}
	data := src[mdat.off+mdat.head : mdat.off+mdat.size]
	bounds := append(append([]int{0}, cuts...), len(data))
	var out []byte
	out = append(out, src[ftyp.off:ftyp.off+ftyp.size]...)
	if moovFirst {
		out = append(out, src[moov.off:moov.off+moov.size]...)
	}
	var starts []int // each part's payload start in out
	for i := range len(bounds) - 1 {
		part := data[bounds[i]:bounds[i+1]]
		out = binary.BigEndian.AppendUint32(out, uint32(8+len(part)))
		out = append(out, "mdat"...)
		starts = append(starts, len(out))
		out = append(out, part...)
	}
	at := ftyp.size
	if !moovFirst {
		at = len(out)
		out = append(out, src[moov.off:moov.off+moov.size]...)
	}
	patchChunks(t, out, mp4Box{off: at, size: moov.size, head: moov.head}, func(_, _ int, off uint64) uint64 {
		into := int(off) - (mdat.off + mdat.head)
		i := len(bounds) - 2
		for into < bounds[i] {
			i--
		}
		return uint64(starts[i] + into - bounds[i])
	})
	return out
}

// moovOf is the moov box of b.
func moovOf(t *testing.T, b []byte) mp4Box {
	t.Helper()
	for _, x := range boxesOf(t, b, 0, len(b)) {
		if x.typ == "moov" {
			return x
		}
	}
	t.Fatal("no moov")
	return mp4Box{}
}

// A copy whose media data moved (exiftool puts moov ahead of a GoPro
// clip's mdat, MYPR-601) is fine only when every chunk offset moved with
// it, to the same place in the same mdat payload.
func TestChunksMoved(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "shift", "gopro.MP4"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	gopro := write("gopro.MP4", relaid(t, src, false))
	l, err := readLayout(gopro)
	if err != nil || len(l.mdats) != 1 || l.mdats[0].start != 40 || len(l.tracks) != 2 || len(l.tracks[0]) == 0 {
		t.Fatalf("the GoPro-shaped original: %+v, %v", l, err)
	}
	if l.tracks[0][0] != 40 {
		t.Fatalf("its first chunk is at %d, not at the start of its mdat", l.tracks[0][0])
	}
	good := relaid(t, src, true)
	// The media data at the same chunk offsets as the original's: they didn't move with it.
	stale := slices.Clone(good)
	patchChunks(t, stale, moovOf(t, stale), func(tr, c int, _ uint64) uint64 { return l.tracks[tr][c] })
	oneOff := slices.Clone(good)
	patchChunks(t, oneOff, moovOf(t, oneOff), func(tr, c int, off uint64) uint64 {
		if tr == 1 && c == 3 {
			return off + 1
		}
		return off
	})
	// A fragment's offsets into the media data aren't chunk offsets.
	frag := append(slices.Clone(good), 0, 0, 0, 8, 'm', 'o', 'o', 'f')
	// Split at a chunk of the first track, past the middle.
	cut := 0
	for _, off := range l.tracks[0] {
		if into := int(off) - 40; into > int(l.mdats[0].size)/2 {
			cut = into
			break
		}
	}
	// An original whose first chunk isn't in its media data (it points into ftyp).
	outside := relaid(t, src, false)
	patchChunks(t, outside, moovOf(t, outside), func(tr, c int, off uint64) uint64 {
		if tr == 0 && c == 0 {
			return 2
		}
		return off
	})
	for name, c := range map[string]struct {
		orig, cp []byte
		want     string // "" = fine; else a part of the reason
	}{
		"moved with it":                 {relaid(t, src, false), good, ""},
		"two mdats, moved with them":    {relaid(t, src, false, cut), relaid(t, src, true, cut), ""},
		"unchanged layout":              {relaid(t, src, true), good, ""},
		"offsets didn't move":           {relaid(t, src, false), stale, "its chunk offsets didn't move with its video data (chunk 1 of track 1 is at 40, not "},
		"one chunk off by one":          {relaid(t, src, false), oneOff, "chunk 4 of track 2 is at"},
		"split differently":             {relaid(t, src, false, cut), relaid(t, src, true, cut+8), "mdat box 1 is now"},
		"split into more mdats":         {relaid(t, src, false), relaid(t, src, true, cut), "now in 2 mdat boxes, not 1"},
		"fragmented":                    {relaid(t, src, false), frag, "can't check the offsets of its moof box"},
		"a chunk outside its mdat":      {outside, good, "chunk 1 of track 1 (at 2) wasn't in its video data to begin with"},
		"the copy's boxes don't add up": {relaid(t, src, false), good[:len(good)-1], "chunk offsets can't be read"},
	} {
		got := chunksMoved(write(strings.ReplaceAll(name, " ", "-")+".orig.MP4", c.orig), write(strings.ReplaceAll(name, " ", "-")+".MP4", c.cp))
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// The samples are the same bytes whatever the layout: mdatHash compares them.
	h1, err1 := mdatHash(gopro)
	h2, err2 := mdatHash(write("good.MP4", good))
	h3, err3 := mdatHash(write("split.MP4", relaid(t, src, true, cut)))
	if err := errors.Join(err1, err2, err3); err != nil || h1 != h2 || h1 != h3 {
		t.Errorf("mdatHash: %s %s %s, %v", h1, h2, h3, err)
	}
}

// compareLayouts counts mdats, tracks and each track's chunks before it
// compares a single chunk, so a copy with fewer chunks is refused, never a
// panic, and one with more is refused, never accepted with its extra
// chunks unchecked.
func TestCompareLayouts(t *testing.T) {
	// The original: its media data at 40 (ftyp, mdat, moov); the copy's at
	// 2510 (ftyp, moov, mdat).
	orig := func() mediaLayout {
		return mediaLayout{mdats: []payload{{start: 40, size: 1000}}, tracks: [][]uint64{{40, 400, 800}, {300, 700}}}
	}
	moved := func(over func(l *mediaLayout)) mediaLayout {
		l := mediaLayout{mdats: []payload{{start: 2510, size: 1000}}, tracks: [][]uint64{{2510, 2870, 3270}, {2770, 3170}}}
		if over != nil {
			over(&l)
		}
		return l
	}
	for name, c := range map[string]struct {
		lo, lc mediaLayout
		want   string // "" = fine; else the reason
	}{
		"moved with it": {orig(), moved(nil), ""},
		"two mdats, the gap between them changed": {
			mediaLayout{mdats: []payload{{start: 40, size: 500}, {start: 548, size: 500}}, tracks: [][]uint64{{40, 548}, {300, 900}}},
			mediaLayout{mdats: []payload{{start: 2510, size: 500}, {start: 3030, size: 500}}, tracks: [][]uint64{{2510, 3030}, {2770, 3382}}}, ""},
		"a track fewer": {orig(), moved(func(l *mediaLayout) { l.tracks = l.tracks[:1] }),
			"its video data moved, and it now has 1 track, not 2"},
		"a track more": {orig(), moved(func(l *mediaLayout) { l.tracks = append(l.tracks, []uint64{2600}) }),
			"its video data moved, and it now has 3 tracks, not 2"},
		"fewer chunks": {orig(), moved(func(l *mediaLayout) { l.tracks[1] = l.tracks[1][:1] }),
			"its video data moved, and track 2 now has 1 chunk, not 2"},
		"more chunks": {orig(), moved(func(l *mediaLayout) { l.tracks[1] = append(l.tracks[1], 3400) }),
			"its video data moved, and track 2 now has 3 chunks, not 2"},
		// Counted before any chunk is compared: track 1's stale offsets
		// don't hide track 2's missing chunk.
		"fewer chunks after a wrong one": {orig(), moved(func(l *mediaLayout) { l.tracks[0][0] = 40; l.tracks[1] = nil }),
			"its video data moved, and track 2 now has 0 chunks, not 2"},
		"no chunks": {mediaLayout{mdats: orig().mdats, tracks: [][]uint64{{}, nil}}, moved(func(l *mediaLayout) { l.tracks = [][]uint64{{}, nil} }),
			"its video data moved, and it has no chunk offsets to check"},
		"no tracks": {mediaLayout{mdats: orig().mdats}, moved(func(l *mediaLayout) { l.tracks = nil }),
			"its video data moved, and it has no chunk offsets to check"},
		"an offset didn't move": {orig(), moved(func(l *mediaLayout) { l.tracks[1][1] = 700 }),
			"its chunk offsets didn't move with its video data (chunk 2 of track 2 is at 700, not 3170)"},
		"a chunk outside its mdat": {mediaLayout{mdats: orig().mdats, tracks: [][]uint64{{40, 400, 800}, {300, 1040}}}, moved(nil),
			"its video data moved, and chunk 2 of track 2 (at 1040) wasn't in its video data to begin with"},
		"an mdat more": {orig(), moved(func(l *mediaLayout) { l.mdats = append(l.mdats, payload{start: 4000, size: 8}) }),
			"its video data moved, and is now in 2 mdat boxes, not 1"},
		"an mdat of another size": {orig(), moved(func(l *mediaLayout) { l.mdats[0].size = 999 }),
			"its video data moved, and mdat box 1 is now 999 bytes, not 1000"},
		"fragmented": {orig(), moved(func(l *mediaLayout) { l.other = "moof" }),
			"its video data moved, and SD2NAS can't check the offsets of its moof box"},
		"a HEIF item list": {mediaLayout{mdats: orig().mdats, tracks: orig().tracks, other: "meta"}, moved(nil),
			"its video data moved, and SD2NAS can't check the offsets of its meta box"},
	} {
		if got := compareLayouts(c.lo, c.lc); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// Shift times on GoPro clips (ftyp, mdat, then moov): exiftool puts the
// moov ahead of the media data, so MediaDataOffset changes; the copy is
// used when every chunk offset moved with it, and refused when they didn't
// (MYPR-601: every clip of a folder was refused).
func TestShiftVerifyAcceptsMovedVideoData(t *testing.T) {
	needExiftool(t)
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "shift", "gopro.MP4"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := readLayout(filepath.Join("..", "..", "testdata", "shift", "gopro.MP4"))
	if err != nil {
		t.Fatal(err)
	}
	cut := int(l.tracks[0][len(l.tracks[0])/2]) - int(l.mdats[0].start)
	for name, cuts := range map[string][]int{"one mdat": nil, "two mdats": {cut}, "an M4V": nil} {
		ext := ".MP4"
		if name == "an M4V" {
			ext = ".M4V"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			rel := "Archive/2019-07-21 - Fall City Tubing/Video/GOPR1397" + ext
			oldSHA := e.archive(rel, relaid(t, src, false, cuts...), 0)
			orig := filepath.Join(e.photos, rel)
			d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
			const secs = 1663 * 86400
			cs := catalog.Changeset{ID: 13, Input: string(shiftIn("", secs, "", ""))}
			st := catalog.ChangeStep{Seq: 1, From: rel, To: rel, SHA256: oldSHA}
			before := readTags(t, orig)
			args, err := d.args(cs, st, before)
			if err != nil {
				t.Fatal(err)
			}
			cp := filepath.Join(t.TempDir(), "copy"+ext)
			if out, err := exec.Command("exiftool", append(args, "-o", cp, orig)...).CombinedOutput(); err != nil {
				t.Fatalf("exiftool: %v %s", err, out)
			}
			verify := func() archiveops.Verified {
				t.Helper()
				b, _ := os.ReadFile(cp)
				v, err := d.verify(t.Context(), archiveops.VerifyRequest{Changeset: cs, Step: st, Original: orig, Copy: cp,
					NewSHA256: shaOf(b), Before: before.Values(), After: readTags(t, cp).Values(), Tags: before})
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			if moved := movedMediaData(before.Values(), readTags(t, cp).Values()); len(moved) == 0 {
				t.Fatal("exiftool left the media data where it was: this test no longer covers a moved mdat")
			}
			if v := verify(); v.Why != "" {
				t.Fatalf("a copy whose chunk offsets moved with its media data: %+v", v)
			}
			// The same copy with the original's chunk offsets: the media data
			// moved and they didn't.
			lo, err := readLayout(orig)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(cp)
			patchChunks(t, b, moovOf(t, b), func(tr, c int, _ uint64) uint64 { return lo.tracks[tr][c] })
			if err := os.WriteFile(cp, b, 0o644); err != nil {
				t.Fatal(err)
			}
			v := verify()
			if !strings.Contains(v.Why, "MediaDataOffset changed from") || !strings.Contains(v.Why, "its chunk offsets didn't move with its video data") {
				t.Errorf("a copy whose chunk offsets didn't move: %+v", v)
			}
		})
	}
}
