package archiveops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
	"github.com/aspiziri/SD2NAS/internal/indexer"
	"github.com/aspiziri/SD2NAS/internal/media"
	"github.com/aspiziri/SD2NAS/internal/thumbs"
)

// Shift times on an archive folder (MYPR-588), against the real exiftool
// and the fixtures in testdata/shift (made by its make.sh).

// needTool returns the path of a real tool, skipping the test when it is
// not installed, or failing it when SD2NAS_REQUIRE_TOOLS=1 (CI sets it).
func needTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("SD2NAS_REQUIRE_TOOLS") == "1" {
			t.Fatalf("%s is required (SD2NAS_REQUIRE_TOOLS=1): %v", name, err)
		}
		t.Skipf("%s is not installed: %v", name, err)
	}
	return p
}

// pics renders thumbnails with the real renderer (JPEG in Go, HEIC with heif-thumbnailer).
type pics struct{ c *thumbs.Cache }

func (p pics) Thumb(ctx context.Context, sha, path string, kind media.Kind) (string, error) {
	return p.c.Get(ctx, thumbs.Source{SHA256: sha, Path: path, Kind: kind}, thumbs.ThumbSize)
}

// shiftEnv is an env whose engine shifts with the real exiftool and compares
// pictures with the real thumbnail renderer, and a checks service that
// runs Folder/date mismatch over it.
type shiftEnv struct {
	*env
	svc *checks.Service
}

func newShiftEnv(t *testing.T) *shiftEnv {
	t.Helper()
	needTool(t, "exiftool")
	e := newEnv(t)
	cache, err := thumbs.New(thumbs.Config{Dir: t.TempDir(), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache.Close)
	e.pics = pics{cache}
	e.ops = e.engine()
	svc, err := checks.New(checks.Config{DB: e.db, PhotosRoot: e.photos, Thumbs: e.pics, Now: func() time.Time { return e.now },
		Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return &shiftEnv{env: e, svc: svc}
}

// fixture reads testdata/shift/name (or the HEIC fixture).
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "testdata", "shift", name)
	if name == "iphone.HEIC" {
		p = filepath.Join("..", "..", "testdata", "heic", "20261204_032517000_iOS.heic")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fileMtime is the modified time the tests give archive files: with
// nanoseconds, so a rewrite that keeps only whole seconds shows.
var fileMtime = time.Date(2015, 6, 21, 20, 0, 0, 123456789, time.UTC)

// put writes b at rel with fileMtime.
// purgeOne purges quarantined file id.
func (e *shiftEnv) purgeOne(id int64) {
	e.t.Helper()
	ctx := e.t.Context()
	if err := errors.Join(e.svc.Purge(ctx, []int64{id}), e.svc.Wait(ctx)); err != nil {
		e.t.Fatalf("purge: %v", err)
	}
	if l, err := e.svc.Quarantined(ctx); err != nil || l.LastPurge == nil || l.LastPurge.Done != 1 {
		e.t.Fatalf("purge: %+v, %v", l.LastPurge, err)
	}
}

func (e *shiftEnv) put(rel string, b []byte) {
	e.t.Helper()
	p := e.abs(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Chtimes(p, fileMtime, fileMtime); err != nil {
		e.t.Fatal(err)
	}
}

// variant is fixture name with its dates set to at (exiftool's form), and
// its own content.
func (e *shiftEnv) variant(name, at string) []byte {
	e.t.Helper()
	dir := e.t.TempDir()
	src := filepath.Join(dir, name)
	if err := os.WriteFile(src, fixture(e.t, name), 0o644); err != nil {
		e.t.Fatal(err)
	}
	out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-AllDates="+at, src).CombinedOutput()
	if err != nil {
		e.t.Fatalf("exiftool: %v: %s", err, out)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// tagged is fixture name with exiftool's assignment set applied.
func (e *shiftEnv) tagged(name, set string) []byte {
	e.t.Helper()
	src := filepath.Join(e.t.TempDir(), name)
	if err := os.WriteFile(src, fixture(e.t, name), 0o644); err != nil {
		e.t.Fatal(err)
	}
	if out, err := exec.Command("exiftool", "-q", "-overwrite_original", set, src).CombinedOutput(); err != nil {
		e.t.Fatalf("exiftool: %v: %s", err, out)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// chelan files, by camera. The GoPro's clock was reset: its files say
// 2010-01-21, and the photo named 10.05:33 was really taken at
// 2015-06-18 13:05:33.
const (
	goproJPG   = lake + "/2010-01-21 10.05.33.JPG"
	goproJPG2  = lake + "/2010-01-21 10.15.00.JPG"
	goproJPG3  = lake + "/GOPR0004.JPG" // a name without a stamp keeps its name
	goproMP4   = lake + "/GOPR0003.MP4"
	iphoneJPG  = lake + "/IMG_0001.JPG"
	iphoneHEIC = lake + "/IMG_0002.HEIC"
	iphoneMOV  = lake + "/IMG_0003.MOV"

	gopro     = "GoPro HERO3+ Black Edition"
	goproFix  = int64(1974*86400 + 3*3600) // 2010-01-21 10:05:33 -> 2015-06-18 13:05:33
	goproReal = "2015-06-18T13:05:33"
)

// chelan builds a folder shaped like 2015-06-21 - Lake Chelan: most of its
// dated files come from a GoPro whose clock was reset, the rest from
// iPhones, all indexed by an archive index pass. It returns each file's
// content by path.
func (e *shiftEnv) chelan() map[string][]byte {
	e.t.Helper()
	files := map[string][]byte{
		goproJPG:  fixture(e.t, "gopro.JPG"),
		goproJPG2: e.variant("gopro.JPG", "2010:01:21 10:15:00"),
		goproJPG3: e.variant("gopro.JPG", "2010:01:21 10:20:00"),
		goproMP4:  fixture(e.t, "gopro.MP4"),
		// Its XMP was written by another program: exiftool must keep that toolkit.
		iphoneJPG: e.tagged("iphone.JPG", "-XMP-x:XMPToolkit=Adobe XMP Core 5.6-c140"),
		iphoneMOV: fixture(e.t, "iphone.MOV"),
		// The HEIC fixture was taken in 2026: here it is one of the trip's.
		iphoneHEIC: e.variant("iphone.HEIC", "2015:06:18 16:00:00"),
	}
	for rel, b := range files {
		e.put(rel, b)
	}
	e.index()
	return files
}

// index runs an archive index pass that adds what is new.
func (e *shiftEnv) index() {
	e.t.Helper()
	idx, err := indexer.New(indexer.Config{DB: e.db, PhotosRoot: e.photos, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		e.t.Fatal(err)
	}
	defer idx.Close()
	if _, err := idx.Rescan(e.t.Context(), indexer.TriggerManual, false); err != nil {
		e.t.Fatal(err)
	}
}

// check runs Folder/date mismatch and returns its open finding for the lake folder.
func (e *shiftEnv) check() checks.Finding {
	e.t.Helper()
	if ok, err := e.svc.Run(checks.CheckFolderDates); err != nil || !ok {
		e.t.Fatalf("run: %v, %v", ok, err)
	}
	ctx, cancel := context.WithTimeout(e.t.Context(), time.Minute)
	defer cancel()
	if err := e.svc.Wait(ctx); err != nil {
		e.t.Fatal(err)
	}
	ff, _, err := e.svc.Findings(e.t.Context(), checks.CheckFolderDates, catalog.FindingOpen)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, f := range ff {
		if f.Key == lake {
			return f
		}
	}
	e.t.Fatalf("no open finding for %s: %+v", lake, ff)
	return checks.Finding{}
}

func shiftInput(camera string, secs int64) json.RawMessage {
	b, _ := json.Marshal(checks.ShiftTimesInput{Camera: &camera, Seconds: &secs})
	return b
}

// tags is every tag exiftool reads from p (-a -G1 -n), without the System group.
func tags(t *testing.T, p string) map[string]any {
	t.Helper()
	out, err := exec.Command("exiftool", "-j", "-a", "-G1", "-n", p).Output()
	if err != nil {
		t.Fatalf("exiftool %s: %v", p, err)
	}
	var all []map[string]any
	if err := json.Unmarshal(out, &all); err != nil || len(all) != 1 {
		t.Fatalf("exiftool %s: %v", p, err)
	}
	m := all[0]
	delete(m, "SourceFile")
	for k := range m {
		if strings.HasPrefix(k, "System:") || strings.HasPrefix(k, "ExifTool:") {
			delete(m, k)
		}
	}
	return m
}

var dateTime = regexp.MustCompile(`^(\d{4}):(\d{2}):(\d{2}) (\d{2}):(\d{2}):(\d{2})(\.\d+)?(Z|[+-]\d{2}:\d{2})?$`)

// naive parses a date and time tag as a wall clock, keeping its fraction and zone.
func naive(v any) (t time.Time, rest string, ok bool) {
	s, _ := v.(string)
	m := dateTime.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, "", false
	}
	t, err := time.Parse("2006:01:02 15:04:05", s[:19])
	return t, m[7] + m[8], err == nil
}

// kept are the date tags a shift leaves alone on purpose: GPS time is the
// satellites' (right even when the camera's clock wasn't).
func kept(tag string) bool {
	return strings.HasPrefix(tag, "GPS:") || tag == "Composite:GPSDateTime"
}

// compareShifted checks, tag by tag, that after is before with every date
// and time tag moved by exactly secs and nothing else changed, and returns
// the before/after table of the date tags (the test's evidence, in -v).
func compareShifted(t *testing.T, name string, before, after map[string]any, secs int64) string {
	t.Helper()
	var keys []string
	for k := range before {
		keys = append(keys, k)
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			t.Errorf("%s: %s was added: %v", name, k, after[k])
		}
	}
	slices.Sort(keys)
	var table strings.Builder
	moved := 0
	for _, k := range keys {
		b, a := before[k], after[k]
		if _, ok := after[k]; !ok {
			t.Errorf("%s: %s is gone", name, k)
			continue
		}
		tb, rb, isDate := naive(b)
		if !isDate || kept(k) {
			if fmt.Sprint(a) != fmt.Sprint(b) {
				t.Errorf("%s: %s changed from %v to %v", name, k, b, a)
			}
			if isDate {
				fmt.Fprintf(&table, "  %-36s %-30v -> %v (kept: GPS time)\n", k, b, a)
			}
			continue
		}
		ta, ra, ok := naive(a)
		if !ok || ra != rb || ta.Sub(tb) != time.Duration(secs)*time.Second {
			t.Errorf("%s: %s is %v, was %v: not moved by %ds", name, k, a, b, secs)
		}
		moved++
		fmt.Fprintf(&table, "  %-36s %-30v -> %v\n", k, b, a)
	}
	if moved == 0 {
		t.Errorf("%s: no date tag moved", name)
	}
	return table.String()
}

func sha(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return shaOf(b)
}

// Every date and time tag of each kind of file (GoPro JPG and MP4, iPhone
// JPG, HEIC and MOV) moves by exactly the shift and nothing else changes;
// the file keeps its modified time to the nanosecond, a photo its picture
// and a video its size and length; the original is in quarantine with its
// old hash, and Revert brings back its exact bytes.
func TestShiftTimesExiftoolBeforeAfter(t *testing.T) {
	for _, c := range []struct {
		camera string
		secs   int64
		files  []string // the camera's files in the lake folder
		renamd map[string]string
		tool   string // a tool the case needs besides exiftool
	}{
		{camera: gopro, secs: goproFix, files: []string{goproJPG, goproJPG2, goproJPG3, goproMP4},
			renamd: map[string]string{goproJPG: lake + "/2015-06-18 13.05.33.JPG", goproJPG2: lake + "/2015-06-18 13.15.00.JPG"}},
		{camera: "Apple iPhone 6", secs: -3600, files: []string{iphoneJPG}},
		{camera: "Apple iPhone 16 Pro", secs: 2*86400 + 61, files: []string{iphoneHEIC}, tool: "heif-thumbnailer"},
		{camera: "", secs: -(366*86400 + 7), files: []string{iphoneMOV}}, // ReadVideoMeta reads no camera from Keys
	} {
		t.Run(checks.FormatShift(c.secs)+" "+c.camera, func(t *testing.T) {
			t.Parallel()
			if c.tool != "" {
				needTool(t, c.tool)
			}
			e := newShiftEnv(t)
			ctx := t.Context()
			orig := e.chelan()
			f := e.check()
			before := map[string]map[string]any{}
			for _, rel := range c.files {
				before[rel] = tags(t, e.abs(rel))
			}
			cs, err := e.ops.Preview(ctx, checks.ActionShiftTimes, f.ID, shiftInput(c.camera, c.secs))
			if err != nil {
				t.Fatal(err)
			}
			if len(cs.Steps) != len(c.files) {
				t.Fatalf("steps: %+v; want %v", cs.Steps, c.files)
			}
			res, err := e.ops.Apply(ctx, cs.ID)
			if err != nil || res.Done != len(c.files) || len(res.Skipped) != 0 {
				t.Fatalf("apply: %+v, %v", res, err)
			}
			cs, _ = e.ops.Changeset(ctx, cs.ID)
			var evidence strings.Builder
			for _, st := range cs.Steps {
				want := st.From
				if r, ok := c.renamd[st.From]; ok {
					want = r
				}
				if st.To != want || st.State != catalog.StepDone {
					t.Errorf("step %s -> %s (%s); want -> %s", st.From, st.To, st.State, want)
				}
				if e.exists(st.From) && st.From != st.To {
					t.Errorf("%s is still there", st.From)
				}
				after := tags(t, e.abs(st.To))
				fmt.Fprintf(&evidence, "%s -> %s (%s)\n%s", path.Base(st.From), path.Base(st.To), st.Note,
					compareShifted(t, path.Base(st.From), before[st.From], after, c.secs))
				if fi, err := os.Lstat(e.abs(st.To)); err != nil || !fi.ModTime().Equal(fileMtime) {
					t.Errorf("%s: modified time %v, want %v (kept)", st.To, fi.ModTime(), fileMtime)
				}
				// The original, byte for byte, is in quarantine with its old hash.
				if got := sha(t, e.abs(st.QPath)); got != shaOf(orig[st.From]) || st.SHA256 != got {
					t.Errorf("%s in quarantine: %s, want %s", st.QPath, got, shaOf(orig[st.From]))
				}
				// The catalog: the new content at To, its header data, the old content an alias.
				a, err := e.db.AssetBySHA(ctx, st.NewSHA256)
				if err != nil || a.RelPath != st.To || a.State != catalog.StateArchived || a.Size != st.NewSize || a.Mtime != fileMtime.UnixNano() {
					t.Errorf("new asset of %s: %+v, %v", st.To, a, err)
				}
				// The old content is an alias of the new: a card or OneDrive import still finds the original as imported.
				if a, err := e.db.AssetBySHA(ctx, st.SHA256); err != nil || a.SHA256 != st.NewSHA256 {
					t.Errorf("the old content of %s: %+v, %v; want an alias of the new", st.From, a, err)
				}
				m, err := e.db.AssetMetaOf(ctx, st.NewSHA256)
				om, _ := e.db.AssetMetaOf(ctx, st.SHA256)
				if err != nil || m.Width != om.Width || m.Height != om.Height || m.Duration != om.Duration || m.Camera != om.Camera {
					t.Errorf("header data of %s: %+v, was %+v (%v)", st.To, m, om, err)
				}
				if want := media.ShiftWall(om.CaptureTime, time.Duration(c.secs)*time.Second); m.CaptureSource == string(media.SourceExif) &&
					m.CaptureTime.Format(catalog.CaptureLayout) != want.Format(catalog.CaptureLayout) {
					t.Errorf("capture time of %s: %v, want %v", st.To, m.CaptureTime, want)
				}
				if a.Kind != media.KindVideo && (m.DHash == "" || om.DHash != "" && m.DHash != om.DHash) {
					t.Errorf("picture hash of %s: %q, was %q", st.To, m.DHash, om.DHash)
				}
			}
			t.Logf("exiftool before -> after, shift %s:\n%s", checks.FormatShift(c.secs), evidence.String())
			e.scanClean()

			// Revert: the exact original bytes come back; the edited file goes to quarantine.
			rres, err := e.ops.Revert(ctx, cs.ID)
			if err != nil || rres.Done != len(c.files) || len(rres.Skipped) != 0 {
				t.Fatalf("revert: %+v, %v", rres, err)
			}
			cs, _ = e.ops.Changeset(ctx, cs.ID)
			for _, st := range cs.Steps {
				if got := sha(t, e.abs(st.From)); got != shaOf(orig[st.From]) {
					t.Errorf("%s after revert: %s, want the original %s", st.From, got, shaOf(orig[st.From]))
				}
				if st.To != st.From && e.exists(st.To) {
					t.Errorf("%s is still there after the revert", st.To)
				}
				if e.exists(st.QPath) || sha(t, e.abs(st.BackQPath)) != st.NewSHA256 {
					t.Errorf("quarantine after revert: original %s there=%v, edited %s", st.QPath, e.exists(st.QPath), st.BackQPath)
				}
				if a, err := e.db.AssetBySHA(ctx, st.SHA256); err != nil || a.SHA256 != st.SHA256 || a.RelPath != st.From {
					t.Errorf("old asset after revert: %+v, %v", a, err)
				}
			}
			e.scanClean()
		})
	}
}

func (e *env) exists(rel string) bool {
	_, err := os.Lstat(e.abs(rel))
	return err == nil
}

// shiftGoPro previews and applies the GoPro's shift on the lake folder.
func (e *shiftEnv) shiftGoPro() catalog.Changeset {
	e.t.Helper()
	f := e.check()
	cs, err := e.ops.Preview(e.t.Context(), checks.ActionShiftTimes, f.ID, shiftInput(gopro, goproFix))
	if err != nil {
		e.t.Fatal(err)
	}
	return cs
}

// steps reads changeset id's steps.
func (e *shiftEnv) steps(id int64) []catalog.ChangeStep {
	e.t.Helper()
	cs, err := e.db.Changeset(e.t.Context(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return cs.Steps
}

// folderFiles lists the lake folder's files on disk, dot files included.
func (e *shiftEnv) folderFiles() []string {
	e.t.Helper()
	des, err := os.ReadDir(e.abs(lake))
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, d := range des {
		out = append(out, d.Name())
	}
	return out
}

// originalsSafe checks that every step's original, byte for byte, is at
// its old path or in quarantine: never lost, whatever was interrupted.
func (e *shiftEnv) originalsSafe(orig map[string][]byte, steps []catalog.ChangeStep, when string) {
	e.t.Helper()
	for _, st := range steps {
		want := shaOf(orig[st.From])
		atFrom := e.exists(st.From) && sha(e.t, e.abs(st.From)) == want
		inQ := st.QPath != "" && e.exists(st.QPath) && sha(e.t, e.abs(st.QPath)) == want
		if !atFrom && !inQ {
			e.t.Errorf("%s: the original of %s is neither in place nor in quarantine (%s)", when, st.From, st.State)
		}
	}
}

// back checks that the lake folder holds exactly its originals again, the
// catalog agrees, and nothing is stuck.
func (e *shiftEnv) back(orig map[string][]byte) {
	e.t.Helper()
	var want []string
	for rel, b := range orig {
		want = append(want, path.Base(rel))
		if !e.exists(rel) || sha(e.t, e.abs(rel)) != shaOf(b) {
			e.t.Errorf("%s isn't its original", rel)
		}
	}
	slices.Sort(want)
	if got := e.folderFiles(); !slices.Equal(got, want) {
		e.t.Errorf("lake folder: %q, want %q (no copy left behind)", got, want)
	}
	if st := e.ops.Stuck(); len(st) != 0 {
		e.t.Errorf("stuck: %v", st)
	}
	e.scanClean()
}

// A stop at any point of a shift recovers at the next start: the original
// is in place or in quarantine at the moment of the stop, and afterwards
// the change is rolled back whole (it was interrupted with files still to
// shift) with every original back in place. A stop while reverting
// finishes the revert.
func TestShiftTimesCrashRecovery(t *testing.T) {
	for _, seq := range []int{1, 2} { // seq 1 is renamed (its name has its stamp); seq 2 (the MP4) keeps its name
		for _, point := range []string{"pending", "copied", "quarantined", "moved", "done"} {
			t.Run(fmt.Sprintf("apply seq %d at %s", seq, point), func(t *testing.T) {
				t.Parallel()
				e := newShiftEnv(t)
				orig := e.chelan()
				cs := e.shiftGoPro()
				archiveops.SetCrash(e.ops, func(p string, st catalog.ChangeStep) bool { return p == point && st.Seq == seq })
				if _, err := e.ops.Apply(t.Context(), cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
					t.Fatalf("apply: %v", err)
				}
				e.originalsSafe(orig, e.steps(cs.ID), "at the stop")
				e.ops = e.engine() // the restart recovers
				got, err := e.db.Changeset(t.Context(), cs.ID)
				if err != nil || got.State != catalog.ChangeReverted && got.State != catalog.ChangeSkipped {
					t.Fatalf("after the restart: %s, %v", got.State, err)
				}
				for _, st := range got.Steps {
					if st.State == catalog.StepDone || st.State == catalog.StepPending || st.State == catalog.StepUndoing {
						t.Errorf("step %d is %s after the restart", st.Seq, st.State)
					}
				}
				e.back(orig)
			})
		}
	}
	for _, point := range []string{"pending", "aside", "moved", "done"} {
		t.Run("revert seq 2 at "+point, func(t *testing.T) {
			t.Parallel()
			e := newShiftEnv(t)
			orig := e.chelan()
			cs := e.shiftGoPro()
			if res, err := e.ops.Apply(t.Context(), cs.ID); err != nil || res.Done != 4 {
				t.Fatalf("apply: %+v, %v", res, err)
			}
			archiveops.SetCrash(e.ops, func(p string, st catalog.ChangeStep) bool { return p == point && st.Seq == 2 })
			if _, err := e.ops.Revert(t.Context(), cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
				t.Fatalf("revert: %v", err)
			}
			e.originalsSafe(orig, e.steps(cs.ID), "at the stop")
			e.ops = e.engine()
			got, err := e.db.Changeset(t.Context(), cs.ID)
			if err != nil || got.State != catalog.ChangeReverted {
				t.Fatalf("after the restart: %s, %v", got.State, err)
			}
			for _, st := range got.Steps {
				if st.State != catalog.StepUndone || !e.exists(st.BackQPath) || sha(t, e.abs(st.BackQPath)) != st.NewSHA256 {
					t.Errorf("step %d: %s, edited copy at %q", st.Seq, st.State, st.BackQPath)
				}
			}
			e.back(orig)
		})
	}
}

// A copy that isn't the original with its dates shifted is never swapped
// in: here each copy also gets an XMP tag after exiftool wrote it. Each
// file is skipped with the reason, its original untouched, the copy deleted.
func TestShiftTimesRefusesABadCopy(t *testing.T) {
	e := newShiftEnv(t)
	archiveops.SetAfterCopy(e.ops, func(p string) { tamper(t, p) })
	orig := e.chelan()
	cs := e.shiftGoPro()
	res, err := e.ops.Apply(t.Context(), cs.ID)
	if err != nil || res.Done != 0 || len(res.Skipped) != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	for _, s := range res.Skipped {
		if !strings.Contains(s.Reason, "The shifted copy was not used") || !strings.Contains(s.Reason, "XMP") && !strings.Contains(s.Reason, "QuickTime:") {
			t.Errorf("%s: %q", s.From, s.Reason)
		}
	}
	got, _ := e.db.Changeset(t.Context(), cs.ID)
	if got.State != catalog.ChangeSkipped {
		t.Errorf("changeset: %s", got.State)
	}
	if ff, _, _ := e.svc.Findings(t.Context(), checks.CheckFolderDates, catalog.FindingOpen); len(ff) != 1 {
		t.Errorf("the finding isn't open any more: %+v", ff)
	}
	if qs, _ := e.db.QuarantineFiles(t.Context()); len(qs) != 0 {
		t.Errorf("quarantine: %+v", qs)
	}
	e.back(orig)
}

// The end-to-end run: a folder shaped like Lake Chelan suggests 2010
// because of the GoPro; its times are shifted from one file and when it
// was really taken, the check runs again and now suggests 2015-06-18,
// which Rename folder applies.
func TestShiftTimesLakeChelanEndToEnd(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	e.chelan()
	f := e.check()
	t.Logf("before: %d of %d files outside the folder's date, suggested %q, cameras %+v", f.Outside, f.Total, f.Suggest, f.Cameras)
	if f.Suggest != "2010-01-21 - Lake Chelan" {
		t.Fatalf("suggested %q before the shift", f.Suggest)
	}
	got, err := e.ops.Inspect(ctx, checks.ActionShiftTimes, f.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	in := got.(checks.ShiftInspect)
	if len(in.Cameras) == 0 || in.Cameras[0].Camera != gopro || in.Cameras[0].Shiftable != 4 {
		t.Fatalf("inspect: %+v", in)
	}
	camera, secs := gopro, goproFix
	input, _ := json.Marshal(checks.ShiftTimesInput{Camera: &camera, Seconds: &secs, Reference: goproJPG, Actual: goproReal})
	cs, err := e.ops.Preview(ctx, checks.ActionShiftTimes, f.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("preview: %s", cs.Title)
	for _, st := range cs.Steps {
		t.Logf("  %s -> %s  (%s)", path.Base(st.From), path.Base(st.To), st.Note)
	}
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	e.scanClean()
	f2 := e.check()
	t.Logf("after the shift, the check again: %d of %d outside, suggested %q, cameras %+v", f2.Outside, f2.Total, f2.Suggest, f2.Cameras)
	if f2.Suggest != "2015-06-18 - Lake Chelan" || f2.ID == f.ID {
		t.Fatalf("suggested %q after the shift (finding %d, was %d)", f2.Suggest, f2.ID, f.ID)
	}
	if fixed, _, _ := e.svc.Findings(ctx, checks.CheckFolderDates, catalog.FindingFixed); len(fixed) != 1 || fixed[0].ID != f.ID {
		t.Errorf("fixed: %+v", fixed)
	}
	rn, err := e.ops.Preview(ctx, checks.ActionRenameFolder, f2.ID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.Apply(ctx, rn.ID); err != nil {
		t.Fatal(err)
	}
	if !e.exists(renamed+"/2015-06-18 13.05.33.JPG") || !e.exists(renamed+"/GOPR0003.MP4") {
		t.Errorf("after Rename folder: %v", e.paths(renamed))
	}
	e.scanClean()
	if ff, _, _ := e.svc.Findings(ctx, checks.CheckFolderDates, catalog.FindingOpen); len(ff) != 0 {
		t.Errorf("open findings left: %+v", ff)
	}

	// Reverting the shift now says why it can't: the later Rename folder
	// moved its files. Reverting that first, then the shift, works.
	rres, err := e.ops.Revert(ctx, cs.ID)
	if err != nil || rres.Done != 0 || len(rres.Skipped) != 4 {
		t.Fatalf("revert the shift after the rename: %+v, %v", rres, err)
	}
	for _, s := range rres.Skipped {
		if !strings.Contains(s.Reason, "was moved to 2015-06-18 - Lake Chelan/") || !strings.Contains(s.Reason, "Revert that change first") {
			t.Errorf("reason: %q", s.Reason)
		}
	}
	t.Logf("revert after Rename folder: %s", rres.Skipped[0].Reason)
	if _, err := e.ops.Revert(ctx, rn.ID); err != nil {
		t.Fatal(err)
	}
	if rres, err := e.ops.Revert(ctx, cs.ID); err != nil || rres.Done != 4 {
		t.Fatalf("revert the shift after reverting the rename: %+v, %v", rres, err)
	}
	e.scanClean()
}

// The originals copied into a second folder after a shift are files of their
// own to the index, which holds each content once: a revert leaves the
// shifted files as they are and says why, in words.
func TestRevertShiftWithTheOriginalsIndexedAgain(t *testing.T) {
	const second = "Archive/Second/"
	for _, tc := range []struct {
		name    string
		then    func(e *shiftEnv, orig map[string][]byte)
		want    string
		missing int
	}{
		{"in the archive", func(*shiftEnv, map[string][]byte) {}, "is in the archive again, at Second/gopro.JPG.", 0},
		{"deleted from there since", func(e *shiftEnv, _ map[string][]byte) {
			e.put(second+"notes.txt", []byte("so the folder isn't empty"))
			if err := os.Remove(e.abs(second + "gopro.JPG")); err != nil {
				e.t.Fatal(err)
			}
			e.index()
		}, "is listed by itself since, last seen at Second/gopro.JPG.", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newShiftEnv(t)
			ctx := t.Context()
			orig := e.chelan()
			cs := e.shiftGoPro()
			if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 4 {
				t.Fatalf("apply: %+v, %v", res, err)
			}
			e.put(second+"gopro.JPG", orig[goproJPG])
			e.index()
			tc.then(e, orig)

			res, err := e.ops.Revert(ctx, cs.ID)
			if err != nil || res.Done != 3 || len(res.Skipped) != 1 {
				t.Fatalf("revert: %+v, %v; want three back and one left", res, err)
			}
			why := res.Skipped[0].Reason
			t.Log(why)
			if !strings.Contains(why, tc.want) || !strings.Contains(why, "its original stays in quarantine") || strings.Contains(why, "UNIQUE") {
				t.Errorf("reason = %q; want %q", why, tc.want)
			}
			for _, st := range e.steps(cs.ID) {
				if st.From != goproJPG {
					continue
				}
				if st.State != catalog.StepDone || sha(t, e.abs(st.To)) != st.NewSHA256 || sha(t, e.abs(st.QPath)) != shaOf(orig[goproJPG]) {
					t.Errorf("step %+v: want the shifted file in place and its original in quarantine", st)
				}
			}
			if tc.missing == 0 {
				e.scanClean()
			}
			if gone, err := e.db.MissingFiles(ctx, 10); err != nil || len(gone) != tc.missing {
				t.Errorf("missing files after the revert: %+v, %v; want %d", gone, err, tc.missing)
			}
		})
	}
}

// The original's bytes are checked before it moves to quarantine: an edit
// that kept the size and modified time (exiftool -P over SMB) is caught,
// and that file is left as it is, so quarantine only ever holds the
// content the catalog records.
func TestShiftTimesHashesTheOriginal(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	e.chelan()
	cs := e.shiftGoPro()
	b, err := os.ReadFile(e.abs(goproJPG2))
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-10] ^= 0x01 // inside the picture data: same size
	e.put(goproJPG2, b)  // same modified time
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 3 || len(res.Skipped) != 1 || res.Skipped[0].From != goproJPG2 ||
		!strings.Contains(res.Skipped[0].Reason, "changed since the archive scan read it") {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	if sha(t, e.abs(goproJPG2)) != shaOf(b) {
		t.Error("the edited original moved")
	}
	qs, err := e.db.QuarantineFiles(ctx)
	if err != nil || len(qs) != 3 {
		t.Fatalf("quarantine: %+v, %v", qs, err)
	}
	for _, q := range qs {
		if sha(t, e.abs(q.QPath)) != q.SHA256 {
			t.Errorf("%s in quarantine doesn't hold its recorded hash", q.QPath)
		}
	}
}

// The originals sit in quarantine as their own "Shift times" batch, which
// Restore refuses (only Revert brings an original back, with the catalog);
// purging one makes Revert leave that file as it is.
func TestShiftTimesQuarantineBatch(t *testing.T) {
	e := newShiftEnv(t)
	ctx := t.Context()
	orig := e.chelan()
	cs := e.shiftGoPro()
	if _, err := e.ops.Apply(ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	q, err := e.svc.Quarantined(ctx)
	if err != nil || len(q.Batches) != 1 || q.Batches[0].CheckID != checks.ShiftTimesLabel || q.Batches[0].ChangesetID != cs.ID ||
		len(q.Batches[0].Files) != 4 {
		t.Fatalf("quarantine: %+v, %v", q, err)
	}
	var ids []int64
	for _, f := range q.Batches[0].Files {
		ids = append(ids, f.ID)
	}
	res, err := e.svc.Restore(ctx, ids)
	if err != nil || res.Done != 0 || len(res.Left) != 4 || !strings.Contains(res.Left[0].Reason, "Revert") {
		t.Errorf("restore: %+v, %v", res, err)
	}
	// Purge the MP4's original: Revert can't bring that one back.
	var mp4 int64
	for _, f := range q.Batches[0].Files {
		if f.RelPath == goproMP4 {
			mp4 = f.ID
		}
	}
	e.purgeOne(mp4)
	rres, err := e.ops.Revert(ctx, cs.ID)
	if err != nil || rres.Done != 3 || len(rres.Skipped) != 1 || !strings.Contains(rres.Skipped[0].Reason, "isn't in quarantine") &&
		!strings.Contains(rres.Skipped[0].Reason, "purged") {
		t.Fatalf("revert: %+v, %v", rres, err)
	}
	if got, _ := e.db.Changeset(ctx, cs.ID); got.State != catalog.ChangeApplied {
		t.Errorf("changeset after a partial revert: %s", got.State)
	}
	for _, rel := range []string{goproJPG, goproJPG2, goproJPG3} {
		if sha(t, e.abs(rel)) != shaOf(orig[rel]) {
			t.Errorf("%s isn't its original after the revert", rel)
		}
	}
	e.scanClean()
}

// An original and its edited copy, both damaged: a purge leaves the
// original, and says what to do with it, which Restore and Revert refuse:
// copy it over the archive's, or delete it by hand.
func TestShiftTimesBothCopiesDamaged(t *testing.T) {
	for _, better := range []bool{true, false} {
		e := newShiftEnv(t)
		ctx := t.Context()
		e.chelan()
		cs := e.shiftGoPro()
		if _, err := e.ops.Apply(ctx, cs.ID); err != nil {
			t.Fatal(err)
		}
		q, err := e.svc.Quarantined(ctx)
		if err != nil || len(q.Batches) != 1 {
			t.Fatalf("quarantine: %+v, %v", q, err)
		}
		var f catalog.QuarantineFile
		for _, x := range q.Batches[0].Files {
			if x.RelPath == goproJPG2 {
				f = x
			}
		}
		// spoil changes one byte and keeps the size and modified time.
		spoil := func(rel string, at int) []byte {
			t.Helper()
			fi, err := os.Stat(e.abs(rel))
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(e.abs(rel))
			if err != nil {
				t.Fatal(err)
			}
			b[len(b)-at] ^= 0x01
			if err := errors.Join(os.WriteFile(e.abs(rel), b, 0o644), os.Chtimes(e.abs(rel), fi.ModTime(), fi.ModTime())); err != nil {
				t.Fatal(err)
			}
			return b
		}
		orig := spoil(f.QPath, 10)
		spoil(f.KeptRelPath, 20)
		purge := func() checks.PurgeResult {
			t.Helper()
			if err := errors.Join(e.svc.Purge(ctx, []int64{f.ID}), e.svc.Wait(ctx)); err != nil {
				t.Fatal(err)
			}
			q, err := e.svc.Quarantined(ctx)
			if err != nil || q.LastPurge == nil {
				t.Fatalf("last purge: %+v, %v", q.LastPurge, err)
			}
			return *q.LastPurge
		}
		if res := purge(); res.Done != 0 || len(res.Left) != 1 || !strings.Contains(res.Left[0].Reason, "copy it over the one in the archive") || !e.exists(f.QPath) {
			t.Fatalf("purge: %+v", res)
		}
		if res, err := e.svc.Restore(ctx, []int64{f.ID}); err != nil || res.Done != 0 {
			t.Fatalf("restore: %+v, %v; if it works now, the reason should name it", res, err)
		}
		if better {
			if err := os.WriteFile(e.abs(f.KeptRelPath), orig, 0o644); err != nil {
				t.Fatal(err)
			}
			e.index()
		}
		if err := os.Remove(e.abs(f.QPath)); err != nil {
			t.Fatal(err)
		}
		if res := purge(); res.Missing != 1 || len(res.Left) != 0 {
			t.Fatalf("purge after deleting it by hand: %+v", res)
		}
		if better && sha(t, e.abs(f.KeptRelPath)) != shaOf(orig) {
			t.Error("the archive doesn't hold the better copy")
		}
	}
}

// The undo script brings the originals back from quarantine without
// SD2NAS, and sets each edited file aside next to its original.
func TestShiftTimesUndoScript(t *testing.T) {
	sh := needTool(t, "sh")
	e := newShiftEnv(t)
	orig := e.chelan()
	cs := e.shiftGoPro()
	res, err := e.ops.Apply(t.Context(), cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	script := e.abs(strings.TrimSuffix(res.Changeset.Log, ".tsv") + "-undo.sh")
	out, err := exec.Command(sh, script).CombinedOutput()
	if err != nil {
		t.Fatalf("undo script: %v\n%s", err, out)
	}
	for _, st := range e.steps(cs.ID) {
		if sha(t, e.abs(st.From)) != shaOf(orig[st.From]) || !e.exists(st.QPath+".edited") {
			t.Errorf("%s after the undo script\n%s", st.From, out)
		}
	}
	tsv, _ := os.ReadFile(e.abs(res.Changeset.Log))
	if !strings.Contains(string(tsv), "original_in_quarantine") || !strings.Contains(string(tsv), "\trewrite\t") {
		t.Errorf("undo log:\n%s", tsv)
	}
}

// A shift needs the files' size free above the free-space reserve, since
// the originals stay in quarantine.
func TestShiftTimesNeedsRoom(t *testing.T) {
	e := newShiftEnv(t)
	e.free = func(string) (uint64, error) { return 50_000_000_000 + 1000, nil } // 1 KB above the default reserve
	e.ops = e.engine()
	e.chelan()
	f := e.check()
	_, err := e.ops.Preview(t.Context(), checks.ActionShiftTimes, f.ID, shiftInput(gopro, goproFix))
	if !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), "free-space reserve") {
		t.Errorf("preview: %v", err)
	}
}

// A JPG and an MP4 with one name, both from the clock-reset GoPro, and an
// exiftool that spoils only the MP4's copy (Reviewer's case): the engine
// shifts each file on its own, so the plan never renames either half, and
// the pair keeps one name whatever is skipped.
func TestShiftTimesNeverSplitsAPair(t *testing.T) {
	e := newShiftEnv(t)
	real := needTool(t, "exiftool")
	archiveops.SetAfterCopy(e.ops, func(p string) {
		if strings.HasSuffix(p, ".MP4") {
			tamper(t, p)
		}
	})
	e.chelan()
	// The MP4 half of goproJPG2 (2010-01-21 10.15.00.JPG): its own content, the same name.
	pairMP4 := lake + "/2010-01-21 10.15.00.MP4"
	src := filepath.Join(t.TempDir(), "pair.MP4")
	if err := os.WriteFile(src, fixture(t, "gopro.MP4"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(real, "-q", "-overwrite_original", "-QuickTime:CreateDate=2010:01:21 10:15:00", src).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v %s", err, out)
	}
	b, _ := os.ReadFile(src)
	e.put(pairMP4, b)
	e.index()
	cs := e.shiftGoPro()
	for _, st := range cs.Steps {
		if (st.From == goproJPG2 || st.From == pairMP4) && (st.To != st.From || !strings.Contains(st.Note, "has a partner")) {
			t.Errorf("planned %s -> %s (%s); want the name kept", st.From, st.To, st.Note)
		}
	}
	res, err := e.ops.Apply(t.Context(), cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !e.exists(goproJPG2) || !e.exists(pairMP4) {
		t.Errorf("the pair was split: JPG there %v, MP4 there %v", e.exists(goproJPG2), e.exists(pairMP4))
	}
	for _, s := range res.Skipped {
		if s.From != pairMP4 && s.From != goproMP4 {
			t.Errorf("skipped %s: %s", s.From, s.Reason)
		}
	}
	matches, _ := filepath.Glob(e.abs(lake + "/2015-06-18 13.15.00*"))
	if len(matches) != 0 {
		t.Errorf("a half took the new name: %v", matches)
	}
	e.scanClean()
}

// tamper adds an XMP tag to the file at p, as a broken exiftool might.
func tamper(t *testing.T, p string) {
	t.Helper()
	if out, err := exec.Command("exiftool", "-q", "-m", "-overwrite_original", "-XMP-xmp:CreatorTool=Tampered", p).CombinedOutput(); err != nil {
		t.Errorf("tamper %s: %v %s", p, err, out)
	}
}

// MYPR-588 follow-up: Apply of 18 photos on the NAS stayed on "Shifting…".
// Each file started exiftool twice, and each write expanded eight
// "-GROUP:time:all" wildcards, about 2.7 s a file. An apply now runs every
// exiftool command through one process, and names the tags it shifts.
func TestShiftTimesOneExiftoolPerApply(t *testing.T) {
	e := newShiftEnv(t)
	real := needTool(t, "exiftool")
	dir := t.TempDir()
	log := filepath.Join(dir, "starts")
	wrapper := filepath.Join(dir, "exiftool")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.exiftool = wrapper
	e.ops = e.engine()
	e.chelan()
	cs := e.shiftGoPro()
	res, err := e.ops.Apply(t.Context(), cs.ID)
	if err != nil || res.Done != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	b, _ := os.ReadFile(log)
	starts := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(starts) != 1 || starts[0] != "-stay_open True -@ -" {
		t.Errorf("exiftool started %d times for 4 files: %q; want once, kept open", len(starts), starts)
	}
	e.scanClean()
}

// exiftool dying, or hanging past its timeout, in the middle of an apply:
// the file it was on is skipped with the reason, its original stays in
// place byte for byte, no copy is left behind, and the files after it are
// shifted by a new exiftool.
func TestShiftTimesExiftoolFailsMidApply(t *testing.T) {
	for name, body := range map[string]string{"dies": "exit 1", "hangs": "exec sleep 60"} {
		t.Run(name, func(t *testing.T) {
			e := newShiftEnv(t)
			real := needTool(t, "exiftool")
			defer archiveops.SetExifTimeout(5 * time.Second)()
			dir := t.TempDir()
			// The next exiftool started fails once, then the real one runs again.
			once := filepath.Join(dir, "once")
			broken := filepath.Join(dir, "exiftool")
			script := "#!/bin/sh\nif [ ! -e " + once + " ]; then : > " + once + "; " + body + "; fi\nexec " + real + " \"$@\"\n"
			if err := os.WriteFile(broken, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			orig := e.chelan()
			cs := e.shiftGoPro()
			var victim string
			archiveops.SetAfterCopy(e.ops, func(p string) {
				if victim == "" { // the first copy: its check runs on the broken exiftool
					victim = p
					archiveops.SetExiftool(e.ops, broken)
				}
			})
			res, err := e.ops.Apply(t.Context(), cs.ID)
			if err != nil || res.Done != 3 || len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0].Reason, "exiftool") {
				t.Fatalf("apply: %+v, %v", res, err)
			}
			skipped := res.Skipped[0].From
			if sha(t, e.abs(skipped)) != shaOf(orig[skipped]) {
				t.Errorf("%s isn't its original", skipped)
			}
			if _, err := os.Lstat(victim); err == nil {
				t.Errorf("its copy %s is still there", victim)
			}
			if m, _ := filepath.Glob(e.abs(lake + "/.sd2nas-*")); len(m) != 0 {
				t.Errorf("copies left behind: %v", m)
			}
			t.Logf("%s: %s", skipped, res.Skipped[0].Reason)
			e.scanClean()
		})
	}
}

// A copy where one date tag args named stayed as it was is refused (here
// the hook puts IFD0:ModifyDate back, as when exiftool can't write a tag):
// "no date tag missed" holds by construction, not only by the fixtures.
func TestShiftTimesRefusesAMissedTag(t *testing.T) {
	e := newShiftEnv(t)
	e.chelan()
	cs := e.shiftGoPro()
	archiveops.SetAfterCopy(e.ops, func(p string) {
		if strings.HasSuffix(p, ".JPG") {
			if out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-IFD0:ModifyDate-=0:0:1974 3:0:0", p).CombinedOutput(); err != nil {
				t.Errorf("exiftool: %v %s", err, out)
			}
		}
	})
	res, err := e.ops.Apply(t.Context(), cs.ID)
	if err != nil || res.Done != 1 || len(res.Skipped) != 3 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	for _, s := range res.Skipped {
		if !strings.Contains(s.Reason, "IFD0:ModifyDate wasn't shifted") {
			t.Errorf("%s: %s", s.From, s.Reason)
		}
	}
	e.scanClean()
}

// syncBuffer is a log the engine and its watch goroutine write to at once.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// MYPR-588: the owner's Apply left nothing in docker logs. Every outcome
// of an apply is logged now: its start, each file shifted or skipped
// (with why), and how it ended.
func TestShiftTimesLogsEveryOutcome(t *testing.T) {
	e := newShiftEnv(t)
	e.logs = &syncBuffer{}
	e.ops = e.engine()
	archiveops.SetAfterCopy(e.ops, func(p string) {
		if strings.HasSuffix(p, ".MP4") {
			tamper(t, p)
		}
	})
	e.chelan()
	cs := e.shiftGoPro()
	if res, err := e.ops.Apply(t.Context(), cs.ID); err != nil || res.Done != 3 || len(res.Skipped) != 1 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	log := e.logs.String()
	for _, want := range []string{
		fmt.Sprintf(`msg="archive change: applying" changeset=%d action=shift_times`, cs.ID),
		`msg="archive change: a step was skipped" changeset=` + fmt.Sprint(cs.ID) + ` path="` + goproMP4 + `" why="The shifted copy was not used:`,
		`msg="archive change: rewrote a file"`,
		fmt.Sprintf(`msg="archive change: finished" changeset=%d state=applied done=3 skipped=1`, cs.ID),
		`msg="archive change: exiftool for this change" started=1`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log has no %s\n%s", want, log)
		}
	}
	if n := strings.Count(log, `msg="archive change: rewrote a file"`); n != 3 {
		t.Errorf("%d files logged as rewritten, want 3", n)
	}
}

// A file that takes long says what it is doing every so often, and an
// apply or revert that waits for another change says so.
func TestShiftTimesLogsWaits(t *testing.T) {
	e := newShiftEnv(t)
	e.logs = &syncBuffer{}
	e.ops = e.engine()
	defer archiveops.SetWatchEvery(50 * time.Millisecond)()
	e.chelan()
	cs := e.shiftGoPro()
	reverted := make(chan error, 1)
	first := true
	archiveops.SetAfterCopy(e.ops, func(string) {
		if !first {
			return
		}
		first = false
		go func() { _, err := e.ops.Revert(context.Background(), cs.ID); reverted <- err }()
		time.Sleep(400 * time.Millisecond) // a slow exiftool
	})
	if _, err := e.ops.Apply(t.Context(), cs.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-reverted; err != nil {
		t.Fatalf("the revert that waited: %v", err)
	}
	log := e.logs.String()
	for _, want := range []string{
		`msg="archive change: still working on a file" changeset=` + fmt.Sprint(cs.ID) + ` path="` + goproJPG + `" stage="writing the shifted copy with exiftool"`,
		fmt.Sprintf(`msg="archive change: waiting for another change to finish" changeset=%d for=revert`, cs.ID),
		fmt.Sprintf(`msg="archive change: the other change finished" changeset=%d for=revert`, cs.ID),
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log has no %s\n%s", want, log)
		}
	}
}

// A refused copy's reason is for people: a binary tag that differs (an
// embedded thumbnail, read with -b) is worded by its size, never dumped,
// and the stored reason and toast name the first ten differences; the log
// has them all. Reviewer's case: a copy with another thumbnail, plus a
// dozen tags added.
func TestShiftTimesRefusalIsShort(t *testing.T) {
	e := newShiftEnv(t)
	e.logs = &syncBuffer{}
	e.ops = e.engine()
	other := filepath.Join(t.TempDir(), "thumb.jpg")
	img := image.NewRGBA(image.Rect(0, 0, 160, 120))
	for x := range 160 {
		img.Set(x, x%120, color.RGBA{R: 255, A: 255})
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	archiveops.SetAfterCopy(e.ops, func(p string) {
		if !strings.HasSuffix(p, ".JPG") {
			return
		}
		args := []string{"-q", "-overwrite_original", "-ThumbnailImage<=" + other}
		for _, tag := range []string{"Title", "Description", "Creator", "Rights", "Source", "Coverage", "Identifier", "Language", "Publisher", "Relation", "Type", "Format"} {
			args = append(args, "-XMP-dc:"+tag+"=added")
		}
		if out, err := exec.Command("exiftool", append(args, p)...).CombinedOutput(); err != nil {
			t.Errorf("exiftool: %v %s", err, out)
		}
	})
	e.chelan()
	cs := e.shiftGoPro()
	res, err := e.ops.Apply(t.Context(), cs.ID)
	if err != nil || res.Done != 1 || len(res.Skipped) != 3 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	for _, s := range res.Skipped {
		if len(s.Reason) > 800 || !strings.Contains(s.Reason, "IFD1:ThumbnailImage differs (was 4.5 KB of binary data, now ") ||
			!regexp.MustCompile(`; and \d+ more \(SD2NAS's log lists them all: on Unraid, Docker → SD2NAS → Logs\)\.$`).MatchString(s.Reason) {
			t.Errorf("%s: a %d-byte reason: %s", s.From, len(s.Reason), s.Reason)
		}
	}
	got, _ := e.db.Changeset(t.Context(), cs.ID)
	log := e.logs.String()
	for _, st := range got.Steps {
		if strings.Contains(st.Reason, "base64:") {
			t.Errorf("the catalog keeps a dumped value for %s", st.From)
		}
	}
	if strings.Contains(log, "base64:") {
		t.Error("the log dumps a binary value")
	}
	if !strings.Contains(log, `msg="archive change: every difference of a refused copy"`) || !strings.Contains(log, "XMP-dc:Type was added") ||
		!strings.Contains(log, "XMP-dc:Coverage was added") {
		t.Errorf("the log doesn't list every difference:\n%s", log)
	}
	t.Logf("reason: %s", res.Skipped[0].Reason)
}

// A revert reads as fully in the log as an apply: its start, each file
// that can't go back (with why), and how it ended.
func TestShiftTimesLogsRevert(t *testing.T) {
	e := newShiftEnv(t)
	e.logs = &syncBuffer{}
	e.ops = e.engine()
	e.chelan()
	cs := e.shiftGoPro()
	if _, err := e.ops.Apply(t.Context(), cs.ID); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(e.abs(goproMP4)) // the MP4 changes after the shift: it stays
	if err != nil {
		t.Fatal(err)
	}
	e.put(goproMP4, append(b, 0)) // edited since: another size
	if _, err := e.ops.Revert(t.Context(), cs.ID); err != nil {
		t.Fatal(err)
	}
	log := e.logs.String()
	for _, want := range []string{
		fmt.Sprintf(`msg="archive change: reverting" changeset=%d action=shift_times`, cs.ID),
		fmt.Sprintf(`msg="archive change: a step was not reverted" changeset=%d path="%s" why=`, cs.ID, goproMP4),
		`msg="archive change reverted: a rewritten file is back"`,
		fmt.Sprintf(`msg="archive change: revert finished" changeset=%d state=applied reverted=3 not_reverted=1`, cs.ID),
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log has no %s\n%s", want, log)
		}
	}
}
