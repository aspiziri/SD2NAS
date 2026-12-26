package checks

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// Set date on Bad capture dates (MYPR-608): the owner says when a photo
// was really taken, and its capture date is corrected inside the file.
// Under the hood it is Shift times: every selected photo moves by the same
// amount (worked out from one of them, the anchor, and its real time), so
// a reset camera's photos keep their order and the gaps between them. It
// rewrites with Shift times' exiftool arguments and checks, and fixes one
// finding a photo: each step names its finding, so the change fixes (and a
// revert opens again) every photo whose rewrite was done.
//
// A photo with no date inside it (MYPR-611) has nothing to shift from, so
// Set date writes one instead: the date and time the owner gives goes into
// its EXIF DateTimeOriginal and CreateDate. Several such photos get the
// same date a second apart, in name order (a camera numbers its photos in
// the order it took them), so they keep their order everywhere that sorts
// by capture time. A selection is either all dated or all undated: one
// date can't mean "move by this much" for some photos and "this is when"
// for others.
//
// Videos (MYPR-652) are listed only for a date that is wrong, so they are
// always shifted, never written to. Their header is in UTC, so the shift
// inside the file allows for daylight saving (headerShift). Where that
// changes the shift, a video that also holds local-time dates is left alone
// (localDate): one shift can't be right for both.
const (
	ActionSetDate = "set_date"
	// SetDateLabel is the quarantine batch the originals go to.
	SetDateLabel = "set_date"
)

// SetDateInput is the owner's input to Set date: the photos' findings (one
// folder's; the finding the request names among them), the shift in
// seconds, and the photo it was worked out from with its real time
// (Reference and Actual, which the plan checks against Seconds). Photos
// with no date take Date instead of a shift.
type SetDateInput struct {
	IDs       []int64 `json:"ids"`
	Seconds   *int64  `json:"seconds"`
	Reference string  `json:"reference,omitempty"` // rel_path of one of the photos
	Actual    string  `json:"actual,omitempty"`    // when it was really taken, 2006-01-02T15:04:05
	// Date is when photos with no date were taken, 2006-01-02T15:04:05:
	// written into the first in name order, each next one a second later.
	Date string `json:"date,omitempty"`
}

// SetDateFile is one photo the Set date dialog lists: Shift times' file,
// with its camera and its finding.
type SetDateFile struct {
	ShiftFile
	Finding int64  `json:"finding_id"`
	Camera  string `json:"camera"`            // "" = it names none
	Reason  string `json:"reason"`            // the finding's reason: reset, future or none
	NoDate  bool   `json:"no_date,omitempty"` // it has no date inside it: Set date writes one (Capture is "")
}

// SetDateInspect is what the Set date dialog shows: the photos, earliest
// first, and the date the folder's name gives (for the prefill).
type SetDateInspect struct {
	Folder     string        `json:"folder"`
	FolderDate string        `json:"folder_date,omitempty"` // YYYY-MM-DD; "" = its name has none
	Files      []SetDateFile `json:"files"`
}

// maxSetDate bounds the photos of one Set date: a change's steps at most.
const maxSetDate = 20_000

const whyMoved = "It moved or changed since the check ran. Run the check again."

// whyMixed refuses a selection of dated and undated photos.
const whyMixed = "Set photos with no date apart from photos that have one: a date is written into those with none, while the others move by how far off theirs is."

// setDateFile is a selected photo: Shift times' file and its finding.
type setDateFile struct {
	shiftFile
	finding int64
	reason  string
	noDate  bool // no capture time inside it (its catalog time is the file's modified time): Set date writes one into a photo
}

// selected reads the photos of the owner's selection (the input's ids, or
// the request's finding alone): open Bad capture dates findings of one
// folder, the dated ones earliest first, then those with no date by name,
// each with why Set date leaves it alone ("" = it can be set).
func (d shiftDeps) selected(ctx context.Context, req archiveops.PlanRequest, in SetDateInput) ([]setDateFile, string, error) {
	ids := in.IDs
	if len(ids) == 0 {
		ids = []int64{req.Finding.ID}
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	if len(ids) > maxSetDate {
		return nil, "", archiveops.BadInput("Pick at most %d files.", maxSetDate)
	}
	if !slices.Contains(ids, req.Finding.ID) {
		return nil, "", archiveops.BadInput("The file the dialog opened on isn't in the selection. Open the dialog again.")
	}
	rows, err := d.db.FindingsByID(ctx, CheckBadDates, ids)
	if err != nil {
		return nil, "", err
	}
	folder := req.Finding.Folder
	var shas []string
	ff := make([]Finding, 0, len(ids))
	for _, id := range ids {
		row, ok := rows[id]
		switch {
		case !ok:
			return nil, "", archiveops.Refuse("A file you picked is no longer listed. Run the check again.")
		case row.State != catalog.FindingOpen:
			return nil, "", archiveops.Refuse("A file you picked was dismissed or fixed already.")
		case row.Folder != folder:
			return nil, "", archiveops.BadInput("Set dates one folder at a time.")
		}
		f, err := decodeFinding(row)
		if err != nil {
			return nil, "", err
		}
		if len(f.Members) != 1 {
			return nil, "", fmt.Errorf("bad capture dates finding %d has %d members", f.ID, len(f.Members))
		}
		ff = append(ff, f)
		shas = append(shas, f.Members[0].SHA256)
	}
	as, err := d.db.AssetsByHash(ctx, shas)
	if err != nil {
		return nil, "", err
	}
	out := make([]setDateFile, 0, len(ff))
	for _, f := range ff {
		m := f.Members[0]
		a, ok := as[m.SHA256]
		if !ok || a.State != catalog.StateArchived || a.RelPath != m.RelPath {
			a = catalog.Asset{SHA256: m.SHA256, RelPath: m.RelPath, Kind: m.Kind}
			out = append(out, setDateFile{shiftFile: shiftFile{a: a, left: whyMoved}, finding: f.ID, reason: f.Reason})
			continue
		}
		meta, err := d.db.AssetMetaOf(ctx, a.SHA256)
		if err != nil && !errors.Is(err, catalog.ErrNotFound) {
			return nil, "", err
		}
		sf := setDateFile{shiftFile: shiftFile{a: a, meta: meta}, finding: f.ID, reason: f.Reason,
			noDate: !hasCapture(meta)}
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(a.RelPath), "."))
		switch {
		case a.Kind == media.KindRaw:
			sf.left = "RAW files are never rewritten."
		case !shiftExts[ext]:
			sf.left = fmt.Sprintf("SD2NAS doesn't rewrite .%s files.", ext)
		case meta.Problem != catalog.ProblemNone:
			sf.left = "The Broken files check found a problem with it."
		case sf.noDate && a.Kind == media.KindVideo:
			sf.left = "It has no date inside it, and SD2NAS writes dates only into photos."
		}
		out = append(out, sf)
	}
	slices.SortFunc(out, func(x, y setDateFile) int {
		switch {
		case x.noDate != y.noDate:
			if x.noDate {
				return 1
			}
			return -1
		case x.noDate:
			return strings.Compare(x.a.RelPath, y.a.RelPath) // their catalog time is only the modified time
		}
		return cmp.Or(x.meta.CaptureTime.Compare(y.meta.CaptureTime), strings.Compare(x.a.RelPath, y.a.RelPath))
	})
	return out, folder, nil
}

func parseSetDate(raw json.RawMessage) (SetDateInput, error) {
	var in SetDateInput
	if len(raw) == 0 {
		return in, nil
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, archiveops.BadInput("Send the photos and when they were really taken.")
	}
	return in, nil
}

// inspectSetDate lists the selected photos for the dialog: each with its
// capture time, camera and why it is left alone, and the folder's date.
func (d shiftDeps) inspectSetDate(ctx context.Context, req archiveops.PlanRequest) (any, error) {
	in, err := parseSetDate(req.Input)
	if err != nil {
		return nil, err
	}
	ff, folder, err := d.selected(ctx, req, in)
	if err != nil {
		return nil, err
	}
	out := SetDateInspect{Folder: folder, Files: []SetDateFile{}}
	if df, ok := folderOf(folder + "/x"); ok {
		out.FolderDate = df.date()
	}
	for _, f := range ff {
		capture := ""
		if !f.noDate && !f.meta.CaptureTime.IsZero() {
			capture = f.meta.CaptureTime.Format(catalog.CaptureLayout)
		}
		out.Files = append(out.Files, SetDateFile{ShiftFile: ShiftFile{RelPath: f.a.RelPath, SHA256: f.a.SHA256, Kind: f.a.Kind,
			Capture: capture, Left: f.left}, Finding: f.finding, Camera: f.meta.Camera, Reason: f.reason, NoDate: f.noDate})
	}
	return out, nil
}

// planSetDate moves every selected photo that can be set by the shift,
// each step fixing that photo's finding; the rest are left alone, with why.
// The steps are Shift times' (rewriteSteps). Photos with no date are
// planned by planWrite.
func (d shiftDeps) planSetDate(ctx context.Context, req archiveops.PlanRequest) (archiveops.Plan, error) {
	in, err := parseSetDate(req.Input)
	if err != nil {
		return archiveops.Plan{}, err
	}
	ff, folder, err := d.selected(ctx, req, in)
	if err != nil {
		return archiveops.Plan{}, err
	}
	dated, undated := 0, 0
	for _, f := range ff {
		switch {
		case f.left != "":
		case f.noDate:
			undated++
		default:
			dated++
		}
	}
	switch {
	case dated == 0 && undated == 0:
		if len(ff) == 1 {
			return archiveops.Plan{}, archiveops.Refuse("This %s's date can't be set here. %s", nounOf(1, ff[0].a), ff[0].left)
		}
		return archiveops.Plan{}, archiveops.Refuse("None of these files' dates can be set here.")
	case dated > 0 && undated > 0:
		return archiveops.Plan{}, archiveops.BadInput("%s", whyMixed)
	case undated > 0:
		return d.planWrite(ctx, folder, ff, in)
	}
	if in.Date != "" {
		return archiveops.Plan{}, archiveops.BadInput("These files have a date: give how far off it is. Open the dialog again.")
	}
	if in.Seconds == nil {
		return archiveops.Plan{}, archiveops.BadInput("Give the date and time it was really taken.")
	}
	secs := *in.Seconds
	switch {
	case secs == 0:
		return archiveops.Plan{}, archiveops.BadInput("That is the time it already reads.")
	case secs > maxShiftSeconds || secs < -maxShiftSeconds:
		return archiveops.Plan{}, archiveops.BadInput("A shift can be at most 100 years.")
	}
	if in.Reference != "" || in.Actual != "" {
		i := slices.IndexFunc(ff, func(f setDateFile) bool { return f.a.RelPath == in.Reference && f.left == "" })
		if i < 0 {
			return archiveops.Plan{}, archiveops.BadInput("The file you picked isn't one of these, or can't be set here.")
		}
		actual, err := time.Parse(catalog.CaptureLayout, in.Actual)
		if err != nil {
			return archiveops.Plan{}, archiveops.BadInput("Give the time it was really taken as a date and a time.")
		}
		if want := wallSeconds(actual) - wallSeconds(ff[i].meta.CaptureTime); want != secs {
			return archiveops.Plan{}, archiveops.BadInput("The shift doesn't match the file you picked. Open the dialog again.")
		}
	}
	plan := archiveops.Plan{Left: []catalog.LeftOut{}}
	var ps []*shiftPlanned
	for _, f := range ff {
		if f.left != "" {
			plan.Left = append(plan.Left, catalog.LeftOut{Path: f.a.RelPath, Reason: f.left})
			continue
		}
		p, err := planShifted(f.shiftFile, f.finding, secs)
		if err != nil {
			return archiveops.Plan{}, err
		}
		ps = append(ps, p)
	}
	if plan.Steps, err = d.rewriteSteps(ctx, folder, ps); err != nil {
		return archiveops.Plan{}, err
	}
	if len(ps) == 1 {
		plan.Title = fmt.Sprintf("Set the capture date of %s to %s", path.Base(ps[0].f.a.RelPath), ps[0].newCapture.Format(noteLayout))
	} else {
		as := make([]catalog.Asset, len(ps))
		for i, p := range ps {
			as[i] = p.f.a
		}
		plan.Title = fmt.Sprintf("Set the capture dates of %d %s in %s by %s", len(ps), nounOf(len(ps), as...), path.Base(folder), FormatShift(secs))
	}
	return plan, nil
}

// nounOf words n of as: photos, videos, or files when there are both.
func nounOf(n int, as ...catalog.Asset) string {
	isVideo := func(a catalog.Asset) bool { return a.Kind == media.KindVideo }
	switch {
	case !slices.ContainsFunc(as, isVideo):
		return plural(n, "photo", "photos")
	case !slices.ContainsFunc(as, func(a catalog.Asset) bool { return !isVideo(a) }):
		return plural(n, "video", "videos")
	}
	return plural(n, "file", "files")
}

// headerShift is how far the dates inside a file of kind kind move so that
// its capture time t, a wall clock, moves by secs. A video's header is in
// UTC: when only one of the two times is in daylight saving, moving it by
// secs would leave the video an hour off the time the owner gave.
func headerShift(kind media.Kind, t time.Time, secs int64) int64 {
	if kind != media.KindVideo {
		return secs
	}
	to := media.ShiftWall(t, time.Duration(secs)*time.Second)
	return time.Date(to.Year(), to.Month(), to.Day(), to.Hour(), to.Minute(), to.Second(), 0, time.Local).Unix() - t.Unix()
}

// dateShift is the shift of a Set date step: wall on the wall clock, and
// header inside its file (headerShift). want is the capture time a video
// must read afterwards, zero for a photo (verifyShift checks a photo's).
type dateShift struct {
	header, wall int64
	want         time.Time
}

func (d shiftDeps) setDateShift(ctx context.Context, cs catalog.Changeset, st catalog.ChangeStep) (dateShift, error) {
	secs, err := shiftSeconds(cs)
	if err != nil {
		return dateShift{}, err
	}
	as, err := d.db.AssetsByHash(ctx, []string{st.SHA256})
	if err != nil {
		return dateShift{}, err
	}
	a, ok := as[st.SHA256]
	if !ok || a.Kind != media.KindVideo {
		return dateShift{header: secs, wall: secs}, nil // verify refuses a file the index no longer lists
	}
	m, err := d.db.AssetMetaOf(ctx, st.SHA256)
	if err != nil {
		return dateShift{}, err
	}
	return dateShift{header: headerShift(a.Kind, m.CaptureTime, secs), wall: secs,
		want: media.ShiftWall(m.CaptureTime, time.Duration(secs)*time.Second)}, nil
}

// headerDates are the dates in a video's own header (its movie, track and
// media boxes), which are in UTC.
var headerDates = map[string]bool{"CreateDate": true, "ModifyDate": true, "TrackCreateDate": true, "TrackModifyDate": true,
	"MediaCreateDate": true, "MediaModifyDate": true}

// localDate names a date a shift would move in a video that isn't one of
// headerDates ("" = none), as "Group1:Name value": an iPhone's CreationDate
// or an XMP date gives the wall clock, not UTC.
func localDate(before archiveops.Tags) string {
	for _, k := range slices.Sorted(maps.Keys(before)) {
		t := before[k]
		g1, name := splitKey(k)
		header := t.Group0 == "QuickTime" && (g1 == "QuickTime" || strings.HasPrefix(g1, "Track")) && headerDates[name]
		if shifts(k, t) && !header && !placeholder(t.Value) {
			return shown(k) + " " + value(t.Value)
		}
	}
	return ""
}

// setDateAction is the Set date action on Bad capture dates findings. It
// rewrites as Shift times does (args, verify), or writes a date into
// photos with none (writeArgs, verifyWrite), its originals in their own
// quarantine batch.
func setDateAction(db *catalog.DB, photos string, thumbs Thumbnailer) archiveops.Action {
	d := shiftDeps{db: db, photos: photos, thumbs: thumbs, now: time.Now}
	return archiveops.Action{ID: ActionSetDate, CheckID: CheckBadDates, Title: "Set date", Plan: d.planSetDate, Inspect: d.inspectSetDate,
		Rewrite: &archiveops.Rewrite{Label: SetDateLabel, Args: d.setDateArgs, Verify: d.setDateVerify}}
}

// exifLayout is a date and time as EXIF stores it.
const exifLayout = "2006:01:02 15:04:05"

// writtenTags are the tags Set date writes into a photo with no date (as
// archiveops keys them): the capture time SD2NAS reads (DateTimeOriginal),
// and CreateDate, which Immich and Capture One fall back on. No zone
// (OffsetTime*) is written: the owner gives a wall clock, as the camera's
// own would be, and SD2NAS reads capture times as wall clocks.
var writtenTags = []string{"EXIF:ExifIFD:DateTimeOriginal", "EXIF:ExifIFD:CreateDate"}

// fallbackDates are the XMP date tags (family 1 group and name) Immich and
// exiftool read a capture date from when the EXIF block has none; IPTC's
// DateCreated counts too, in any IPTC block. SD2NAS's header reader reads
// none of them, so a photo dated only there is listed as having no date,
// and a date written into its EXIF would replace the one Immich shows.
var fallbackDates = map[string]bool{"XMP-exif:DateTimeOriginal": true, "XMP-xmp:CreateDate": true, "XMP-photoshop:DateCreated": true}

// brokenPreview reports whether a PreviewImage's value (exiftool -b: a
// "base64:" string, or plain text when its bytes are) isn't a JPEG: it
// doesn't start with FF D8 FF, base64 "/9j/". An edit that rewrote the
// EXIF without the maker note's preview can leave the preview's pointer
// aimed at other bytes: Windows Photo Viewer's rotation leaves a Nikon
// Coolpix's aimed into its own XMP packet (MYPR-611). exiftool won't copy
// those bytes as a preview, so the copy has none; nothing is lost. A JPEG
// always reads as "base64:/9j/": FF D8 isn't text.
func brokenPreview(v any) bool {
	s, ok := v.(string)
	return ok && !strings.HasPrefix(s, "base64:/9j/")
}

// placeholder reports whether a date tag's value holds no date: empty or
// blank, or a camera's unset clock ("0000:00:00 00:00:00", or its blank
// form "    :  :     :  :  "). Anything else, whatever its format, is a
// date someone or something wrote, and is kept.
func placeholder(v any) bool {
	s, ok := v.(string)
	return ok && strings.Trim(s, " 0:\x00") == ""
}

// keptDate names the date already in a photo that Set date must not write
// over or hide ("" = none), as "Group1:Name value", and whether it is one
// of writtenTags (exif) or a date Immich falls back on (fallbackDates,
// IPTC's DateCreated). The EXIF ones are named first.
func keptDate(before archiveops.Tags) (kept string, exif bool) {
	for _, k := range slices.Sorted(maps.Keys(before)) {
		t := before[k]
		g1, name := splitKey(k)
		written := slices.Contains(writtenTags, k)
		fallback := t.Group0 == "XMP" && fallbackDates[g1+":"+name] || t.Group0 == "IPTC" && name == "DateCreated"
		if (written || fallback) && !placeholder(t.Value) {
			return shown(k) + " " + value(t.Value), written
		}
	}
	return "", false
}

// planWrite plans a date written into each selected photo with no date:
// in.Date into the first in name order, each next one a second later, so
// they keep their order. Every one of them must fall on the same day and
// between 1970 and 2099. Rewritten files keep their names: they have no
// capture stamp to rename by.
func (d shiftDeps) planWrite(ctx context.Context, folder string, ff []setDateFile, in SetDateInput) (archiveops.Plan, error) {
	if in.Seconds != nil || in.Reference != "" || in.Actual != "" {
		return archiveops.Plan{}, archiveops.BadInput("Photos with no date get a date, not a shift. Open the dialog again.")
	}
	if in.Date == "" {
		return archiveops.Plan{}, archiveops.BadInput("Give the date and time it was taken.")
	}
	at, err := time.Parse(catalog.CaptureLayout, in.Date)
	if err != nil {
		return archiveops.Plan{}, archiveops.BadInput("Give the date and time it was taken as a date and a time.")
	}
	if y := at.Year(); y < 1970 || y > 2099 {
		return archiveops.Plan{}, archiveops.BadInput("Capture times stay between 1970 and 2099.")
	}
	plan := archiveops.Plan{Left: []catalog.LeftOut{}}
	var ps []*shiftPlanned
	for _, f := range ff {
		if f.left != "" {
			plan.Left = append(plan.Left, catalog.LeftOut{Path: f.a.RelPath, Reason: f.left})
			continue
		}
		ps = append(ps, &shiftPlanned{f: f.shiftFile, finding: f.finding, newCapture: at.Add(time.Duration(len(ps)) * time.Second), written: true})
	}
	if last := ps[len(ps)-1].newCapture; last.YearDay() != at.YearDay() || last.Year() != at.Year() {
		return archiveops.Plan{}, archiveops.BadInput("A second apart, the last of these %d photos would be dated the next day. Give an earlier time.", len(ps))
	}
	if plan.Steps, err = d.rewriteSteps(ctx, folder, ps); err != nil {
		return archiveops.Plan{}, err
	}
	if len(ps) == 1 {
		plan.Title = fmt.Sprintf("Set the capture date of %s to %s", path.Base(ps[0].f.a.RelPath), at.Format(noteLayout))
	} else {
		plan.Title = fmt.Sprintf("Set the capture dates of %d photos in %s to %s, a second apart", len(ps), path.Base(folder), at.Format(noteLayout))
	}
	return plan, nil
}

// writeAt is the capture time a Set date that writes dates gives step st
// of changeset cs (ok false: cs shifts instead): its input's Date, plus a
// second for each step before st (planWrite's order). That count holds only
// while every step is one photo's rewrite, so a change with any other step
// is an error: its rewrites are skipped, never given the wrong second.
func writeAt(cs catalog.Changeset, st catalog.ChangeStep) (at time.Time, ok bool, err error) {
	var in SetDateInput
	if err := json.Unmarshal([]byte(cs.Input), &in); err != nil {
		return time.Time{}, false, fmt.Errorf("changeset %d: %w", cs.ID, err)
	}
	if in.Date == "" {
		return time.Time{}, false, nil
	}
	if at, err = time.Parse(catalog.CaptureLayout, in.Date); err != nil {
		return time.Time{}, false, fmt.Errorf("changeset %d: %w", cs.ID, err)
	}
	if j := slices.IndexFunc(cs.Steps, func(s catalog.ChangeStep) bool { return s.Op != catalog.OpRewrite }); j >= 0 {
		return time.Time{}, false, fmt.Errorf("changeset %d writes dates, but its step %d isn't a rewrite, so each photo's time can't be worked out", cs.ID, cs.Steps[j].Seq)
	}
	i := slices.IndexFunc(cs.Steps, func(s catalog.ChangeStep) bool { return s.Seq == st.Seq })
	if i < 0 {
		return time.Time{}, false, fmt.Errorf("changeset %d has no step %d", cs.ID, st.Seq)
	}
	return at.Add(time.Duration(i) * time.Second), true, nil
}

// setDateArgs are exiftool's arguments for a Set date step: Shift times'
// (shiftArgs), or for a photo with no date writeArgs. A video whose header
// moves by more or less than the wall clock is left alone when it holds a
// local-time date too (localDate): that one would come out wrong.
func (d shiftDeps) setDateArgs(cs catalog.Changeset, st catalog.ChangeStep, before archiveops.Tags) ([]string, error) {
	at, ok, err := writeAt(cs, st)
	if err != nil {
		return nil, err
	}
	if !ok {
		s, err := d.setDateShift(context.Background(), cs, st)
		if err != nil {
			return nil, err
		}
		if s.header != s.wall {
			if local := localDate(before); local != "" {
				return nil, fmt.Errorf("it also holds a date in local time (%s), which would come out wrong because the clocks change between the old date and the new one", local)
			}
		}
		return shiftArgs(s.header, before)
	}
	return writeArgs(at, before)
}

// writeArgs are exiftool's arguments that write capture time at into a
// photo with no date (writtenTags). A photo that holds a date already is
// left alone, and the reason names it (keptDate): one in writtenTags that
// SD2NAS's reader couldn't read (another format, no seconds), or one in
// XMP or IPTC that Immich shows. Only a placeholder is written over.
// NoMandatory keeps exiftool from adding the tags it otherwise puts in a
// new EXIF block (resolution, ExifVersion, …), so the copy differs from
// its original by the date alone.
func writeArgs(at time.Time, before archiveops.Tags) ([]string, error) {
	if kept, exif := keptDate(before); kept != "" {
		if exif {
			return nil, fmt.Errorf("it has a date inside it already (%s), which SD2NAS keeps rather than write over", kept)
		}
		return nil, fmt.Errorf("it has a date in its XMP or IPTC (%s), which Immich shows, so SD2NAS keeps it", kept)
	}
	v := at.Format(exifLayout)
	out := []string{"-q", "-P", "-api", "LargeFileSupport=1", "-api", "NoMandatory=1"}
	for _, k := range writtenTags {
		out = append(out, "-"+shown(k)+"="+v)
	}
	return out, nil
}

// setDateVerify checks a Set date step's copy: as Shift times' (verifyShift),
// or for a photo with no date verifyWrite. A video must then read the time
// asked for. It doesn't when that time is skipped as the clocks go forward,
// or when its old one fell in the hour repeated as they go back: the
// catalog doesn't say which of the two it was.
func (d shiftDeps) setDateVerify(ctx context.Context, req archiveops.VerifyRequest) (archiveops.Verified, error) {
	at, ok, err := writeAt(req.Changeset, req.Step)
	if err != nil {
		return archiveops.Verified{}, err
	}
	if !ok {
		s, err := d.setDateShift(ctx, req.Changeset, req.Step)
		if err != nil {
			return archiveops.Verified{}, err
		}
		v, err := d.verifyShift(ctx, req, s.header, s.wall)
		if err != nil || v.Why != "" || s.want.IsZero() {
			return v, err
		}
		m, err := media.ReadVideoMeta(req.Copy)
		if err != nil {
			return archiveops.Verified{}, err
		}
		if got := m.CreationTime.In(time.Local); wallSeconds(got) != wallSeconds(s.want) {
			return archiveops.Verified{Why: fmt.Sprintf("The copy with its new date was not used: it reads %s, not %s, because the clocks change around its old or new time.",
				got.Format(noteLayout), s.want.Format(noteLayout))}, nil
		}
		return v, nil
	}
	return d.verifyWrite(ctx, req, at)
}

// verifyWrite checks a copy with a date written into it before it takes
// its original's place:
//   - the original held no date writeArgs keeps (keptDate), and every tag
//     exiftool reads is the same, except writtenTags, which held no date
//     and now read at (writeDiffs);
//   - the header pass finds nothing wrong with the copy, and reads the
//     same camera, size and Software, and at as its EXIF capture time;
//   - its picture hash (dHash) is the same.
func (d shiftDeps) verifyWrite(ctx context.Context, req archiveops.VerifyRequest, at time.Time) (archiveops.Verified, error) {
	const not = "The copy with its new date was not used: "
	refuse := func(format string, args ...any) (archiveops.Verified, error) {
		return archiveops.Verified{Why: not + fmt.Sprintf(format, args...)}, nil
	}
	if kept, _ := keptDate(req.Tags); kept != "" {
		return refuse("it had a date already (%s).", kept)
	}
	if diffs := writeDiffs(req.Before, req.After, at.Format(exifLayout), media.IsHEIF(req.Step.From)); len(diffs) > 0 {
		return archiveops.Verified{Why: not + listCapped(diffs, maxShown), Detail: not + listAll(diffs)}, nil
	}
	found, err := d.db.AssetsByHash(ctx, []string{req.Step.SHA256})
	if err != nil {
		return archiveops.Verified{}, err
	}
	a, ok := found[req.Step.SHA256]
	if !ok {
		return refuse("the archive index no longer lists it.")
	}
	if !isPhoto(a.Kind) {
		return refuse("SD2NAS writes dates only into photos.")
	}
	h, err := readHeader(req.Copy)
	if err != nil {
		return archiveops.Verified{}, err
	}
	if h.Problem != catalog.ProblemNone {
		return refuse("it looks broken (%s).", h.Detail)
	}
	before, after := catalog.AssetMeta{}, catalog.AssetMeta{SHA256: req.NewSHA256, Reader: headerReader, ReadAt: d.now()}
	readMeta(req.Original, a.Kind, &before)
	readMeta(req.Copy, a.Kind, &after)
	switch {
	case after.CaptureSource != string(media.SourceExif):
		return refuse("SD2NAS can't read the date it was given.")
	case wallSeconds(after.CaptureTime) != wallSeconds(at):
		return refuse("its capture time is %s, not %s.", after.CaptureTime.Format(noteLayout), at.Format(noteLayout))
	case after.Camera != before.Camera || after.Software != before.Software:
		return refuse("its camera or software tag changed.")
	case after.Width != before.Width || after.Height != before.Height:
		return refuse("its size changed from %d×%d to %d×%d.", before.Width, before.Height, after.Width, after.Height)
	}
	hash, why, err := d.samePicture(ctx, req, a.Kind)
	if err != nil || why != "" {
		return archiveops.Verified{Why: not + why}, err
	}
	after.DHash = hash
	after.Problem, after.Detail, after.ExpectedSize = h.Problem, h.Detail, h.Expected
	out := archiveops.Verified{Meta: after}
	if !a.CaptureTime.IsZero() {
		out.Capture = at // the time import named it by was its modified time: the new date replaces it
	}
	return out, nil
}

// writeDiffs is what is wrong with after when it isn't before with
// writtenTags reading want, one finding per tag; a written tag that held
// anything but a placeholder before was written over, and is named. A
// maker note's PreviewImage may be gone only when it wasn't a picture
// (brokenPreview); any other group's is compared as every tag is. Not compared: exiftool's
// own group, Composite tags (worked out from the others, which are),
// layout pointers (derived), the byte order of an EXIF block the copy
// gained, and, in a HEIF file, the size of its media data, where its
// EXIF item lives (its picture is compared on its own).
func writeDiffs(before, after map[string]any, want string, heif bool) []string {
	keys := map[string]bool{}
	for _, k := range writtenTags {
		keys[k] = true // in neither file, it wasn't written
	}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	var problems []string
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if strings.HasPrefix(k, "ExifTool:") || strings.HasPrefix(k, "Composite:") || derived(k) {
			continue
		}
		_, name := splitKey(k)
		b, inB := before[k]
		a, inA := after[k]
		switch {
		case slices.Contains(writtenTags, k) && inB && !placeholder(b):
			problems = append(problems, fmt.Sprintf("%s held a date (%s), which was written over", shown(k), value(b)))
		case slices.Contains(writtenTags, k) && !inA:
			problems = append(problems, shown(k)+" wasn't written")
		case slices.Contains(writtenTags, k):
			if a != want {
				problems = append(problems, fmt.Sprintf("%s reads %s, not %s", shown(k), value(a), want))
			}
		case !inA && strings.HasPrefix(k, "MakerNotes:") && name == "PreviewImage" && brokenPreview(b):
		case !inA:
			problems = append(problems, shown(k)+" is gone")
		case !inB && strings.HasPrefix(k, "File:") && name == "ExifByteOrder":
		case !inB:
			problems = append(problems, shown(k)+" was added")
		case reflect.DeepEqual(a, b):
		case heif && strings.HasPrefix(k, "QuickTime:") && name == "MediaDataSize":
		case isBinary(a) || isBinary(b):
			problems = append(problems, fmt.Sprintf("%s differs (was %s, now %s)", shown(k), value(b), value(a)))
		default:
			problems = append(problems, fmt.Sprintf("%s changed from %s to %s", shown(k), value(b), value(a)))
		}
	}
	return problems
}
