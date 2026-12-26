package checks

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/bits"
	"os"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/abema/go-mp4"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// Shift times on an archive folder (MYPR-588): one camera's clock was
// wrong, so its files' capture dates are shifted inside the files, by the
// same amount, with exiftool's relative shift: every date and time tag
// moves, so the camera's own conventions are kept (some GoPro firmware
// writes local time where UTC belongs). The engine writes each new copy,
// the original goes to quarantine, and Revert brings it back.
const (
	ActionShiftTimes = "shift_times"
	ActionShiftClock = "shift_clock" // the same on a GPS clock finding: each action belongs to one check
	// ShiftTimesLabel is the quarantine batch the originals go to.
	ShiftTimesLabel = "shift_times"
)

// maxShiftSeconds is the largest shift (100 years of 365.25 days), as in staging.
const maxShiftSeconds = 3155760000

// shiftExts are the file types Shift times rewrites (exiftool writes them,
// and the checks can compare them): JPEG, HEIC, MP4 (also as M4V) and MOV. RAW
// files are never rewritten (parent decision).
var shiftExts = map[string]bool{"jpg": true, "jpeg": true, "heic": true, "mp4": true, "m4v": true, "mov": true}

// shiftGroups0 are the family 0 groups whose date and time tags a shift
// moves, and shiftEXIF the EXIF directories among them. GPS is left out:
// its date and time come from the satellites, not the camera's clock, so
// they are right even when the clock was wrong (and a separate date and
// time can't be shifted exactly by exiftool). XMP's copy of them stays too
// (gpsTag). The ICC profile's date is the profile's, not the picture's.
var (
	shiftGroups0 = map[string]bool{"EXIF": true, "XMP": true, "IPTC": true, "QuickTime": true, "MakerNotes": true}
	shiftEXIF    = map[string]bool{"IFD0": true, "ExifIFD": true, "IFD1": true, "InteropIFD": true}
)

// shifts reports whether a shift moves tag key ("Group0:Group1:Name") of a file:
// a date or time value in exiftool's Time group, in one of the shifted groups.
func shifts(key string, t archiveops.Tag) bool {
	if t.Group2 != "Time" || !shiftGroups0[t.Group0] || gpsTag(key) {
		return false
	}
	if g1, _ := splitKey(key); t.Group0 == "EXIF" && !shiftEXIF[g1] {
		return false
	}
	_, ok := parseDate(t.Value)
	return ok
}

// gpsTag reports whether tag key is the GPS's own, in EXIF or XMP (GPSDateTime).
func gpsTag(key string) bool {
	_, name := splitKey(key)
	return strings.HasPrefix(name, "GPS")
}

// gpsMoved lists the GPS dates and times that moved: tagDiffs takes one
// that moved by the shift as fine, but a shift must leave them alone.
func gpsMoved(before, after map[string]any) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(before)) {
		if _, ok := parseDate(after[k]); ok && gpsTag(k) && !reflect.DeepEqual(before[k], after[k]) {
			out = append(out, shown(k)+" moved, and GPS time must stay")
		}
	}
	return out
}

// ShiftTimesInput is the owner's input to Shift times: the camera whose
// clock was wrong, and the shift in seconds (the dialog works it out from
// one of its files and when it was really taken: Reference and Actual,
// which the plan checks against Seconds).
type ShiftTimesInput struct {
	Camera    *string `json:"camera"`
	Seconds   *int64  `json:"seconds"`
	Reference string  `json:"reference,omitempty"` // rel_path of one of the camera's files
	Actual    string  `json:"actual,omitempty"`    // when it was really taken, 2006-01-02T15:04:05
}

// ShiftCamera is one camera's dated files in a folder, as the dialog lists them.
type ShiftCamera struct {
	Camera    string      `json:"camera"` // "" = the files name none
	Files     []ShiftFile `json:"files"`
	Shiftable int         `json:"shiftable"`
}

// ShiftFile is one dated file of a camera in the folder.
type ShiftFile struct {
	RelPath string     `json:"rel_path"`
	SHA256  string     `json:"sha256"`
	Kind    media.Kind `json:"kind"`
	Capture string     `json:"capture"`        // its capture time by the camera's clock, 2006-01-02T15:04:05
	Left    string     `json:"left,omitempty"` // why Shift times leaves it alone
	// NoGPS: on a GPS clock finding, a file it shifts that has no GPS time to
	// go by, so whether its clock was right can't be told.
	NoGPS bool `json:"no_gps,omitempty"`
}

// ShiftInspect is what the Shift times dialog shows: the folder's dated files by camera.
type ShiftInspect struct {
	Folder  string        `json:"folder"`
	Cameras []ShiftCamera `json:"cameras"`
	// Suggest is the shift in seconds that puts the camera's clock right by
	// its photos' GPS time; 0: unknown.
	Suggest int64 `json:"suggest,omitempty"`
}

// shiftDeps is what Shift times plans and checks from.
type shiftDeps struct {
	db     *catalog.DB
	photos string      // the photos root: Capture One traces and same-name files are read from the disk
	thumbs Thumbnailer // compares a photo's picture before and after; nil: photos are refused
	now    func() time.Time
	clock  bool // it fixes a GPS clock finding (gpsclock.go): one folder's one camera
}

// shiftFile is a dated file of the folder.
type shiftFile struct {
	a    catalog.Asset
	meta catalog.AssetMeta
	left string

	noGPS bool // ShiftFile.NoGPS
}

// target reads the folder a finding is about and its dated files. For a GPS
// clock finding that's its camera's only, and judge says which of them it
// is about.
func (d shiftDeps) target(ctx context.Context, row catalog.Finding) (folder string, ff []shiftFile, err error) {
	if !d.clock {
		ff, err = d.files(ctx, row.Key, func(rel string) string { df, _ := folderOf(rel); return df.path })
		return row.Key, ff, err
	}
	f, err := decodeFinding(row)
	if err != nil {
		return "", nil, err
	}
	if len(f.Cameras) != 1 || f.Clock == nil {
		return "", nil, fmt.Errorf("GPS clock finding %d has %d cameras, clock %v", f.ID, len(f.Cameras), f.Clock)
	}
	if ff, err = d.files(ctx, f.Folder, clockFolder); err != nil {
		return "", nil, err
	}
	camera := f.Cameras[0].Camera
	ff = slices.DeleteFunc(ff, func(x shiftFile) bool { return x.meta.Camera != camera || !cameraKnown(x.a, x.meta) })
	past, err := loadShifts(ctx, d.db)
	if err != nil {
		return "", nil, err
	}
	cc := past.clockFiles(ff)
	judge(cc, f.Reason, *f.Clock)
	for i, c := range cc {
		ff[i].left, ff[i].noGPS = c.left, c.left == "" && !c.gps
	}
	return f.Folder, ff, nil
}

// files reads the dated files of folder, as the check counts them:
// archived, in the folder by folderOf (not a dated folder inside it), with
// an EXIF or video capture time.
func (d shiftDeps) files(ctx context.Context, folder string, folderOf func(rel string) string) ([]shiftFile, error) {
	as, err := d.db.AssetsUnder(ctx, folder+"/", catalog.StateArchived)
	if err != nil {
		return nil, err
	}
	var out []shiftFile
	for _, a := range as {
		if folderOf(a.RelPath) != folder {
			continue
		}
		m, err := d.db.AssetMetaOf(ctx, a.SHA256)
		if errors.Is(err, catalog.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if m.CaptureTime.IsZero() || m.CaptureSource != string(media.SourceExif) && m.CaptureSource != string(media.SourceMvhd) {
			continue
		}
		out = append(out, shiftFile{a: a, meta: m, left: neverRewritten(a, m)})
	}
	slices.SortFunc(out, func(x, y shiftFile) int {
		return cmp.Or(x.meta.CaptureTime.Compare(y.meta.CaptureTime), strings.Compare(x.a.RelPath, y.a.RelPath))
	})
	return out, nil
}

// neverRewritten is why no shift ever rewrites a file; "" when one may.
func neverRewritten(a catalog.Asset, m catalog.AssetMeta) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(a.RelPath), "."))
	switch {
	case a.Kind == media.KindRaw:
		return "RAW files are never rewritten."
	case !shiftExts[ext]:
		return fmt.Sprintf("SD2NAS doesn't rewrite .%s files.", ext)
	case m.Problem != catalog.ProblemNone:
		return "The Broken files check found a problem with it."
	}
	return ""
}

// inspect lists the finding's folder's dated files by camera, the cameras
// in the order the finding's breakdown has them (earliest first).
func (d shiftDeps) inspect(ctx context.Context, req archiveops.PlanRequest) (any, error) {
	folder, ff, err := d.target(ctx, req.Finding)
	if err != nil {
		return nil, err
	}
	out := ShiftInspect{Folder: folder, Cameras: []ShiftCamera{}}
	if d.clock {
		f, err := decodeFinding(req.Finding)
		if err != nil {
			return nil, err
		}
		switch {
		case f.Clock.Again != 0:
			out.Suggest = f.Clock.Again
		case f.Reason == clockWrong:
			out.Suggest = -f.Clock.Seconds
		}
	}
	at := map[string]int{}
	for _, f := range ff {
		i, ok := at[f.meta.Camera]
		if !ok {
			i = len(out.Cameras)
			at[f.meta.Camera] = i
			out.Cameras = append(out.Cameras, ShiftCamera{Camera: f.meta.Camera, Files: []ShiftFile{}})
		}
		c := &out.Cameras[i]
		c.Files = append(c.Files, ShiftFile{RelPath: f.a.RelPath, SHA256: f.a.SHA256, Kind: f.a.Kind,
			Capture: f.meta.CaptureTime.Format(catalog.CaptureLayout), Left: f.left, NoGPS: f.noGPS})
		if f.left == "" {
			c.Shiftable++
		}
	}
	return out, nil
}

// parseShift reads the owner's input: the camera, and the shift (checked
// against the reference file when one is named).
func parseShift(raw json.RawMessage, ff []shiftFile) (camera string, secs int64, err error) {
	var in ShiftTimesInput
	if err := json.Unmarshal(raw, &in); err != nil || in.Camera == nil {
		return "", 0, archiveops.BadInput("Pick the camera whose clock was wrong.")
	}
	if in.Seconds == nil {
		return "", 0, archiveops.BadInput("Give the shift, or pick a file and when it was really taken.")
	}
	secs = *in.Seconds
	if secs == 0 {
		return "", 0, archiveops.BadInput("A shift of zero changes nothing.")
	}
	if secs > maxShiftSeconds || secs < -maxShiftSeconds {
		return "", 0, archiveops.BadInput("A shift can be at most 100 years.")
	}
	if !slices.ContainsFunc(ff, func(f shiftFile) bool { return f.meta.Camera == *in.Camera }) {
		return "", 0, archiveops.BadInput("No dated file in this folder is from that camera.")
	}
	if in.Reference != "" || in.Actual != "" {
		i := slices.IndexFunc(ff, func(f shiftFile) bool { return f.a.RelPath == in.Reference && f.meta.Camera == *in.Camera })
		if i < 0 {
			return "", 0, archiveops.BadInput("The file you picked isn't one of that camera's files in this folder.")
		}
		actual, err := time.Parse(catalog.CaptureLayout, in.Actual)
		if err != nil {
			return "", 0, archiveops.BadInput("Give the time it was really taken as a date and a time.")
		}
		if want := wallSeconds(actual) - wallSeconds(ff[i].meta.CaptureTime); want != secs {
			return "", 0, archiveops.BadInput("The shift doesn't match the file you picked. Open the dialog again.")
		}
	}
	return *in.Camera, secs, nil
}

// wallSeconds is t's wall clock as seconds, whatever its zone.
func wallSeconds(t time.Time) int64 {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC).Unix()
}

// FormatShift words a shift for the owner: "+1974 days 3:00:00", "-0:00:05".
func FormatShift(secs int64) string {
	sign := "+"
	if secs < 0 {
		sign, secs = "-", -secs
	}
	days, rest := secs/86400, secs%86400
	hms := fmt.Sprintf("%d:%02d:%02d", rest/3600, rest/60%60, rest%60)
	switch {
	case days == 1:
		return fmt.Sprintf("%s1 day %s", sign, hms)
	case days > 0:
		return fmt.Sprintf("%s%d days %s", sign, days, hms)
	}
	return sign + hms
}

// cameraName words a camera for the owner.
func cameraName(c string) string {
	if c == "" {
		return "files that name no camera"
	}
	return c
}

// plan shifts the chosen camera's files of the finding's folder by the
// shift (rewriteSteps names each step). Files Shift times never rewrites,
// and those target rules out, are left alone, with why.
func (d shiftDeps) plan(ctx context.Context, req archiveops.PlanRequest) (archiveops.Plan, error) {
	folder, ff, err := d.target(ctx, req.Finding)
	if err != nil {
		return archiveops.Plan{}, err
	}
	camera, secs, err := parseShift(req.Input, ff)
	if err != nil {
		return archiveops.Plan{}, err
	}
	plan := archiveops.Plan{Left: []catalog.LeftOut{}}
	var ps []*shiftPlanned
	for _, f := range ff {
		if f.meta.Camera != camera {
			continue
		}
		if f.left != "" {
			plan.Left = append(plan.Left, catalog.LeftOut{Path: f.a.RelPath, Reason: f.left})
			continue
		}
		p, err := planShifted(f, 0, secs)
		if err != nil {
			return archiveops.Plan{}, err
		}
		ps = append(ps, p)
	}
	if plan.Steps, err = d.rewriteSteps(ctx, folder, ps); err != nil {
		return archiveops.Plan{}, err
	}
	if len(plan.Steps) == 0 {
		return archiveops.Plan{}, archiveops.Refuse("None of %s's files here can be shifted.", cameraName(camera))
	}
	plan.Title = fmt.Sprintf("Shifted the times of %d %s from %s by %s", len(plan.Steps), plural(len(plan.Steps), "file", "files"),
		cameraName(camera), FormatShift(secs))
	return plan, nil
}

// shiftPlanned is one file a shift rewrites: its new capture time, the
// name its stamp asks for, and the finding its step fixes.
type shiftPlanned struct {
	f          shiftFile
	finding    int64 // 0: the changeset's
	newCapture time.Time
	want       string // the new name before any -1, -2; "" = its name has no stamp to rename
	written    bool   // it had no date: Set date writes newCapture into it (MYPR-611)
}

// planShifted plans file f shifted by secs, its step fixing finding: a
// new capture time outside 1970–2099 is refused.
func planShifted(f shiftFile, finding, secs int64) (*shiftPlanned, error) {
	shift := time.Duration(secs) * time.Second
	p := &shiftPlanned{f: f, finding: finding, newCapture: media.ShiftWall(f.meta.CaptureTime, shift)}
	if y := p.newCapture.Year(); y < 1970 || y > 2099 {
		return nil, archiveops.BadInput("That shift moves %s to %d; capture times stay between 1970 and 2099.", path.Base(f.a.RelPath), y)
	}
	stamp := f.a.CaptureTime // the time import named it by; files the indexer found have none, so their header's
	if stamp.IsZero() {
		stamp = f.meta.CaptureTime
	}
	if name, ok := media.ShiftedName(path.Base(f.a.RelPath), stamp, media.ShiftWall(stamp, shift)); ok {
		p.want = name
	}
	return p, nil
}

// rewriteSteps is the shift's rewrite step of each planned file below
// folder, renamed when its name starts with its old capture stamp (as
// staging's Shift times does). A new name that is taken, or that another
// file of the plan takes, gets -1, -2 …. The name is kept, and the step's
// note says why, where phase 2's renames would not go: a file that shares
// its name with one the plan doesn't rename to the same new name (a pair
// or a sidecar), a folder with Capture One traces, or one the owner said
// never to rename files in. Shift times and Set date (MYPR-608) both plan
// through it, so their steps are the same.
func (d shiftDeps) rewriteSteps(ctx context.Context, folder string, ps []*shiftPlanned) ([]archiveops.Step, error) {
	var dirs []string
	for _, p := range ps {
		dirs = append(dirs, path.Dir(p.f.a.RelPath))
	}
	// The stems in use in each folder, under any extension, on disk (files
	// the index doesn't list yet included) and in the catalog: a renamed
	// file never takes one, or it would make a pair with a file it has
	// nothing to do with. Its own stem counts too.
	entries, err := readEntries(d.photos, dirs)
	if err != nil {
		return nil, err
	}
	as, err := d.db.ArchivePathsUnder(ctx, folder)
	if err != nil {
		return nil, err
	}
	stems := map[string][]string{} // folder + "/" + lower-cased stem -> the names that use it
	use := func(dir, name string) {
		k := dir + "/" + strings.ToLower(stemOf(name))
		if !slices.ContainsFunc(stems[k], func(n string) bool { return strings.EqualFold(n, name) }) {
			stems[k] = append(stems[k], name)
		}
	}
	for dir, names := range entries {
		for _, n := range names {
			use(dir, n)
		}
	}
	for _, p := range as {
		use(path.Dir(p.RelPath), path.Base(p.RelPath))
	}
	var steps []archiveops.Step
	keep := map[string]string{} // session folder -> why its names are kept
	for _, p := range ps {
		f := p.f
		dir, base := path.Dir(f.a.RelPath), path.Base(f.a.RelPath)
		to := f.a.RelPath
		was := f.meta.CaptureTime.Format(noteLayout)
		if p.written {
			was = "No date"
		}
		note := was + " → " + p.newCapture.Format(noteLayout)
		kept := ""
		if p.want != "" {
			// A file that shares its stem with another (a RAW and its JPG, a
			// Live Photo's MOV, a sidecar) keeps its name: the engine
			// shifts each file on its own, so a pair renamed together could
			// still end up split.
			for _, n := range stems[dir+"/"+strings.ToLower(stemOf(base))] {
				if !strings.EqualFold(n, base) {
					kept = fmt.Sprintf("it has a partner with the same name (%s)", n)
					break
				}
			}
			if kept == "" {
				if kept, err = d.keepNames(ctx, keep, sessionFolder(f.a.RelPath)); err != nil {
					return nil, err
				}
			}
		}
		switch {
		case kept != "":
			note += " · name kept: " + kept
		case p.want != "":
			for n := 0; ; n++ {
				name := media.SuffixName(p.want, n)
				if len(stems[dir+"/"+strings.ToLower(stemOf(name))]) == 0 {
					to = dir + "/" + name
					use(dir, name)
					break
				}
			}
		}
		steps = append(steps, archiveops.Step{Op: catalog.OpRewrite, From: f.a.RelPath, To: to, Note: note, Finding: p.finding})
	}
	return steps, nil
}

const noteLayout = "2006-01-02 15:04:05"

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// shiftSeconds reads the shift a changeset was planned with.
func shiftSeconds(cs catalog.Changeset) (int64, error) {
	var in ShiftTimesInput
	if err := json.Unmarshal([]byte(cs.Input), &in); err != nil || in.Seconds == nil || *in.Seconds == 0 {
		return 0, fmt.Errorf("changeset %d has no shift", cs.ID)
	}
	return *in.Seconds, nil
}

// exifShift is a shift in exiftool's form: "0:0:D H:M:S", unsigned.
func exifShift(secs int64) string {
	if secs < 0 {
		secs = -secs
	}
	days, rest := secs/86400, secs%86400
	return fmt.Sprintf("0:0:%d %d:%d:%d", days, rest/3600, rest/60%60, rest%60)
}

// args are exiftool's arguments for a Shift times step (shiftArgs).
func (d shiftDeps) args(cs catalog.Changeset, _ catalog.ChangeStep, before archiveops.Tags) ([]string, error) {
	secs, err := shiftSeconds(cs)
	if err != nil {
		return nil, err
	}
	return shiftArgs(secs, before)
}

// shiftArgs are exiftool's arguments for a shift of secs: each date and time tag the
// original has in the shifted groups (shifts) moves by the shift, named
// one by one. exiftool's "-EXIF:time:all+=" does the same, but expands its
// wildcard again for every file, which cost more than a second a file on a
// NAS (MYPR-588: an apply of 18 photos looked hung). -wm w creates no tag;
// -P keeps the modified time (the engine sets it to the nanosecond too).
// Writing XMP stamps exiftool's own version into XMP-x:XMPToolkit, so it
// is copied over from the original: a file whose XMP another program wrote
// keeps its toolkit (and the copy passes verify's "nothing else changed").
func shiftArgs(secs int64, before archiveops.Tags) ([]string, error) {
	op := "+="
	if secs < 0 {
		op = "-="
	}
	out := []string{"-q", "-P", "-wm", "w", "-api", "LargeFileSupport=1"}
	xmp := false
	named := map[string]bool{}
	for _, k := range slices.Sorted(maps.Keys(before)) {
		t := before[k]
		if !shifts(k, t) {
			continue
		}
		if named[writeName(k, t)] {
			continue
		}
		named[writeName(k, t)] = true
		out = append(out, "-"+writeName(k, t)+op+exifShift(secs))
		xmp = xmp || t.Group0 == "XMP"
	}
	if len(out) == 6 {
		return nil, errors.New("it has no date or time tag to shift")
	}
	if xmp {
		out = append(out, "-XMP-x:XMPToolkit<XMP-x:XMPToolkit")
	}
	return out, nil
}

// writeName is how a shifted tag is named to exiftool: by its family 1
// group ("IFD0:ModifyDate", "Track1:TrackCreateDate"), except IPTC's,
// named by the main group: a second IPTC block's family 1 group ("IPTC2")
// can't be written to, while "-IPTC:DateCreated" shifts every block's.
func writeName(key string, t archiveops.Tag) string {
	g1, name := splitKey(key)
	if t.Group0 == "IPTC" {
		return "IPTC:" + name
	}
	return g1 + ":" + name
}

// splitKey reads a tag key ("Family0:Family1:Name", as archiveops keys
// Tags, or "Family1:Name") as its family 1 group and its name.
func splitKey(key string) (g1, name string) {
	i := strings.LastIndex(key, ":")
	if i < 0 {
		return "", key
	}
	g := key[:i]
	return g[strings.LastIndex(g, ":")+1:], key[i+1:]
}

// shown is a tag key as the owner reads it: "Family1:Name" ("IFD0:ModifyDate").
func shown(key string) string {
	g1, name := splitKey(key)
	return g1 + ":" + name
}

// unshifted says which date tag of before that args named (shifts) is
// unchanged in after ("" = none): exiftool can skip a tag it was asked to
// shift, and compareTags alone would take an unchanged tag as fine. Not
// counted: maker notes' dates, often read-only or not dates to exiftool
// (Casio's, Ricoh's), which it may leave without a word, as its "time:all"
// did (compareTags still refuses one that moved wrongly); a time without a
// date under a shift of whole days; a date without a time under a shift of
// less than a day. A standard date exiftool can't shift refuses the copy.
func unshifted(before archiveops.Tags, after map[string]any, secs int64) string {
	return listAll(unshiftedList(before, after, secs))
}

// unshiftedList is unshifted's findings, one per tag.
func unshiftedList(before archiveops.Tags, after map[string]any, secs int64) []string {
	var missed []string
	for _, k := range slices.Sorted(maps.Keys(before)) {
		t := before[k]
		if !shifts(k, t) || t.Group0 == "MakerNotes" {
			continue
		}
		d, _ := parseDate(t.Value)
		if !d.date && secs%86400 == 0 || !d.time && secs < 86400 && secs > -86400 {
			continue // a time under whole days, or a date under less than a day, stays
		}
		if reflect.DeepEqual(after[k], t.Value) {
			missed = append(missed, shown(k))
		}
	}
	for i, k := range missed {
		missed[i] = k + " wasn't shifted"
	}
	return missed
}

// verify checks a Shift times step's copy (verifyShift).
func (d shiftDeps) verify(ctx context.Context, req archiveops.VerifyRequest) (archiveops.Verified, error) {
	secs, err := shiftSeconds(req.Changeset)
	if err != nil {
		return archiveops.Verified{}, err
	}
	return d.verifyShift(ctx, req, secs, secs)
}

// verifyShift checks a copy whose dates moved by secs against its original
// before it takes the original's place; wall is how far its capture time
// moved on the wall clock (they differ only for a video Set date moves in
// or out of daylight saving, headerShift):
//   - every tag exiftool reads is the same, except date and time tags,
//     which moved by exactly the shift (a date without a time, or a time
//     without a date, only by whole days), and every date tag args named
//     did move (unshifted); GPS time stays (gpsMoved);
//   - the header pass finds nothing wrong with the copy, and reads the
//     same camera, size, Software and length, and a capture time moved by
//     the shift;
//   - a photo's picture hash (dHash) is the same, and a video's media data
//     (its mdat payloads) the same bytes;
//   - a video's media data may have moved (MediaDataOffset) only when every
//     chunk offset moved with it (chunksMoved).
func (d shiftDeps) verifyShift(ctx context.Context, req archiveops.VerifyRequest, secs, wall int64) (archiveops.Verified, error) {
	refuse := func(format string, args ...any) (archiveops.Verified, error) {
		return archiveops.Verified{Why: "The shifted copy was not used: " + fmt.Sprintf(format, args...)}, nil
	}
	// A video's media data may move (exiftool puts moov ahead of an mdat
	// that came first, MYPR-601) when its chunk offsets moved with it; the
	// media bytes themselves are compared below (mdatHash).
	tags, moved := req.After, ""
	if ks := movedMediaData(req.Before, req.After); len(ks) > 0 && isVideoExt(req.Step.From) {
		if moved = chunksMoved(req.Original, req.Copy); moved == "" {
			tags = maps.Clone(req.After)
			for _, k := range ks {
				tags[k] = req.Before[k]
			}
		}
	}
	// Every difference goes to the log; the stored reason and the toast
	// name the first maxShown of them.
	diffs := tagDiffs(req.Before, tags, secs)
	if moved != "" {
		diffs = append(diffs, moved)
	}
	diffs = append(diffs, gpsMoved(req.Before, req.After)...)
	if diffs = append(diffs, unshiftedList(req.Tags, req.After, secs)...); len(diffs) > 0 {
		return archiveops.Verified{Why: "The shifted copy was not used: " + listCapped(diffs, maxShown),
			Detail: "The shifted copy was not used: " + listAll(diffs)}, nil
	}
	found, err := d.db.AssetsByHash(ctx, []string{req.Step.SHA256})
	if err != nil {
		return archiveops.Verified{}, err
	}
	a, ok := found[req.Step.SHA256]
	if !ok {
		return refuse("the archive index no longer lists it.")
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
	shift := time.Duration(secs) * time.Second
	switch {
	case before.CaptureTime.IsZero() || after.CaptureTime.IsZero():
		return refuse("its capture time can't be read.")
	case after.Camera != before.Camera || after.Software != before.Software:
		return refuse("its camera or software tag changed.")
	case after.Width != before.Width || after.Height != before.Height:
		return refuse("its size changed from %d×%d to %d×%d.", before.Width, before.Height, after.Width, after.Height)
	case after.Duration != before.Duration:
		return refuse("its length changed from %gs to %gs.", before.Duration, after.Duration)
	}
	if a.Kind == media.KindVideo {
		vb, err1 := media.ReadVideoMeta(req.Original)
		va, err2 := media.ReadVideoMeta(req.Copy)
		if err := errors.Join(err1, err2); err != nil {
			return refuse("its video header can't be read: %v", err)
		}
		if va.CreationTime.Sub(vb.CreationTime) != shift {
			return refuse("its capture time moved by %s, not %s.", FormatShift(int64(va.CreationTime.Sub(vb.CreationTime)/time.Second)), FormatShift(secs))
		}
		// exiftool never touches the samples: the media data must be the
		// same bytes, in the same order.
		hb, err1 := mdatHash(req.Original)
		ha, err2 := mdatHash(req.Copy)
		if err := errors.Join(err1, err2); err != nil {
			return refuse("its video data can't be read: %v", err)
		}
		if ha != hb {
			return refuse("its video data (mdat) changed.")
		}
	} else if want := media.ShiftWall(before.CaptureTime, shift); wallSeconds(after.CaptureTime) != wallSeconds(want) {
		return refuse("its capture time is %s, not %s.", after.CaptureTime.Format(noteLayout), want.Format(noteLayout))
	}
	if isPhoto(a.Kind) {
		hash, why, err := d.samePicture(ctx, req, a.Kind)
		if err != nil || why != "" {
			return archiveops.Verified{Why: "The shifted copy was not used: " + why}, err
		}
		after.DHash = hash
	}
	after.Problem, after.Detail, after.ExpectedSize = h.Problem, h.Detail, h.Expected
	out := archiveops.Verified{Meta: after}
	if !a.CaptureTime.IsZero() {
		out.Capture = media.ShiftWall(a.CaptureTime, time.Duration(wall)*time.Second) // its wall clock is what the catalog stores
	}
	return out, nil
}

// samePicture compares a photo's picture before and after a rewrite by
// their dHash: hash is the copy's, why a reason to refuse the copy ("" =
// the same picture).
func (d shiftDeps) samePicture(ctx context.Context, req archiveops.VerifyRequest, kind media.Kind) (hash, why string, err error) {
	if d.thumbs == nil {
		return "", "SD2NAS can't render thumbnails here, so it can't check that the picture is the same.", nil
	}
	hb, err := d.pictureHash(ctx, req.Step.SHA256, req.Original, kind)
	if err != nil {
		return "", fmt.Sprintf("its picture can't be compared: %v", err), nil
	}
	ha, err := d.pictureHash(ctx, req.NewSHA256, req.Copy, kind)
	if err != nil {
		return "", fmt.Sprintf("its picture can't be compared: %v", err), nil
	}
	if ha != hb {
		return "", fmt.Sprintf("its picture changed (dHash %016x, was %016x; %d bits differ).", ha, hb, bits.OnesCount64(ha^hb)), nil
	}
	return fmt.Sprintf("%016x", ha), "", nil
}

// keepNames says why no file of session folder session (sessionFolder)
// is renamed ("" = they may be): it has Capture One traces, or the owner
// said never to rename files there, as phase 2's renames decide it. The
// answer is cached in seen, one per session.
func (d shiftDeps) keepNames(ctx context.Context, seen map[string]string, session string) (string, error) {
	if why, ok := seen[session]; ok {
		return why, nil
	}
	never, err := d.db.RenameNever(ctx)
	if err != nil {
		return "", err
	}
	why := ""
	if never[session] {
		why = "you said never to rename files in this folder"
	} else {
		t, err := readTraces(d.photos, session)
		if err != nil {
			return "", err
		}
		if t.found != "" {
			why = fmt.Sprintf("the folder has Capture One files (%s)", t.found)
		}
	}
	seen[session] = why
	return why, nil
}

// isVideoExt reports whether rel is an MP4, M4V or MOV file, whose media data
// its tracks' chunk offsets point into.
func isVideoExt(rel string) bool {
	ext := strings.ToLower(path.Ext(rel))
	return ext == ".mp4" || ext == ".m4v" || ext == ".mov"
}

// stemOf is a file name without its last extension.
func stemOf(name string) string {
	b := path.Base(name)
	return strings.TrimSuffix(b, path.Ext(b))
}

// mdatHash is the SHA-256 of the payloads of an MP4 or MOV file's
// top-level mdat boxes, in order: its media samples, which a metadata
// rewrite never changes (and must not move out of step with). A file with
// no mdat, or whose boxes don't add up to its size, is an error.
func mdatHash(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	ms, err := mdats(f)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, m := range ms {
		if _, err := io.Copy(h, io.NewSectionReader(f, m.start, m.size)); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// payload is where a top-level mdat box's payload sits in its file.
type payload struct{ start, size int64 }

// mdats lists the payloads of an MP4 or MOV file's top-level mdat boxes,
// in file order. A file with no mdat, or whose boxes don't add up to its
// size, is an error.
func mdats(f *os.File) ([]payload, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := fi.Size()
	var out []payload
	for off := int64(0); off < size; {
		var hdr [16]byte
		if _, err := f.ReadAt(hdr[:8], off); err != nil {
			return nil, fmt.Errorf("box at %d: %w", off, err)
		}
		n, head := int64(binary.BigEndian.Uint32(hdr[:4])), int64(8)
		switch n {
		case 0: // to the end of the file
			n = size - off
		case 1: // a 64-bit size follows the type
			if _, err := f.ReadAt(hdr[8:16], off+8); err != nil {
				return nil, fmt.Errorf("box at %d: %w", off, err)
			}
			n, head = int64(binary.BigEndian.Uint64(hdr[8:16])), 16
		}
		if n < head || off+n > size {
			return nil, fmt.Errorf("box %q at %d has a bad size %d", hdr[4:8], off, n)
		}
		if string(hdr[4:8]) == "mdat" {
			out = append(out, payload{start: off + head, size: n - head})
		}
		off += n
	}
	if len(out) == 0 {
		return nil, errors.New("no mdat box")
	}
	return out, nil
}

// mediaLayout is where an MP4 or MOV file's media data sits, and where its
// tracks say their chunks of it start.
type mediaLayout struct {
	mdats  []payload  // the top-level mdat payloads, in file order
	tracks [][]uint64 // each trak's chunk offsets (stco or co64), in file order
	// other names a top-level box whose offsets into the media data
	// readLayout doesn't read: a fragment (moof) or a HEIF item list (meta).
	other string
}

// readLayout reads the file at p's mediaLayout.
func readLayout(p string) (_ mediaLayout, err error) {
	f, err := os.Open(p)
	if err != nil {
		return mediaLayout{}, err
	}
	defer f.Close()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the parser panicked: %v", r)
		}
	}()
	var l mediaLayout
	if l.mdats, err = mdats(f); err != nil {
		return mediaLayout{}, err
	}
	_, err = mp4.ReadBoxStructure(f, func(h *mp4.ReadHandle) (any, error) {
		typ := h.BoxInfo.Type.String()
		switch {
		case len(h.Path) == 1 && (typ == "moof" || typ == "meta"):
			if l.other == "" {
				l.other = typ
			}
		case typ == "moov" && len(h.Path) == 1, typ == "mdia", typ == "minf", typ == "stbl":
			_, err := h.Expand()
			return nil, err
		case typ == "trak":
			l.tracks = append(l.tracks, nil)
			_, err := h.Expand()
			return nil, err
		case typ == "stco" || typ == "co64":
			if len(l.tracks) == 0 {
				return nil, nil
			}
			box, _, err := h.ReadPayload()
			if err != nil {
				return nil, err
			}
			t := &l.tracks[len(l.tracks)-1]
			switch b := box.(type) {
			case *mp4.Stco:
				for _, o := range b.ChunkOffset {
					*t = append(*t, uint64(o))
				}
			case *mp4.Co64:
				*t = append(*t, b.ChunkOffset...)
			}
		}
		return nil, nil
	})
	if err != nil {
		return mediaLayout{}, err
	}
	return l, nil
}

// at is where offset off of the file falls in its media data: which mdat
// payload, and how far into it (ok false: in none of them).
func (l mediaLayout) at(off uint64) (mdat int, into int64, ok bool) {
	for i, m := range l.mdats {
		if off >= uint64(m.start) && off < uint64(m.start+m.size) {
			return i, int64(off) - m.start, true
		}
	}
	return 0, 0, false
}

// chunksMoved says what is wrong ("" = nothing) with a copy whose media
// data moved (its MediaDataOffset changed: exiftool 13.30 puts the moov
// box ahead of an mdat that came first, as every GoPro clip has it,
// MYPR-601): it reads both files' layouts for compareLayouts.
func chunksMoved(orig, cp string) string {
	lo, err1 := readLayout(orig)
	lc, err2 := readLayout(cp)
	if err := errors.Join(err1, err2); err != nil {
		return fmt.Sprintf("its video data moved, and its chunk offsets can't be read: %v", err)
	}
	return compareLayouts(lo, lc)
}

// compareLayouts says what is wrong ("" = nothing) with a copy's layout lc
// against its original's lo when its media data moved. Each track's chunk
// offsets must have moved with the media data: the copy's mdat payloads
// are the same size, in the same order (the bytes are mdatHash's to
// compare), it has as many tracks, each with as many chunks (all counted
// before any chunk is compared), and each chunk starts at the same place
// in the same payload as the original's. A fragmented file or one with a
// HEIF item list keeps other offsets into its media data, which
// readLayout doesn't read, so it is refused; so is one with no chunk
// offsets at all.
func compareLayouts(lo, lc mediaLayout) string {
	if o := cmp.Or(lo.other, lc.other); o != "" {
		return fmt.Sprintf("its video data moved, and SD2NAS can't check the offsets of its %s box", o)
	}
	if len(lc.mdats) != len(lo.mdats) {
		return fmt.Sprintf("its video data moved, and is now in %d mdat %s, not %d", len(lc.mdats), plural(len(lc.mdats), "box", "boxes"), len(lo.mdats))
	}
	for i := range lo.mdats {
		if lc.mdats[i].size != lo.mdats[i].size {
			return fmt.Sprintf("its video data moved, and mdat box %d is now %d %s, not %d", i+1, lc.mdats[i].size, plural(int(lc.mdats[i].size), "byte", "bytes"), lo.mdats[i].size)
		}
	}
	if len(lc.tracks) != len(lo.tracks) {
		return fmt.Sprintf("its video data moved, and it now has %d %s, not %d", len(lc.tracks), plural(len(lc.tracks), "track", "tracks"), len(lo.tracks))
	}
	n := 0
	for t := range lo.tracks {
		if len(lc.tracks[t]) != len(lo.tracks[t]) {
			return fmt.Sprintf("its video data moved, and track %d now has %d %s, not %d", t+1, len(lc.tracks[t]), plural(len(lc.tracks[t]), "chunk", "chunks"), len(lo.tracks[t]))
		}
		n += len(lo.tracks[t])
	}
	if n == 0 {
		return "its video data moved, and it has no chunk offsets to check"
	}
	for t, offs := range lo.tracks {
		for c, off := range offs {
			i, into, ok := lo.at(off)
			if !ok {
				return fmt.Sprintf("its video data moved, and chunk %d of track %d (at %d) wasn't in its video data to begin with", c+1, t+1, off)
			}
			if want := uint64(lc.mdats[i].start + into); lc.tracks[t][c] != want {
				return fmt.Sprintf("its chunk offsets didn't move with its video data (chunk %d of track %d is at %d, not %d)", c+1, t+1, lc.tracks[t][c], want)
			}
		}
	}
	return ""
}

// movedMediaData lists the MediaDataOffset tags ("Group0:Group1:Name"
// keys) whose value differs between before and after.
func movedMediaData(before, after map[string]any) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(before)) {
		if _, name := splitKey(k); name != "MediaDataOffset" {
			continue
		}
		if a, ok := after[k]; ok && !reflect.DeepEqual(a, before[k]) {
			out = append(out, k)
		}
	}
	return out
}

// pictureHash is the dHash of the picture of the file at p (content sha), from its thumbnail.
func (d shiftDeps) pictureHash(ctx context.Context, sha, p string, kind media.Kind) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	t, err := d.thumbs.Thumb(ctx, sha, p, kind)
	if err != nil {
		return 0, err
	}
	return dhashFile(t)
}

// exifDate is a date and time value as exiftool writes it: a date, a time,
// or both, with optional fractions of a second and a zone.
var exifDate = regexp.MustCompile(`^(?:(\d{4}):(\d{2}):(\d{2}))?(?: ?(\d{2}):(\d{2}):(\d{2})(\.\d+)?)?(Z|[+-]\d{2}:?\d{2})?$`)

// dateValue is a parsed exifDate.
type dateValue struct {
	t          time.Time // the date and time as a naive wall clock (UTC)
	date, time bool      // which parts it has
	frac, zone string
}

func parseDate(v any) (dateValue, bool) {
	s, ok := v.(string)
	if !ok || len(s) < 8 {
		return dateValue{}, false
	}
	m := exifDate.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil || m[1] == "" && m[4] == "" {
		return dateValue{}, false
	}
	n := func(i int) int { x, _ := strconv.Atoi(m[i]); return x }
	out := dateValue{date: m[1] != "", time: m[4] != "", frac: m[7], zone: m[8]}
	y, mo, day := 2000, 1, 1
	if out.date {
		y, mo, day = n(1), n(2), n(3)
	}
	out.t = time.Date(y, time.Month(mo), day, n(4), n(5), n(6), 0, time.UTC)
	if out.date && (out.t.Year() != y || int(out.t.Month()) != mo || out.t.Day() != day) {
		return dateValue{}, false // 0000:00:00 and other placeholders
	}
	return out, true
}

// layoutTags are where in the file a block sits, not what it holds:
// exiftool repacks the EXIF block when it rewrites it, so a thumbnail's
// offset can move while its bytes (compared as ThumbnailImage, read with
// -b) stay the same. QuickTime's MediaDataOffset isn't one of them: it
// guards the media's chunk offsets, so it may change only when they all
// moved with the media data (verify's chunksMoved).
var layoutTags = map[string]bool{"ThumbnailOffset": true, "PreviewImageStart": true, "JpgFromRawStart": true, "OtherImageStart": true,
	"MPImageStart": true}

// derived reports whether tag key ("Group0:Group1:Name") is computed from other
// data a shift legitimately changes: a layout pointer (layoutTags), or the
// digest of the IPTC block, which changes when its dates do.
func derived(key string) bool {
	_, name := splitKey(key)
	return layoutTags[name] || name == "CurrentIPTCDigest" || name == "IPTCDigest"
}

// compareTags says what is wrong ("" = nothing) when after isn't before
// with its date and time tags shifted by secs. The ExifTool group (its
// version, its warnings about the file) isn't compared.
func compareTags(before, after map[string]any, secs int64) string {
	return listAll(tagDiffs(before, after, secs))
}

// tagDiffs is compareTags's findings, one per tag, worded for people:
// values shortened (value), binary ones by their size.
func tagDiffs(before, after map[string]any, secs int64) []string {
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	var problems []string
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range keys {
			if !yield(k) {
				return
			}
		}
	}) {
		if strings.HasPrefix(k, "ExifTool:") || derived(k) {
			continue
		}
		b, inB := before[k]
		a, inA := after[k]
		switch {
		case !inA:
			problems = append(problems, shown(k)+" is gone")
			continue
		case !inB:
			problems = append(problems, shown(k)+" was added")
			continue
		case reflect.DeepEqual(a, b):
			continue
		}
		db, okB := parseDate(b)
		da, okA := parseDate(a)
		if !okA || !okB || db.date != da.date || db.time != da.time || db.frac != da.frac || db.zone != da.zone {
			if isBinary(a) || isBinary(b) {
				problems = append(problems, fmt.Sprintf("%s differs (was %s, now %s)", shown(k), value(b), value(a)))
				continue
			}
			problems = append(problems, fmt.Sprintf("%s changed from %s to %s", shown(k), value(b), value(a)))
			continue
		}
		if !db.date || !db.time {
			// exiftool's rule for a date or a time stored on its own: a date
			// moves by the shift's whole days, a time by the rest, round the
			// clock. Where its other half sits next to it, pairs checks the two.
			if want := shiftPart(db, secs); !da.t.Equal(want) {
				problems = append(problems, fmt.Sprintf("%s moved from %s to %s, not as a shift of %s moves it", shown(k), value(b), value(a), FormatShift(secs)))
			}
			continue
		}
		if da.t.Sub(db.t) != time.Duration(secs)*time.Second {
			problems = append(problems, fmt.Sprintf("%s moved from %s to %s, not by %s", shown(k), value(b), value(a), FormatShift(secs)))
		}
	}
	return append(problems, pairs(before, after, secs)...)
}

// maxShown is how many differences a refusal's stored reason and toast
// name; the log has them all.
const maxShown = 10

// maxValue is how much of a tag's value a difference quotes, in characters.
const maxValue = 80

// isBinary reports whether v is a binary tag's value as exiftool -b reads it.
func isBinary(v any) bool {
	s, ok := v.(string)
	return ok && strings.HasPrefix(s, "base64:")
}

// value words a tag's value for a person: a binary one (an embedded
// thumbnail or preview, read with -b) by its size, never its bytes;
// any other cut at maxValue characters.
func value(v any) string {
	s := fmt.Sprint(v)
	if b, ok := strings.CutPrefix(s, "base64:"); ok {
		n := len(b) * 3 / 4
		switch {
		case n >= 1<<20:
			return fmt.Sprintf("%.1f MB of binary data", float64(n)/(1<<20))
		case n >= 1<<10:
			return fmt.Sprintf("%.1f KB of binary data", float64(n)/(1<<10))
		}
		return fmt.Sprintf("%d bytes of binary data", n)
	}
	if r := []rune(s); len(r) > maxValue {
		return string(r[:maxValue]) + "…"
	}
	return s
}

// listCapped is listAll for people: the first n problems, how many more
// there are, and where the log that lists them all is.
func listCapped(problems []string, n int) string {
	if len(problems) <= n {
		return listAll(problems)
	}
	return fmt.Sprintf("%s; and %d more (SD2NAS's log lists them all: on Unraid, Docker → SD2NAS → Logs).", strings.Join(problems[:n], "; "), len(problems)-n)
}

// listAll words every problem found (the log names them all; people see
// listCapped).
func listAll(problems []string) string {
	if len(problems) == 0 {
		return ""
	}
	return strings.Join(problems, "; ") + "."
}

// shiftPart is where exiftool moves a date-only or time-only value d by a
// shift of secs: a date by the shift's whole days, a time by the rest of
// it, round the clock (on the parse's fixed day).
func shiftPart(d dateValue, secs int64) time.Time {
	sign := int64(1)
	if secs < 0 {
		sign = -1
	}
	days, rest := sign*(sign*secs/86400), sign*(sign*secs%86400)
	if d.date {
		return d.t.AddDate(0, 0, int(days))
	}
	t := d.t.Add(time.Duration(rest) * time.Second)
	return time.Date(d.t.Year(), d.t.Month(), d.t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

// pairs checks the dates stored apart from their times, in the same group
// (IPTC's DateCreated and TimeCreated, a maker note's Date and Time): taken
// together, each pair must have moved by exactly the shift. exiftool moves
// the two halves on their own, so a shift that takes the time past
// midnight leaves the pair a day off, and that copy is refused.
func pairs(before, after map[string]any, secs int64) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(before)) {
		dk := k
		i := strings.LastIndex(dk, ":")
		if i < 0 || !strings.Contains(dk[i+1:], "Date") {
			continue
		}
		tk := dk[:i+1] + strings.Replace(dk[i+1:], "Date", "Time", 1) // the same groups
		db, ok1 := parseDate(before[dk])
		tb, ok2 := parseDate(before[tk])
		da, ok3 := parseDate(after[dk])
		ta, ok4 := parseDate(after[tk])
		if !ok1 || !ok2 || !ok3 || !ok4 || !db.date || db.time || tb.date || !tb.time || !da.date || ta.date {
			continue
		}
		if reflect.DeepEqual(before[dk], after[dk]) && reflect.DeepEqual(before[tk], after[tk]) {
			continue // not shifted (GPS's are kept on purpose)
		}
		at := func(d, t dateValue) time.Time {
			return time.Date(d.t.Year(), d.t.Month(), d.t.Day(), t.t.Hour(), t.t.Minute(), t.t.Second(), 0, time.UTC)
		}
		if at(da, ta).Sub(at(db, tb)) != time.Duration(secs)*time.Second {
			out = append(out, fmt.Sprintf("%s and %s would end up a day apart (the shift takes the time past midnight)", shown(dk), shown(tk)))
		}
	}
	return out
}

// shiftAction is the Shift times action on Folder/date mismatch findings.
func shiftAction(db *catalog.DB, photos string, thumbs Thumbnailer) archiveops.Action {
	d := shiftDeps{db: db, photos: photos, thumbs: thumbs, now: time.Now}
	return archiveops.Action{ID: ActionShiftTimes, CheckID: CheckFolderDates, Title: "Shift times", Plan: d.plan, Inspect: d.inspect,
		Rewrite: &archiveops.Rewrite{Label: ShiftTimesLabel, Args: d.args, Verify: d.verify}}
}

// shiftClockAction is the same on GPS clock findings.
func shiftClockAction(db *catalog.DB, photos string, thumbs Thumbnailer) archiveops.Action {
	a := shiftAction(db, photos, thumbs)
	d := shiftDeps{db: db, photos: photos, thumbs: thumbs, now: time.Now, clock: true}
	a.ID, a.CheckID, a.Plan, a.Inspect = ActionShiftClock, CheckGPSClock, d.plan, d.inspect
	return a
}
