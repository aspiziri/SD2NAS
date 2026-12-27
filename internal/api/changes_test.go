package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
	"github.com/aspiziri/SD2NAS/internal/indexer"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

type findingsPage struct {
	Check    checks.Summary          `json:"check"`
	Findings []checks.Finding        `json:"findings"`
	Actions  []archiveops.ActionInfo `json:"actions"`
	Changes  bool                    `json:"changes"`
}

func findingsOf(t *testing.T, f fullServer, id, state string) findingsPage {
	t.Helper()
	rec := send(t, f.s, http.MethodGet, "/api/checks/"+id+"/findings?state="+state, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("findings: %d %s", rec.Code, rec.Body)
	}
	var p findingsPage
	decodeInto(t, rec, &p)
	return p
}

func rescan(t *testing.T, f fullServer) indexer.ScanResult {
	t.Helper()
	r, err := f.idx.Rescan(t.Context(), indexer.TriggerManual, false)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Rename folder over HTTP: hidden and refused (403) with the master switch
// off; with it on, preview, apply, the Fixed tab and Revert.
func TestRenameFolderOverHTTP(t *testing.T) {
	f := newFullServer(t)
	for i := range 5 {
		pic, err := mediatest.JPEG(mediatest.ExifSpec{Make: "Apple", Model: "iPhone 6", DateTimeOriginal: fmt.Sprintf("2015:06:18 1%d:00:00", i)})
		if err != nil {
			t.Fatal(err)
		}
		putArchive(t, f, fmt.Sprintf("2015-06-21 - Lake Chelan/IMG_%04d.JPG", i), string(pic)+fmt.Sprint(i))
	}
	if r := rescan(t, f); r.Added != 5 {
		t.Fatalf("index: %+v", r)
	}
	runCheck(t, f, checks.CheckFolderDates)
	page := findingsOf(t, f, checks.CheckFolderDates, "open")
	if len(page.Findings) != 1 || len(page.Actions) != 0 || page.Changes {
		t.Fatalf("with the switch off: %+v", page)
	}
	fd := page.Findings[0]
	if len(fd.Cameras) != 1 || fd.Cameras[0].Camera != "Apple iPhone 6" || fd.Cameras[0].Files != 5 {
		t.Errorf("cameras: %+v", fd.Cameras)
	}
	body := fmt.Sprintf(`{"action":"rename_folder","finding_id":%d,"input":{"date":"2015-06-18","title":"Lake Chelan"}}`, fd.ID)
	rec := send(t, f.s, http.MethodPost, "/api/changes/preview", body)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Let SD2NAS change the archive") {
		t.Fatalf("preview with the switch off: %d %s", rec.Code, rec.Body)
	}
	for _, p := range []string{"/api/changes/1/apply", "/api/changes/1/revert"} {
		if rec := send(t, f.s, http.MethodPost, p, ""); rec.Code != http.StatusForbidden {
			t.Errorf("%s with the switch off: %d %s", p, rec.Code, rec.Body)
		}
	}

	if rec := send(t, f.s, http.MethodPut, "/api/settings", `{"archive_changes":"on"}`); rec.Code != http.StatusOK {
		t.Fatalf("switch on: %d %s", rec.Code, rec.Body)
	}
	page = findingsOf(t, f, checks.CheckFolderDates, "open")
	if !page.Changes || len(page.Actions) != 2 || page.Actions[0].ID != checks.ActionRenameFolder || page.Actions[1].ID != checks.ActionShiftTimes {
		t.Fatalf("with the switch on: actions %+v", page.Actions)
	}
	if p := findingsOf(t, f, checks.CheckDuplicates, "open"); len(p.Actions) != 0 {
		t.Errorf("another check's actions: %+v", p.Actions)
	}
	rec = send(t, f.s, http.MethodPost, "/api/changes/preview", fmt.Sprintf(`{"action":"rename_folder","finding_id":%d,"input":{"date":"2015-06-31","title":"x"}}`, fd.ID))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Use a date such as") {
		t.Errorf("a bad date: %d %s", rec.Code, rec.Body)
	}
	if err := os.Mkdir(filepath.Join(f.photos, "Archive", "2015-06-19 - Lake Chelan"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec = send(t, f.s, http.MethodPost, "/api/changes/preview", fmt.Sprintf(`{"action":"rename_folder","finding_id":%d,"input":{"date":"2015-06-19","title":"Lake Chelan"}}`, fd.ID))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "merge") {
		t.Errorf("onto an existing folder: %d %s", rec.Code, rec.Body)
	}

	rec = send(t, f.s, http.MethodPost, "/api/changes/preview", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	var cs catalog.Changeset
	decodeInto(t, rec, &cs)
	if cs.State != catalog.ChangePlanned || cs.Steps[0].To != "Archive/2015-06-18 - Lake Chelan" {
		t.Fatalf("preview: %+v", cs)
	}
	rec = send(t, f.s, http.MethodPost, fmt.Sprintf("/api/changes/%d/apply", cs.ID), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", rec.Code, rec.Body)
	}
	var res archiveops.Result
	decodeInto(t, rec, &res)
	if res.Done != 1 || res.Changeset.State != catalog.ChangeApplied {
		t.Fatalf("apply: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(f.photos, "Archive", "2015-06-18 - Lake Chelan", "IMG_0000.JPG")); err != nil {
		t.Fatal(err)
	}
	st := checksStatus(t, f)
	sum := st.Checks[slices.IndexFunc(st.Checks, func(c checks.Summary) bool { return c.ID == checks.CheckFolderDates })]
	if sum.Fixed != 1 || sum.Open != 0 {
		t.Errorf("summary after apply: %+v", sum)
	}
	fixed := findingsOf(t, f, checks.CheckFolderDates, "fixed")
	if len(fixed.Findings) != 1 || fixed.Findings[0].Change == nil || fixed.Findings[0].Change.ID != cs.ID {
		t.Fatalf("Fixed tab: %+v", fixed.Findings)
	}
	if r := rescan(t, f); r.Added+r.Moved+r.Missing+r.Changed != 0 || r.Unchanged != 5 {
		t.Errorf("index after the rename: %+v", r)
	}
	runCheck(t, f, checks.CheckFolderDates)
	if p := findingsOf(t, f, checks.CheckFolderDates, "open"); len(p.Findings) != 0 || p.Check.Fixed != 1 {
		t.Errorf("the check after the rename: %+v", p)
	}

	rec = send(t, f.s, http.MethodPost, fmt.Sprintf("/api/changes/%d/revert", cs.ID), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("revert: %d %s", rec.Code, rec.Body)
	}
	if p := findingsOf(t, f, checks.CheckFolderDates, "open"); len(p.Findings) != 1 || p.Check.Fixed != 0 {
		t.Errorf("after revert: %+v", p)
	}
	if rec := send(t, f.s, http.MethodPost, fmt.Sprintf("/api/changes/%d/revert", cs.ID), ""); rec.Code != http.StatusConflict {
		t.Errorf("revert twice: %d %s", rec.Code, rec.Body)
	}
	if rec := send(t, f.s, http.MethodPost, "/api/changes/999/apply", ""); rec.Code != http.StatusConflict {
		t.Errorf("an unknown preview: %d %s", rec.Code, rec.Body)
	}
	if rec := send(t, f.s, http.MethodGet, "/api/changes/999", ""); rec.Code != http.StatusNotFound {
		t.Errorf("GET an unknown change: %d %s", rec.Code, rec.Body)
	}
}

// A change that gets stuck while SD2NAS runs shows on /healthz at once,
// not only after a restart.
func TestHealthzListsStuckChangesLive(t *testing.T) {
	photos := t.TempDir()
	db, err := catalog.Open(filepath.Join(t.TempDir(), "sd2nas.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := t.Context()
	const folder = "Archive/2015-06-21 - Lake"
	pic, err := mediatest.JPEG(mediatest.ExifSpec{Make: "Apple", Model: "iPhone 6", DateTimeOriginal: "2015:06:18 10:00:00"})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(photos, filepath.FromSlash(folder), "a.jpg")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, pic, 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pic)
	if err := db.IndexAsset(ctx, catalog.Asset{SHA256: hex.EncodeToString(sum[:]), Size: fi.Size(), Kind: "image", State: catalog.StateArchived,
		RelPath: folder + "/a.jpg", Mtime: fi.ModTime().UnixNano(), UpdatedAt: time.Now()}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceFindings(ctx, checks.CheckFolderDates, []catalog.FindingInput{{Key: folder, Folder: folder,
		Data: `{"key":"` + folder + `","folder":"` + folder + `","folder_date":"2015-06-21"}`}}, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	// Another check's finding names the folder, so the move rewrites it.
	if err := db.ReplaceFindings(ctx, checks.CheckDuplicates, []catalog.FindingInput{{Key: "dup", Folder: folder,
		Data: `{"key":"dup","folder":"` + folder + `","members":[{"rel_path":"` + folder + `/a.jpg"}]}`}}, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(ctx, catalog.KeyArchiveChanges, "on"); err != nil {
		t.Fatal(err)
	}
	// The catalog write fails and something takes the old name, so the folder can't go back.
	ops, err := archiveops.New(archiveops.Config{DB: db, PhotosRoot: photos, Log: slog.New(slog.DiscardHandler),
		Rewrite: func(f catalog.Finding, from, to string, dir bool) (catalog.Finding, bool, error) {
			if err := os.MkdirAll(filepath.Join(photos, filepath.FromSlash(folder)), 0o755); err != nil {
				t.Error(err)
			}
			return f, false, errors.New("disk full")
		}}, checks.Actions(db, photos, nil)...)
	if err != nil {
		t.Fatal(err)
	}
	s := New("test", nil)
	var logs bytes.Buffer
	s.SetLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	s.MountChanges(ops)
	health := func() (int, string) {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return rec.Code, rec.Body.String()
	}
	if code, body := health(); code != http.StatusOK {
		t.Fatalf("before: %d %s", code, body)
	}
	ff, _, err := db.Findings(ctx, checks.CheckFolderDates, catalog.FindingOpen, 1)
	if err != nil || len(ff) != 1 {
		t.Fatal(ff, err)
	}
	rec := send(t, s, http.MethodPost, "/api/changes/preview",
		fmt.Sprintf(`{"action":"rename_folder","finding_id":%d,"input":{"date":"2015-06-18","title":"Lake"}}`, ff[0].ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	var cs catalog.Changeset
	decodeInto(t, rec, &cs)
	if rec := send(t, s, http.MethodPost, fmt.Sprintf("/api/changes/%d/apply", cs.ID), ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("apply: %d %s; want the failure", rec.Code, rec.Body)
	}
	code, body := health()
	whatToDo := " was interrupted. Check that the archive's share is mounted, then restart SD2NAS to finish it. If this message stays, see the log."
	if code != http.StatusServiceUnavailable || !strings.Contains(body, fmt.Sprintf("archive changes: change %d%s", cs.ID, whatToDo)) {
		t.Errorf("after the change got stuck: %d %s", code, body)
	}
	// The Revert dialog says the same (it shows the answer's error).
	if rec := send(t, s, http.MethodPost, fmt.Sprintf("/api/changes/%d/revert", cs.ID), ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), fmt.Sprintf(`"Change %d%s"`, cs.ID, whatToDo)) {
		t.Errorf("revert: %d %s; want what to do", rec.Code, rec.Body)
	}
	// MYPR-588: every apply request and every answer that isn't a success
	// is in the log, a refusal included.
	if rec := send(t, s, http.MethodPost, fmt.Sprintf("/api/changes/%d/apply", cs.ID), ""); rec.Code != http.StatusConflict {
		t.Fatalf("a second apply: %d %s; want it refused", rec.Code, rec.Body)
	}
	for _, want := range []string{
		fmt.Sprintf(`msg="archive change: apply requested" changeset=%d`, cs.ID),
		`msg="archive change: apply a change failed"`,
		`msg="archive change: apply a change refused" reason=`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log has no %s\n%s", want, logs.String())
		}
	}
}
