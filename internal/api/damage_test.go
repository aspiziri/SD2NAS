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
