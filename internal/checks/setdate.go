package checks

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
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
const (
	ActionSetDate = "set_date"
	// SetDateLabel is the quarantine batch the originals go to.
	SetDateLabel = "set_date"
)

// SetDateInput is the owner's input to Set date: the photos' findings (one
// folder's; the finding the request names among them), the shift in
// seconds, and the photo it was worked out from with its real time
// (Reference and Actual, which the plan checks against Seconds).
type SetDateInput struct {
	IDs       []int64 `json:"ids"`
	Seconds   *int64  `json:"seconds"`
	Reference string  `json:"reference,omitempty"` // rel_path of one of the photos
	Actual    string  `json:"actual,omitempty"`    // when it was really taken, 2006-01-02T15:04:05
}

// SetDateFile is one photo the Set date dialog lists: Shift times' file,
// with its camera and its finding.
type SetDateFile struct {
	ShiftFile
	Finding int64  `json:"finding_id"`
	Camera  string `json:"camera"` // "" = it names none
	Reason  string `json:"reason"` // the finding's reason: reset, future or none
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

const (
	whyNoDate = "It has no date inside it to correct."
	whyMoved  = "It moved or changed since the check ran. Run the check again."
)

// setDateFile is a selected photo: Shift times' file and its finding.
type setDateFile struct {
	shiftFile
	finding int64
	reason  string
}

// selected reads the photos of the owner's selection (the input's ids, or
// the request's finding alone): open Bad capture dates findings of one
// folder, earliest first, each with why Set date leaves it alone ("" = it
// can be set).
func (d shiftDeps) selected(ctx context.Context, req archiveops.PlanRequest, in SetDateInput) ([]setDateFile, string, error) {
	ids := in.IDs
	if len(ids) == 0 {
		ids = []int64{req.Finding.ID}
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	if len(ids) > maxSetDate {
		return nil, "", archiveops.BadInput("Pick at most %d photos.", maxSetDate)
	}
	if !slices.Contains(ids, req.Finding.ID) {
		return nil, "", archiveops.BadInput("The photo the dialog opened on isn't in the selection. Open the dialog again.")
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
			return nil, "", archiveops.Refuse("A photo you picked is no longer listed. Run the check again.")
		case row.State != catalog.FindingOpen:
			return nil, "", archiveops.Refuse("A photo you picked was dismissed or fixed already.")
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
		sf := setDateFile{shiftFile: shiftFile{a: a, meta: meta}, finding: f.ID, reason: f.Reason}
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(a.RelPath), "."))
		switch {
		case a.Kind == media.KindRaw:
			sf.left = "RAW files are never rewritten."
		case f.Reason == dateNone || meta.CaptureTime.IsZero() || meta.CaptureSource != string(media.SourceExif):
			sf.left = whyNoDate
		case !shiftExts[ext]:
			sf.left = fmt.Sprintf("SD2NAS doesn't rewrite .%s files.", ext)
		case meta.Problem != catalog.ProblemNone:
			sf.left = "The Broken files check found a problem with it."
		}
		out = append(out, sf)
	}
	slices.SortFunc(out, func(x, y setDateFile) int {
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
		if !f.meta.CaptureTime.IsZero() {
			capture = f.meta.CaptureTime.Format(catalog.CaptureLayout)
		}
		out.Files = append(out.Files, SetDateFile{ShiftFile: ShiftFile{RelPath: f.a.RelPath, SHA256: f.a.SHA256, Kind: f.a.Kind,
			Capture: capture, Left: f.left}, Finding: f.finding, Camera: f.meta.Camera, Reason: f.reason})
	}
	return out, nil
}

// planSetDate moves every selected photo that can be set by the shift,
// each step fixing that photo's finding; the rest are left alone, with why.
// The steps are Shift times' (rewriteSteps).
func (d shiftDeps) planSetDate(ctx context.Context, req archiveops.PlanRequest) (archiveops.Plan, error) {
	in, err := parseSetDate(req.Input)
	if err != nil {
		return archiveops.Plan{}, err
	}
	ff, folder, err := d.selected(ctx, req, in)
	if err != nil {
		return archiveops.Plan{}, err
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
			return archiveops.Plan{}, archiveops.BadInput("The photo you picked isn't one of these, or can't be set here.")
		}
		actual, err := time.Parse(catalog.CaptureLayout, in.Actual)
		if err != nil {
			return archiveops.Plan{}, archiveops.BadInput("Give the time it was really taken as a date and a time.")
		}
		if want := wallSeconds(actual) - wallSeconds(ff[i].meta.CaptureTime); want != secs {
			return archiveops.Plan{}, archiveops.BadInput("The shift doesn't match the photo you picked. Open the dialog again.")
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
	if len(ps) == 0 {
		if len(ff) == 1 {
			return archiveops.Plan{}, archiveops.Refuse("This photo's date can't be set here. %s", ff[0].left)
		}
		return archiveops.Plan{}, archiveops.Refuse("None of these photos' dates can be set here.")
	}
	if plan.Steps, err = d.rewriteSteps(ctx, folder, ps); err != nil {
		return archiveops.Plan{}, err
	}
	if len(ps) == 1 {
		plan.Title = fmt.Sprintf("Set the capture date of %s to %s", path.Base(ps[0].f.a.RelPath), ps[0].newCapture.Format(noteLayout))
	} else {
		plan.Title = fmt.Sprintf("Set the capture dates of %d photos in %s by %s", len(ps), path.Base(folder), FormatShift(secs))
	}
	return plan, nil
}

// setDateAction is the Set date action on Bad capture dates findings. It
// rewrites as Shift times does (args, verify), its originals in their own
// quarantine batch.
func setDateAction(db *catalog.DB, photos string, thumbs Thumbnailer) archiveops.Action {
	d := shiftDeps{db: db, photos: photos, thumbs: thumbs, now: time.Now}
	return archiveops.Action{ID: ActionSetDate, CheckID: CheckBadDates, Title: "Set date", Plan: d.planSetDate, Inspect: d.inspectSetDate,
		Rewrite: &archiveops.Rewrite{Label: SetDateLabel, Args: d.args, Verify: d.verify}}
}
