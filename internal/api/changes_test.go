package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	if !page.Changes || len(page.Actions) != 1 || page.Actions[0].ID != checks.ActionRenameFolder {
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
	if st := checksStatus(t, f); st.Checks[len(st.Checks)-1].Fixed != 1 || st.Checks[len(st.Checks)-1].Open != 0 {
		t.Errorf("summary after apply: %+v", st.Checks[len(st.Checks)-1])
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
