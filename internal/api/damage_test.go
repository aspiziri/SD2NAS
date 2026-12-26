package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/checks"
	"github.com/aspiziri/SD2NAS/internal/indexer"
)

type importView struct {
	ID           int64    `json:"id"`
	SafeToFormat bool     `json:"safe_to_format"`
	Damaged      []string `json:"damaged"`
	Missing      int      `json:"damaged_missing"`
	Gone         int      `json:"gone"`
	Level        string   `json:"level"`
	Message      string   `json:"message"`
}

func importOf(t *testing.T, f fullServer, id int64) importView {
	t.Helper()
	rec := send(t, f.s, http.MethodGet, fmt.Sprintf("/api/ingests/%d", id), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("import %d: %d %s", id, rec.Code, rec.Body)
	}
	var v importView
	decodeInto(t, rec, &v)
	return v
}

// damageFile changes one byte of the file at p, keeping its size and time.
func damageFile(t *testing.T, p string) (good []byte) {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	good, err = os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte{}, good...)
	bad[len(bad)/2] ^= 1
	writeAt(t, p, bad, st)
	return good
}

func writeAt(t *testing.T, p string, b []byte, st os.FileInfo) {
	t.Helper()
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
}

// The gap: a card whose only archive copy went bad was still "Card safe to
// format", and importing it again said "already known" and "safe" too.
func TestDamagedArchiveFileBlocksSafeToFormat(t *testing.T) {
	f := newFullServer(t)
	rec := post(t, f.s, "?wait=1", cardBody(f.card))
	var in importView
	decodeInto(t, rec, &in)
	if rec.Code != http.StatusOK || !in.SafeToFormat {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	for _, a := range listing(t, f).Folders {
		if rec := send(t, f.s, http.MethodPost, "/api/staging/promote", fmt.Sprintf(`{"ids":[%d],"pattern":""}`, a.ID)); rec.Code >= 300 {
			t.Fatalf("promote: %d %s", rec.Code, rec.Body)
		}
	}
	waitPromoted(t, f)
	if _, err := f.idx.Rescan(t.Context(), indexer.TriggerManual, false); err != nil {
		t.Fatal(err)
	}
	runCheck(t, f, checks.CheckSilentDamage)
	if v := importOf(t, f, in.ID); !v.SafeToFormat || v.Damaged != nil {
		t.Fatalf("healthy archive: %+v", v)
	}

	all, err := f.db.ArchiveFiles(t.Context())
	if err != nil || len(all) == 0 {
		t.Fatalf("archive files: %+v, %v", all, err)
	}
	rel := all[0].RelPath
	p := filepath.Join(f.photos, filepath.FromSlash(rel))
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	damageFile(t, p)
	runCheck(t, f, checks.CheckSilentDamage)

	blocked := func(when string, v importView) {
		t.Helper()
		if v.SafeToFormat || len(v.Damaged) != 1 || v.Damaged[0] != rel || v.Level != "warning" ||
			!strings.Contains(v.Message, "Do not format the card.") || !strings.Contains(v.Message, rel) || strings.Contains(v.Message, "Card safe to format") {
			t.Errorf("%s: %+v; want blocked by %s", when, v, rel)
		}
	}
	blocked("the import from before the damage", importOf(t, f, in.ID))
	rec = send(t, f.s, http.MethodGet, "/api/ingests", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"damaged":["`+rel+`"]`) || strings.Contains(rec.Body.String(), `"safe_to_format":true`) {
		t.Errorf("import list: %d %s", rec.Code, rec.Body)
	}
	rec = post(t, f.s, "?wait=1", cardBody(f.card))
	var again importView
	decodeInto(t, rec, &again)
	blocked("the same card imported again", again)
	rec = post(t, f.s, "?wait=1&format=text", cardBody(f.card))
	if s := rec.Body.String(); !strings.HasPrefix(s, "warning\n") || !strings.Contains(s, "Do not format the card.") || !strings.Contains(s, rel) {
		t.Errorf("text for Unraid: %q", s)
	}

	// The API the review page reads.
	rec = send(t, f.s, http.MethodGet, "/api/checks/silent_damage/findings", "")
	var list struct {
		Check    checks.Summary   `json:"check"`
		Findings []checks.Finding `json:"findings"`
		Total    int              `json:"total"`
	}
	decodeInto(t, rec, &list)
	if list.Total != 1 || list.Check.Coverage == nil || list.Check.Coverage.Files != len(all) || list.Check.Coverage.Checked != len(all) {
		t.Fatalf("findings: %+v", list)
	}
	for _, want := range []string{`"coverage":{`, `"state":"damaged"`, `"found_at":`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("findings have no %s: %s", want, rec.Body)
		}
	}

	// Dismissing hides the finding, not the block.
	rec = send(t, f.s, http.MethodPost, "/api/checks/silent_damage/dismiss", fmt.Sprintf(`{"ids":[%d]}`, list.Findings[0].ID))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"changed":1}` {
		t.Fatalf("dismiss: %d %s", rec.Code, rec.Body)
	}
	blocked("dismissed", importOf(t, f, in.ID))

	t.Run("accept", func(t *testing.T) {
		// What the page tells the owner to do: a new modified time, then a rescan.
		now := st.ModTime().Add(60e9)
		if err := os.Chtimes(p, now, now); err != nil {
			t.Fatal(err)
		}
		if _, err := f.idx.Rescan(t.Context(), indexer.TriggerManual, false); err != nil {
			t.Fatal(err)
		}
		if v := importOf(t, f, in.ID); !v.SafeToFormat || v.Damaged != nil {
			t.Errorf("accepted: %+v; want safe again", v)
		}
		runCheck(t, f, checks.CheckSilentDamage)
		if c := silentSummary(t, f); c.Open != 0 || c.Dismissed != 0 {
			t.Errorf("accepted: %+v; want no findings", c)
		}
	})
	t.Run("restore", func(t *testing.T) {
		q := filepath.Join(f.photos, filepath.FromSlash(all[len(all)-1].RelPath))
		if q == p {
			t.Skip("one archive file")
		}
		st, err := os.Stat(q)
		if err != nil {
			t.Fatal(err)
		}
		good := damageFile(t, q)
		for range all { // each run reads one of so few files, the longest unread first
			runCheck(t, f, checks.CheckSilentDamage)
		}
		if v := importOf(t, f, in.ID); v.SafeToFormat {
			t.Fatalf("damaged again: %+v", v)
		}
		writeAt(t, q, good, st)
		runCheck(t, f, checks.CheckSilentDamage)
		if v := importOf(t, f, in.ID); !v.SafeToFormat || v.Damaged != nil {
			t.Errorf("restored: %+v; want safe again", v)
		}
		if c := silentSummary(t, f); c.Open != 0 {
			t.Errorf("restored: %+v; want no findings", c)
		}
	})
}

// promotedImport imports the card, promotes everything and scans the archive.
func promotedImport(t *testing.T, f fullServer) importView {
	t.Helper()
	rec := post(t, f.s, "?wait=1", cardBody(f.card))
	var in importView
	decodeInto(t, rec, &in)
	if rec.Code != http.StatusOK || !in.SafeToFormat {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	promoteAll(t, f)
	return in
}

func promoteAll(t *testing.T, f fullServer) {
	t.Helper()
	for _, a := range listing(t, f).Folders {
		if rec := send(t, f.s, http.MethodPost, "/api/staging/promote", fmt.Sprintf(`{"ids":[%d],"pattern":""}`, a.ID)); rec.Code >= 300 {
			t.Fatalf("promote: %d %s", rec.Code, rec.Body)
		}
	}
	waitPromoted(t, f)
	rescanNow(t, f)
}

func rescanNow(t *testing.T, f fullServer) {
	t.Helper()
	if _, err := f.idx.Rescan(t.Context(), indexer.TriggerManual, false); err != nil {
		t.Fatal(err)
	}
}

// aJPEG is an archived photo of the card.
func aJPEG(t *testing.T, f fullServer) (rel, p, sha string) {
	t.Helper()
	all, err := f.db.ArchiveFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range all {
		if strings.HasSuffix(strings.ToLower(a.RelPath), ".jpg") {
			return a.RelPath, filepath.Join(f.photos, filepath.FromSlash(a.RelPath)), a.SHA256
		}
	}
	t.Fatalf("no JPG in %+v", all)
	return
}

// The gap: quarantining a damaged photo from Broken files marked the good
// original as dealt with, so its card went back to safe, and importing it
// again said "already known".
func TestQuarantiningADamagedFileKeepsTheCardBlocked(t *testing.T) {
	for _, known := range []bool{true, false} {
		f := newFullServer(t)
		in := promotedImport(t, f)
		rel, p, _ := aJPEG(t, f)
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		clear(b[len(b)/2:])
		writeAt(t, p, b, st)
		if known {
			for range 90 {
				runCheck(t, f, checks.CheckSilentDamage)
				if silentSummary(t, f).Open > 0 {
					break
				}
			}
		}
		runCheck(t, f, checks.CheckBroken)
		rec := send(t, f.s, http.MethodGet, "/api/checks/broken/findings", "")
		var list struct {
			Findings []checks.Finding `json:"findings"`
		}
		decodeInto(t, rec, &list)
		var id int64
		for _, x := range list.Findings {
			if x.Members[0].RelPath == rel {
				id = x.ID
			}
		}
		if id == 0 {
			t.Fatalf("broken files don't list %s: %s", rel, rec.Body)
		}
		rec = send(t, f.s, http.MethodPost, "/api/checks/broken/quarantine", fmt.Sprintf(`{"items":[{"id":%d,"remove":[%q]}]}`, id, rel))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"done":0`) || !strings.Contains(rec.Body.String(), "See Silent damage.") {
			t.Fatalf("known %v: quarantine: %d %s", known, rec.Code, rec.Body)
		}
		if n := silentSummary(t, f).Open; n != 1 {
			t.Errorf("known %v: silent damage lists %d files; want the refused one", known, n)
		}
		if v := importOf(t, f, in.ID); v.SafeToFormat || len(v.Damaged) != 1 || v.Damaged[0] != rel {
			t.Errorf("known %v: the import: %+v; want it blocked", known, v)
		}
		rec = post(t, f.s, "?wait=1", cardBody(f.card))
		var again importView
		decodeInto(t, rec, &again)
		if again.SafeToFormat || strings.Contains(again.Message, "Card safe to format") {
			t.Errorf("known %v: imported again: %+v", known, again)
		}
	}
}

// The gap: deleting the damaged file by hand lifted the block. What does
// lift it is the original back in the archive, or the owner ignoring the
// missing file, which is theirs to undo.
func TestDeletedDamagedFileKeepsTheCardBlocked(t *testing.T) {
	f := newFullServer(t)
	in := promotedImport(t, f)
	rel, p, sha := aJPEG(t, f)
	damageFile(t, p)
	for range 90 {
		runCheck(t, f, checks.CheckSilentDamage)
		if silentSummary(t, f).Open > 0 {
			break
		}
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	rescanNow(t, f)
	blocked := func(when string) {
		t.Helper()
		if v := importOf(t, f, in.ID); v.SafeToFormat || len(v.Damaged) != 1 || v.Damaged[0] != rel || v.Missing != 1 ||
			!strings.Contains(v.Message, rel+" was damaged and is now missing from the archive") {
			t.Errorf("%s: %+v; want it blocked by the missing file", when, v)
		}
		runCheck(t, f, checks.CheckSilentDamage)
		if n := silentSummary(t, f).Open; n != 1 {
			t.Errorf("%s: silent damage lists %d files, want 1", when, n)
		}
	}
	safe := func(when string) {
		t.Helper()
		if v := importOf(t, f, in.ID); !v.SafeToFormat || v.Damaged != nil {
			t.Errorf("%s: %+v; want it safe", when, v)
		}
		runCheck(t, f, checks.CheckSilentDamage)
		if n := silentSummary(t, f).Open; n != 0 {
			t.Errorf("%s: silent damage lists %d files, want 0", when, n)
		}
	}
	blocked("deleted")
	if rec := send(t, f.s, http.MethodPost, "/api/archive/missing/ignore", fmt.Sprintf(`{"sha256":%q}`, sha)); rec.Code >= 300 {
		t.Fatalf("ignore: %d %s", rec.Code, rec.Body)
	}
	safe("the missing file ignored")
	if rec := send(t, f.s, http.MethodPost, "/api/archive/missing/unignore", fmt.Sprintf(`{"sha256":%q}`, sha)); rec.Code >= 300 {
		t.Fatalf("unignore: %d %s", rec.Code, rec.Body)
	}
	blocked("the ignore undone")

	// The card brings the good file back.
	var again importView
	decodeInto(t, post(t, f.s, "?wait=1", cardBody(f.card)), &again)
	if again.SafeToFormat {
		t.Fatalf("imported again: %+v", again)
	}
	if rec := send(t, f.s, http.MethodPost, fmt.Sprintf("/api/ingest/%d/reimport-missing", again.ID), ""); rec.Code >= 300 {
		t.Fatalf("re-import missing: %d %s", rec.Code, rec.Body)
	}
	pollUntil(t, "the good file to be staged", func() bool { return len(listing(t, f).Folders) > 0 && !f.mgrBusy() })
	promoteAll(t, f)
	safe("restored from the card")
}

// The gap: with the damaged file deleted, a quarantined copy that was
// restored lifted the block without being read, damaged or not.
func TestRestoreInPlaceOfAMissingDamagedFile(t *testing.T) {
	for _, bad := range []bool{false, true} {
		t.Run(fmt.Sprintf("damaged %v", bad), func(t *testing.T) {
			f := newFullServer(t)
			in := promotedImport(t, f)
			rel, p, _ := aJPEG(t, f)
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			putArchive(t, f, "copies/copy.JPG", string(b))
			rescanNow(t, f)
			runCheck(t, f, checks.CheckDuplicates)
			var list struct {
				Findings []checks.Finding `json:"findings"`
			}
			decodeInto(t, send(t, f.s, http.MethodGet, "/api/checks/duplicates/findings", ""), &list)
			if len(list.Findings) != 1 {
				t.Fatalf("duplicates: %+v", list.Findings)
			}
			body := fmt.Sprintf(`{"items":[{"id":%d,"remove":["Archive/copies/copy.JPG"]}]}`, list.Findings[0].ID)
			if rec := send(t, f.s, http.MethodPost, "/api/checks/duplicates/quarantine", body); !strings.Contains(rec.Body.String(), `"done":1`) {
				t.Fatalf("quarantine: %d %s", rec.Code, rec.Body)
			}
			var q checks.QuarantineList
			decodeInto(t, send(t, f.s, http.MethodGet, "/api/quarantine", ""), &q)
			file := q.Batches[0].Files[0]

			damageFile(t, p)
			for range 90 {
				runCheck(t, f, checks.CheckSilentDamage)
				if silentSummary(t, f).Open > 0 {
					break
				}
			}
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			rescanNow(t, f)
			if v := importOf(t, f, in.ID); v.SafeToFormat || len(v.Damaged) != 1 || v.Damaged[0] != rel {
				t.Fatalf("before the restore: %+v; want it blocked", v)
			}
			if bad { // since its last read, so nobody knows
				damageFile(t, filepath.Join(f.photos, filepath.FromSlash(file.QPath)))
			}
			if rec := send(t, f.s, http.MethodPost, "/api/quarantine/restore", fmt.Sprintf(`{"ids":[%d]}`, file.ID)); !strings.Contains(rec.Body.String(), `"done":1`) {
				t.Fatalf("restore: %d %s", rec.Code, rec.Body)
			}
			v := importOf(t, f, in.ID)
			if !bad {
				if !v.SafeToFormat || v.Damaged != nil {
					t.Errorf("a good file restored: %+v; want it safe", v)
				}
				return
			}
			if v.SafeToFormat || len(v.Damaged) != 1 || v.Damaged[0] != "Archive/copies/copy.JPG" {
				t.Errorf("a damaged file restored: %+v; want it blocked by that file", v)
			}
			if n := silentSummary(t, f).Open; n != 1 {
				t.Errorf("silent damage lists %d files, want the restored one", n)
			}
		})
	}
}

func (f fullServer) mgrBusy() bool {
	running, queued := f.mgr.Current()
	return running != nil || len(queued) > 0
}

// Purge runs in the background: the request answers at once, checks.progress
// shows it, DELETE stops it, and the quarantine list has its result.
func TestPurgeAPI(t *testing.T) {
	f := newFullServer(t)
	putArchive(t, f, "a/x.JPG", "the same picture")
	putArchive(t, f, "b/x.JPG", "the same picture")
	rescanNow(t, f)
	runCheck(t, f, checks.CheckDuplicates)
	var list struct {
		Findings []checks.Finding `json:"findings"`
	}
	decodeInto(t, send(t, f.s, http.MethodGet, "/api/checks/duplicates/findings", ""), &list)
	fd := list.Findings[0]
	body := fmt.Sprintf(`{"items":[{"id":%d,"remove":[%q]}]}`, fd.ID, fd.Members[1].RelPath)
	if rec := send(t, f.s, http.MethodPost, "/api/checks/duplicates/quarantine", body); rec.Code != http.StatusOK {
		t.Fatalf("quarantine: %d %s", rec.Code, rec.Body)
	}
	var q checks.QuarantineList
	decodeInto(t, send(t, f.s, http.MethodGet, "/api/quarantine", ""), &q)
	if q.LastPurge != nil {
		t.Fatalf("a purge before the first: %+v", q.LastPurge)
	}
	file := q.Batches[0].Files[0]
	ids := fmt.Sprintf(`{"ids":[%d]}`, file.ID)
	rec := send(t, f.s, http.MethodPost, "/api/quarantine/purge/preview", ids)
	for _, want := range []string{`"purgeable":1`, `"reads":1`, `"read_bytes":16`, `"kept_changed":[]`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("preview has no %s: %s", want, rec.Body)
		}
	}
	if rec := send(t, f.s, http.MethodDelete, "/api/quarantine/purge", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "No purge is running.") {
		t.Errorf("stop without a purge: %d %s", rec.Code, rec.Body)
	}

	f.busy.Store(true)
	if rec := send(t, f.s, http.MethodPost, "/api/quarantine/purge", ids); rec.Code != http.StatusAccepted || strings.TrimSpace(rec.Body.String()) != `{"queued":true}` {
		t.Fatalf("purge: %d %s", rec.Code, rec.Body)
	}
	pollUntil(t, "the purge to wait", func() bool {
		r := checksStatus(t, f).Running
		return r != nil && r.Check == checks.PurgeJob && r.PausedBy == "busy"
	})
	if rec := send(t, f.s, http.MethodPost, "/api/quarantine/purge", ids); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"purging"`) {
		t.Errorf("a second purge: %d %s", rec.Code, rec.Body)
	}
	if rec := send(t, f.s, http.MethodDelete, "/api/quarantine/purge", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body)
	}
	result := func() checks.PurgeResult {
		t.Helper()
		if err := f.chk.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		q = checks.QuarantineList{}
		decodeInto(t, send(t, f.s, http.MethodGet, "/api/quarantine", ""), &q)
		if q.LastPurge == nil {
			t.Fatal("no last purge")
		}
		return *q.LastPurge
	}
	if r := result(); !r.Stopped || r.Done != 0 || q.Files != 1 {
		t.Fatalf("stopped: %+v, %d in quarantine", r, q.Files)
	}
	f.busy.Store(false)
	if rec := send(t, f.s, http.MethodPost, "/api/quarantine/purge", ids); rec.Code != http.StatusAccepted {
		t.Fatalf("purge: %d %s", rec.Code, rec.Body)
	}
	if r := result(); r.Stopped || r.Done != 1 || r.Bytes != file.Size || q.Files != 0 {
		t.Fatalf("purged: %+v, %d in quarantine", r, q.Files)
	}
	if _, err := os.Stat(filepath.Join(f.photos, filepath.FromSlash(file.QPath))); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
}

func silentSummary(t *testing.T, f fullServer) checks.Summary {
	t.Helper()
	for _, c := range checksStatus(t, f).Checks {
		if c.ID == checks.CheckSilentDamage {
			return c
		}
	}
	t.Fatal("no silent damage check")
	return checks.Summary{}
}

// A healthy file deleted by hand blocks its card until the owner ignores it.
func TestDeletedFileBlocksTheCard(t *testing.T) {
	f := newFullServer(t)
	in := promotedImport(t, f)
	_, p, sha := aJPEG(t, f)
	putArchive(t, f, strings.TrimPrefix(filepath.ToSlash(filepath.Dir(strings.TrimPrefix(p, filepath.Join(f.photos, "Archive")))), "/")+"/notes.txt", "so the folder isn't empty")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	rescanNow(t, f)
	const why = "Do not format the card. 1 of its files has gone missing from the archive since. Put it back, or ignore it on the Archive index page if you deleted it on purpose."
	blocked := func(when string) {
		t.Helper()
		if v := importOf(t, f, in.ID); v.SafeToFormat || v.Gone != 1 || v.Level != "warning" || !strings.HasSuffix(v.Message, why) {
			t.Errorf("%s: %+v; want it blocked by one missing file", when, v)
		}
	}
	setIgnored := func(verb string) {
		t.Helper()
		if rec := send(t, f.s, http.MethodPost, "/api/archive/missing/"+verb, `{"sha256":"`+sha+`"}`); rec.Code != http.StatusNoContent {
			t.Fatalf("%s: %d %s", verb, rec.Code, rec.Body)
		}
	}
	blocked("deleted")
	setIgnored("ignore")
	if v := importOf(t, f, in.ID); !v.SafeToFormat || v.Gone != 0 || !strings.Contains(v.Message, "Card safe to format.") {
		t.Errorf("ignored: %+v; want it safe", v)
	}
	setIgnored("unignore")
	blocked("un-ignored")
}

// A share that isn't mounted blocks no past import. Importing the card
// meanwhile doesn't call it safe, and once the owner says that the files are
// gone, they are missing.
func TestUnmountedShareAndCards(t *testing.T) {
	f := newFullServer(t)
	in := promotedImport(t, f)
	archive, away := filepath.Join(f.photos, "Archive"), filepath.Join(t.TempDir(), "away")
	if err := os.Rename(archive, away); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(archive, 0o755); err != nil {
		t.Fatal(err)
	}
	rescanNow(t, f)
	if v := importOf(t, f, in.ID); !v.SafeToFormat || v.Gone != 0 {
		t.Errorf("past import: %+v; want it left as it was", v)
	}
	st := archiveStats(t, f)
	empty, _ := st["last"].(map[string]any)["empty"].([]any)
	if len(empty) != 1 || empty[0].(map[string]any)["folder"] != "Archive" || st["missing"] != float64(0) {
		t.Fatalf("empty %v, missing %v; want Archive and 0", empty, st["missing"])
	}
	var again importView
	decodeInto(t, post(t, f.s, "?wait=1", cardBody(f.card)), &again)
	if again.SafeToFormat || !strings.Contains(again.Message, "archive cop") || !strings.Contains(again.Message, "missing") {
		t.Errorf("imported meanwhile: %+v; want it not safe", again)
	}

	for body, want := range map[string]int{`{"folder":"Archive/2025"}`: http.StatusConflict, `{"folder":""}`: http.StatusConflict,
		`{`: http.StatusBadRequest, `{"path":"Archive"}`: http.StatusBadRequest} {
		if rec := send(t, f.s, http.MethodPost, "/api/archive/empty/confirm", body); rec.Code != want {
			t.Errorf("confirm %s: %d %s; want %d", body, rec.Code, rec.Body, want)
		}
	}
	if rec := send(t, f.s, http.MethodPost, "/api/archive/empty/confirm", `{"folder":"Archive"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	if st := waitIdle(t, f); st["missing"] == float64(0) || st["last"].(map[string]any)["empty"] != nil {
		t.Errorf("confirmed: missing %v, last %v", st["missing"], st["last"])
	}
	if v := importOf(t, f, in.ID); v.SafeToFormat || v.Gone == 0 {
		t.Errorf("confirmed: %+v; want it blocked", v)
	}

	// The share comes back after all.
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(away, archive); err != nil {
		t.Fatal(err)
	}
	rescanNow(t, f)
	if v := importOf(t, f, in.ID); !v.SafeToFormat || v.Gone != 0 {
		t.Errorf("mounted again: %+v; want it safe", v)
	}
}
