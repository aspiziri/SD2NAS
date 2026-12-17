package archiveops_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
	"github.com/aspiziri/SD2NAS/internal/indexer"
	"github.com/aspiziri/SD2NAS/internal/media"
)

const (
	lake    = "Archive/2015-06-21 - Lake Chelan"
	renamed = "Archive/2015-06-18 - Lake Chelan"
)

type env struct {
	t        *testing.T
	db       *catalog.DB
	photos   string
	now      time.Time
	held     atomic.Value // string: a path prefix reported as held
	scanning atomic.Bool
	checking atomic.Value // string: what Config.Checking reports
	changed  atomic.Int32
	ops      *archiveops.Engine
	rewrite  catalog.FindingRewrite // nil: checks.RewriteFinding
	groupOff atomic.Bool            // test_groups is switched off
	recheck  atomic.Value           // string: test_groups' Recheck reason
	pics     checks.Thumbnailer     // Shift times compares photos through it; nil: it refuses photos
	exiftool string                 // Config.Exiftool; "": exiftool
	free     func(string) (uint64, error)
	logs     *syncBuffer // the engine's log, when set
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, photos: t.TempDir(), now: time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local)}
	e.held.Store("")
	db, err := catalog.Open(filepath.Join(t.TempDir(), "sd2nas.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	e.db = db
	if err := os.MkdirAll(filepath.Join(e.photos, "Archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.setSwitch("on")
	e.ops = e.engine()
	return e
}

func (e *env) setSwitch(v string) {
	e.t.Helper()
	if err := e.db.SetSetting(e.t.Context(), catalog.KeyArchiveChanges, v); err != nil {
		e.t.Fatal(err)
	}
}

// testRename is a second check's action: it renames the files its input
// lists, so the engine is exercised with several steps.
var testRename = archiveops.Action{ID: "test_rename_files", CheckID: "test", Title: "Rename files",
	Plan: func(_ context.Context, req archiveops.PlanRequest) (archiveops.Plan, error) {
		var in struct{ Steps [][2]string }
		if err := json.Unmarshal(req.Input, &in); err != nil {
			return archiveops.Plan{}, archiveops.BadInput("Bad input.")
		}
		p := archiveops.Plan{Title: "Renamed files"}
		for _, s := range in.Steps {
			p.Steps = append(p.Steps, archiveops.Step{Op: catalog.OpRename, From: s[0], To: s[1]})
		}
		return p, nil
	}}

// groupStep is a step of test_groups' input.
type groupStep struct {
	From, To string
	Group    int
}

// testGroups is the env's action whose steps come in groups, with its own
// switch and recheck.
func (e *env) testGroups() archiveops.Action {
	return archiveops.Action{ID: "test_groups", CheckID: "test", Title: "Rename pairs",
		Plan: func(_ context.Context, req archiveops.PlanRequest) (archiveops.Plan, error) {
			var in struct{ Steps []groupStep }
			if err := json.Unmarshal(req.Input, &in); err != nil {
				return archiveops.Plan{}, archiveops.BadInput("Bad input.")
			}
			p := archiveops.Plan{Title: "Renamed pairs"}
			for _, s := range in.Steps {
				p.Steps = append(p.Steps, archiveops.Step{Op: catalog.OpRename, From: s.From, To: s.To, Group: s.Group})
			}
			return p, nil
		},
		Enabled: func(context.Context) (bool, error) { return !e.groupOff.Load(), nil },
		Recheck: func(context.Context, catalog.Changeset) (string, error) {
			s, _ := e.recheck.Load().(string)
			return s, nil
		},
	}
}

// engine builds an engine over e's catalog and photos: a new one is what a
// restart builds, recovering what a stop left.
func (e *env) engine() *archiveops.Engine {
	e.t.Helper()
	rewrite := e.rewrite
	if rewrite == nil {
		rewrite = checks.RewriteFinding
	}
	log := slog.New(slog.DiscardHandler)
	if e.logs != nil {
		log = slog.New(slog.NewTextHandler(e.logs, nil))
	}
	ops, err := archiveops.New(archiveops.Config{DB: e.db, PhotosRoot: e.photos, Log: log,
		Held: func(rel string) bool {
			h := e.held.Load().(string)
			return h != "" && strings.HasPrefix(rel, h)
		},
		Scanning:  e.scanning.Load,
		Checking:  func() string { s, _ := e.checking.Load().(string); return s },
		Rewrite:   rewrite,
		Changed:   func() { e.changed.Add(1) },
		Exiftool:  e.exiftool,
		FreeSpace: e.free,
		Now:       func() time.Time { return e.now }}, append(checks.Actions(e.db, e.photos, e.pics), testRename, e.testGroups())...)
	if err != nil {
		e.t.Fatal(err)
	}
	return ops
}

func (e *env) abs(rel string) string { return filepath.Join(e.photos, filepath.FromSlash(rel)) }

func shaOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// write puts content at rel with a whole-second modified time.
func (e *env) write(rel, content string) {
	e.t.Helper()
	p := e.abs(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
	mt := time.Unix(e.now.Add(-time.Hour).Unix(), 0)
	if err := os.Chtimes(p, mt, mt); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) mtime(rel string) int64 {
	e.t.Helper()
	fi, err := os.Lstat(e.abs(rel))
	if err != nil {
		e.t.Fatal(err)
	}
	return fi.ModTime().UnixNano()
}

// archive writes content at rel and indexes it as an archived asset.
func (e *env) archive(rel, content string) string {
	e.t.Helper()
	e.write(rel, content)
	kind, ok := media.DefaultRules().KindOf(rel)
	if !ok {
		e.t.Fatalf("%s is not a media file", rel)
	}
	sha := shaOf([]byte(content))
	a := catalog.Asset{SHA256: sha, Size: int64(len(content)), Kind: kind, State: catalog.StateArchived, RelPath: rel,
		Mtime: e.mtime(rel), UpdatedAt: e.now}
	if err := e.db.IndexAsset(e.t.Context(), a, "", e.now); err != nil {
		e.t.Fatal(err)
	}
	return sha
}

// copyOf writes content at rel as an archive copy of sha.
func (e *env) copyOf(sha, rel, content string) {
	e.t.Helper()
	e.write(rel, content)
	if err := e.db.PutArchiveCopy(e.t.Context(), catalog.ArchiveCopy{RelPath: rel, SHA256: sha, Size: int64(len(content)),
		Mtime: e.mtime(rel), CheckedAt: e.now}); err != nil {
		e.t.Fatal(err)
	}
}

// findings stores check's findings and returns their ids by key.
func (e *env) findings(check string, in ...catalog.FindingInput) map[string]int64 {
	e.t.Helper()
	ctx := e.t.Context()
	if err := e.db.ReplaceFindings(ctx, check, in, e.now.Add(-time.Minute), e.now.Add(-time.Minute)); err != nil {
		e.t.Fatal(err)
	}
	out := map[string]int64{}
	for _, st := range []string{catalog.FindingOpen, catalog.FindingDismissed, catalog.FindingFixed} {
		ff, _, err := e.db.Findings(ctx, check, st, 1000)
		if err != nil {
			e.t.Fatal(err)
		}
		for _, f := range ff {
			out[f.Key] = f.ID
		}
	}
	return out
}

func (e *env) finding(check string, id int64) catalog.Finding {
	e.t.Helper()
	ff, err := e.db.FindingsByID(e.t.Context(), check, []int64{id})
	if err != nil {
		e.t.Fatal(err)
	}
	f, ok := ff[id]
	if !ok {
		e.t.Fatalf("finding %d of %s is gone", id, check)
	}
	return f
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// lakeFolder is the archive the tests rename: a session folder whose name
// is three days off, with a Capture One subfolder, a sidecar the index
// doesn't list, a duplicate copy, a quarantined file, and findings of
// other checks that name its files.
type lakeFolder struct {
	folderID int64 // its folder/date mismatch finding
	dupID    int64 // an exact-duplicates finding naming one of its files
	qID      int64 // the quarantine record of a file that was in it
	shas     []string
}

func (e *env) lake() lakeFolder {
	e.t.Helper()
	ctx := e.t.Context()
	var l lakeFolder
	for _, rel := range []string{lake + "/2015-06-18 10.00.00.jpg", lake + "/2015-06-18 10.05.00.jpg", lake + "/Capture/GOPR0001.MP4"} {
		l.shas = append(l.shas, e.archive(rel, "content of "+rel))
	}
	e.write(lake+"/notes.xmp", "a sidecar the index doesn't list")
	other := e.archive("Archive/2015-06-20 - Other/dup.jpg", "duplicated content")
	e.copyOf(other, lake+"/dup.jpg", "duplicated content")
	// A copy that was quarantined from this folder: its record must follow the rename.
	gone := e.archive("Archive/2015-06-20 - Other/gone.jpg", "quarantined content")
	e.copyOf(gone, lake+"/gone.jpg", "quarantined content")
	qrel := catalog.QuarantineRoot + "2026-12-15/2015-06-21 - Lake Chelan/gone.jpg"
	e.write(qrel, "quarantined content")
	if err := os.Remove(e.abs(lake + "/gone.jpg")); err != nil {
		e.t.Fatal(err)
	}
	if err := e.db.RecordQuarantine(ctx, catalog.QuarantineMove{File: catalog.QuarantineFile{CheckID: "duplicates", Day: "2026-12-15",
		SHA256: gone, RelPath: lake + "/gone.jpg", QPath: qrel, Size: 19, Mtime: e.mtime(qrel), At: e.now,
		KeptSHA256: gone, KeptRelPath: "Archive/2015-06-20 - Other/gone.jpg"}}); err != nil {
		e.t.Fatal(err)
	}
	qs, err := e.db.QuarantineFiles(ctx)
	if err != nil || len(qs) != 1 {
		e.t.Fatalf("quarantine: %v, %v", qs, err)
	}
	l.qID = qs[0].ID

	folder := checks.Finding{Key: lake, Folder: lake, Reason: "mismatch", Members: []checks.Member{}, FolderDate: "2015-06-21",
		Outside: 3, Total: 3, From: "2015-06-18", To: "2015-06-18", Suggest: "2015-06-18 - Lake Chelan",
		Samples: []checks.Member{{SHA256: l.shas[0], RelPath: lake + "/2015-06-18 10.00.00.jpg", Size: 1, Kind: media.KindImage}}}
	ids := e.findings(checks.CheckFolderDates, catalog.FindingInput{Key: lake, Folder: lake, Data: jsonOf(e.t, folder)})
	l.folderID = ids[lake]
	dup := checks.Finding{Key: other, Reason: "copies", Folder: "Archive/2015-06-20 - Other\n" + lake, Members: []checks.Member{
		{SHA256: other, RelPath: "Archive/2015-06-20 - Other/dup.jpg", Keep: true}, {SHA256: other, RelPath: lake + "/dup.jpg"}}}
	ids = e.findings(checks.CheckDuplicates, catalog.FindingInput{Key: other, Folder: dup.Folder, Data: jsonOf(e.t, dup)})
	l.dupID = ids[other]
	return l
}

func renameInput(date, title string) json.RawMessage {
	b, _ := json.Marshal(checks.RenameFolderInput{Date: date, Title: title})
	return b
}

// paths lists what the catalog has under dir (a folder), as rel paths below it.
func (e *env) paths(dir string) []string {
	e.t.Helper()
	ps, err := e.db.ArchivePathsUnder(e.t.Context(), dir)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, p := range ps {
		out = append(out, strings.TrimPrefix(p.RelPath, dir+"/"))
	}
	return out
}

var lakeFiles = []string{"2015-06-18 10.00.00.jpg", "2015-06-18 10.05.00.jpg", "Capture/GOPR0001.MP4", "dup.jpg"}

// at checks that the lake folder, on disk and in the catalog, is at dir and nowhere else.
func (e *env) at(dir, not string) {
	e.t.Helper()
	if got := e.paths(dir); !slices.Equal(got, lakeFiles) {
		e.t.Errorf("catalog under %s: %q, want %q", dir, got, lakeFiles)
	}
	if got := e.paths(not); len(got) != 0 {
		e.t.Errorf("catalog under %s: %q, want nothing", not, got)
	}
	for _, f := range append(slices.Clone(lakeFiles), "notes.xmp") {
		if _, err := os.Lstat(e.abs(dir + "/" + f)); err != nil {
			e.t.Errorf("disk: %v", err)
		}
	}
	if _, err := os.Lstat(e.abs(not)); !errors.Is(err, os.ErrNotExist) {
		e.t.Errorf("disk: %s is still there (%v)", not, err)
	}
}

// scanClean runs an archive index pass and checks it found nothing to
// read again, nothing moved and nothing missing.
func (e *env) scanClean() {
	e.t.Helper()
	idx, err := indexer.New(indexer.Config{DB: e.db, PhotosRoot: e.photos, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		e.t.Fatal(err)
	}
	defer idx.Close()
	r, err := idx.Rescan(e.t.Context(), indexer.TriggerManual, false)
	if err != nil {
		e.t.Fatal(err)
	}
	if r.Added+r.Moved+r.Changed+r.Missing+r.Copies+r.Reappeared != 0 || len(r.Errors) != 0 || r.Unchanged != r.Listed {
		e.t.Errorf("index pass after the change: %+v; want every file unchanged", r)
	}
	counts, err := e.db.ArchiveCounts(e.t.Context())
	if err != nil || counts.Missing != 0 {
		e.t.Errorf("missing files after the change: %d, %v", counts.Missing, err)
	}
}

func TestRenameFolderAndRevert(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()

	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	if cs.State != catalog.ChangePlanned || len(cs.Steps) != 1 || cs.Steps[0].From != lake || cs.Steps[0].To != renamed ||
		!cs.Steps[0].Dir || cs.Steps[0].Files != 4 {
		t.Fatalf("preview: %+v", cs)
	}
	if _, err := os.Lstat(e.abs(lake)); err != nil {
		t.Fatalf("a preview moved something: %v", err)
	}

	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Done != 1 || len(res.Skipped) != 0 || res.Changeset.State != catalog.ChangeApplied || res.Warning != "" {
		t.Fatalf("apply: %+v", res)
	}
	e.at(renamed, lake)
	// The finding is fixed and linked; the other check's finding follows the files.
	if f := e.finding(checks.CheckFolderDates, l.folderID); f.State != catalog.FindingFixed || f.Key != catalog.FixedKey(lake, cs.ID) {
		t.Errorf("folder finding: %s %q, want fixed and moved off its live key", f.State, f.Key)
	}
	dup := e.finding(checks.CheckDuplicates, l.dupID)
	if !strings.Contains(dup.Data, renamed+"/dup.jpg") || strings.Contains(dup.Data, lake+"/") || dup.Folder != "Archive/2015-06-20 - Other\n"+renamed {
		t.Errorf("duplicates finding not rewritten: folder %q data %s", dup.Folder, dup.Data)
	}
	qs, err := e.db.QuarantineFilesByID(ctx, []int64{l.qID})
	if err != nil || len(qs) != 1 || qs[0].RelPath != renamed+"/gone.jpg" {
		t.Errorf("quarantine record: %+v, %v; want it to follow the folder", qs, err)
	}
	changes, err := e.db.ChangesetsOfFindings(ctx, []int64{l.folderID})
	if err != nil || changes[l.folderID].ID != cs.ID {
		t.Errorf("finding -> changeset: %+v, %v", changes, err)
	}
	if e.changed.Load() != 1 {
		t.Errorf("Changed ran %d times, want 1", e.changed.Load())
	}
	// The undo log, outside the catalog.
	log := res.Changeset.Log
	tsvb, err := os.ReadFile(e.abs(log))
	if err != nil || !strings.Contains(string(tsvb), "done\trename folder\t"+lake+"\t"+renamed+"\t") {
		t.Errorf("undo log %s: %q, %v", log, tsvb, err)
	}
	e.scanClean()

	// Applying it again is refused.
	if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("apply twice: %v, want ErrRefused", err)
	}

	res, err = e.ops.Revert(ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Done != 1 || len(res.Skipped) != 0 || res.Changeset.State != catalog.ChangeReverted {
		t.Fatalf("revert: %+v", res)
	}
	e.at(lake, renamed)
	if f := e.finding(checks.CheckFolderDates, l.folderID); f.State != catalog.FindingOpen || f.Key != lake {
		t.Errorf("folder finding after revert: %s %q, want open under its key again", f.State, f.Key)
	}
	dup = e.finding(checks.CheckDuplicates, l.dupID)
	if !strings.Contains(dup.Data, lake+"/dup.jpg") || dup.Folder != "Archive/2015-06-20 - Other\n"+lake {
		t.Errorf("duplicates finding after revert: %q %s", dup.Folder, dup.Data)
	}
	if qs, err := e.db.QuarantineFilesByID(ctx, []int64{l.qID}); err != nil || qs[0].RelPath != lake+"/gone.jpg" {
		t.Errorf("quarantine record after revert: %+v, %v", qs, err)
	}
	if _, err := os.Lstat(e.abs(strings.TrimSuffix(log, ".tsv") + "-revert.tsv")); err != nil {
		t.Errorf("revert log: %v", err)
	}
	e.scanClean()
	if _, err := e.ops.Revert(ctx, cs.ID); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("revert twice: %v, want ErrRefused", err)
	}
}

// The undo script undoes a change without SD2NAS.
func TestUndoScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	script := e.abs(strings.TrimSuffix(res.Changeset.Log, ".tsv") + "-undo.sh")
	out, err := exec.Command(sh, script).CombinedOutput()
	if err != nil {
		t.Fatalf("undo script: %v\n%s", err, out)
	}
	if _, err := os.Lstat(e.abs(lake + "/Capture/GOPR0001.MP4")); err != nil {
		t.Errorf("after the undo script: %v\n%s", err, out)
	}
	// Run again: the old place is taken now, so it skips and says so.
	if out, err := exec.Command(sh, script).CombinedOutput(); err == nil || !strings.Contains(string(out), "skipped") {
		t.Errorf("a second run: %v\n%s", err, out)
	}
}

func TestTargetExistsIsRefused(t *testing.T) {
	for _, name := range []string{"2015-06-18 - Lake Chelan", "2015-06-18 - lake chelan"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			l := e.lake()
			if err := os.Mkdir(e.abs("Archive/"+name), 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := e.ops.Preview(t.Context(), checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
			if !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), "merge") {
				t.Fatalf("preview onto %s: %v, want a refusal that names the merge", name, err)
			}
			if got := e.paths(lake); !slices.Equal(got, lakeFiles) {
				t.Errorf("catalog: %q", got)
			}
			if entries, err := os.ReadDir(e.abs("Archive/" + name)); err != nil || len(entries) != 0 {
				t.Errorf("the existing folder: %d entries, %v", len(entries), err)
			}
			if f := e.finding(checks.CheckFolderDates, l.folderID); f.State != catalog.FindingOpen {
				t.Errorf("finding: %s", f.State)
			}
		})
	}
}

// A folder that appears at the target after the preview: the step is
// skipped and reported, and nothing changes.
func TestTargetAppearsAfterPreview(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(e.abs(renamed), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Done != 0 || len(res.Skipped) != 1 || res.Changeset.State != catalog.ChangeSkipped ||
		res.Changeset.Steps[0].State != catalog.StepSkipped || !strings.Contains(res.Skipped[0].Reason, "merge") {
		t.Fatalf("apply: %+v", res)
	}
	if got := e.paths(lake); !slices.Equal(got, lakeFiles) {
		t.Errorf("catalog: %q", got)
	}
	if entries, _ := os.ReadDir(e.abs(renamed)); len(entries) != 0 {
		t.Errorf("the empty folder at the target got %d entries", len(entries))
	}
	if f := e.finding(checks.CheckFolderDates, l.folderID); f.State != catalog.FindingOpen {
		t.Errorf("finding: %s, want open", f.State)
	}
}

// A file in the folder changed after the preview: skipped and reported.
func TestSourceChangedAfterPreview(t *testing.T) {
	for name, change := range map[string]func(e *env){
		"a file was edited":   func(e *env) { e.write(lake+"/2015-06-18 10.00.00.jpg", "edited, longer than it was") },
		"a file was indexed":  func(e *env) { e.archive(lake+"/2015-06-18 11.00.00.jpg", "a new photo") },
		"the folder is gone":  func(e *env) { must(e.t, os.Rename(e.abs(lake), e.abs("Archive/elsewhere"))) },
		"a file is not there": func(e *env) { must(e.t, os.Remove(e.abs(lake+"/dup.jpg"))) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			l := e.lake()
			cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
			if err != nil {
				t.Fatal(err)
			}
			change(e)
			res, err := e.ops.Apply(ctx, cs.ID)
			if err != nil {
				t.Fatal(err)
			}
			if res.Done != 0 || len(res.Skipped) != 1 || res.Changeset.State != catalog.ChangeSkipped {
				t.Fatalf("apply: %+v", res)
			}
			t.Log(res.Skipped[0].Reason)
			if _, err := os.Lstat(e.abs(renamed)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the target exists: %v", err)
			}
			if f := e.finding(checks.CheckFolderDates, l.folderID); f.State != catalog.FindingOpen {
				t.Errorf("finding: %s, want open", f.State)
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMasterSwitchOff(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	e.setSwitch("off")
	if acts, err := e.ops.Actions(ctx, checks.CheckFolderDates); err != nil || len(acts) != 0 {
		t.Errorf("actions with the switch off: %v, %v", acts, err)
	}
	if _, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan")); !errors.Is(err, archiveops.ErrDisabled) {
		t.Errorf("preview: %v", err)
	}
	if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrDisabled) {
		t.Errorf("apply: %v", err)
	}
	e.at(lake, renamed)
	e.setSwitch("on")
	if acts, err := e.ops.Actions(ctx, checks.CheckFolderDates); err != nil || len(acts) != 2 || acts[0].ID != checks.ActionRenameFolder ||
		acts[1].ID != checks.ActionShiftTimes {
		t.Errorf("actions with the switch on: %v, %v", acts, err)
	}
	if _, err := e.ops.Apply(ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	e.setSwitch("off")
	if _, err := e.ops.Revert(ctx, cs.ID); !errors.Is(err, archiveops.ErrDisabled) {
		t.Errorf("revert: %v", err)
	}
	e.at(renamed, lake)
}

func TestBusy(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	e.scanning.Store(true)
	if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrBusy) {
		t.Errorf("while a scan runs: %v, want ErrBusy", err)
	}
	e.scanning.Store(false)
	for state, says := range map[string]string{
		archiveops.CheckRunning: "A check is running.",
		archiveops.CheckQueued:  "A check is queued",
		archiveops.CheckPaused:  "A check is paused. Resume it or stop it",
		archiveops.CheckWaiting: "waiting for an import or promote",
	} {
		e.checking.Store(state)
		if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrBusy) || !strings.Contains(err.Error(), says) {
			t.Errorf("while a check is %s: %v, want ErrBusy saying %q", state, err, says)
		}
	}
	e.checking.Store("")
	e.held.Store(renamed)
	if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrBusy) {
		t.Errorf("while a promote writes into the target: %v, want ErrBusy", err)
	}
	e.held.Store("")
	if e.ops.Applying() {
		t.Error("still applying after a refusal")
	}
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 1 {
		t.Fatalf("apply once free: %+v, %v", res, err)
	}
}

func TestPreviewRefusesBadInput(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	for _, c := range []struct {
		date, title string
		want        error
	}{
		{"2015-06-31", "Lake Chelan", archiveops.ErrBadRequest},
		{"15-06-18", "Lake Chelan", archiveops.ErrBadRequest},
		{"2015-06-21", "Lake Chelan", archiveops.ErrBadRequest}, // unchanged
		{"2015-06-18", "Lake/Chelan", archiveops.ErrBadRequest},
		{"2015-06-18", "Lake Chelan.", archiveops.ErrBadRequest},
	} {
		if _, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput(c.date, c.title)); !errors.Is(err, c.want) {
			t.Errorf("%q %q: %v, want %v", c.date, c.title, err, c.want)
		}
	}
	if _, err := e.ops.Preview(ctx, "nope", l.folderID, renameInput("2015-06-18", "")); !errors.Is(err, archiveops.ErrNotFound) {
		t.Errorf("unknown action: %v", err)
	}
	if _, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.dupID, renameInput("2015-06-18", "")); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("another check's finding: %v", err)
	}
	// A title can change and be cleared; the separator stays.
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", ""))
	if err != nil || cs.Steps[0].To != "Archive/2015-06-18" {
		t.Errorf("no title: %+v, %v", cs, err)
	}
}

// A revert whose folder changed since is refused for that step, and stays
// available: it works once the folder is as it was.
func TestRevertRefusedWhenChanged(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.Apply(ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	must(t, os.Mkdir(e.abs(lake), 0o755)) // something took the old name
	res, err := e.ops.Revert(ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Done != 0 || len(res.Skipped) != 1 || res.Changeset.State != catalog.ChangeApplied || res.Changeset.Steps[0].Reason == "" {
		t.Fatalf("revert onto a taken name: %+v", res)
	}
	if f := e.finding(checks.CheckFolderDates, l.folderID); f.State != catalog.FindingFixed {
		t.Errorf("finding: %s, want still fixed", f.State)
	}
	must(t, os.Remove(e.abs(lake)))
	e.write(renamed+"/dup.jpg", "edited since the rename")
	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 0 || len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0].Reason, "archive scan") {
		t.Fatalf("revert of a changed folder: %+v, %v", res, err)
	}
	e.write(renamed+"/dup.jpg", "duplicated content")
	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 1 || res.Changeset.State != catalog.ChangeReverted {
		t.Fatalf("revert once it is as it was: %+v, %v", res, err)
	}
	e.at(lake, renamed)
}

// A stop at any journal point recovers, at the next start, to fully
// applied or fully reverted, with the disk and the catalog agreeing.
func TestCrashRecovery(t *testing.T) {
	for _, c := range []struct {
		point   string
		applied bool // where it ends: applied (renamed) or not
	}{
		{"pending", false}, // journalled, nothing moved: nothing was done
		{"moved", true},    // moved, not recorded: recorded at the start, and finished
		{"done", true},     // the last step recorded: finished
	} {
		t.Run("apply stopped at "+c.point, func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			l := e.lake()
			cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
			if err != nil {
				t.Fatal(err)
			}
			archiveops.SetCrash(e.ops, func(p string, _ catalog.ChangeStep) bool { return p == c.point })
			if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
				t.Fatalf("apply: %v, want the stop", err)
			}
			if got, _ := e.ops.Changeset(ctx, cs.ID); got.State != catalog.ChangeApplying {
				t.Fatalf("after the stop: %s, want applying", got.State)
			}
			e.engine() // the restart
			got, err := e.ops.Changeset(ctx, cs.ID)
			if err != nil {
				t.Fatal(err)
			}
			f := e.finding(checks.CheckFolderDates, l.folderID)
			if c.applied {
				if got.State != catalog.ChangeApplied || got.Steps[0].State != catalog.StepDone || f.State != catalog.FindingFixed || got.Log == "" {
					t.Fatalf("recovered: %+v, finding %s; want applied, fixed, logged", got, f.State)
				}
				e.at(renamed, lake)
			} else {
				if got.State != catalog.ChangeSkipped || got.Steps[0].State != catalog.StepPlanned || f.State != catalog.FindingOpen {
					t.Fatalf("recovered: %+v, finding %s; want nothing done", got, f.State)
				}
				e.at(lake, renamed)
			}
			e.scanClean()
		})
		t.Run("revert stopped at "+c.point, func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			l := e.lake()
			cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.ops.Apply(ctx, cs.ID); err != nil {
				t.Fatal(err)
			}
			archiveops.SetCrash(e.ops, func(p string, _ catalog.ChangeStep) bool { return p == c.point })
			if _, err := e.ops.Revert(ctx, cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
				t.Fatalf("revert: %v, want the stop", err)
			}
			e.engine()
			got, err := e.ops.Changeset(ctx, cs.ID)
			if err != nil {
				t.Fatal(err)
			}
			// A revert the owner asked for is carried through.
			if got.State != catalog.ChangeReverted || got.Steps[0].State != catalog.StepUndone {
				t.Fatalf("recovered: %+v; want reverted", got)
			}
			if f := e.finding(checks.CheckFolderDates, l.folderID); f.State != catalog.FindingOpen {
				t.Errorf("finding: %s, want open", f.State)
			}
			e.at(lake, renamed)
			e.scanClean()
		})
	}
}

// A changeset of several steps stopped between them is rolled back: the
// steps that ran are undone, so it never stays half applied.
func TestCrashBetweenStepsRollsBack(t *testing.T) {
	for _, point := range []string{"done", "moved"} {
		t.Run(point, func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			a := e.archive("Archive/X/IMG_0001.JPG", "one")
			b := e.archive("Archive/X/IMG_0002.JPG", "two")
			ids := e.findings("test", catalog.FindingInput{Key: "Archive/X", Folder: "Archive/X", Data: "{}"})
			in, _ := json.Marshal(map[string]any{"steps": [][2]string{
				{"Archive/X/IMG_0001.JPG", "Archive/X/2024-01-01 10.00.00.JPG"},
				{"Archive/X/IMG_0002.JPG", "Archive/X/2024-01-01 10.00.01.JPG"},
			}})
			cs, err := e.ops.Preview(ctx, "test_rename_files", ids["Archive/X"], in)
			if err != nil {
				t.Fatal(err)
			}
			if cs.Steps[0].SHA256 != a || cs.Steps[1].SHA256 != b {
				t.Fatalf("file steps expect their content hashes: %+v", cs.Steps)
			}
			archiveops.SetCrash(e.ops, func(p string, st catalog.ChangeStep) bool { return p == point && st.Seq == 1 })
			if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
				t.Fatalf("apply: %v", err)
			}
			e.engine()
			got, err := e.ops.Changeset(ctx, cs.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != catalog.ChangeReverted || got.Steps[0].State != catalog.StepUndone || got.Steps[1].State != catalog.StepPlanned {
				t.Fatalf("recovered: %+v; want the first step undone and the second never run", got)
			}
			for sha, rel := range map[string]string{a: "Archive/X/IMG_0001.JPG", b: "Archive/X/IMG_0002.JPG"} {
				as, err := e.db.AssetBySHA(ctx, sha)
				if err != nil || as.RelPath != rel {
					t.Errorf("catalog: %s at %s, %v; want %s", sha, as.RelPath, err, rel)
				}
				if _, err := os.Lstat(e.abs(rel)); err != nil {
					t.Errorf("disk: %v", err)
				}
			}
			if f := e.finding("test", ids["Archive/X"]); f.State != catalog.FindingOpen {
				t.Errorf("finding: %s", f.State)
			}
			e.scanClean()
		})
	}
}

// A file rename (the step phase 2 plans) moves the asset's path and keeps
// the rest of the catalog in step.
func TestRenameFiles(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	a := e.archive("Archive/X/IMG_0001.JPG", "one")
	e.archive("Archive/X/IMG_0002.JPG", "two")
	ids := e.findings("test", catalog.FindingInput{Key: "Archive/X", Folder: "Archive/X", Data: "{}"})
	in, _ := json.Marshal(map[string]any{"steps": [][2]string{{"Archive/X/IMG_0001.JPG", "Archive/X/IMG_0002.JPG"}}})
	if _, err := e.ops.Preview(ctx, "test_rename_files", ids["Archive/X"], in); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("onto another file: %v, want refused", err)
	}
	in, _ = json.Marshal(map[string]any{"steps": [][2]string{{"Archive/X/IMG_0001.JPG", "Archive/X/2024-01-01 10.00.00.JPG"}}})
	cs, err := e.ops.Preview(ctx, "test_rename_files", ids["Archive/X"], in)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 1 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	if as, err := e.db.AssetBySHA(ctx, a); err != nil || as.RelPath != "Archive/X/2024-01-01 10.00.00.JPG" {
		t.Errorf("catalog: %+v, %v", as, err)
	}
	e.scanClean()
	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 1 {
		t.Fatalf("revert: %+v, %v", res, err)
	}
	if as, err := e.db.AssetBySHA(ctx, a); err != nil || as.RelPath != "Archive/X/IMG_0001.JPG" {
		t.Errorf("catalog after revert: %+v, %v", as, err)
	}
	e.scanClean()
}

// A newer preview of the same finding replaces the older one; Discard drops a preview.
func TestPreviewsAreReplacedAndDiscarded(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	first, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-19", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.Changeset(ctx, first.ID); !errors.Is(err, archiveops.ErrNotFound) {
		t.Errorf("the first preview: %v, want gone", err)
	}
	if _, err := e.ops.Apply(ctx, first.ID); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("apply a replaced preview: %v", err)
	}
	if err := e.ops.Discard(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.Changeset(ctx, second.ID); !errors.Is(err, archiveops.ErrNotFound) {
		t.Errorf("a discarded preview: %v", err)
	}
	e.at(lake, renamed)
}

// A stop after a change is applied but before its undo log is written:
// the next start writes it (safety rule 7).
func TestCrashBeforeUndoLog(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	archiveops.SetCrash(e.ops, func(p string, _ catalog.ChangeStep) bool { return p == "finished" })
	if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
		t.Fatalf("apply: %v, want the stop", err)
	}
	if got, _ := e.ops.Changeset(ctx, cs.ID); got.State != catalog.ChangeApplied || got.Log != "" {
		t.Fatalf("after the stop: %s, log %q; want applied with no log", got.State, got.Log)
	}
	e.engine() // the restart
	got, err := e.ops.Changeset(ctx, cs.ID)
	if err != nil || got.Log == "" {
		t.Fatalf("after the restart: %+v, %v; want the log written", got, err)
	}
	for _, f := range []string{got.Log, strings.TrimSuffix(got.Log, ".tsv") + "-undo.sh"} {
		if _, err := os.Lstat(e.abs(f)); err != nil {
			t.Errorf("undo log: %v", err)
		}
	}
}

// An undo log never replaces another: a rebuilt catalog starts its ids at 1
// again, so the same name can come round on the same day.
func TestUndoLogNeverOverwrites(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	day := e.now.Format("2006-01-02")
	old := map[string]string{
		catalog.ChangesRoot + day + "-1.tsv":       "an earlier change's log",
		catalog.ChangesRoot + day + "-1-2-undo.sh": "an earlier change's script",
	}
	for rel, content := range old {
		e.write(rel, content)
	}
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil || cs.ID != 1 {
		t.Fatalf("preview: %+v, %v; want changeset 1", cs, err)
	}
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Warning != "" {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	if want := catalog.ChangesRoot + day + "-1-3.tsv"; res.Changeset.Log != want {
		t.Errorf("log at %q; want %q", res.Changeset.Log, want)
	}
	for rel, content := range old {
		if b, err := os.ReadFile(e.abs(rel)); err != nil || string(b) != content {
			t.Errorf("%s: %q, %v; want it left as it was", rel, b, err)
		}
	}
	if _, err := os.Lstat(e.abs(catalog.ChangesRoot + day + "-1-2.tsv")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a half-written pair was left at -1-2: %v", err)
	}
	b, err := os.ReadFile(e.abs(catalog.ChangesRoot + day + "-1-3-undo.sh"))
	if err != nil || !strings.Contains(string(b), "undo '"+renamed+"' '"+lake+"'") {
		t.Errorf("the new script: %q, %v", b, err)
	}
	if tsvb, _ := os.ReadFile(e.abs(res.Changeset.Log)); !strings.Contains(string(tsvb), day+"-1-3-undo.sh") {
		t.Errorf("the log names another script: %s", tsvb)
	}
	// Two partial reverts on one day each keep their own revert log.
	if _, err := e.ops.Revert(ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(e.abs(catalog.ChangesRoot + day + "-1-revert.tsv")); err != nil {
		t.Errorf("revert log: %v", err)
	}
}

// A failure part way (the catalog can't record a move, and the move back is
// blocked) is settled at once, as a restart would; a change that can't be
// settled is listed by Stuck, here and at the next start, and is left as it is.
func TestFailurePartWayIsSettledOrStuck(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	// The catalog write fails, and something takes the old name meanwhile,
	// so the folder can't go back.
	e.rewrite = func(f catalog.Finding, from, to string, dir bool) (catalog.Finding, bool, error) {
		if err := os.MkdirAll(e.abs(lake), 0o755); err != nil {
			t.Error(err)
		}
		return f, false, errors.New("disk full")
	}
	ops := e.engine()
	if _, err := ops.Apply(ctx, cs.ID); err == nil {
		t.Fatal("apply: no error")
	}
	if got := ops.Stuck(); !slices.Equal(got, []int64{cs.ID}) {
		t.Fatalf("stuck = %v; want [%d]", got, cs.ID)
	}
	got, _ := ops.Changeset(ctx, cs.ID)
	if got.State != catalog.ChangeApplying || got.Steps[0].State != catalog.StepPending {
		t.Fatalf("a stuck change: %s, step %s; want it left as it is", got.State, got.Steps[0].State)
	}
	if again := e.engine().Stuck(); !slices.Equal(again, []int64{cs.ID}) {
		t.Errorf("at the next start: stuck = %v", again)
	}
	// Sorted out by hand (the stray folder goes), the next start finishes it.
	must(t, os.Remove(e.abs(lake)))
	e.rewrite = nil
	if again := e.engine().Stuck(); len(again) != 0 {
		t.Fatalf("after sorting it out: stuck = %v", again)
	}
	if got, _ := ops.Changeset(ctx, cs.ID); got.State != catalog.ChangeApplied {
		t.Errorf("after the start: %s, want applied", got.State)
	}
	e.at(renamed, lake)
}

// Review MYPR-586 (second pass) #1: rename X to Y; a later run still flags
// Y and the owner dismisses that finding, meaning the name Y; then Revert.
// The revert moves the Y finding's key back to X, so it meets the original
// finding about X there: the original opens again with its id, and the
// finding about Y goes, dismissal and all.
func TestRevertReopensTheOriginalFinding(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.Apply(ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	later := checks.Finding{Key: renamed, Folder: renamed, Reason: "mismatch", Members: []checks.Member{}, FolderDate: "2015-06-18",
		Outside: 3, Total: 4, From: "2010-01-21", To: "2010-01-23", Suggest: "2010-01-21 - Lake Chelan",
		Samples: []checks.Member{{SHA256: l.shas[2], RelPath: renamed + "/Capture/GOPR0001.MP4", Size: 1, Kind: media.KindVideo}}}
	ids := e.findings(checks.CheckFolderDates, catalog.FindingInput{Key: renamed, Folder: renamed, Data: jsonOf(t, later)})
	if n, err := e.db.SetFindingState(ctx, checks.CheckFolderDates, []int64{ids[renamed]}, []string{catalog.FindingOpen}, catalog.FindingDismissed, e.now); err != nil || n != 1 {
		t.Fatalf("dismiss: %d, %v", n, err)
	}
	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 1 {
		t.Fatalf("revert: %+v, %v", res, err)
	}
	counts, err := e.db.FindingCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := counts[checks.CheckFolderDates]; c.Open != 1 || c.Dismissed != 0 || c.Fixed != 0 {
		t.Fatalf("folder/date findings after revert: %+v; want just one, open", c)
	}
	f := e.finding(checks.CheckFolderDates, l.folderID)
	if f.State != catalog.FindingOpen || f.Key != lake || !strings.Contains(f.Data, `"suggest":"2015-06-18 - Lake Chelan"`) {
		t.Errorf("after revert: %s %q %s; want the original finding open under its key", f.State, f.Key, f.Data)
	}
	if ff, _ := e.db.FindingsByID(ctx, checks.CheckFolderDates, []int64{ids[renamed]}); len(ff) != 0 {
		t.Errorf("the finding about the new name is still there: %+v", ff)
	}
}

// pairs sets up two pairs in Archive/X, a finding for them, and previews
// renaming them as two groups.
func (e *env) pairs() (catalog.Changeset, int64) {
	e.t.Helper()
	for _, f := range []string{"A.ARW", "A.JPG", "B.ARW", "B.JPG"} {
		e.archive("Archive/X/"+f, "content of "+f)
	}
	ids := e.findings("test", catalog.FindingInput{Key: "Archive/X", Folder: "Archive/X", Data: "{}"})
	in, _ := json.Marshal(map[string]any{"steps": []groupStep{
		{"Archive/X/A.ARW", "Archive/X/2024-01-01 10.00.00.ARW", 1}, {"Archive/X/A.JPG", "Archive/X/2024-01-01 10.00.00.JPG", 1},
		{"Archive/X/B.ARW", "Archive/X/2024-01-01 11.00.00.ARW", 2}, {"Archive/X/B.JPG", "Archive/X/2024-01-01 11.00.00.JPG", 2}}})
	cs, err := e.ops.Preview(e.t.Context(), "test_groups", ids["Archive/X"], in)
	if err != nil {
		e.t.Fatal(err)
	}
	return cs, ids["Archive/X"]
}

// there lists which of names are in Archive/X on disk.
func (e *env) there(names ...string) []string {
	var out []string
	for _, n := range names {
		if _, err := os.Lstat(e.abs("Archive/X/" + n)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// MYPR-587: a pair is renamed together or not at all. A JPG that changed
// after the preview holds its RAW back; the other pair goes ahead.
func TestGroupIsSkippedTogether(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	cs, _ := e.pairs()
	e.write("Archive/X/A.JPG", "edited since")
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 2 || len(res.Skipped) != 2 {
		t.Fatalf("apply: %+v, %v; want pair B done and pair A skipped", res, err)
	}
	if !strings.Contains(res.Skipped[0].Reason, "It goes with X/A.JPG") || !strings.HasPrefix(res.Skipped[1].Reason, "X/A.JPG ") {
		t.Errorf("reasons: %+v", res.Skipped)
	}
	if got := e.there("A.ARW", "A.JPG", "2024-01-01 11.00.00.ARW", "2024-01-01 11.00.00.JPG"); len(got) != 4 {
		t.Errorf("on disk: %q", got)
	}
}

// A step that fails to move after its partner moved (something appeared in
// its way between the checks and the move) puts the partner back.
func TestGroupPartnerPutBackWhenAMoveFails(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	cs, _ := e.pairs()
	archiveops.SetCrash(e.ops, func(p string, st catalog.ChangeStep) bool {
		if p == "pending" && st.Seq == 2 {
			e.write("Archive/X/2024-01-01 10.00.00.JPG", "in the way")
		}
		return false
	})
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 2 {
		t.Fatalf("apply: %+v, %v; want only pair B done", res, err)
	}
	if got := e.there("A.ARW", "A.JPG", "2024-01-01 10.00.00.ARW"); !slices.Equal(got, []string{"A.ARW", "A.JPG"}) {
		t.Errorf("pair A on disk: %q; want both under their old names", got)
	}
	if a, err := e.db.ArchivePathAt(ctx, "Archive/X/A.ARW"); err != nil || a.RelPath != "Archive/X/A.ARW" {
		t.Errorf("catalog: %+v, %v", a, err)
	}
	if !slices.ContainsFunc(res.Skipped, func(s archiveops.Skip) bool {
		return s.From == "Archive/X/A.ARW" && strings.Contains(s.Reason, "put back")
	}) {
		t.Errorf("skipped: %+v", res.Skipped)
	}
	if err := os.Remove(e.abs("Archive/X/2024-01-01 10.00.00.JPG")); err != nil {
		t.Fatal(err)
	}
	e.scanClean()
}

// Revert brings a pair back together or leaves both: a RAW changed since
// keeps its JPG where the change put it.
func TestGroupRevertsTogether(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	cs, _ := e.pairs()
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	e.write("Archive/X/2024-01-01 10.00.00.ARW", "edited since")
	res, err := e.ops.Revert(ctx, cs.ID)
	if err != nil || res.Done != 2 || len(res.Skipped) != 2 {
		t.Fatalf("revert: %+v, %v; want pair B back, pair A left", res, err)
	}
	if got := e.there("2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG", "B.ARW", "B.JPG"); len(got) != 4 {
		t.Errorf("on disk: %q", got)
	}
	if got, _ := e.ops.Changeset(ctx, cs.ID); got.State != catalog.ChangeApplied {
		t.Errorf("change: %s; want still applied (pair A)", got.State)
	}
}

// An action's own switch hides it and refuses its previews and applies;
// its recheck can refuse a planned change just before it runs.
func TestActionSwitchAndRecheck(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	cs, fid := e.pairs()
	e.groupOff.Store(true)
	if acts, err := e.ops.Actions(ctx, "test"); err != nil || slices.ContainsFunc(acts, func(a archiveops.ActionInfo) bool { return a.ID == "test_groups" }) {
		t.Errorf("actions while off: %+v, %v", acts, err)
	}
	if _, err := e.ops.Preview(ctx, "test_groups", fid, json.RawMessage(`{"steps":[]}`)); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("preview while off: %v", err)
	}
	if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrRefused) {
		t.Errorf("apply while off: %v", err)
	}
	e.groupOff.Store(false)
	e.recheck.Store("Capture One traces appeared in this folder.")
	if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), "Capture One") {
		t.Errorf("apply with a recheck reason: %v", err)
	}
	if got := e.there("A.ARW", "A.JPG", "B.ARW", "B.JPG"); len(got) != 4 {
		t.Errorf("a refused change moved files: %q", got)
	}
	e.recheck.Store("")
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 4 {
		t.Errorf("apply: %+v, %v", res, err)
	}
}

// A plan whose groups are split up is refused.
func TestGroupsMustFollowEachOther(t *testing.T) {
	e := newEnv(t)
	for _, f := range []string{"A.ARW", "A.JPG", "B.ARW"} {
		e.archive("Archive/X/"+f, "content of "+f)
	}
	ids := e.findings("test", catalog.FindingInput{Key: "Archive/X", Folder: "Archive/X", Data: "{}"})
	in, _ := json.Marshal(map[string]any{"steps": []groupStep{
		{"Archive/X/A.ARW", "Archive/X/a1.ARW", 1}, {"Archive/X/B.ARW", "Archive/X/b1.ARW", 2}, {"Archive/X/A.JPG", "Archive/X/a1.JPG", 1}}})
	if _, err := e.ops.Preview(t.Context(), "test_groups", ids["Archive/X"], in); err == nil {
		t.Error("a split group was planned")
	}
}

// Review, Could fix 3: a step that fails to go back after its partner went
// back (something appeared in its way after the checks) moves the partner
// forward again, so the pair stays together where the change put it; a
// later Revert, with the way clear, brings both back.
func TestGroupRevertMovesPartnerForwardAgain(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	cs, _ := e.pairs()
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	archiveops.SetCrash(e.ops, func(p string, st catalog.ChangeStep) bool {
		if p == "pending" && st.Seq == 1 && len(e.there("A.ARW")) == 0 {
			e.write("Archive/X/A.ARW", "in the way")
		}
		return false
	})
	res, err := e.ops.Revert(ctx, cs.ID)
	if err != nil || res.Done != 2 {
		t.Fatalf("revert: %+v, %v; want only pair B back", res, err)
	}
	if got := e.there("2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG", "A.JPG"); !slices.Equal(got, []string{"2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG"}) {
		t.Errorf("pair A on disk: %q; want both where the change put them", got)
	}
	if !slices.ContainsFunc(res.Skipped, func(s archiveops.Skip) bool {
		return s.To == "Archive/X/A.JPG" && strings.Contains(s.Reason, "moved forward again")
	}) {
		t.Errorf("skipped: %+v", res.Skipped)
	}
	got, _ := e.ops.Changeset(ctx, cs.ID)
	if got.State != catalog.ChangeApplied || got.Steps[0].State != catalog.StepDone || got.Steps[1].State != catalog.StepDone {
		t.Fatalf("change: %s %+v", got.State, got.Steps)
	}
	if a, err := e.db.ArchivePathAt(ctx, "Archive/X/2024-01-01 10.00.00.JPG"); err != nil || a.RelPath == "" {
		t.Errorf("catalog: %+v, %v", a, err)
	}
	archiveops.SetCrash(e.ops, nil)
	if err := os.Remove(e.abs("Archive/X/A.ARW")); err != nil {
		t.Fatal(err)
	}
	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 2 {
		t.Fatalf("second revert: %+v, %v", res, err)
	}
	if got := e.there("A.ARW", "A.JPG", "B.ARW", "B.JPG"); len(got) != 4 {
		t.Errorf("after the second revert: %q", got)
	}
	e.scanClean()
}

// Review, Could fix 4: the undo script moves a pair back together or not
// at all: with one old name taken, both halves stay; the other pair goes back.
func TestUndoScriptMovesPairsTogether(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	e := newEnv(t)
	ctx := t.Context()
	cs, _ := e.pairs()
	res, err := e.ops.Apply(ctx, cs.ID)
	if err != nil || res.Done != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	script := e.abs(strings.TrimSuffix(res.Changeset.Log, ".tsv") + "-undo.sh")
	b, err := os.ReadFile(script)
	if err != nil || strings.Count(string(b), "\nundo_group '") != 2 {
		t.Fatalf("script: %v\n%s", err, b)
	}
	e.write("Archive/X/A.JPG", "in the way")
	out, err := exec.Command(sh, script).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "skipped with the rest of its group: Archive/X/A.JPG is taken") {
		t.Errorf("undo script: %v\n%s", err, out)
	}
	if got := e.there("2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG", "A.ARW", "B.ARW", "B.JPG"); !slices.Equal(got,
		[]string{"2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG", "B.ARW", "B.JPG"}) {
		t.Errorf("on disk: %q; want pair A left together, pair B back\n%s", got, out)
	}
}

// Review, Could fix 1 (second pass): a stop while a step follows its
// partner forward again (keepGroup's redo) is journalled as redoing; the
// next start settles it to undone, and the revert's recovery moves it
// forward again, so the pair is together where the change put it. With the
// way clear, Revert brings both back.
func TestCrashDuringRedoRejoinsTheGroup(t *testing.T) {
	for _, point := range []string{"pending", "moved"} {
		t.Run(point, func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			cs, _ := e.pairs()
			if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 4 {
				t.Fatalf("apply: %+v, %v", res, err)
			}
			passes := 0
			archiveops.SetCrash(e.ops, func(p string, st catalog.ChangeStep) bool {
				if p == "pending" && st.Seq == 1 && len(e.there("A.ARW")) == 0 {
					e.write("Archive/X/A.ARW", "in the way")
				}
				if st.Seq == 2 && p == "pending" {
					passes++
				}
				// The second pass of seq 2 is the redo.
				return st.Seq == 2 && passes == 2 && p == point
			})
			if _, err := e.ops.Revert(ctx, cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
				t.Fatalf("revert: %v, want the stop", err)
			}
			if got, _ := e.ops.Changeset(ctx, cs.ID); got.Steps[1].State != catalog.StepRedoing {
				t.Fatalf("after the stop: %+v; want seq 2 journalled as redoing", got.Steps)
			}
			ops := e.engine() // the restart
			got, err := ops.Changeset(ctx, cs.ID)
			if err != nil || got.State != catalog.ChangeApplied || got.Steps[0].State != catalog.StepDone || got.Steps[1].State != catalog.StepDone {
				t.Fatalf("after the restart: %+v, %v; want applied with pair A done", got, err)
			}
			if there := e.there("2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG", "A.JPG"); !slices.Equal(there,
				[]string{"2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG"}) {
				t.Fatalf("pair A on disk: %q; want together where the change put it", there)
			}
			if len(ops.Stuck()) != 0 {
				t.Errorf("stuck: %v", ops.Stuck())
			}
			if err := os.Remove(e.abs("Archive/X/A.ARW")); err != nil {
				t.Fatal(err)
			}
			if res, err := ops.Revert(ctx, cs.ID); err != nil || res.Done != 2 {
				t.Fatalf("revert with the way clear: %+v, %v", res, err)
			}
			if there := e.there("A.ARW", "A.JPG", "B.ARW", "B.JPG"); len(there) != 4 {
				t.Errorf("after the revert: %q", there)
			}
			e.scanClean()
		})
	}
}

// Review (third pass), Could fix 1: in the last group of a change, a step
// moves, its partner is skipped (something appeared in its way), and a
// stop comes while applyGroup puts the first one back. The next start
// moves it back, so the pair is applied whole or not at all; the other
// pair stays applied.
func TestCrashWhileApplyPutsAPartnerBack(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	cs, _ := e.pairs()
	passes := 0
	archiveops.SetCrash(e.ops, func(p string, st catalog.ChangeStep) bool {
		if p == "pending" && st.Seq == 4 {
			e.write("Archive/X/2024-01-01 11.00.00.JPG", "in the way")
		}
		if p == "pending" && st.Seq == 3 {
			passes++
		}
		return p == "pending" && st.Seq == 3 && passes == 2 // the put-back
	})
	if _, err := e.ops.Apply(ctx, cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
		t.Fatalf("apply: %v, want the stop", err)
	}
	ops := e.engine() // the restart
	got, err := ops.Changeset(ctx, cs.ID)
	if err != nil || got.State != catalog.ChangeApplied {
		t.Fatalf("after the restart: %+v, %v", got, err)
	}
	if s := got.Steps; s[0].State != catalog.StepDone || s[1].State != catalog.StepDone || s[2].State != catalog.StepUndone || s[3].State != catalog.StepSkipped {
		t.Fatalf("steps: %+v; want pair A done, pair B back (undone and skipped)", s)
	}
	if there := e.there("B.ARW", "B.JPG", "2024-01-01 11.00.00.ARW", "2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG"); !slices.Equal(there,
		[]string{"B.ARW", "B.JPG", "2024-01-01 10.00.00.ARW", "2024-01-01 10.00.00.JPG"}) {
		t.Fatalf("on disk: %q; want pair B under its old names", there)
	}
	if len(ops.Stuck()) != 0 {
		t.Errorf("stuck: %v", ops.Stuck())
	}
	if err := os.Remove(e.abs("Archive/X/2024-01-01 11.00.00.JPG")); err != nil {
		t.Fatal(err)
	}
	e.scanClean()
	if res, err := ops.Revert(ctx, cs.ID); err != nil || res.Done != 2 {
		t.Fatalf("revert: %+v, %v", res, err)
	}
	if there := e.there("A.ARW", "A.JPG", "B.ARW", "B.JPG"); len(there) != 4 {
		t.Errorf("after the revert: %q", there)
	}
}
