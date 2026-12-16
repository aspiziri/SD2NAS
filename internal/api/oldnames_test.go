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
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

// Old file names over HTTP (MYPR-587): the dry run with the Rename buttons
// off, then the buttons on, Rename files, an index pass that re-reads
// nothing, Revert, and Never.
func TestOldFileNamesOverHTTP(t *testing.T) {
	f := newFullServer(t)
	for i := range 3 {
		pic, err := mediatest.JPEG(mediatest.ExifSpec{Make: "Apple", Model: "iPhone 15", DateTimeOriginal: fmt.Sprintf("2024:11:14 1%d:00:00", i)})
		if err != nil {
			t.Fatal(err)
		}
		putArchive(t, f, fmt.Sprintf("2024-11-14 - Trip/IMG_%04d.JPG", i), string(pic)+fmt.Sprint(i))
	}
	if r := rescan(t, f); r.Added != 3 {
		t.Fatalf("index: %+v", r)
	}
	runCheck(t, f, checks.CheckOldNames)
	if rec := send(t, f.s, http.MethodPut, "/api/settings", `{"archive_changes":"on"}`); rec.Code != http.StatusOK {
		t.Fatalf("switch on: %d %s", rec.Code, rec.Body)
	}
	page := findingsOf(t, f, checks.CheckOldNames, "open")
	if len(page.Findings) != 1 || page.Findings[0].Names == nil || page.Findings[0].Names.IPhone != 3 {
		t.Fatalf("findings: %+v", page.Findings)
	}
	if len(page.Actions) != 0 {
		t.Errorf("actions with the Rename buttons off: %+v", page.Actions)
	}
	fd := page.Findings[0]

	// The dry run.
	rec := send(t, f.s, http.MethodGet, "/api/checks/old_names/report", "")
	var rep struct{ Report string }
	decodeInto(t, rec, &rep)
	if rec.Code != http.StatusOK || !strings.Contains(rep.Report, "iphone_img (iPhone, e.g. IMG_1234)") || !strings.Contains(rep.Report, "2024-11-14 - Trip") {
		t.Errorf("report: %d %s", rec.Code, rep.Report)
	}
	rec = send(t, f.s, http.MethodGet, "/api/checks/old_names/report?download=1", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") || !strings.HasPrefix(rec.Body.String(), "SD2NAS · Old file names") {
		t.Errorf("download: %d %v", rec.Code, rec.Header())
	}

	if rec := send(t, f.s, http.MethodPut, "/api/checks/old_names", `{"options":{"rename":true}}`); rec.Code != http.StatusOK {
		t.Fatalf("buttons on: %d %s", rec.Code, rec.Body)
	}
	page = findingsOf(t, f, checks.CheckOldNames, "open")
	if len(page.Actions) != 2 || page.Actions[0].ID != checks.ActionRenameFiles || page.Actions[1].ID != checks.ActionRenameAnyway {
		t.Fatalf("actions: %+v", page.Actions)
	}
	rec = send(t, f.s, http.MethodPost, "/api/changes/preview", fmt.Sprintf(`{"action":"rename_files","finding_id":%d}`, fd.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	var cs catalog.Changeset
	decodeInto(t, rec, &cs)
	if len(cs.Steps) != 3 || cs.Steps[0].To != "Archive/2024-11-14 - Trip/2024-11-14 10.00.00.JPG" {
		t.Fatalf("preview: %+v", cs.Steps)
	}
	rec = send(t, f.s, http.MethodPost, fmt.Sprintf("/api/changes/%d/apply", cs.ID), "")
	var res archiveops.Result
	decodeInto(t, rec, &res)
	if rec.Code != http.StatusOK || res.Done != 3 {
		t.Fatalf("apply: %d %+v", rec.Code, res)
	}
	if _, err := os.Stat(filepath.Join(f.photos, "Archive", "2024-11-14 - Trip", "2024-11-14 12.00.00.JPG")); err != nil {
		t.Fatal(err)
	}
	if r := rescan(t, f); r.Added+r.Moved+r.Missing+r.Changed != 0 || r.Unchanged != 3 {
		t.Errorf("index pass after the rename: %+v", r)
	}
	if fixed := findingsOf(t, f, checks.CheckOldNames, "fixed"); len(fixed.Findings) != 1 || fixed.Findings[0].Change == nil {
		t.Errorf("Fixed tab: %+v", fixed.Findings)
	}
	rec = send(t, f.s, http.MethodPost, fmt.Sprintf("/api/changes/%d/revert", cs.ID), "")
	decodeInto(t, rec, &res)
	if rec.Code != http.StatusOK || res.Done != 3 {
		t.Fatalf("revert: %d %+v", rec.Code, res)
	}
	if r := rescan(t, f); r.Added+r.Moved+r.Missing+r.Changed != 0 || r.Unchanged != 3 {
		t.Errorf("index pass after the revert: %+v", r)
	}

	// Never: the finding is dismissed, and a preview is refused once it is opened again.
	if rec := send(t, f.s, http.MethodPost, "/api/checks/old_names/never", fmt.Sprintf(`{"id":%d,"never":true}`, fd.ID)); rec.Code != http.StatusNoContent {
		t.Fatalf("never: %d %s", rec.Code, rec.Body)
	}
	d := findingsOf(t, f, checks.CheckOldNames, "dismissed")
	if len(d.Findings) != 1 || !d.Findings[0].Names.Never {
		t.Fatalf("dismissed: %+v", d.Findings)
	}
	if rec := send(t, f.s, http.MethodPost, "/api/checks/old_names/never", `{"id":0}`); rec.Code != http.StatusBadRequest {
		t.Errorf("no finding: %d", rec.Code)
	}
	if rec := send(t, f.s, http.MethodPost, "/api/checks/old_names/never", fmt.Sprintf(`{"id":%d,"never":false}`, fd.ID)); rec.Code != http.StatusNoContent {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body)
	}
	if o := findingsOf(t, f, checks.CheckOldNames, "open"); len(o.Findings) != 1 || o.Findings[0].Names.Never {
		t.Errorf("open again: %+v", o.Findings)
	}
}
