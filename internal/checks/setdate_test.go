package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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

const bbq = "Archive/2014-07-04 - BBQ"

// bbqDates archives a folder whose camera's clock was reset (its photos
// say 2000-01-01), with a RAW, a photo with no date, and a reset photo in
// another folder, then runs Bad capture dates. It returns the open
// findings by file name.
func (e *env) bbqDates() map[string]Finding {
	e.t.Helper()
	e.putDated(bbq+"/2000-01-01 00.03.12.jpg", "Canon EOS 80D", "2000-01-01 00:03:12")
	e.putDated(bbq+"/2000-01-01 00.05.00.jpg", "Canon EOS 80D", "2000-01-01 00:05:00")
	e.putDated(bbq+"/DSC0001.ARW", "Canon EOS 80D", "2000-01-01 00:04:00")
	sha := e.archive(bbq+"/nodate.jpg", []byte("a photo with no date"), 0)
	if err := e.db.PutAssetMeta(e.t.Context(), catalog.AssetMeta{SHA256: sha, Reader: headerReader, ReadAt: e.now}); err != nil {
		e.t.Fatal(err)
	}
	e.putDated("Archive/2013-05-01 - Other/2000-01-01 00.09.00.jpg", "Canon EOS 80D", "2000-01-01 00:09:00")
	e.run(CheckBadDates)
	out := map[string]Finding{}
	for _, f := range e.findings(CheckBadDates, catalog.FindingOpen) {
		out[path.Base(f.Members[0].RelPath)] = f
	}
	if len(out) != 5 {
		e.t.Fatalf("findings: %+v", out)
	}
	return out
}

func setDateIn(ids []int64, secs int64, ref, actual string) json.RawMessage {
	b, _ := json.Marshal(SetDateInput{IDs: ids, Seconds: &secs, Reference: ref, Actual: actual})
	return b
}

func TestSetDatePlan(t *testing.T) {
	e := newEnv(t)
	ff := e.bbqDates()
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
	ctx := t.Context()
	anchor := ff["2000-01-01 00.03.12.jpg"]
	fin := catalog.Finding{ID: anchor.ID, Key: anchor.Key, Folder: anchor.Folder}
	ids := []int64{anchor.ID, ff["2000-01-01 00.05.00.jpg"].ID, ff["DSC0001.ARW"].ID, ff["nodate.jpg"].ID}
	idsIn, _ := json.Marshal(SetDateInput{IDs: ids})

	got, err := d.inspectSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: idsIn})
	if err != nil {
		t.Fatal(err)
	}
	in := got.(SetDateInspect)
	if in.Folder != bbq || in.FolderDate != "2014-07-04" || len(in.Files) != 4 {
		t.Fatalf("inspect: %+v", in)
	}
	left := map[string]string{}
	for _, f := range in.Files {
		left[path.Base(f.RelPath)] = f.Left
		if f.Finding == 0 {
			t.Errorf("%s: no finding", f.RelPath)
		}
	}
	if left["2000-01-01 00.03.12.jpg"] != "" || left["DSC0001.ARW"] != "RAW files are never rewritten." || left["nodate.jpg"] != "" {
		t.Errorf("left: %v", left)
	}
	if f := in.Files[0]; f.Camera != "Canon EOS 80D" || f.Capture != "2000-01-01T00:03:12" || f.Reason != dateReset || f.NoDate {
		t.Errorf("earliest dated photo first: %+v", in.Files)
	}
	if f := in.Files[3]; path.Base(f.RelPath) != "nodate.jpg" || !f.NoDate || f.Capture != "" || f.Reason != dateNone {
		t.Errorf("the photo with no date last, with no capture time: %+v", in.Files)
	}

	// Bulk: every photo that can be set moves by the anchor's shift, each
	// step fixing its own finding; the RAW is left alone.
	dated := []int64{anchor.ID, ff["2000-01-01 00.05.00.jpg"].ID, ff["DSC0001.ARW"].ID}
	secs := int64(time.Date(2014, 7, 4, 0, 3, 12, 0, time.UTC).Sub(time.Date(2000, 1, 1, 0, 3, 12, 0, time.UTC)) / time.Second)
	plan, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: setDateIn(dated, secs, anchor.Members[0].RelPath, "2014-07-04T00:03:12")})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct {
		to      string
		finding int64
	}{
		"2000-01-01 00.03.12.jpg": {"2014-07-04 00.03.12.jpg", anchor.ID},
		"2000-01-01 00.05.00.jpg": {"2014-07-04 00.05.00.jpg", ff["2000-01-01 00.05.00.jpg"].ID},
	}
	if len(plan.Steps) != len(want) {
		t.Fatalf("steps: %+v", plan.Steps)
	}
	for _, s := range plan.Steps {
		w := want[path.Base(s.From)]
		if s.Op != catalog.OpRewrite || path.Base(s.To) != w.to || s.Finding != w.finding {
			t.Errorf("step %s -> %s, finding %d; want %s, finding %d", s.From, s.To, s.Finding, w.to, w.finding)
		}
	}
	if len(plan.Left) != 1 {
		t.Errorf("left: %+v", plan.Left)
	}
	if want := "Set the capture dates of 2 photos in 2014-07-04 - BBQ by " + FormatShift(secs); plan.Title != want {
		t.Errorf("title %q, want %q", plan.Title, want)
	}

	// One photo: the request's finding alone.
	one, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: setDateIn(nil, secs, "", "")})
	if err != nil || len(one.Steps) != 1 || one.Steps[0].Finding != anchor.ID {
		t.Fatalf("one photo: %+v, %v", one, err)
	}
	if one.Title != "Set the capture date of 2000-01-01 00.03.12.jpg to 2014-07-04 00:03:12" {
		t.Errorf("title %q", one.Title)
	}

	other := ff["2000-01-01 00.09.00.jpg"].ID
	raw := ff["DSC0001.ARW"]
	for name, c := range map[string]struct {
		req  archiveops.PlanRequest
		want error
		says string
	}{
		"spans folders": {archiveops.PlanRequest{Finding: fin, Input: setDateIn([]int64{anchor.ID, other}, secs, "", "")}, archiveops.ErrBadRequest, "one folder at a time"},
		"dated and not": {archiveops.PlanRequest{Finding: fin, Input: setDateIn(ids, secs, "", "")}, archiveops.ErrBadRequest, "apart from photos that have one"},
		"a date, not a shift": {archiveops.PlanRequest{Finding: fin, Input: dateIn(dated, "2014-07-04T12:00:00")},
			archiveops.ErrBadRequest, "give how far off it is"},
		"not the finding": {archiveops.PlanRequest{Finding: fin, Input: setDateIn([]int64{ff["2000-01-01 00.05.00.jpg"].ID}, secs, "", "")}, archiveops.ErrBadRequest, "isn't in the selection"},
		"zero":            {archiveops.PlanRequest{Finding: fin, Input: setDateIn(dated, 0, "", "")}, archiveops.ErrBadRequest, "already reads"},
		"wrong anchor":    {archiveops.PlanRequest{Finding: fin, Input: setDateIn(dated, secs+60, anchor.Members[0].RelPath, "2014-07-04T00:03:12")}, archiveops.ErrBadRequest, "doesn't match"},
		"RAW anchor":      {archiveops.PlanRequest{Finding: fin, Input: setDateIn(dated, secs, raw.Members[0].RelPath, "2014-07-04T00:04:00")}, archiveops.ErrBadRequest, "can't be set here"},
		"before 1970":     {archiveops.PlanRequest{Finding: fin, Input: setDateIn(dated, -40*365*86400, "", "")}, archiveops.ErrBadRequest, "between 1970 and 2099"},
		"only a RAW": {archiveops.PlanRequest{Finding: catalog.Finding{ID: raw.ID, Folder: raw.Folder}, Input: setDateIn(nil, secs, "", "")},
			archiveops.ErrRefused, "This photo's date can't be set here. RAW files are never rewritten."},
	} {
		_, err := d.planSetDate(ctx, c.req)
		if !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want %v saying %q", name, err, c.want, c.says)
		}
	}

	// A photo dismissed since the dialog opened is refused.
	if _, err := e.db.SetFindingState(ctx, CheckBadDates, []int64{ff["2000-01-01 00.05.00.jpg"].ID}, []string{catalog.FindingOpen}, catalog.FindingDismissed, e.now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: setDateIn(dated, secs, "", "")}); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("a dismissed photo: %v", err)
	}
}

func dateIn(ids []int64, date string) json.RawMessage {
	b, _ := json.Marshal(SetDateInput{IDs: ids, Date: date})
	return b
}

// Photos with no date get one written (MYPR-611): the date the owner gives
// goes into the first in name order, each next one a second later, every
// step fixing its own finding and keeping the file's name; a RAW with no
// date is still left alone.
func TestSetDateWritePlan(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	const folder = "Archive/2007-09-25 - Maggies Birthday"
	for _, name := range []string{"2_IMG_4036.JPG", "2_IMG_4035.JPG", "IMG_4037.CR2"} {
		sha := e.archive(folder+"/"+name, []byte("no date: "+name), 0)
		if err := e.db.PutAssetMeta(ctx, catalog.AssetMeta{SHA256: sha, Reader: headerReader, ReadAt: e.now}); err != nil {
			t.Fatal(err)
		}
	}
	e.run(CheckBadDates)
	ff := map[string]Finding{}
	var ids []int64
	for _, f := range e.findings(CheckBadDates, catalog.FindingOpen) {
		ff[path.Base(f.Members[0].RelPath)] = f
		ids = append(ids, f.ID)
	}
	if len(ff) != 3 {
		t.Fatalf("findings: %+v", ff)
	}
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
	first := ff["2_IMG_4036.JPG"] // the dialog may open on any of them
	fin := catalog.Finding{ID: first.ID, Key: first.Key, Folder: first.Folder}

	got, err := d.inspectSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: dateIn(ids, "")})
	if err != nil {
		t.Fatal(err)
	}
	in := got.(SetDateInspect)
	if in.FolderDate != "2007-09-25" || len(in.Files) != 3 {
		t.Fatalf("inspect: %+v", in)
	}
	for i, want := range []string{"2_IMG_4035.JPG", "2_IMG_4036.JPG", "IMG_4037.CR2"} {
		if f := in.Files[i]; path.Base(f.RelPath) != want || !f.NoDate || f.Capture != "" {
			t.Errorf("file %d: %+v; want %s, by name, with no date", i, f, want)
		}
	}

	plan, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: dateIn(ids, "2007-09-25T12:00:00")})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		name, note string
		finding    int64
	}{
		{"2_IMG_4035.JPG", "No date → 2007-09-25 12:00:00", ff["2_IMG_4035.JPG"].ID},
		{"2_IMG_4036.JPG", "No date → 2007-09-25 12:00:01", ff["2_IMG_4036.JPG"].ID},
	}
	if len(plan.Steps) != len(want) {
		t.Fatalf("steps: %+v", plan.Steps)
	}
	for i, s := range plan.Steps {
		w := want[i]
		if s.Op != catalog.OpRewrite || path.Base(s.From) != w.name || s.To != s.From || s.Note != w.note || s.Finding != w.finding {
			t.Errorf("step %d: %+v; want %s kept, %q, finding %d", i, s, w.name, w.note, w.finding)
		}
	}
	if len(plan.Left) != 1 || path.Base(plan.Left[0].Path) != "IMG_4037.CR2" || plan.Left[0].Reason != "RAW files are never rewritten." {
		t.Errorf("left: %+v", plan.Left)
	}
	if plan.Title != "Set the capture dates of 2 photos in 2007-09-25 - Maggies Birthday to 2007-09-25 12:00:00, a second apart" {
		t.Errorf("title %q", plan.Title)
	}

	one, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: dateIn(nil, "2007-09-25T18:30:00")})
	if err != nil || len(one.Steps) != 1 || one.Steps[0].Finding != first.ID || one.Steps[0].Note != "No date → 2007-09-25 18:30:00" {
		t.Fatalf("one photo: %+v, %v", one, err)
	}
	if one.Title != "Set the capture date of 2_IMG_4036.JPG to 2007-09-25 18:30:00" {
		t.Errorf("title %q", one.Title)
	}

	for name, c := range map[string]struct {
		input json.RawMessage
		says  string
	}{
		"no date given":  {dateIn(ids, ""), "Give the date and time it was taken."},
		"not a date":     {dateIn(ids, "2007-09-25"), "as a date and a time"},
		"before 1970":    {dateIn(ids, "1969-12-31T12:00:00"), "between 1970 and 2099"},
		"next day":       {dateIn(ids, "2007-09-25T23:59:59"), "the next day"},
		"a shift":        {setDateIn(ids, 60, "", ""), "a date, not a shift"},
		"a date and one": {[]byte(`{"ids":[` + fmt.Sprint(first.ID) + `],"date":"2007-09-25T12:00:00","seconds":60}`), "a date, not a shift"},
	} {
		_, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: c.input})
		if !errors.Is(err, archiveops.ErrBadRequest) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want a bad request saying %q", name, err, c.says)
		}
	}
	// The last photo at 23:59:59 on its own is fine: nothing runs past midnight.
	if _, err := d.planSetDate(ctx, archiveops.PlanRequest{Finding: fin, Input: dateIn(nil, "2007-09-25T23:59:59")}); err != nil {
		t.Errorf("one photo at 23:59:59: %v", err)
	}
}

// writeAt gives each step of a change that writes dates its own second,
// in step order; a change that shifts has none.
func TestSetDateWriteAt(t *testing.T) {
	cs := catalog.Changeset{ID: 7, Input: `{"ids":[1,2,3],"date":"2007-09-25T12:00:00"}`,
		Steps: []catalog.ChangeStep{{Seq: 1, Op: catalog.OpRewrite}, {Seq: 2, Op: catalog.OpRewrite}, {Seq: 3, Op: catalog.OpRewrite}}}
	for i, st := range cs.Steps {
		at, ok, err := writeAt(cs, st)
		if want := time.Date(2007, 9, 25, 12, 0, i, 0, time.UTC); err != nil || !ok || !at.Equal(want) {
			t.Errorf("step %d: %v, %v, %v; want %v", st.Seq, at, ok, err, want)
		}
	}
	if _, _, err := writeAt(cs, catalog.ChangeStep{Seq: 9}); err == nil {
		t.Error("a step the change hasn't: no error")
	}
	shift := catalog.Changeset{Input: `{"ids":[1],"seconds":60}`, Steps: cs.Steps}
	if _, ok, err := writeAt(shift, cs.Steps[0]); ok || err != nil {
		t.Errorf("a shift: %v, %v", ok, err)
	}
	// A step that isn't a photo's rewrite (a rename) would put every later
	// photo a second off: no photo of that change gets a time.
	renamed := cs
	renamed.Steps = []catalog.ChangeStep{{Seq: 1, Op: catalog.OpRewrite}, {Seq: 2, Op: catalog.OpRename}, {Seq: 3, Op: catalog.OpRewrite}}
	for _, st := range renamed.Steps {
		if _, _, err := writeAt(renamed, st); err == nil || !strings.Contains(err.Error(), "step 2 isn't a rewrite") {
			t.Errorf("step %d of a change with a rename: %v", st.Seq, err)
		}
	}
}

// writeArgs writes DateTimeOriginal and CreateDate over nothing but a
// placeholder, and leaves alone a photo that holds a date already, in any
// format, in either of them or in the XMP or IPTC dates Immich falls back
// on, naming the date it kept.
func TestSetDateWriteArgs(t *testing.T) {
	at := time.Date(2007, 9, 25, 12, 0, 0, 0, time.UTC)
	tag := func(g0, v string) archiveops.Tag { return archiveops.Tag{Group0: g0, Group2: "Time", Value: v} }
	for _, blank := range []string{"0000:00:00 00:00:00", "    :  :     :  :  ", "", "  "} {
		args, err := writeArgs(at, archiveops.Tags{"EXIF:IFD0:Make": {Group0: "EXIF", Value: "Canon"},
			"EXIF:ExifIFD:DateTimeOriginal": tag("EXIF", blank), "XMP:XMP-xmp:CreateDate": tag("XMP", blank)})
		if err != nil {
			t.Fatalf("placeholder %q: %v", blank, err)
		}
		if got := strings.Join(args, " "); !strings.Contains(got, "-api NoMandatory=1") ||
			!strings.HasSuffix(got, "-ExifIFD:DateTimeOriginal=2007:09:25 12:00:00 -ExifIFD:CreateDate=2007:09:25 12:00:00") {
			t.Errorf("args: %q", got)
		}
	}
	for name, c := range map[string]struct {
		tags archiveops.Tags
		says string
	}{
		"EXIF":                  {archiveops.Tags{"EXIF:ExifIFD:CreateDate": tag("EXIF", "2007:09:25 14:03:00")}, "inside it already (ExifIFD:CreateDate 2007:09:25 14:03:00)"},
		"EXIF, another format":  {archiveops.Tags{"EXIF:ExifIFD:DateTimeOriginal": tag("EXIF", "2007-09-25 14:03:00")}, "(ExifIFD:DateTimeOriginal 2007-09-25 14:03:00)"},
		"EXIF, no seconds":      {archiveops.Tags{"EXIF:ExifIFD:DateTimeOriginal": tag("EXIF", "2007:09:25 14:03")}, "(ExifIFD:DateTimeOriginal 2007:09:25 14:03)"},
		"XMP-exif":              {archiveops.Tags{"XMP:XMP-exif:DateTimeOriginal": tag("XMP", "2007:09:25 14:03:00")}, "in its XMP or IPTC (XMP-exif:DateTimeOriginal 2007:09:25 14:03:00)"},
		"XMP-xmp":               {archiveops.Tags{"XMP:XMP-xmp:CreateDate": tag("XMP", "2007:09:25 14:03:00")}, "(XMP-xmp:CreateDate 2007:09:25 14:03:00)"},
		"XMP-photoshop":         {archiveops.Tags{"XMP:XMP-photoshop:DateCreated": tag("XMP", "2007:09:25")}, "(XMP-photoshop:DateCreated 2007:09:25)"},
		"IPTC":                  {archiveops.Tags{"IPTC:IPTC:DateCreated": tag("IPTC", "2007:09:25")}, "(IPTC:DateCreated 2007:09:25)"},
		"a second IPTC block":   {archiveops.Tags{"IPTC:IPTC2:DateCreated": tag("IPTC", "2007:09:25")}, "(IPTC2:DateCreated 2007:09:25)"},
		"EXIF named before XMP": {archiveops.Tags{"XMP:XMP-xmp:CreateDate": tag("XMP", "2001:01:01 00:00:00"), "EXIF:ExifIFD:CreateDate": tag("EXIF", "2007:09:25 14:03")}, "inside it already (ExifIFD:CreateDate 2007:09:25 14:03)"},
	} {
		if _, err := writeArgs(at, c.tags); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want it kept, saying %q", name, err, c.says)
		}
	}
	// Other XMP dates (when it was edited, say) aren't capture dates: written as usual.
	if _, err := writeArgs(at, archiveops.Tags{"XMP:XMP-xmp:ModifyDate": tag("XMP", "2020:01:01 10:00:00")}); err != nil {
		t.Errorf("an XMP ModifyDate: %v", err)
	}
}

// writeDiffs accepts a copy that differs from its original by the written
// dates alone (and what exiftool must add or move for them), and names
// anything else.
func TestSetDateWriteDiffs(t *testing.T) {
	const want = "2007:09:25 12:00:00"
	before := map[string]any{"EXIF:IFD0:Make": "Canon", "File:File:ImageWidth": json.Number("640"),
		"QuickTime:QuickTime:MediaDataSize": json.Number("676"), "EXIF:IFD1:ThumbnailOffset": json.Number("406")}
	ok := map[string]any{"EXIF:IFD0:Make": "Canon", "File:File:ImageWidth": json.Number("640"),
		"QuickTime:QuickTime:MediaDataSize": json.Number("782"), "EXIF:IFD1:ThumbnailOffset": json.Number("470"),
		"EXIF:ExifIFD:DateTimeOriginal": want, "EXIF:ExifIFD:CreateDate": want, "File:File:ExifByteOrder": "MM",
		"Composite:Composite:SubSecDateTimeOriginal": want, "ExifTool:ExifTool:Warning": "anything"}
	if got := writeDiffs(before, ok, want, true); len(got) != 0 {
		t.Errorf("a good HEIC copy: %v", got)
	}
	if got := writeDiffs(before, ok, want, false); len(got) != 1 || !strings.Contains(got[0], "MediaDataSize changed") {
		t.Errorf("a JPEG's media data size changed: %v", got)
	}
	bad := map[string]any{"File:File:ImageWidth": json.Number("640"), "QuickTime:QuickTime:MediaDataSize": json.Number("676"),
		"EXIF:ExifIFD:DateTimeOriginal": "2007:09:25 12:00:01", "EXIF:IFD0:Software": "exiftool"}
	got := strings.Join(writeDiffs(before, bad, want, true), "; ")
	for _, s := range []string{"IFD0:Make is gone", "IFD0:Software was added", "ExifIFD:DateTimeOriginal reads 2007:09:25 12:00:01, not " + want,
		"ExifIFD:CreateDate wasn't written"} {
		if !strings.Contains(got, s) {
			t.Errorf("bad copy: %q; want %q", got, s)
		}
	}
	// A written tag that held a date before was written over, whatever its
	// format: refused even though it now reads the new date. A placeholder may go.
	over := map[string]any{"EXIF:ExifIFD:DateTimeOriginal": "2007-09-25 14:03:00", "EXIF:ExifIFD:CreateDate": "0000:00:00 00:00:00"}
	if got := writeDiffs(over, map[string]any{"EXIF:ExifIFD:DateTimeOriginal": want, "EXIF:ExifIFD:CreateDate": want}, want, false); len(got) != 1 ||
		got[0] != "ExifIFD:DateTimeOriginal held a date (2007-09-25 14:03:00), which was written over" {
		t.Errorf("a date written over: %v", got)
	}
	// A PreviewImage that wasn't a picture (a pointer an earlier edit left
	// aimed at XMP padding) may be gone: exiftool won't copy it. A real one
	// (FF D8 FF, base64 "/9j/") gone is refused, and so is any other change.
	const preview = "MakerNotes:PreviewIFD:PreviewImage"
	dated := map[string]any{"EXIF:ExifIFD:DateTimeOriginal": want, "EXIF:ExifIFD:CreateDate": want}
	for name, c := range map[string]struct {
		before, after any // nil after: gone
		says          string
	}{
		"padding, base64":  {"base64:ICAgICAgICAgICAgICAgICAgICAgICAgICAg", nil, ""},
		"padding, text":    {"                          ", nil, ""},
		"empty":            {"", nil, ""},
		"a JPEG":           {"base64:/9j/2wCEAAMCAgICAgMCAgI", nil, "PreviewIFD:PreviewImage is gone"},
		"not a string":     {json.Number("26"), nil, "PreviewIFD:PreviewImage is gone"},
		"padding, changed": {"                          ", "base64:/9j/2wCE", "PreviewIFD:PreviewImage differs"},
	} {
		before := map[string]any{preview: c.before}
		after := maps.Clone(dated)
		if c.after != nil {
			after[preview] = c.after
		}
		got := strings.Join(writeDiffs(before, after, want, false), "; ")
		if c.says == "" && got != "" || !strings.Contains(got, c.says) {
			t.Errorf("%s: %q; want %q", name, got, c.says)
		}
	}
	// Only a maker note's: another group's PreviewImage that wasn't a JPEG and is gone is refused.
	for _, k := range []string{"EXIF:IFD0:PreviewImage", "QuickTime:QuickTime:PreviewImage", "XMP:XMP-xmp:PreviewImage"} {
		if got := writeDiffs(map[string]any{k: "base64:ICAgICAg"}, dated, want, false); len(got) != 1 || !strings.HasSuffix(got[0], ":PreviewImage is gone") {
			t.Errorf("%s gone: %v", k, got)
		}
	}
	// Only a PreviewImage: a thumbnail that wasn't a JPEG and is gone is refused.
	if got := writeDiffs(map[string]any{"EXIF:IFD1:ThumbnailImage": "    "}, dated, want, false); len(got) != 1 || got[0] != "IFD1:ThumbnailImage is gone" {
		t.Errorf("a thumbnail gone: %v", got)
	}
}

// Set date is offered on Bad capture dates, with Shift times' rewrite and
// its own quarantine batch.
func TestSetDateAction(t *testing.T) {
	for _, a := range Actions(nil, "", nil) {
		if a.ID != ActionSetDate {
			continue
		}
		if a.CheckID != CheckBadDates || a.Title != "Set date" || a.Rewrite == nil || a.Rewrite.Label != SetDateLabel || a.Inspect == nil {
			t.Errorf("set date: %+v", a)
		}
		if got := changeName(catalog.QuarantineFile{CheckID: SetDateLabel}); got != "Set date" {
			t.Errorf("its batch is named %q", got)
		}
		return
	}
	t.Error("no Set date action")
}

// The photos the dialog lists are the selection's files as the catalog has
// them: a photo that moved since the check ran is left alone.
func TestSetDateLeavesAMovedPhoto(t *testing.T) {
	e := newEnv(t)
	ff := e.bbqDates()
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
	f := ff["2000-01-01 00.05.00.jpg"]
	sha := f.Members[0].SHA256
	if err := e.db.SetArchivePath(t.Context(), sha, bbq+"/elsewhere.jpg", e.asset(sha).Mtime, e.now); err != nil {
		t.Fatal(err)
	}
	got, err := d.inspectSetDate(t.Context(), archiveops.PlanRequest{Finding: catalog.Finding{ID: f.ID, Folder: f.Folder}})
	if err != nil {
		t.Fatal(err)
	}
	if files := got.(SetDateInspect).Files; len(files) != 1 || files[0].Left != whyMoved || files[0].Kind != media.KindImage || files[0].Capture != "" || files[0].NoDate {
		t.Errorf("a moved photo: %+v", files)
	}
}

// fixedBulk stores n Bad capture dates findings in folder bbq, fixed by one
// applied change whose steps name them (as a Set date of n photos leaves
// them), and returns the change's id.
func (e *env) fixedBulk(n int) int64 {
	e.t.Helper()
	ctx := e.t.Context()
	var in []catalog.FindingInput
	for i := range n {
		rel := fmt.Sprintf("%s/2000-01-01 00.%02d.%02d.jpg", bbq, i/60, i%60)
		sha := shaOf([]byte(rel))
		b, err := json.Marshal(Finding{Folder: bbq, Reason: dateReset, Detail: "Camera reset date",
			Members: []Member{{SHA256: sha, RelPath: rel, Size: 4 << 20, Kind: media.KindImage, Capture: "2000-01-01T00:00:00"}}})
		if err != nil {
			e.t.Fatal(err)
		}
		in = append(in, catalog.FindingInput{Key: sha, Folder: bbq, Data: string(b)})
	}
	if err := e.db.ReplaceFindings(ctx, CheckBadDates, in, e.now, e.now); err != nil {
		e.t.Fatal(err)
	}
	rows, _, err := e.db.Findings(ctx, CheckBadDates, catalog.FindingOpen, n)
	if err != nil || len(rows) != n {
		e.t.Fatalf("findings: %d, %v", len(rows), err)
	}
	cs := catalog.Changeset{Action: ActionSetDate, CheckID: CheckBadDates, FindingID: rows[0].ID, FindingKey: rows[0].Key,
		Title: "Set the capture dates", CreatedAt: e.now}
	for _, r := range rows {
		f, err := decodeFinding(r)
		if err != nil {
			e.t.Fatal(err)
		}
		from := f.Members[0].RelPath
		cs.Steps = append(cs.Steps, catalog.ChangeStep{Op: catalog.OpRewrite, From: from, To: strings.Replace(from, "2000-01-01", "2014-07-04", 1),
			SHA256: f.Members[0].SHA256, Size: 4 << 20, Note: "2000-01-01 00:00:00 → 2014-07-04 00:00:00", FindingID: r.ID})
	}
	id, err := e.db.AddChangeset(ctx, cs)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.db.SetChangesetState(ctx, id, catalog.ChangePlanned, catalog.ChangeApplying); err != nil {
		e.t.Fatal(err)
	}
	for i := range cs.Steps {
		if err := e.db.SetStepState(ctx, id, i+1, catalog.StepPlanned, catalog.StepDone, ""); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := e.db.FinishChangeset(ctx, id, catalog.ChangeApplying, catalog.ChangeApplied, e.now); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// The Fixed tab lists each finding a change of several fixed with its own
// step and how many the change fixed, never every step of the change: its
// response grows with the photos, not with their square (MYPR-608: 1,000
// photos made 347 MB).
func TestFixedFindingsOfABulkChangeStayFlat(t *testing.T) {
	perFinding := map[int]float64{}
	for _, n := range []int{10, 400} {
		e := newEnv(t)
		id := e.fixedBulk(n)
		ff := e.findings(CheckBadDates, catalog.FindingFixed)
		if len(ff) != n {
			t.Fatalf("n=%d: %d fixed", n, len(ff))
		}
		for _, f := range ff {
			c := f.Change
			if c == nil || c.ID != id || c.Findings != n || len(c.Steps) != 1 || c.Steps[0].FindingID != f.ID || f.Key != f.Members[0].SHA256 {
				t.Fatalf("n=%d: finding %d: key %q, change %+v", n, f.ID, f.Key, c)
			}
		}
		b, err := json.Marshal(map[string]any{"findings": ff})
		if err != nil {
			t.Fatal(err)
		}
		perFinding[n] = float64(len(b)) / float64(n)
		t.Logf("n=%d: %d bytes, %.0f a finding", n, len(b), perFinding[n])
	}
	if perFinding[400] > 1.2*perFinding[10] {
		t.Errorf("a finding takes %.0f bytes in a change of 400, %.0f in one of 10: the response grows faster than the change", perFinding[400], perFinding[10])
	}
}

// A HEIC with no date gets one through the real exiftool: its EXIF item
// (kept in the media data, which grows) gains the date and nothing else,
// whether it had an EXIF item without dates or none at all, and the
// header pass reads the new date. The picture check is a fake here: the
// end-to-end tests cover JPEGs with the real renderer.
func TestSetDateVerifyWriteHEIC(t *testing.T) {
	needExiftool(t)
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "heic", "20261204_032517000_iOS.heic"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2007, 9, 25, 12, 0, 0, 0, time.UTC)
	for name, strip := range map[string][]string{"no dates": {"-AllDates="}, "no EXIF": {"-EXIF:all="}} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			orig := filepath.Join(t.TempDir(), "IMG_0002.HEIC")
			if err := os.WriteFile(orig, src, 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("exiftool", append(append([]string{"-q", "-overwrite_original"}, strip...), orig)...).CombinedOutput(); err != nil {
				t.Fatalf("exiftool: %v %s", err, out)
			}
			b, _ := os.ReadFile(orig)
			rel := "Archive/2007-09-25 - Maggies Birthday/IMG_0002.HEIC"
			oldSHA := e.archive(rel, b, 0)
			abs := filepath.Join(e.photos, rel)
			var m catalog.AssetMeta
			if readMeta(abs, media.KindImage, &m); m.CaptureSource == string(media.SourceExif) {
				t.Fatalf("the original reads a date: %+v", m)
			}
			before := readTags(t, abs)
			args, err := writeArgs(at, before)
			if err != nil {
				t.Fatal(err)
			}
			cp := filepath.Join(t.TempDir(), "copy.HEIC")
			if out, err := exec.Command("exiftool", append(args, "-o", cp, abs)...).CombinedOutput(); err != nil {
				t.Fatalf("exiftool: %v %s", err, out)
			}
			cb, _ := os.ReadFile(cp)
			newSHA := shaOf(cb)
			cs := catalog.Changeset{ID: 1, Input: string(dateIn([]int64{1}, at.Format(catalog.CaptureLayout))), Steps: []catalog.ChangeStep{{Seq: 1, Op: catalog.OpRewrite}}}
			req := archiveops.VerifyRequest{Changeset: cs, Step: catalog.ChangeStep{Seq: 1, From: rel, To: rel, SHA256: oldSHA}, Original: abs, Copy: cp,
				NewSHA256: newSHA, Before: before.Values(), After: readTags(t, cp).Values(), Tags: before}
			pic := encode(t, scene(10, 10), 90)
			d := shiftDeps{db: e.db, now: func() time.Time { return e.now }, thumbs: &fakeThumbs{dir: t.TempDir(), pics: map[string][]byte{oldSHA: pic, newSHA: pic}}}
			v, err := d.setDateVerify(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if v.Why != "" || v.Meta.CaptureSource != string(media.SourceExif) || wallSeconds(v.Meta.CaptureTime) != wallSeconds(at) || v.Meta.DHash == "" {
				t.Errorf("verify: %+v", v)
			}
		})
	}
}

// verify is a second guard: a copy made from an original that held a date
// (writeArgs should have left it alone) is refused, naming the date.
func TestSetDateVerifyRefusesAKeptDate(t *testing.T) {
	cs := catalog.Changeset{ID: 1, Input: string(dateIn([]int64{1}, "2007-09-25T12:00:00")), Steps: []catalog.ChangeStep{{Seq: 1, Op: catalog.OpRewrite}}}
	req := archiveops.VerifyRequest{Changeset: cs, Step: catalog.ChangeStep{Seq: 1, Op: catalog.OpRewrite},
		Tags: archiveops.Tags{"XMP:XMP-exif:DateTimeOriginal": {Group0: "XMP", Group2: "Time", Value: "2007:09:25 14:03:00"}}}
	v, err := shiftDeps{}.setDateVerify(t.Context(), req)
	if err != nil || v.Why != "The copy with its new date was not used: it had a date already (XMP-exif:DateTimeOriginal 2007:09:25 14:03:00)." {
		t.Errorf("verify: %+v, %v", v, err)
	}
}

// verify against the real exiftool, on a Nikon's maker note preview: a
// "preview" that is XMP padding (testdata/setdate/brokenpreview.jpg, as
// Windows Photo Viewer leaves a rotated Coolpix photo) is dropped by
// exiftool and the copy is used; a real preview kept passes, and a real
// preview gone is refused.
func TestSetDateVerifyPreviews(t *testing.T) {
	needExiftool(t)
	at := time.Date(2004, 5, 15, 12, 0, 0, 0, time.UTC)
	broken, err := os.ReadFile(filepath.Join("..", "..", "testdata", "setdate", "brokenpreview.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	// A real preview: NikonD70.jpg with its dates removed and a JPEG put in its PreviewIFD.
	dir := t.TempDir()
	pv, real := filepath.Join(dir, "preview.jpg"), filepath.Join(dir, "real.jpg")
	if err := os.WriteFile(pv, encode(t, scene(10, 10), 90), 0o644); err != nil {
		t.Fatal(err)
	}
	d70, err := os.ReadFile(filepath.Join("..", "..", "testdata", "exiftool", "NikonD70.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, d70, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-AllDates=", "-PreviewImage<="+pv, real).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v %s", err, out)
	}
	withPreview, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		file  []byte
		extra []string // more exiftool arguments: what goes wrong in the write
		says  string   // "" = the copy is used
	}{
		"broken preview":    {broken, nil, ""},
		"real preview kept": {withPreview, nil, ""},
		"real preview gone": {withPreview, []string{"-PreviewImage="}, "PreviewIFD:PreviewImage is gone"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			rel := "Archive/2004-05-15 - Nikon/DSC_0001.JPG"
			oldSHA := e.archive(rel, c.file, 0)
			abs := filepath.Join(e.photos, rel)
			before := readTags(t, abs)
			pv, ok := before["MakerNotes:PreviewIFD:PreviewImage"]
			if !ok {
				t.Fatalf("the original has no PreviewImage: %v", before)
			}
			// As DSCN1874's: the broken one arrives as base64 (it isn't text), and isn't a JPEG.
			if v, _ := pv.Value.(string); name == "broken preview" && !strings.HasPrefix(v, "base64:ICAg") || name != "broken preview" && !strings.HasPrefix(v, "base64:/9j/") {
				t.Fatalf("the original's PreviewImage reads %.40q", v)
			}
			args, err := writeArgs(at, before)
			if err != nil {
				t.Fatal(err)
			}
			cp := filepath.Join(t.TempDir(), "copy.JPG")
			if out, err := exec.Command("exiftool", append(append(args, c.extra...), "-o", cp, abs)...).CombinedOutput(); err != nil {
				t.Fatalf("exiftool: %v %s", err, out)
			}
			after := readTags(t, cp)
			if _, ok := after["MakerNotes:PreviewIFD:PreviewImage"]; ok == (name != "real preview kept") {
				t.Fatalf("the copy's PreviewImage: present %v", ok)
			}
			cb, _ := os.ReadFile(cp)
			newSHA := shaOf(cb)
			cs := catalog.Changeset{ID: 1, Input: string(dateIn([]int64{1}, at.Format(catalog.CaptureLayout))), Steps: []catalog.ChangeStep{{Seq: 1, Op: catalog.OpRewrite}}}
			req := archiveops.VerifyRequest{Changeset: cs, Step: catalog.ChangeStep{Seq: 1, Op: catalog.OpRewrite, From: rel, To: rel, SHA256: oldSHA},
				Original: abs, Copy: cp, NewSHA256: newSHA, Before: before.Values(), After: after.Values(), Tags: before}
			pic := encode(t, scene(10, 10), 90)
			d := shiftDeps{db: e.db, now: func() time.Time { return e.now }, thumbs: &fakeThumbs{dir: t.TempDir(), pics: map[string][]byte{oldSHA: pic, newSHA: pic}}}
			v, err := d.setDateVerify(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if c.says == "" && v.Why != "" || !strings.Contains(v.Why, c.says) {
				t.Errorf("verify: %q; want %q", v.Why, c.says)
			}
		})
	}
}

// Videos (MYPR-652): one with a wrong date is moved like a photo, one with
// no date is left alone.
func TestSetDateVideos(t *testing.T) {
	e := newEnv(t)
	video := func(name string, at time.Time) {
		m := catalog.AssetMeta{SHA256: e.archive(bbq+"/"+name, []byte(name), 0), Reader: headerReader, ReadAt: e.now, Camera: "Canon EOS 80D",
			CaptureTime: at, CaptureSource: string(media.SourceMvhd)}
		if err := e.db.PutAssetMeta(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	e.putDated(bbq+"/2000-01-01 00.03.12.jpg", "Canon EOS 80D", "2000-01-01 00:03:12")
	video("2000-01-01 00.04.00.MP4", time.Date(2000, 1, 1, 0, 4, 0, 0, time.Local))
	video("clip.AVI", time.Date(2000, 1, 1, 0, 5, 0, 0, time.Local))
	e.run(CheckBadDates)
	ff := map[string]Finding{}
	for _, f := range e.findings(CheckBadDates, catalog.FindingOpen) {
		ff[path.Base(f.Members[0].RelPath)] = f
	}
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }}
	mp4, avi := ff["2000-01-01 00.04.00.MP4"], ff["clip.AVI"]
	fin := catalog.Finding{ID: mp4.ID, Key: mp4.Key, Folder: mp4.Folder}
	secs := int64(time.Date(2014, 7, 4, 13, 4, 0, 0, time.UTC).Sub(time.Date(2000, 1, 1, 0, 4, 0, 0, time.UTC)) / time.Second)
	plan := func(ids ...int64) (archiveops.Plan, error) {
		return d.planSetDate(t.Context(), archiveops.PlanRequest{Finding: fin, Input: setDateIn(ids, secs, mp4.Members[0].RelPath, "2014-07-04T13:04:00")})
	}
	one, err := plan(mp4.ID)
	if err != nil || len(one.Steps) != 1 || path.Base(one.Steps[0].To) != "2014-07-04 13.04.00.MP4" ||
		one.Title != "Set the capture date of 2000-01-01 00.04.00.MP4 to 2014-07-04 13:04:00" {
		t.Fatalf("one video: %+v, %v", one, err)
	}
	both, err := plan(mp4.ID, ff["2000-01-01 00.03.12.jpg"].ID, avi.ID)
	if err != nil || len(both.Steps) != 2 || !strings.HasPrefix(both.Title, "Set the capture dates of 2 files in ") ||
		len(both.Left) != 1 || both.Left[0].Reason != "SD2NAS doesn't rewrite .avi files." {
		t.Fatalf("a photo and videos: %+v, %v", both, err)
	}
	// Its date went since the check ran: never treated as a photo to write a date into.
	if err := e.db.PutAssetMeta(t.Context(), catalog.AssetMeta{SHA256: mp4.Key, Reader: headerReader, ReadAt: e.now}); err != nil {
		t.Fatal(err)
	}
	if _, err := plan(mp4.ID); !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), "This video's date can't be set here. It has no date inside it") {
		t.Errorf("a video with no date: %v", err)
	}
}

func TestHeaderShift(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip(err)
	}
	was := time.Local
	time.Local = la
	t.Cleanup(func() { time.Local = was })
	winter := time.Date(2000, 1, 1, 0, 3, 0, 0, la)
	const day = 86400
	for _, c := range []struct {
		kind       media.Kind
		secs, want int64
	}{
		{media.KindVideo, 5000 * day, 5000*day - 3600}, // to 2013-09-09, in daylight saving
		{media.KindVideo, 5100 * day, 5100 * day},      // to 2013-12-18
		{media.KindImage, 5000 * day, 5000 * day},      // EXIF is a wall clock
	} {
		if got := headerShift(c.kind, winter, c.secs); got != c.want {
			t.Errorf("headerShift(%s, %d) = %d; want %d", c.kind, c.secs, got, c.want)
		}
	}
}
