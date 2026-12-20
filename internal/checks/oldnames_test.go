package checks

import (
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

func TestNamePatterns(t *testing.T) {
	for stem, want := range map[string]string{
		"IMG_1234": "iphone_img", "img_0001": "iphone_img", "IMG_E1234": "iphone_edited",
		"20241114_021323432_iOS": "onedrive_ios", "20241114_0213234323": "dated_digits",
		"2024-11-14 - 01.04": "sd2nas_old", "2024-11-14 - 01.04.22": "sd2nas_old", "2024-11-14 - 01.04-1": "sd2nas_old",
		"PXL_20241114_012345678": "android", "DJI_20241114012345_0001_D": "dji",
		"DSC01234": "dcf", "_DSC1234": "dcf", "DSCF1234": "dcf", "GOPR0001": "dcf", "P1010123": "dcf", "GH011234": "dcf",
		"Sunset final": "", "IMG_1234 2": "", "IMG_12345": "", "scan": "",
	} {
		p, ok := patternOf(stem)
		if ok != (want != "") || p.id != want {
			t.Errorf("patternOf(%q) = %q, %v; want %q", stem, p.id, ok, want)
		}
	}
	for stem, want := range map[string]bool{
		"2024-11-14 01.04.22": true, "2024-11-14 01.04.22-1": true, "2024-11-14 01.04.22 - 3840w - 29.970 - 12sec": true,
		"2024-11-14 - 01.04": false, "IMG_1234": false, "2024-11-14": false,
	} {
		if got := newName.MatchString(stem); got != want {
			t.Errorf("newName(%q) = %v", stem, got)
		}
	}
	if got := shapeOf("20241114_0213234323_iOS"); got != "########_##########_iOS" {
		t.Errorf("shapeOf = %q", got)
	}
}

// file is a test file of an Old file names folder: its capture time and
// camera (as the header pass would have stored them), or none.
type file struct {
	rel, camera, at string // at: "2006-01-02 15:04:05" wall clock; "" = no capture time
	content         []byte // nil: made up from rel
}

// oldFiles archives files with their headers already read (so the run
// doesn't read them again), and returns their hashes by rel.
func (e *env) oldFiles(files ...file) map[string]string {
	e.t.Helper()
	out := map[string]string{}
	for _, f := range files {
		b := f.content
		if b == nil {
			b = []byte("content of " + f.rel)
		}
		sha := e.archive(f.rel, b, 0)
		out[f.rel] = sha
		m := catalog.AssetMeta{SHA256: sha, Reader: headerReader, ReadAt: e.now, Camera: f.camera}
		if f.at != "" {
			t, err := time.ParseInLocation(time.DateTime, f.at, time.Local)
			if err != nil {
				e.t.Fatal(err)
			}
			m.CaptureTime, m.CaptureSource = t, string(media.SourceExif)
			if strings.HasSuffix(strings.ToLower(f.rel), ".mov") || strings.HasSuffix(strings.ToLower(f.rel), ".mp4") {
				m.CaptureSource = string(media.SourceMvhd)
			}
		}
		if err := e.db.PutAssetMeta(e.t.Context(), m); err != nil {
			e.t.Fatal(err)
		}
	}
	return out
}

const (
	session = "Archive/2024/2024-11-14 - Session" // Capture One: only the iPhone files go
	hike    = "Archive/2023/2023-05-01 - Hike"    // no Capture One: the camera files go too
)

// oldNamesArchive sets up the two folders the tests rename.
func (e *env) oldNamesArchive() map[string]string {
	e.t.Helper()
	e.write(session+"/Session.cosessiondb", []byte("db"))
	shas := e.oldFiles(
		// The acceptance example: Capture/ with ARWs, camera JPGs, and iPhone files at the top level.
		file{rel: session + "/Capture/DSC00001.ARW", camera: "SONY ILCE-7M4", at: "2024-11-14 09:00:00"},
		file{rel: session + "/Capture/DSC00001.JPG", camera: "SONY ILCE-7M4", at: "2024-11-14 09:00:00"},
		file{rel: session + "/DSC00002.JPG", camera: "SONY ILCE-7M4", at: "2024-11-14 09:05:00"},
		file{rel: session + "/20241114_0213234323.jpg", camera: "Apple iPhone 15 Pro", at: "2024-11-13 18:13:23"},
		// A Live Photo: its MOV names no camera.
		file{rel: session + "/IMG_0001.HEIC", camera: "Apple iPhone 15 Pro", at: "2024-11-14 10:00:00"},
		file{rel: session + "/IMG_0001.MOV", at: "2024-11-14 09:59:59"},

		// A RAW and its JPG in the owner's earlier format; the JPG's second differs.
		file{rel: hike + "/2023-05-01 - 10.04.ARW", camera: "SONY ILCE-7M4", at: "2023-05-01 10:04:31"},
		file{rel: hike + "/2023-05-01 - 10.04.JPG", camera: "SONY ILCE-7M4", at: "2023-05-01 10:04:32"},
		// A burst: the same second twice.
		file{rel: hike + "/DSC00004.JPG", camera: "SONY ILCE-7M4", at: "2023-05-01 11:00:00"},
		file{rel: hike + "/DSC00005.JPG", camera: "SONY ILCE-7M4", at: "2023-05-01 11:00:00"},
		// Its name is taken by a file already named the new way, in another case.
		file{rel: hike + "/DSC00006.JPG", camera: "SONY ILCE-7M4", at: "2023-05-01 10:00:00"},
		file{rel: hike + "/2023-05-01 10.00.00.jpg", camera: "SONY ILCE-7M4", at: "2023-05-01 10:00:00"},
		// Needs a decision: a name nobody's camera gives, and a sidecar.
		file{rel: hike + "/Sunset final.jpg", camera: "Canon EOS R5", at: "2023-05-01 20:00:00"},
		file{rel: hike + "/IMG_0002.JPG", camera: "Apple iPhone 12", at: "2023-05-01 12:00:00"},
		// Never renamed: no capture time.
		file{rel: hike + "/DSC00003.JPG", camera: "SONY ILCE-7M4"},
	)
	e.write(hike+"/IMG_0002.AAE", []byte("edits"))
	return shas
}

func names(f Finding) NameCounts {
	if f.Names == nil {
		return NameCounts{}
	}
	return *f.Names
}

func findingOf(t *testing.T, ff []Finding, folder string) Finding {
	t.Helper()
	i := slices.IndexFunc(ff, func(f Finding) bool { return f.Folder == folder })
	if i < 0 {
		t.Fatalf("no finding for %s in %+v", folder, ff)
	}
	return ff[i]
}

func TestOldNamesTiers(t *testing.T) {
	e := newEnv(t)
	e.oldNamesArchive()
	sum := e.run(CheckOldNames)
	if sum.Open != 2 || sum.Last == nil || sum.Last.Error != "" || sum.Last.Checked != 15 {
		t.Fatalf("summary: %+v %+v", sum, sum.Last)
	}
	ff := e.findings(CheckOldNames, catalog.FindingOpen)
	s := names(findingOf(t, ff, session))
	if s.IPhone != 3 || s.Camera != 0 || s.Decide != 3 || s.NoDate != 0 || s.Traces != "2024/2024-11-14 - Session/Session.cosessiondb" {
		t.Errorf("session: %+v; want the 3 iPhone files (a Live Photo's MOV included), the camera files waiting on you", s)
	}
	if len(s.Reasons) != 1 || s.Reasons[0].Reason != whyCaptureOne || s.Reasons[0].Files != 3 {
		t.Errorf("session reasons: %+v", s.Reasons)
	}
	h := names(findingOf(t, ff, hike))
	if h.IPhone != 0 || h.Camera != 5 || h.Decide != 2 || h.NoDate != 1 || h.Traces != "" {
		t.Errorf("hike: %+v", h)
	}
	reasons := map[string]int{}
	for _, r := range h.Reasons {
		reasons[r.Reason] = r.Files
	}
	if reasons[whyUnknown] != 1 || reasons[whySidecar] != 1 {
		t.Errorf("hike reasons: %+v", h.Reasons)
	}
	if len(h.Shapes) != 1 || h.Shapes[0].Shape != "Sunset final" {
		t.Errorf("hike shapes: %+v", h.Shapes)
	}
	pats := map[string]NameMatch{}
	for _, p := range h.Patterns {
		pats[p.Pattern] = p
	}
	if pats["sd2nas_old"].Camera != 2 || pats["dcf"].Camera != 3 || pats["dcf"].NoDate != 1 || pats["iphone_img"].Decide != 1 {
		t.Errorf("hike patterns: %+v", h.Patterns)
	}
	f := findingOf(t, ff, hike)
	if len(f.Samples) == 0 || f.Samples[0].NewName != "2023-05-01 10.00.00-1.JPG" || f.Samples[0].Capture != "2023-05-01T10:00:00" {
		t.Errorf("examples: %+v", f.Samples)
	}
}

// engine builds the changeset engine over e with the checks' actions, the
// master switch and the Rename buttons on.
func (e *env) engine() *archiveops.Engine {
	e.t.Helper()
	ctx := e.t.Context()
	if err := e.db.SetSetting(ctx, catalog.KeyArchiveChanges, "on"); err != nil {
		e.t.Fatal(err)
	}
	on := true
	if _, err := e.s.SetSettings(ctx, CheckOldNames, Settings{Options: map[string]any{optRename: on}}); err != nil {
		e.t.Fatal(err)
	}
	ops, err := archiveops.New(archiveops.Config{DB: e.db, PhotosRoot: e.photos, Log: slog.New(slog.DiscardHandler),
		Rewrite: RewriteFinding, Now: func() time.Time { return e.now }}, Actions(e.db, e.photos, nil)...)
	if err != nil {
		e.t.Fatal(err)
	}
	return ops
}

func stepNames(cs catalog.Changeset) map[string]string {
	out := map[string]string{}
	for _, s := range cs.Steps {
		out[path.Base(s.From)] = path.Base(s.To)
	}
	return out
}

func TestRenameFilesOnlyIPhoneInACaptureOneSession(t *testing.T) {
	e := newEnv(t)
	e.oldNamesArchive()
	e.run(CheckOldNames)
	ops := e.engine()
	f := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), session)
	cs, err := ops.Preview(t.Context(), ActionRenameFiles, f.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"20241114_0213234323.jpg": "2024-11-13 18.13.23.jpg",
		"IMG_0001.HEIC":           "2024-11-14 10.00.00.HEIC",
		"IMG_0001.MOV":            "2024-11-14 09.59.59.MOV", // its own time; no header to read here
	}
	if got := stepNames(cs); !mapsEqual(got, want) {
		t.Errorf("steps: %v; want only the iPhone files %v", got, want)
	}
	groups := map[string]int{}
	for _, s := range cs.Steps {
		groups[path.Base(s.From)] = s.Group
	}
	if groups["IMG_0001.HEIC"] == 0 || groups["IMG_0001.HEIC"] != groups["IMG_0001.MOV"] || groups["IMG_0001.HEIC"] == groups["20241114_0213234323.jpg"] {
		t.Errorf("groups: %v; want the Live Photo's two files together", groups)
	}
	// Rename anyway takes the camera files too.
	cs, err = ops.Preview(t.Context(), ActionRenameAnyway, f.ID, nil)
	if err != nil || len(cs.Steps) != 6 {
		t.Fatalf("anyway: %+v, %v", stepNames(cs), err)
	}
	if got := stepNames(cs); got["DSC00001.ARW"] != "2024-11-14 09.00.00.ARW" || got["DSC00001.JPG"] != "2024-11-14 09.00.00.JPG" {
		t.Errorf("anyway: %v", got)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// The phase 1 note's test (MYPR-587): rename files, run the check again,
// leave the new finding open or dismiss it, revert, and see what's left.
func TestRenameFilesApplyRunAgainAndRevert(t *testing.T) {
	for _, dismiss := range []bool{false, true} {
		t.Run(map[bool]string{false: "left open", true: "dismissed"}[dismiss], func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			shas := e.oldNamesArchive()
			e.run(CheckOldNames)
			ops := e.engine()
			orig := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
			cs, err := ops.Preview(ctx, ActionRenameFiles, orig.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				"2023-05-01 - 10.04.ARW": "2023-05-01 10.04.31.ARW", // the pair keeps one name, from the RAW
				"2023-05-01 - 10.04.JPG": "2023-05-01 10.04.31.JPG",
				"DSC00006.JPG":           "2023-05-01 10.00.00-1.JPG", // taken, whatever its case
				"DSC00004.JPG":           "2023-05-01 11.00.00.JPG",
				"DSC00005.JPG":           "2023-05-01 11.00.00-1.JPG",
			}
			if got := stepNames(cs); !mapsEqual(got, want) {
				t.Fatalf("steps: %v; want %v", got, want)
			}
			res, err := ops.Apply(ctx, cs.ID)
			if err != nil || res.Done != 5 {
				t.Fatalf("apply: %+v, %v", res, err)
			}
			if a := e.asset(shas[hike+"/DSC00005.JPG"]); a.RelPath != hike+"/2023-05-01 11.00.00-1.JPG" || !e.exists(a.RelPath) {
				t.Errorf("after apply: %s", a.RelPath)
			}
			// The next run finds what still waits on the owner, beside the fixed finding.
			e.run(CheckOldNames)
			open := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
			if n := names(open); n.Camera != 0 || n.Decide != 2 || open.ID == orig.ID {
				t.Fatalf("after the run: %+v (id %d)", n, open.ID)
			}
			if fixed := e.findings(CheckOldNames, catalog.FindingFixed); len(fixed) != 1 || fixed[0].ID != orig.ID || fixed[0].Change == nil {
				t.Fatalf("fixed: %+v", fixed)
			}
			state := catalog.FindingOpen
			if dismiss {
				if _, err := e.s.Dismiss(ctx, CheckOldNames, []int64{open.ID}); err != nil {
					t.Fatal(err)
				}
				state = catalog.FindingDismissed
			}
			if res, err := ops.Revert(ctx, cs.ID); err != nil || res.Done != 5 {
				t.Fatalf("revert: %+v, %v", res, err)
			}
			if a := e.asset(shas[hike+"/DSC00005.JPG"]); a.RelPath != hike+"/DSC00005.JPG" || !e.exists(a.RelPath) {
				t.Errorf("after revert: %s", a.RelPath)
			}
			var left []Finding
			for _, st := range []string{catalog.FindingOpen, catalog.FindingDismissed, catalog.FindingFixed} {
				for _, f := range e.findings(CheckOldNames, st) {
					if f.Folder == hike {
						left = append(left, f)
					}
				}
			}
			if len(left) != 1 || left[0].ID != open.ID || left[0].State != state || names(left[0]).Camera != 5 || names(left[0]).Decide != 2 {
				t.Fatalf("after revert: %+v; want the newer finding (id %d), still %s, listing the files the revert put back", left, open.ID, state)
			}
			// The next run agrees.
			e.run(CheckOldNames)
			f, err := e.db.FindingsByID(ctx, CheckOldNames, []int64{open.ID})
			if err != nil || f[open.ID].State != state {
				t.Errorf("after the next run: %+v, %v", f, err)
			}
		})
	}
}

// The engine checks the folder again before applying: Capture One opened
// it since the preview, so its camera files may no longer go.
func TestRenameFilesRecheckedBeforeApply(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.oldNamesArchive()
	e.run(CheckOldNames)
	ops := e.engine()
	f := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
	cs, err := ops.Preview(ctx, ActionRenameFiles, f.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.photos, filepath.FromSlash(hike+"/Capture/CaptureOne/Settings153")), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = ops.Apply(ctx, cs.ID)
	if !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), "Capture One files are in its folder") {
		t.Fatalf("apply: %v; want refused", err)
	}
	if !e.exists(hike + "/DSC00004.JPG") {
		t.Error("a refused change renamed a file")
	}
}

// "Never rename files in this folder" dismisses the finding, is kept
// outside it, and refuses both renames; allowing it again reopens it.
func TestRenameNever(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.oldNamesArchive()
	e.run(CheckOldNames)
	ops := e.engine()
	f := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
	if err := e.s.SetRenameNever(ctx, f.ID, true); err != nil {
		t.Fatal(err)
	}
	d := findingOf(t, e.findings(CheckOldNames, catalog.FindingDismissed), hike)
	if !names(d).Never {
		t.Errorf("dismissed finding: %+v", names(d))
	}
	if _, err := ops.Preview(ctx, ActionRenameAnyway, f.ID, nil); err == nil {
		t.Error("a dismissed finding was previewed")
	}
	if _, err := e.s.Undismiss(ctx, CheckOldNames, []int64{f.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Preview(ctx, ActionRenameAnyway, f.ID, nil); !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), "never") {
		t.Errorf("preview of a never folder: %v", err)
	}
	// The decision outlives the finding: a run that drops and finds it again keeps it.
	if err := e.db.ReplaceFindings(ctx, CheckOldNames, nil, e.now, e.now); err != nil {
		t.Fatal(err)
	}
	e.run(CheckOldNames)
	again := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
	if !names(again).Never {
		t.Errorf("found again: %+v", names(again))
	}
	if err := e.s.SetRenameNever(ctx, again.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetRenameNever(ctx, again.ID, false); err != nil {
		t.Fatal(err)
	}
	if f := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike); names(f).Never {
		t.Errorf("allowed again: %+v", names(f))
	}
	if _, err := ops.Preview(ctx, ActionRenameAnyway, again.ID, nil); err != nil {
		t.Errorf("preview once allowed: %v", err)
	}
}

// The Rename buttons have their own switch, off by default.
func TestRenameButtonsSwitch(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.oldNamesArchive()
	e.run(CheckOldNames)
	ops := e.engine()
	acts, err := ops.Actions(ctx, CheckOldNames)
	if err != nil || len(acts) != 2 {
		t.Fatalf("actions while on: %+v, %v", acts, err)
	}
	off := false
	if _, err := e.s.SetSettings(ctx, CheckOldNames, Settings{Options: map[string]any{optRename: off}}); err != nil {
		t.Fatal(err)
	}
	if acts, err := ops.Actions(ctx, CheckOldNames); err != nil || len(acts) != 0 {
		t.Errorf("actions while off: %+v, %v", acts, err)
	}
	f := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
	if _, err := ops.Preview(ctx, ActionRenameFiles, f.ID, nil); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("preview while off: %v", err)
	}
	if sum, _ := e.s.Summary(CheckOldNames); sum.Options[optRename] != false {
		t.Errorf("default: %+v", sum.Options)
	}
}

// A video is named the way an import names it: from its own header.
func TestRenameVideoFromItsHeader(t *testing.T) {
	e := newEnv(t)
	b, err := mediatest.MP4(mediatest.VideoSpec{Timescale: 1000, Duration: 12500, Width: 3840, Height: 2160, MediaTimescale: 30000,
		SampleCount: 375, SampleDelta: 1001, CreationTime: 2082844800 + 1683000000})
	if err != nil {
		t.Fatal(err)
	}
	e.oldFiles(file{rel: hike + "/GOPR0001.MP4", camera: "GoPro HERO9", at: "2023-05-01 09:00:00", content: b})
	e.run(CheckOldNames)
	ops := e.engine()
	f := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
	cs, err := ops.Preview(t.Context(), ActionRenameFiles, f.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := stepNames(cs)["GOPR0001.MP4"]; got != "2023-05-01 09.00.00 - 3840w - 29.970 - 12sec.MP4" {
		t.Errorf("video name: %q", got)
	}
}

func TestNamesReport(t *testing.T) {
	e := newEnv(t)
	e.oldNamesArchive()
	e.run(CheckOldNames)
	rep, err := e.s.NamesReport(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(rep), " ")
	for _, want := range []string{
		"15 files looked at · 2 folders with old names",
		"iPhone (Rename files)                   3",
		"Camera, no Capture One (Rename files)   5",
		"Needs your decision (Rename anyway)     5",
		"Capture One traces in the folder  3",
		"dated_digits (iPhone, e.g. 20241114_0213234323)",
		"Sunset final",
		"2023/2023-05-01 - Hike",
		"Capture One: 2024/2024-11-14 - Session/Session.cosessiondb",
	} {
		if !strings.Contains(flat, strings.Join(strings.Fields(want), " ")) {
			t.Errorf("report lacks %q:\n%s", want, rep)
		}
	}
}

// Review, Should fix 1: a partner catalogued between the preview and the
// apply would be left with its old name, so the recheck refuses. A
// partner only on disk makes the group wait for the index, and the
// recheck refuses Rename anyway too.
func TestRecheckRefusesAPartnerThatAppeared(t *testing.T) {
	for _, c := range []struct {
		name, action, want string
		index              bool
	}{
		{"catalogued, Rename files", ActionRenameFiles, "now goes with DSC00004.ARW, which the preview didn't rename", true},
		{"catalogued, Rename anyway", ActionRenameAnyway, "now goes with DSC00004.ARW, which the preview didn't rename", true},
		{"on disk only, Rename anyway", ActionRenameAnyway, "DSC00004.ARW has the same name and isn't in the archive index", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			e.oldNamesArchive()
			e.run(CheckOldNames)
			ops := e.engine()
			f := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
			cs, err := ops.Preview(ctx, c.action, f.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.index {
				e.oldFiles(file{rel: hike + "/DSC00004.ARW", camera: "SONY ILCE-7M4", at: "2023-05-01 11:00:00"})
			} else {
				e.write(hike+"/DSC00004.ARW", []byte("a RAW the index hasn't seen"))
			}
			_, err = ops.Apply(ctx, cs.ID)
			if !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("apply: %v; want refused: %s", err, c.want)
			}
			if !e.exists(hike+"/DSC00004.JPG") || !e.exists(hike+"/DSC00004.ARW") {
				t.Error("a refused change renamed half of the pair")
			}
		})
	}
}

// Review, Should fix 2: a photo or video with the same name that the
// index doesn't list is the other half of a pair, not a sidecar: the group
// is never renamed, not even by Rename anyway, until the archive scan
// lists it. A real sidecar (.AAE) still makes it the owner's decision.
func TestUnindexedPartnerIsNeverRenamed(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.oldNamesArchive()
	e.write(hike+"/DSC00004.ARW", []byte("a RAW the index hasn't seen"))
	// Review (second pass), Could fix 2: a format SD2NAS doesn't import is a partner too, not a sidecar.
	e.write(hike+"/DSC00006.RW2", []byte("a Panasonic RAW"))
	// A listed sidecar (.xmp) is still the owner's decision.
	e.oldFiles(file{rel: hike + "/DSC00007.JPG", camera: "SONY ILCE-7M4", at: "2023-05-01 13:00:00"})
	e.write(hike+"/DSC00007.xmp", []byte("<x:xmpmeta/>"))
	e.run(CheckOldNames)
	h := names(findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike))
	if h.Camera != 3 || h.Unindexed != 2 || h.Decide != 3 || h.NoDate != 1 {
		t.Fatalf("hike: %+v; want DSC00004.JPG and DSC00006.JPG held back, DSC00007.JPG a decision", h)
	}
	ops := e.engine()
	f := findingOf(t, e.findings(CheckOldNames, catalog.FindingOpen), hike)
	for _, action := range []string{ActionRenameFiles, ActionRenameAnyway} {
		cs, err := ops.Preview(ctx, action, f.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := stepNames(cs); got["DSC00004.JPG"] != "" || got["DSC00006.JPG"] != "" {
			t.Errorf("%s renames a JPG without its RAW: %v", action, got)
		}
		if action == ActionRenameAnyway && (stepNames(cs)["IMG_0002.JPG"] == "" || stepNames(cs)["DSC00007.JPG"] == "") {
			t.Errorf("Rename anyway left out a file with a real sidecar: %v", stepNames(cs))
		}
	}
	rep, err := e.s.NamesReport(ctx)
	flat := strings.Join(strings.Fields(rep), " ")
	for _, want := range []string{"a file with the same name isn't indexed 2", "a sidecar file with the same name (.aae) 1",
		"a sidecar file with the same name (.xmp) 1", ".arw 1", ".rw2 1"} {
		if err != nil || !strings.Contains(flat, want) {
			t.Errorf("report lacks %q: %v\n%s", want, err, rep)
		}
	}
}
