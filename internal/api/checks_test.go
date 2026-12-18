package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
	"github.com/aspiziri/SD2NAS/internal/indexer"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
	"github.com/aspiziri/SD2NAS/internal/staging"
)

func TestChecksArchiveDirMatches(t *testing.T) {
	if checks.ArchiveDir != indexer.ArchiveDir {
		t.Errorf("checks.ArchiveDir %q, indexer.ArchiveDir %q", checks.ArchiveDir, indexer.ArchiveDir)
	}
}

func checksStatus(t *testing.T, f fullServer) checks.Status {
	t.Helper()
	rec := send(t, f.s, http.MethodGet, "/api/checks", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("checks: %d %s", rec.Code, rec.Body)
	}
	var st checks.Status
	decodeInto(t, rec, &st)
	return st
}

func runCheck(t *testing.T, f fullServer, id string) {
	t.Helper()
	rec := send(t, f.s, http.MethodPost, "/api/checks/"+id+"/run", "")
	if rec.Code != http.StatusAccepted || strings.TrimSpace(rec.Body.String()) != `{"queued":true}` {
		t.Fatalf("run %s: %d %s", id, rec.Code, rec.Body)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := f.chk.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestChecksEndToEnd(t *testing.T) {
	f := newFullServer(t)
	pic, err := mediatest.JPEG(mediatest.ExifSpec{Make: "NIKON", Model: "D750", DateTimeOriginal: "2019:08:10 12:00:00"})
	if err != nil {
		t.Fatal(err)
	}
	putArchive(t, f, "2019-08-10 - Lake/DSC_0412.JPG", string(pic))
	putArchive(t, f, "2019-08 - misc/DSC_0412.JPG", string(pic))
	if _, err := f.idx.Rescan(t.Context(), indexer.TriggerManual, false); err != nil {
		t.Fatal(err)
	}

	st := checksStatus(t, f)
	for _, c := range st.Checks {
		if c.Last != nil || c.Nightly {
			t.Fatalf("status = %+v; want nothing run and nightly off", st)
		}
	}
	runCheck(t, f, checks.CheckDuplicates)
	rec := send(t, f.s, http.MethodGet, "/api/checks/duplicates/findings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("findings: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Version  uint64           `json:"version"`
		Check    checks.Summary   `json:"check"`
		Findings []checks.Finding `json:"findings"`
		Total    int              `json:"total"`
	}
	decodeInto(t, rec, &list)
	if list.Total != 1 || list.Check.Open != 1 || len(list.Findings[0].Members) != 2 {
		t.Fatalf("findings = %+v", list)
	}
	fd := list.Findings[0]
	remove := fd.Members[1].RelPath
	if fd.Members[1].Keep {
		remove = fd.Members[0].RelPath
	}

	// Quarantine one copy.
	body := fmt.Sprintf(`{"items":[{"id":%d,"remove":[%q]}]}`, fd.ID, remove)
	rec = send(t, f.s, http.MethodPost, "/api/checks/duplicates/quarantine", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("quarantine: %d %s", rec.Code, rec.Body)
	}
	var res checks.MoveResult
	decodeInto(t, rec, &res)
	if res.Done != 1 || len(res.Left) != 0 {
		t.Fatalf("quarantine = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(f.photos, filepath.FromSlash(remove))); !os.IsNotExist(err) {
		t.Fatalf("the copy is still in the archive: %v", err)
	}
	rec = send(t, f.s, http.MethodGet, "/api/quarantine", "")
	var q checks.QuarantineList
	decodeInto(t, rec, &q)
	if q.Files != 1 || len(q.Batches) != 1 || q.Batches[0].CheckID != checks.CheckDuplicates {
		t.Fatalf("quarantine list = %+v", q)
	}
	id := q.Batches[0].Files[0].ID

	// The next archive pass doesn't treat the moved copy as missing: the asset is still archived.
	if r, err := f.idx.Rescan(t.Context(), indexer.TriggerManual, false); err != nil || r.Missing != 0 {
		t.Fatalf("rescan after quarantine = %+v, %v", r, err)
	}

	// Purge preview, then restore instead.
	rec = send(t, f.s, http.MethodPost, "/api/quarantine/purge/preview", fmt.Sprintf(`{"ids":[%d]}`, id))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"purgeable":1`) {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	rec = send(t, f.s, http.MethodPost, "/api/quarantine/restore", fmt.Sprintf(`{"ids":[%d]}`, id))
	decodeInto(t, rec, &res)
	if rec.Code != http.StatusOK || res.Done != 1 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(f.photos, filepath.FromSlash(remove))); err != nil {
		t.Fatalf("the copy isn't back: %v", err)
	}

	// Dismiss and undismiss after a fresh run.
	runCheck(t, f, checks.CheckDuplicates)
	rec = send(t, f.s, http.MethodGet, "/api/checks/duplicates/findings?state=open", "")
	decodeInto(t, rec, &list)
	rec = send(t, f.s, http.MethodPost, "/api/checks/duplicates/dismiss", fmt.Sprintf(`{"ids":[%d]}`, list.Findings[0].ID))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"changed":1}` {
		t.Fatalf("dismiss: %d %s", rec.Code, rec.Body)
	}
	rec = send(t, f.s, http.MethodGet, "/api/checks/duplicates/findings?state=dismissed", "")
	decodeInto(t, rec, &list)
	if list.Total != 1 || list.Check.Dismissed != 1 {
		t.Fatalf("dismissed = %+v", list)
	}

	// Settings.
	rec = send(t, f.s, http.MethodPut, "/api/checks/broken", `{"nightly":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"nightly":true`) {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}
}

func TestChecksAPIErrors(t *testing.T) {
	f := newFullServer(t)
	for _, c := range []struct {
		method, path, body string
		code               int
		msg                string
	}{
		{http.MethodPost, "/api/checks/nope/run", "", http.StatusNotFound, "There is no such check."},
		{http.MethodGet, "/api/checks/nope/findings", "", http.StatusNotFound, "There is no such check."},
		{http.MethodGet, "/api/checks/broken/findings?state=resolved", "", http.StatusBadRequest, "State must be open, dismissed or fixed."},
		{http.MethodPost, "/api/checks/pause", "", http.StatusConflict, "No check is running."},
		{http.MethodDelete, "/api/checks/broken/run", "", http.StatusConflict, "That check isn't queued or running."},
		{http.MethodPost, "/api/checks/broken/dismiss", `{"ids":[]}`, http.StatusBadRequest, "Pick between 1 and 50000 findings."},
		{http.MethodPost, "/api/checks/broken/dismiss", `{"ids":[1],"x":1}`, http.StatusBadRequest, "The request has a field this server does not know."},
		{http.MethodPost, "/api/checks/duplicates/quarantine", `{"items":[]}`, http.StatusBadRequest, "Pick between 1 and 50000 findings."},
		{http.MethodPut, "/api/checks/broken", `{"options":{"x":true}}`, http.StatusBadRequest, "This check has no setting x."},
		{http.MethodPost, "/api/quarantine/restore", `{"ids":[]}`, http.StatusBadRequest, "Pick between 1 and 50000 files."},
	} {
		rec := send(t, f.s, c.method, c.path, c.body)
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s %s: %d %s; want %d %q", c.method, c.path, rec.Code, rec.Body, c.code, c.msg)
		}
	}
	// Changing requests need the guard header.
	req := httptest.NewRequest(http.MethodPost, "/api/checks/broken/run", nil)
	rec := httptest.NewRecorder()
	f.s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("without X-SD2NAS: %d", rec.Code)
	}
}

func TestThumbOfQuarantinedFile(t *testing.T) {
	f := newFullServer(t)
	pic, err := mediatest.JPEG(mediatest.ExifSpec{})
	if err != nil {
		t.Fatal(err)
	}
	putArchive(t, f, "a/x.jpg", string(pic))
	if _, err := f.idx.Rescan(t.Context(), indexer.TriggerManual, false); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(pic)
	sha := hex.EncodeToString(h[:])
	qrel := catalog.QuarantineRoot + "2026-12-08/a/x.jpg"
	q := filepath.Join(f.photos, filepath.FromSlash(qrel))
	if err := os.MkdirAll(filepath.Dir(q), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(f.photos, "Archive", "a", "x.jpg"), q); err != nil {
		t.Fatal(err)
	}
	err = f.db.RecordQuarantine(t.Context(), catalog.QuarantineMove{Cull: true, File: catalog.QuarantineFile{
		CheckID: "broken", Day: "2026-12-08", SHA256: sha, RelPath: "Archive/a/x.jpg", QPath: qrel, Size: int64(len(pic)), At: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	rec := send(t, f.s, http.MethodGet, "/api/thumbs/"+sha, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumb of a quarantined file: %d %s", rec.Code, rec.Body)
	}
}

// A quarantine holds the lock of every folder above the file, so a promote
// into a target three levels down (Archive/{year}/{month}/{name}) is refused
// while the move runs (review #1).
func TestQuarantineLocksNestedPromoteTargets(t *testing.T) {
	f := newFullServer(t)
	pic, err := mediatest.JPEG(mediatest.ExifSpec{DateTimeOriginal: "2019:08:10 12:00:00"})
	if err != nil {
		t.Fatal(err)
	}
	putArchive(t, f, "2019/08/2019-08-10 - Lake/IMG_1.JPG", string(pic))
	putArchive(t, f, "2019/08/2019-08 - misc/IMG_1.JPG", string(pic))
	if _, err := f.idx.Rescan(t.Context(), indexer.TriggerManual, false); err != nil {
		t.Fatal(err)
	}
	var promoteErr error
	tried := false
	chk, err := checks.New(checks.Config{DB: f.db, PhotosRoot: f.photos, Held: f.locks.NameHeld,
		Lock: func(names []string) (func(), error) {
			release, err := f.locks.TryLockSet(staging.HolderChecks, staging.LockSet{Names: names})
			if err == nil && !tried {
				tried = true // what a promote does, while the move holds its locks
				r, perr := f.locks.TryLockSet(staging.HolderPromote, staging.LockSet{Names: []string{"Archive/2019/08/2019-08-10 - Lake"}})
				if perr == nil {
					r()
				}
				promoteErr = perr
			}
			return release, err
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(chk.Close)
	if ok, err := chk.Run(checks.CheckDuplicates); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := chk.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	ff, _, err := chk.Findings(t.Context(), checks.CheckDuplicates, "open")
	if err != nil || len(ff) != 1 {
		t.Fatalf("findings = %+v, %v", ff, err)
	}
	remove := ff[0].Members[1].RelPath
	res, err := chk.Quarantine(t.Context(), checks.CheckDuplicates, []checks.Item{{ID: ff[0].ID, Remove: []string{remove}}})
	if err != nil || res.Done != 1 {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	var busy *staging.BusyError
	if !errors.As(promoteErr, &busy) || busy.Holder != staging.HolderChecks {
		t.Fatalf("a promote into Archive/2019/08/2019-08-10 - Lake during the move: %v; want refused (held by checks)", promoteErr)
	}
}

// A findings read whose request was given up on (the review page cancels a
// load when it starts a newer one, as it does twice after a change) isn't
// logged as an error (MYPR-611: "findings bad_dates: context canceled" at
// ERROR after every Set date). Any other failure still is, and so is a
// cancel the request didn't make (the handlers that change things run on a
// context the request can't cancel).
func TestChecksCanceledReadIsNotAnError(t *testing.T) {
	db, err := catalog.Open(filepath.Join(t.TempDir(), "sd2nas.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, canceled := db.Findings(ctx, checks.CheckBadDates, catalog.FindingOpen, 10)
	if !errors.Is(canceled, context.Canceled) {
		t.Fatalf("a canceled read: %v; want context.Canceled", canceled)
	}
	gone := httptest.NewRequest(http.MethodGet, "/api/checks/bad_dates/findings", nil).WithContext(ctx)
	live := httptest.NewRequest(http.MethodGet, "/api/checks/bad_dates/findings", nil)
	for name, c := range map[string]struct {
		req   *http.Request
		err   error
		code  int
		level string // the log line's level; "" = no line at INFO and above
	}{
		"request canceled":         {gone, canceled, http.StatusServiceUnavailable, ""},
		"canceled, request isn't":  {live, canceled, http.StatusInternalServerError, "level=ERROR"},
		"failed":                   {live, errors.New("findings bad_dates: disk I/O error"), http.StatusInternalServerError, "level=ERROR"},
		"failed, request canceled": {gone, errors.New("findings bad_dates: disk I/O error"), http.StatusInternalServerError, "level=ERROR"},
	} {
		var logs bytes.Buffer
		h := &checksHandlers{log: slog.New(slog.NewTextHandler(&logs, nil))}
		rec := httptest.NewRecorder()
		h.fail(rec, c.req, "list a check's findings", c.err)
		if rec.Code != c.code {
			t.Errorf("%s: %d; want %d", name, rec.Code, c.code)
		}
		if got := logs.String(); c.level == "" && got != "" || !strings.Contains(got, c.level) {
			t.Errorf("%s: logged %q; want %q", name, got, c.level)
		}
	}
}
