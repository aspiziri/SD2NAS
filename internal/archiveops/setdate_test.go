package archiveops_test

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/aspiziri/SD2NAS/internal/checks"
	"github.com/aspiziri/SD2NAS/internal/media"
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

// A revert that can't bring every original back (one was purged) opens
// again each photo's finding whose original is back, and keeps the other
// fixed: each finding stands for its own file. Reverting again changes
// nothing, and the next run finds no photo twice.
func TestSetDatePartialRevertOpensWhatCameBack(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	for name, at := range map[string]string{
		"2000-01-01 00.03.12.JPG": "2000:01:01 00:03:12",
		"2000-01-01 00.05.00.JPG": "2000:01:01 00:05:00",
		"2000-01-01 00.07.00.JPG": "2000:01:01 00:07:00",
	} {
		e.put(bbq+"/"+name, e.variant("gopro.JPG", at))
	}
	e.index()
	open := e.badDates(catalog.FindingOpen)
	anchor := open["2000-01-01 00.03.12.JPG"]
	var ids []int64
	for _, f := range open {
		ids = append(ids, f.ID)
	}
	secs := int64(time.Date(2014, 7, 4, 0, 3, 12, 0, time.UTC).Sub(time.Date(2000, 1, 1, 0, 3, 12, 0, time.UTC)) / time.Second)
	input, _ := json.Marshal(checks.SetDateInput{IDs: ids, Seconds: &secs})
	cs, err := e.ops.Preview(ctx, checks.ActionSetDate, anchor.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 3 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	// Purge the last photo's original: Revert can't bring that one back.
	purged := bbq + "/2000-01-01 00.07.00.JPG"
	q, err := e.db.QuarantineFiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(q, func(f catalog.QuarantineFile) bool { return f.RelPath == purged })
	if i < 0 {
		t.Fatalf("%s isn't in quarantine: %+v", purged, q)
	}
	e.purgeOne(q[i].ID)
	want := func(when string) {
		t.Helper()
		if got, _ := e.db.Changeset(ctx, cs.ID); got.State != catalog.ChangeApplied {
			t.Errorf("%s: the change is %s, want applied", when, got.State)
		}
		fixed, reopened := e.datesIn(catalog.FindingFixed), e.datesIn(catalog.FindingOpen)
		if f, ok := fixed["2000-01-01 00.07.00.JPG"]; len(fixed) != 1 || !ok || f.ID != open["2000-01-01 00.07.00.JPG"].ID {
			t.Errorf("%s: fixed %+v; want only the purged photo's finding", when, fixed)
		}
		if len(reopened) != 2 {
			t.Errorf("%s: open %+v; want the two photos that are back", when, reopened)
		}
		for _, name := range []string{"2000-01-01 00.03.12.JPG", "2000-01-01 00.05.00.JPG"} {
			if f := reopened[name]; f.ID != open[name].ID || f.Key != open[name].Key {
				t.Errorf("%s: %s is %+v; want finding %d open under %q", when, name, f, open[name].ID, open[name].Key)
			}
		}
	}
	rres, err := e.ops.Revert(ctx, cs.ID)
	if err != nil || rres.Done != 2 || len(rres.Skipped) != 1 {
		t.Fatalf("revert: %+v, %v", rres, err)
	}
	want("after the partial revert")
	if rres, err := e.ops.Revert(ctx, cs.ID); err != nil || rres.Done != 0 || len(rres.Skipped) != 1 {
		t.Fatalf("revert again: %+v, %v", rres, err)
	}
	want("after reverting again")
	e.badDates(catalog.FindingOpen)
	want("after the next run")
}

// Set date on photos with no date (MYPR-611): the date is written into
// each file (DateTimeOriginal and CreateDate, a second apart in name
// order), whether it had an EXIF block without dates or none at all. Their
// findings are fixed, the catalog reads the new capture times (the next
// run lists neither photo), and Revert brings the original bytes back and
// opens both findings again.
func TestSetDateWritesADate(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	const folder = "Archive/2007-09-25 - Maggies Birthday"
	files := map[string][]byte{
		folder + "/2_IMG_4035.JPG": e.tagged("gopro.JPG", "-AllDates="), // EXIF, but no date in it
		folder + "/2_IMG_4036.JPG": e.tagged("gopro.JPG", "-all="),      // no EXIF at all
	}
	for rel, b := range files {
		e.put(rel, b)
	}
	e.index()
	open := e.badDates(catalog.FindingOpen)
	if len(open) != 2 || open["2_IMG_4035.JPG"].Reason != "none" || open["2_IMG_4036.JPG"].Reason != "none" {
		t.Fatalf("open findings: %+v", open)
	}
	first := open["2_IMG_4035.JPG"]
	ids := []int64{first.ID, open["2_IMG_4036.JPG"].ID}
	input, _ := json.Marshal(checks.SetDateInput{IDs: ids, Date: "2007-09-25T12:00:00"})
	got, err := e.ops.Inspect(ctx, checks.ActionSetDate, first.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if in := got.(checks.SetDateInspect); len(in.Files) != 2 || !in.Files[0].NoDate || in.Files[0].Left != "" || in.FolderDate != "2007-09-25" {
		t.Fatalf("inspect: %+v", in)
	}
	cs, err := e.ops.Preview(ctx, checks.ActionSetDate, first.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 2 || len(res.Skipped) != 0 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	want := map[string]string{"2_IMG_4035.JPG": "2007:09:25 12:00:00", "2_IMG_4036.JPG": "2007:09:25 12:00:01"}
	for name, at := range want {
		tt := tags(t, e.abs(folder+"/"+name))
		if tt["ExifIFD:DateTimeOriginal"] != at || tt["ExifIFD:CreateDate"] != at {
			t.Errorf("%s reads %v / %v; want %s", name, tt["ExifIFD:DateTimeOriginal"], tt["ExifIFD:CreateDate"], at)
		}
		if _, ok := tt["ExifIFD:ExifVersion"]; ok && name == "2_IMG_4036.JPG" {
			t.Errorf("%s gained exiftool's mandatory tags: %v", name, tt)
		}
	}
	// The catalog reads the new capture times: its new content's header
	// data is an EXIF date.
	for _, st := range e.steps(cs.ID) {
		m, err := e.db.AssetMetaOf(ctx, st.NewSHA256)
		if err != nil {
			t.Fatal(err)
		}
		at, _ := time.Parse("2006:01:02 15:04:05", want[path.Base(st.From)])
		if m.CaptureSource != "exif" || m.CaptureTime.Format(time.DateTime) != at.Format(time.DateTime) {
			t.Errorf("%s: the catalog reads %s from %s", st.From, m.CaptureTime, m.CaptureSource)
		}
	}
	if fixed := e.datesIn(catalog.FindingFixed); len(fixed) != 2 {
		t.Errorf("fixed: %+v", fixed)
	}
	q, err := e.db.QuarantineFiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := slices.IndexFunc(q, func(f catalog.QuarantineFile) bool { return f.CheckID != checks.SetDateLabel }); len(q) != 2 || n >= 0 {
		t.Errorf("quarantine: %+v", q)
	}
	// A run now finds a date in both: neither is listed.
	if again := e.badDates(catalog.FindingOpen); len(again) != 0 {
		t.Errorf("open after the next run: %+v", again)
	}

	rres, err := e.ops.Revert(ctx, cs.ID)
	if err != nil || rres.Done != 2 {
		t.Fatalf("revert: %+v, %v", rres, err)
	}
	for rel, b := range files {
		if got, err := os.ReadFile(e.abs(rel)); err != nil || shaOf(got) != shaOf(b) {
			t.Errorf("%s: the original bytes aren't back: %v", rel, err)
		}
	}
	reopened := e.datesIn(catalog.FindingOpen)
	for name, f := range open {
		if reopened[name].ID != f.ID {
			t.Errorf("%s after the revert: %+v; want finding %d open", name, reopened[name], f.ID)
		}
	}
}

// A photo with a date SD2NAS couldn't read is left as it is, against the
// real exiftool: a date in either tag Set date writes, in a format
// SD2NAS's reader doesn't parse (dashes, no seconds), or only in the XMP or
// IPTC dates Immich falls back on. Each photo is listed as having no date,
// its step is skipped with the date it kept named, and its bytes are
// untouched. A camera's unset clock (0000:00:00 00:00:00) is no date: it
// is written over.
func TestSetDateKeepsADateItCantRead(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	const folder = "Archive/2007-09-25 - Maggies Birthday/"
	// Each photo's exiftool arguments, after every EXIF date is removed.
	cases := map[string]struct {
		args []string
		says string // "" = written
	}{
		"dashes.JPG":      {[]string{"-DateTimeOriginal#=2007-09-25 14:03:00"}, "It has a date inside it already (ExifIFD:DateTimeOriginal 2007-09-25 14:03:00)"},
		"noseconds.JPG":   {[]string{"-DateTimeOriginal#=2007:09:25 14:03"}, "It has a date inside it already (ExifIFD:DateTimeOriginal 2007:09:25 14:03)"},
		"createdate.JPG":  {[]string{"-CreateDate=2007:09:25 14:03:00"}, "It has a date inside it already (ExifIFD:CreateDate 2007:09:25 14:03:00)"},
		"xmp.JPG":         {[]string{"-XMP-exif:DateTimeOriginal=2007:09:25 14:03:00"}, "It has a date in its XMP or IPTC (XMP-exif:DateTimeOriginal 2007:09:25 14:03:00), which Immich shows"},
		"iptc.JPG":        {[]string{"-IPTC:DateCreated=2007:09:25", "-IPTC:TimeCreated=14:03:00"}, "It has a date in its XMP or IPTC (IPTC:DateCreated 2007:09:25)"},
		"placeholder.JPG": {[]string{"-DateTimeOriginal#=0000:00:00 00:00:00"}, ""},
	}
	files := map[string][]byte{}
	for name, c := range cases {
		src := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(src, fixture(t, "gopro.JPG"), 0o644); err != nil {
			t.Fatal(err)
		}
		args := append(append([]string{"-q", "-overwrite_original", "-AllDates=", "-Comment=" + name}, c.args...), src)
		if out, err := exec.Command("exiftool", args...).CombinedOutput(); err != nil {
			t.Fatalf("exiftool: %v: %s", err, out)
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = b
		e.put(folder+name, b)
	}
	e.index()
	open := e.badDates(catalog.FindingOpen)
	for name, c := range cases {
		f, ok := open[name]
		if !ok || f.Reason != "none" {
			t.Errorf("%s: %+v; want it listed with no date", name, f)
			continue
		}
		input, _ := json.Marshal(checks.SetDateInput{IDs: []int64{f.ID}, Date: "2007-09-25T12:00:00"})
		cs, err := e.ops.Preview(ctx, checks.ActionSetDate, f.ID, input)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		res, err := e.ops.Apply(ctx, cs.ID)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b, _ := os.ReadFile(e.abs(folder + name))
		if c.says == "" {
			if res.Done != 1 || tags(t, e.abs(folder+name))["ExifIFD:DateTimeOriginal"] != "2007:09:25 12:00:00" {
				t.Errorf("%s: %+v; want the placeholder written over", name, res)
			}
			continue
		}
		if res.Done != 0 || len(res.Skipped) != 1 || !strings.HasPrefix(res.Skipped[0].Reason, c.says) {
			t.Errorf("%s: %+v; want it skipped saying %q", name, res, c.says)
		}
		if shaOf(b) != shaOf(files[name]) {
			t.Errorf("%s changed", name)
		}
	}
	if fixed := e.datesIn(catalog.FindingFixed); len(fixed) != 1 {
		t.Errorf("fixed: %+v; want the placeholder's alone", fixed)
	}
}

// A Nikon photo with no date whose maker note "preview" is the end of its
// XMP packet (as Windows Photo Viewer leaves a rotated Coolpix photo,
// MYPR-611) gets its date written over its placeholders: exiftool drops
// that preview, and the copy is used all the same. Revert brings the
// original's bytes back.
func TestSetDateWritesPastABrokenPreview(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "setdate", "brokenpreview.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	rel := "Archive/2004-05-15 - Nikon/DSCN1874.JPG"
	e.put(rel, b)
	e.index()
	f, ok := e.badDates(catalog.FindingOpen)["DSCN1874.JPG"]
	if !ok || f.Reason != "none" {
		t.Fatalf("finding: %+v", f)
	}
	input, _ := json.Marshal(checks.SetDateInput{IDs: []int64{f.ID}, Date: "2004-05-15T12:00:00"})
	cs, err := e.ops.Preview(ctx, checks.ActionSetDate, f.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 1 || len(res.Skipped) != 0 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	before := tags(t, e.abs(e.steps(cs.ID)[0].QPath))
	if before["ExifIFD:DateTimeOriginal"] != "0000:00:00 00:00:00" || before["ExifIFD:CreateDate"] != "0000:00:00 00:00:00" {
		t.Errorf("the original's dates: %v, %v; want placeholders", before["ExifIFD:DateTimeOriginal"], before["ExifIFD:CreateDate"])
	}
	tt := tags(t, e.abs(rel))
	if tt["ExifIFD:DateTimeOriginal"] != "2004:05:15 12:00:00" || tt["ExifIFD:CreateDate"] != "2004:05:15 12:00:00" {
		t.Errorf("dates: %v, %v", tt["ExifIFD:DateTimeOriginal"], tt["ExifIFD:CreateDate"])
	}
	// Read as the engine reads it (-b): without -b exiftool lists a pointer it can't read too.
	out, err := exec.Command("exiftool", append(append([]string{}, archiveops.TagArgs...), e.abs(rel))...).Output()
	if err != nil {
		t.Fatal(err)
	}
	read, err := archiveops.ParseTags(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := read[0]["MakerNotes:PreviewIFD:PreviewImage"]; ok {
		t.Errorf("the copy still has its PreviewImage: exiftool kept it, so this no longer tests the exception")
	}
	if fixed := e.datesIn(catalog.FindingFixed); len(fixed) != 1 {
		t.Errorf("fixed: %+v", fixed)
	}
	if rres, err := e.ops.Revert(ctx, cs.ID); err != nil || rres.Done != 1 {
		t.Fatalf("revert: %+v, %v", rres, err)
	}
	if got, err := os.ReadFile(e.abs(rel)); err != nil || shaOf(got) != shaOf(b) {
		t.Errorf("the original bytes aren't back: %v", err)
	}
}

// A video dated by a reset clock (MYPR-652): Set date moves its header, in
// UTC, so that the video then reads the time the owner gave, into daylight
// saving too, and Revert brings the original back.
func TestSetDateMovesAVideo(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip(err)
	}
	was := time.Local
	time.Local = la
	t.Cleanup(func() { time.Local = was })
	for _, ext := range []string{".MP4", ".M4V"} {
		t.Run(ext, func(t *testing.T) { setDateMovesAVideo(t, la, ext) })
	}
}

func setDateMovesAVideo(t *testing.T, la *time.Location, ext string) {
	e := newShiftEnv(t)
	ctx := t.Context()
	name, moved := "2000-01-01 00.04.00"+ext, "2014-07-04 13.04.00"+ext
	orig := e.tagged("gopro.MP4", "-QuickTime:CreateDate=2000:01:01 08:04:00") // UTC: 00:04 in Los Angeles
	if ext == ".M4V" {
		copy(orig[8:], "M4V ") // the brand such a file starts with
	}
	e.put(bbq+"/"+name, orig)
	e.index()
	open := e.badDates(catalog.FindingOpen)
	f, ok := open[name]
	if !ok || f.Reason != "reset" || f.Members[0].Capture != "2000-01-01T00:04:00" {
		t.Fatalf("open findings: %+v", open)
	}
	secs := int64(time.Date(2014, 7, 4, 13, 4, 0, 0, time.UTC).Sub(time.Date(2000, 1, 1, 0, 4, 0, 0, time.UTC)) / time.Second)
	input, _ := json.Marshal(checks.SetDateInput{Seconds: &secs, Reference: f.Members[0].RelPath, Actual: "2014-07-04T13:04:00"})
	cs, err := e.ops.Preview(ctx, checks.ActionSetDate, f.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 1 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	v, err := media.ReadVideoMeta(e.abs(bbq + "/" + moved))
	if err != nil {
		t.Fatal(err)
	}
	if got := v.CreationTime.In(la).Format(time.DateTime); got != "2014-07-04 13:04:00" {
		t.Errorf("the video reads %s", got)
	}
	if left := e.badDates(catalog.FindingOpen); len(left) != 0 {
		t.Errorf("open after the apply: %+v", left)
	}
	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 1 || e.exists(bbq+"/"+moved) {
		t.Errorf("revert: %+v, %v", res, err)
	}
	if b, err := os.ReadFile(e.abs(bbq + "/" + name)); err != nil || shaOf(b) != shaOf(orig) {
		t.Errorf("after the revert the video isn't the original (%v)", err)
	}
}

// Where the clocks change between a video's old date and its new one, a
// video that would end up with a wrong date is skipped, saying why, and its
// bytes stay as they were: one that also holds a local-time date, one whose
// old time fell in the repeated hour, and one given a time that is skipped.
func TestSetDateSkipsAVideoTheClocksWouldMislead(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip(err)
	}
	was := time.Local
	time.Local = la
	t.Cleanup(func() { time.Local = was })
	const reset = "-QuickTime:CreateDate=2000:01:01 08:04:00" // 00:04 in Los Angeles
	for name, c := range map[string]struct {
		file   string
		args   []string
		actual string
		says   string // "" = set
		tag    string // when set: a local-time tag and its new value
		want   string
	}{
		"xmp": {"gopro.MP4", []string{reset, "-XMP-exif:DateTimeOriginal=2000:01:01 00:04:00"}, "2014-07-04T13:04:00",
			"It also holds a date in local time (XMP-exif:DateTimeOriginal 2000:01:01 00:04:00), which would come out wrong", "", ""},
		"iphone": {"iphone.MOV", []string{reset, "-Keys:CreationDate=2000:01:01 00:04:00-08:00"}, "2014-07-04T13:04:00",
			"It also holds a date in local time (Keys:CreationDate 2000:01:01 00:04:00-08:00), which would come out wrong", "", ""},
		"xmp, no clock change": {"gopro.MP4", []string{reset, "-XMP-exif:DateTimeOriginal=2000:01:01 00:04:00"}, "2014-12-04T13:04:00",
			"", "XMP-exif:DateTimeOriginal", "2014:12:04 13:04:00"},
		"repeated hour, first": {"gopro.MP4", []string{"-QuickTime:CreateDate=2031:11:02 08:30:00"}, "2014-07-04T12:00:00", "", "", ""},
		"repeated hour, second": {"gopro.MP4", []string{"-QuickTime:CreateDate=2031:11:02 09:30:00"}, "2014-07-04T12:00:00",
			"The copy with its new date was not used: it reads 2014-07-04 13:00:00, not 2014-07-04 12:00:00", "", ""},
		"skipped hour": {"gopro.MP4", []string{reset}, "2014-03-09T02:30:00",
			"The copy with its new date was not used: it reads 2014-03-09 01:30:00, not 2014-03-09 02:30:00", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newShiftEnv(t)
			ctx := t.Context()
			src := filepath.Join(t.TempDir(), c.file)
			if err := os.WriteFile(src, fixture(t, c.file), 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("exiftool", append(append([]string{"-q", "-overwrite_original"}, c.args...), src)...).CombinedOutput(); err != nil {
				t.Fatalf("exiftool: %v: %s", err, out)
			}
			orig, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			rel := bbq + "/" + c.file // no stamp in its name, so it keeps it
			e.put(rel, orig)
			e.index()
			f, ok := e.badDates(catalog.FindingOpen)[c.file]
			if !ok {
				t.Fatal("the video isn't listed")
			}
			old, err1 := time.Parse(catalog.CaptureLayout, f.Members[0].Capture)
			actual, err2 := time.Parse(catalog.CaptureLayout, c.actual)
			if err := errors.Join(err1, err2); err != nil {
				t.Fatal(err)
			}
			secs := int64(actual.Sub(old) / time.Second)
			input, _ := json.Marshal(checks.SetDateInput{Seconds: &secs, Reference: rel, Actual: c.actual})
			cs, err := e.ops.Preview(ctx, checks.ActionSetDate, f.ID, input)
			if err != nil {
				t.Fatal(err)
			}
			res, err := e.ops.Apply(ctx, cs.ID)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(e.abs(rel))
			if err != nil {
				t.Fatal(err)
			}
			if c.says != "" {
				if res.Done != 0 || len(res.Skipped) != 1 || !strings.HasPrefix(res.Skipped[0].Reason, c.says) {
					t.Errorf("%+v; want it skipped saying %q", res, c.says)
				}
				if _, open := e.badDates(catalog.FindingOpen)[c.file]; !open || shaOf(b) != shaOf(orig) {
					t.Errorf("the video changed, or its finding isn't open (%v)", open)
				}
				return
			}
			v, err := media.ReadVideoMeta(e.abs(rel))
			if err != nil {
				t.Fatal(err)
			}
			if got := v.CreationTime.In(la).Format(catalog.CaptureLayout); res.Done != 1 || got != c.actual {
				t.Errorf("%+v; the video reads %s, want %s", res, got, c.actual)
			}
			if c.tag != "" && tags(t, e.abs(rel))[c.tag] != c.want {
				t.Errorf("%s = %v; want %s", c.tag, tags(t, e.abs(rel))[c.tag], c.want)
			}
		})
	}
}
