package checks

import (
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path"
	"path/filepath"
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
		"date only, part day":  {shifted(map[string]any{"GPS:GPSDateStamp": "2010:01:22"}), 3 * hour, "can't move by part of a day"},
		"date only, whole day": {shifted(map[string]any{"ExifIFD:DateTimeOriginal": "2010:01:22 10:05:33", "XMP-xmp:CreateDate": "2010:01:22 10:05:33.12+02:00", "GPS:GPSDateStamp": "2010:01:22"}), 86400, ""},
	} {
		got := compareTags(before, c.after, c.secs)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// lakeShift archives a Lake Chelan-shaped folder with its headers read:
// GoPro files whose clock was reset, a RAW from it, and an iPhone photo.
func (e *env) lakeShift() (folder string, finding Finding) {
	e.t.Helper()
	folder = "Archive/2015-06-21 - Lake Chelan"
	put := func(name, camera, at string) {
		sha := e.archive(folder+"/"+name, []byte("content of "+name), 0)
		ct, err := time.ParseInLocation("2006-01-02 15:04:05", at, time.Local)
		if err != nil {
			e.t.Fatal(err)
		}
		if err := e.db.PutAssetMeta(e.t.Context(), catalog.AssetMeta{SHA256: sha, Reader: headerReader, ReadAt: e.now,
			CaptureTime: ct, CaptureSource: string(media.SourceExif), Camera: camera}); err != nil {
			e.t.Fatal(err)
		}
	}
	put("2010-01-21 10.05.33.JPG", "GoPro HERO3", "2010-01-21 10:05:33")
	put("2010-01-21 10.05.33.ARW", "GoPro HERO3", "2010-01-21 10:05:33") // stands in for a RAW of that camera
	put("2010-01-21 10.06.00.JPG", "GoPro HERO3", "2010-01-21 10:06:00")
	put("GOPR0009.JPG", "GoPro HERO3", "2010-01-21 10:07:00")
	put("IMG_0001.JPG", "Apple iPhone 6", "2015-06-18 14:22:01")
	// A file already named the new time of the first GoPro photo: its new name takes -1.
	put("2015-06-18 13.05.33.JPG", "Apple iPhone 6", "2015-06-18 13:05:33")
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
	d := shiftDeps{db: e.db, now: func() time.Time { return e.now }}
	ctx := t.Context()
	fin := catalog.Finding{ID: f.ID, Key: f.Key}
	got, err := d.inspect(ctx, archiveops.PlanRequest{Finding: fin})
	if err != nil {
		t.Fatal(err)
	}
	in := got.(ShiftInspect)
	if len(in.Cameras) != 2 || in.Cameras[0].Camera != "GoPro HERO3" || len(in.Cameras[0].Files) != 4 || in.Cameras[0].Shiftable != 3 {
		t.Fatalf("inspect: %+v", in)
	}
	const secs = 1974*86400 + 3*3600
	plan, err := d.plan(ctx, archiveops.PlanRequest{Finding: fin, Input: shiftIn("GoPro HERO3", secs, folder+"/2010-01-21 10.05.33.JPG", "2015-06-18T13:05:33")})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"2010-01-21 10.05.33.JPG": "2015-06-18 13.05.33-1.JPG", // the new name is taken by the iPhone photo
		"2010-01-21 10.06.00.JPG": "2015-06-18 13.06.00.JPG",
		"GOPR0009.JPG":            "GOPR0009.JPG",
	}
	if len(plan.Steps) != len(want) {
		t.Fatalf("steps: %+v", plan.Steps)
	}
	for _, s := range plan.Steps {
		if s.Op != catalog.OpRewrite || want[path.Base(s.From)] != path.Base(s.To) {
			t.Errorf("step %s -> %s (%s)", s.From, s.To, s.Op)
		}
	}
	if plan.Steps[0].Note != "2010-01-21 10:05:33 → 2015-06-18 13:05:33" {
		t.Errorf("note: %q", plan.Steps[0].Note)
	}
	if len(plan.Left) != 1 || !strings.HasSuffix(plan.Left[0].Path, ".ARW") || !strings.Contains(plan.Left[0].Reason, "RAW") {
		t.Errorf("left: %+v; want the RAW", plan.Left)
	}
	if !strings.Contains(plan.Title, "3 files from GoPro HERO3 by +1974 days 3:00:00") {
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
	args, err := d.args(cs, st)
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
		Before: tagsOf(filepath.Join(e.photos, rel)), After: tagsOf(cp)}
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
	if _, err := exec.LookPath("exiftool"); err != nil {
		if os.Getenv("SD2NAS_REQUIRE_TOOLS") == "1" {
			t.Fatalf("exiftool is required (SD2NAS_REQUIRE_TOOLS=1): %v", err)
		}
		t.Skipf("exiftool is not installed: %v", err)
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
