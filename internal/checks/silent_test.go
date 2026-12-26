package checks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// damage overwrites the file at rel with content, keeping its modified time.
func (e *env) damage(rel string, content []byte) {
	e.t.Helper()
	p := filepath.Join(e.photos, filepath.FromSlash(rel))
	mt := time.Unix(0, e.mtime(rel))
	if err := os.WriteFile(p, content, 0o644); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Chtimes(p, mt, mt); err != nil {
		e.t.Fatal(err)
	}
}

// silent runs Silent damage n times, a day apart, and returns its open
// findings by damaged path.
func (e *env) silent(n int) map[string]Finding {
	e.t.Helper()
	for range n {
		e.now = e.now.Add(24 * time.Hour)
		if sum := e.run(CheckSilentDamage); sum.Last.Error != "" {
			e.t.Fatalf("run failed: %s", sum.Last.Error)
		}
	}
	out := map[string]Finding{}
	for _, f := range e.findings(CheckSilentDamage, catalog.FindingOpen) {
		out[f.Members[0].RelPath] = f
	}
	return out
}

// cycle is how many runs read the whole test archive (cycle_days 7).
const cycle = 7

func (e *env) shortCycle() {
	e.t.Helper()
	if _, err := e.s.SetSettings(e.t.Context(), CheckSilentDamage, Settings{Options: map[string]any{"cycle_days": float64(cycle)}}); err != nil {
		e.t.Fatal(err)
	}
}

// quarantined is the only file in quarantine.
func (e *env) quarantined() catalog.QuarantineFile {
	e.t.Helper()
	ff, err := e.db.QuarantineFiles(e.t.Context())
	if err != nil || len(ff) != 1 {
		e.t.Fatalf("in quarantine: %+v, %v; want one file", ff, err)
	}
	return ff[0]
}

func pair(i int) (good, bad []byte) {
	return fmt.Appendf(nil, "good picture %02d", i), fmt.Appendf(nil, "BAD! picture %02d", i)
}

func TestSilentDamageListsADamagedFile(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	in, err := e.db.CreateIngest(t.Context(), "/cards/SONY_A7", "SONY_A7", "", e.now)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		good, _ := pair(i)
		e.archive(fmt.Sprintf("Archive/2019-08-14 - Lake/%d.JPG", i), good, 0)
	}
	good, bad := pair(6)
	rel := "Archive/2019-08-14 - Lake/6.JPG"
	sha := e.archive(rel, good, in.ID)
	if got := e.silent(cycle); len(got) != 0 {
		t.Fatalf("a healthy archive: findings %v", got)
	}

	e.damage(rel, bad)
	f, ok := e.silent(cycle)[rel]
	if !ok {
		t.Fatal("the damaged file isn't listed after a whole cycle")
	}
	m := f.Members[0]
	if f.Key != rel+"\n"+sha+"\n"+shaOf(bad) || f.Group != groupNoCopy || f.Reason != "changed" || len(f.Members) != 1 || m.State != StateDamaged ||
		f.FoundAt.IsZero() || f.Ingest == nil || f.Ingest.Card != "SONY_A7" || f.Folder != "Archive/2019-08-14 - Lake" || f.Possible {
		t.Fatalf("finding = %+v", f)
	}
	if sum, _ := e.s.Summary(CheckSilentDamage); sum.Open != 1 || sum.Groups[groupNoCopy] != 1 || sum.Coverage == nil || *sum.Coverage != (Coverage{Files: 7, Checked: 7}) {
		t.Fatalf("summary = %+v, coverage %+v", sum, sum.Coverage)
	}
	if a := e.asset(sha); a.State != catalog.StateArchived || a.RelPath != rel {
		t.Fatalf("asset = %+v; the check must leave the catalog's hash alone", a)
	}

	// Dismissed, it stays dismissed while nothing changes.
	if n, err := e.s.Dismiss(t.Context(), CheckSilentDamage, []int64{f.ID}); err != nil || n != 1 {
		t.Fatalf("dismiss = %d, %v", n, err)
	}
	if got := e.silent(2); len(got) != 0 {
		t.Fatalf("open again after a dismissal: %v", got)
	}
	// Other damage to the same file is news.
	e.damage(rel, []byte("WAS! picture 06"))
	if got := e.silent(1); len(got) != 1 {
		t.Fatalf("further damage: %v; want it listed", got)
	}
	// The good file back, with its old time, clears at the next run.
	e.damage(rel, good)
	if got := e.silent(1); len(got) != 0 {
		t.Fatalf("restored, but listed: %v", got)
	}
	if n := len(e.findings(CheckSilentDamage, catalog.FindingDismissed)); n != 0 {
		t.Fatalf("restored, but %d dismissed", n)
	}
}

// TestSilentDamageReadsASlice: each run reads its share of the bytes,
// copies included, the files read longest ago first, and counts them.
func TestSilentDamageReadsASlice(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	var shas []string
	for i := range 13 {
		good, _ := pair(i)
		shas = append(shas, e.archive(fmt.Sprintf("Archive/T/%02d.JPG", i), good, 0))
	}
	good, _ := pair(0)
	e.copyOf(shas[0], "Archive/T/copy.JPG", good) // 14 files of one size: two a run
	var order []string
	inner := e.s.hash
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		order = append(order, filepath.Base(p))
		return inner(ctx, p)
	}
	for i := 1; i <= cycle; i++ {
		e.silent(1)
		sum, _ := e.s.Summary(CheckSilentDamage)
		if sum.Last.Checked != 2 || *sum.Coverage != (Coverage{Files: 14, Checked: 2 * i}) {
			t.Fatalf("run %d: checked %d, coverage %+v", i, sum.Last.Checked, sum.Coverage)
		}
	}
	if len(order) != 14 || len(slices.Compact(slices.Sorted(slices.Values(order)))) != 14 {
		t.Fatalf("read %v; want each file once", order)
	}
	first := slices.Clone(order)
	order = nil
	e.silent(cycle)
	if !slices.Equal(order, first) {
		t.Fatalf("second cycle read %v; want %v", order, first)
	}
	// A new file, never read, goes first.
	order = nil
	content := []byte("just promoted!!!")
	e.write("Archive/T/new.JPG", content)
	if err := e.db.InsertAsset(t.Context(), catalog.Asset{SHA256: shaOf(content), Size: int64(len(content)), Kind: "image", State: catalog.StateArchived,
		RelPath: "Archive/T/new.JPG", Mtime: e.mtime("Archive/T/new.JPG"), UpdatedAt: e.now}, ""); err != nil {
		t.Fatal(err)
	}
	e.silent(1)
	if order[0] != "new.JPG" {
		t.Fatalf("read %v; want the new file first", order)
	}
}

// TestSilentDamageIgnoresEdits: a file with another size or modified time
// is the indexer's, whatever it holds; nor is a rename or one bad read damage.
func TestSilentDamageIgnoresEdits(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	for i := range 4 {
		good, _ := pair(i)
		e.archive(fmt.Sprintf("Archive/T/%d.JPG", i), good, 0)
	}
	_, bad := pair(0)
	e.write("Archive/T/0.JPG", bad) // edited: a new time
	p := filepath.Join(e.photos, "Archive/T/0.JPG")
	if err := os.Chtimes(p, e.now, e.now); err != nil {
		t.Fatal(err)
	}
	e.damage("Archive/T/1.JPG", []byte("edited, and another size")) // the time kept, the size not
	two, _ := pair(2)
	three, _ := pair(3)
	e.damage("Archive/T/2.JPG", three) // names swapped by hand
	e.damage("Archive/T/3.JPG", two)
	if got := e.silent(cycle); len(got) != 0 {
		t.Fatalf("listed: %v", got)
	}

	e.damage("Archive/T/2.JPG", two)
	e.damage("Archive/T/3.JPG", three)
	inner, reads := e.s.hash, map[string]int{}
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		if reads[p]++; reads[p]%2 == 1 {
			return shaOf([]byte("noise")), nil
		}
		return inner(ctx, p)
	}
	if got := e.silent(cycle); len(got) != 0 || len(reads) == 0 {
		t.Fatalf("one bad read of each of %d files: listed %v", len(reads), got)
	}
}

// TestSilentDamageReadErrors: a file the disk can't deliver is damaged; one
// SD2NAS isn't allowed to read is only counted.
func TestSilentDamageReadErrors(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	a, _ := pair(0)
	b, _ := pair(1)
	e.archive("Archive/T/bad.JPG", a, 0)
	e.archive("Archive/T/locked.JPG", b, 0)
	inner := e.s.hash
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		switch filepath.Base(p) {
		case "bad.JPG":
			return "", fmt.Errorf("hash: %w", &os.PathError{Op: "read", Path: p, Err: syscall.EIO})
		case "locked.JPG":
			return "", fmt.Errorf("hash: %w", &os.PathError{Op: "open", Path: p, Err: syscall.EACCES})
		}
		return inner(ctx, p)
	}
	got := e.silent(2)
	f, ok := got["Archive/T/bad.JPG"]
	if len(got) != 1 || !ok || f.Reason != "unreadable" || !strings.HasSuffix(f.Key, "\n") {
		t.Fatalf("findings = %+v", got)
	}
	if sum, _ := e.s.Summary(CheckSilentDamage); sum.Last.Unread != 1 || *sum.Coverage != (Coverage{Files: 2, Checked: 1}) {
		t.Fatalf("last = %+v, coverage %+v", sum.Last, sum.Coverage)
	}
}

// TestSilentDamageHealthyCopies: the other copies are read when damage is
// found, wherever they are, and only then called healthy.
func TestSilentDamageHealthyCopies(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/B/a.JPG", good)
	e.copyOf(sha, "Archive/C/a.JPG", good)
	e.damage("Archive/A/a.JPG", bad)
	e.damage("Archive/C/a.JPG", bad)
	got := e.silent(cycle)
	if len(got) != 2 {
		t.Fatalf("findings = %+v; want both damaged files", got)
	}
	states := func(f Finding) string {
		var out []string
		for _, m := range f.Members {
			s := m.RelPath + " " + m.State
			if m.Quarantined {
				s += " quarantined"
			}
			if m.State == StateHealthy && m.ReadAt.Before(f.FoundAt) {
				t.Errorf("%s is called healthy but was last read %v, before %v", m.RelPath, m.ReadAt, f.FoundAt)
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	a := got["Archive/A/a.JPG"]
	if s := states(a); a.Group != groupHealthy || s != "Archive/A/a.JPG damaged, Archive/B/a.JPG healthy, Archive/C/a.JPG damaged" &&
		s != "Archive/A/a.JPG damaged, Archive/C/a.JPG damaged, Archive/B/a.JPG healthy" {
		t.Fatalf("group %s: %s", a.Group, s)
	}
}

// TestSilentDamageStopKeepsWhatItFound: a stopped run lists the damage it
// got to, and the next one goes on from there.
func TestSilentDamageStopKeepsWhatItFound(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	// The first is small enough to leave room in the same run for the second.
	e.archive("Archive/T/0.JPG", []byte("ok"), 0)
	e.damage("Archive/T/0.JPG", []byte("KO"))
	good, bad := pair(1)
	e.archive("Archive/T/1.JPG", good, 0)
	e.damage("Archive/T/1.JPG", bad)
	inner := e.s.hash
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		if filepath.Base(p) == "1.JPG" {
			if err := e.s.Cancel(CheckSilentDamage); err != nil {
				t.Error(err)
			}
			<-ctx.Done()
			return "", ctx.Err()
		}
		return inner(ctx, p)
	}
	got := e.silent(1)
	sum, _ := e.s.Summary(CheckSilentDamage)
	if _, ok := got["Archive/T/0.JPG"]; !ok || !sum.Last.Stopped || len(got) != 1 || sum.Open != 1 {
		t.Fatalf("after a stop: last %+v, findings %v; want the one it read", sum.Last, got)
	}
	e.s.hash = inner
	if got := e.silent(1); len(got) != 2 {
		t.Fatalf("after the next run: %v; want both", got)
	}
}

// TestDuplicatesNeverKeepTheDamagedCopy: the gap where Exact duplicates
// quarantined the only healthy copy in favour of a damaged one, and purge
// then allowed deleting it.
func TestDuplicatesNeverKeepTheDamagedCopy(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	ctx := t.Context()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/B/a.JPG", good)
	e.damage("Archive/A/a.JPG", bad)
	e.silent(cycle)

	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if f.Members[0].Keep || f.Members[0].State != StateDamaged || !f.Members[1].Keep {
		t.Fatalf("members = %+v; want the healthy copy suggested", f.Members)
	}
	res, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/B/a.JPG"}}})
	if err != nil || res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyKeptBad || !e.exists("Archive/B/a.JPG") {
		t.Fatalf("quarantining the healthy copy = %+v, %v; want it refused", res, err)
	}
	// The other way round is fine, and settles the damage.
	res, err = e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/A/a.JPG"}}})
	if err != nil || res.Done != 1 || e.asset(sha).RelPath != "Archive/B/a.JPG" {
		t.Fatalf("quarantining the damaged copy = %+v, %v", res, err)
	}
	if got := e.silent(1); len(got) != 0 {
		t.Fatalf("listed: %v", got)
	}
	if res := e.purge([]int64{e.quarantined().ID}); res.Done != 1 {
		t.Fatalf("purging the damaged copy = %+v", res)
	}
}

// TestDamagedCopyIsNeverTheNewPrimary: with no copy named to keep that is
// damaged, but the asset's next path is.
func TestDamagedCopyIsNeverTheNewPrimary(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/B/a.JPG", good)
	e.copyOf(sha, "Archive/C/a.JPG", good)
	e.damage("Archive/B/a.JPG", bad)
	e.silent(cycle)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	res, err := e.s.Quarantine(t.Context(), CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/A/a.JPG"}}})
	if err != nil || res.Done != 1 || e.asset(sha).RelPath != "Archive/C/a.JPG" {
		t.Fatalf("quarantine = %+v, %v; asset at %s, want the healthy copy", res, err, e.asset(sha).RelPath)
	}
}

// TestQuarantineReadsTheCopyToKeep: once any copy is damaged, one that
// isn't known to be is read before it is trusted.
func TestQuarantineReadsTheCopyToKeep(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/B/a.JPG", good)
	e.copyOf(sha, "Archive/C/a.JPG", good)
	e.damage("Archive/B/a.JPG", bad)
	e.silent(cycle)
	e.run(CheckDuplicates)
	e.damage("Archive/C/a.JPG", bad) // since that run
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	res, err := e.s.Quarantine(t.Context(), CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/A/a.JPG", "Archive/B/a.JPG"}}})
	if err != nil || res.Done != 0 || !e.exists("Archive/A/a.JPG") {
		t.Fatalf("quarantine = %+v, %v; want the healthy copy to stay", res, err)
	}
	if got := e.silent(1); len(got) != 2 {
		t.Fatalf("findings = %v; want the damage it met listed", got)
	}
}

// TestPurgeKeepsTheLastHealthyCopy: a healthy copy in quarantine is listed
// as such and can't be purged while the archive's copy is damaged, whether
// or not the quarantine names a kept copy. Restoring it settles that.
func TestPurgeKeepsTheLastHealthyCopy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		forget bool // the quarantine row names no kept copy
	}{{"kept copy named", false}, {"no kept copy named", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.shortCycle()
			ctx := t.Context()
			good, bad := pair(0)
			sha := e.archive("Archive/A/a.JPG", good, 0)
			e.copyOf(sha, "Archive/B/a.JPG", good)
			if tc.forget {
				p := catalog.QuarantineFile{CheckID: CheckBroken, Day: "2026-12-08", SHA256: sha, RelPath: "Archive/B/a.JPG",
					QPath: catalog.QuarantineRoot + "2026-12-08/B/a.JPG", Size: int64(len(good)), Mtime: e.mtime("Archive/B/a.JPG"), At: e.now}
				e.write(p.QPath, good)
				if err := os.Remove(filepath.Join(e.photos, "Archive/B/a.JPG")); err != nil {
					t.Fatal(err)
				}
				if err := e.db.RecordQuarantine(ctx, catalog.QuarantineMove{File: p}); err != nil {
					t.Fatal(err)
				}
			} else {
				e.run(CheckDuplicates)
				f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
				if res, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/B/a.JPG"}}}); err != nil || res.Done != 1 {
					t.Fatalf("quarantine = %+v, %v", res, err)
				}
			}
			q := e.quarantined()
			e.damage("Archive/A/a.JPG", bad)
			f, ok := e.silent(cycle)["Archive/A/a.JPG"]
			if !ok || f.Group != groupHealthy || len(f.Members) != 2 || !f.Members[1].Quarantined || f.Members[1].State != StateHealthy ||
				f.Members[1].RelPath != "Archive/B/a.JPG" {
				t.Fatalf("finding = %+v", f)
			}

			plan, err := e.s.PurgePreview(ctx, []int64{q.ID})
			if err != nil || plan.Purgeable != 0 || len(plan.LastGood) != 1 {
				t.Fatalf("preview = %+v, %v", plan, err)
			}
			if res := e.purge([]int64{q.ID}); res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyLastGood || !e.exists(q.QPath) {
				t.Fatalf("purge = %+v; want it refused", res)
			}

			if res, err := e.s.Restore(ctx, []int64{q.ID}); err != nil || res.Done != 1 {
				t.Fatalf("restore = %+v, %v", res, err)
			}
			f = e.silent(1)["Archive/A/a.JPG"]
			if len(f.Members) != 2 || f.Members[1].Quarantined || f.Members[1].State != StateHealthy {
				t.Fatalf("after the restore: %+v", f)
			}
		})
	}
}

// TestPurgeOfADamagedQuarantinedCopy: a file that is no longer what was
// archived is no reason to keep it when the archive holds the very same bytes.
func TestPurgeOfADamagedQuarantinedCopy(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	ctx := t.Context()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/B/a.JPG", good)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if _, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/B/a.JPG"}}}); err != nil {
		t.Fatal(err)
	}
	q := e.quarantined()
	e.damage("Archive/A/a.JPG", bad)
	e.damage(q.QPath, bad)
	if f := e.silent(cycle)["Archive/A/a.JPG"]; f.Group != groupNoCopy || len(f.Members) != 2 || f.Members[1].State != StateDamaged {
		t.Fatalf("finding = %+v", f)
	}
	if res := e.purge([]int64{q.ID}); res.Done != 1 || e.exists(q.QPath) || !e.exists("Archive/A/a.JPG") {
		t.Fatalf("purge = %+v", res)
	}
}

// TestRestoredDamagedCopyIsListed: a copy that went bad in quarantine isn't
// taken for a healthy one when it comes back.
func TestRestoredDamagedCopyIsListed(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	ctx := t.Context()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/B/a.JPG", good)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if _, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/B/a.JPG"}}}); err != nil {
		t.Fatal(err)
	}
	q := e.quarantined()
	e.damage("Archive/A/a.JPG", bad)
	e.silent(cycle)
	e.damage(q.QPath, bad)
	if res, err := e.s.Restore(ctx, []int64{q.ID}); err != nil || res.Done != 1 {
		t.Fatalf("restore = %+v, %v", res, err)
	}
	dd, err := e.db.ArchiveDamagesOf(ctx, sha)
	if err != nil || len(dd) != 2 {
		t.Fatalf("damage = %+v, %v; want both copies", dd, err)
	}
}

// The archive's copy was damaged and is gone. The one restored from quarantine
// can't be read right then, so SD2NAS can't tell whether it is healthy: the
// card stays blocked until a run has read it, and it matched.
func TestRestoredCopyThatCantBeReadKeepsTheBlock(t *testing.T) {
	good, bad := pair(0)
	for _, tc := range []struct {
		name     string
		gone     bool // the archive's damaged copy went missing before the restore
		known    bool // that copy's damage was found; if not, only the quarantined file's own
		restored []byte
	}{
		{"healthy, the damaged copy gone", true, true, good},
		{"damaged, the damaged copy gone", true, true, bad},
		{"healthy, the damaged copy deleted later", false, true, good},
		{"damaged, only that was known", true, false, bad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.shortCycle()
			ctx := t.Context()
			in, err := e.db.CreateIngest(ctx, "/cards/A7", "A7", "", e.now)
			if err != nil {
				t.Fatal(err)
			}
			sha := e.archive("Archive/A/a.JPG", good, in.ID)
			if err := errors.Join(e.db.AddIngestFiles(ctx, in.ID, []catalog.IngestFile{{CardPath: "1.JPG", Size: 15, SHA256: sha, Outcome: catalog.OutcomeNew}}),
				e.db.FinishIngest(ctx, catalog.Ingest{ID: in.ID, Status: catalog.StatusDone, FinishedAt: e.now, SafeToFormat: true})); err != nil {
				t.Fatal(err)
			}
			safe := func(when string, want bool) {
				t.Helper()
				if got, err := e.db.Ingest(ctx, in.ID); err != nil || got.SafeToFormat != want {
					t.Errorf("%s: safe %v, damaged %v, gone %d, %v; want safe %v", when, got.SafeToFormat, got.Damaged, got.Gone, err, want)
				}
			}
			e.copyOf(sha, "Archive/B/a.JPG", good)
			e.run(CheckDuplicates)
			f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
			if _, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/B/a.JPG"}}}); err != nil {
				t.Fatal(err)
			}
			q := e.quarantined()
			e.damage(q.QPath, tc.restored)
			if tc.known {
				e.damage("Archive/A/a.JPG", bad)
				e.silent(cycle)
				safe("damage found", false)
			} else if healthy, err := e.s.quarantinedHealthy(ctx, q); err != nil || healthy {
				t.Fatalf("quarantined file healthy %v, %v", healthy, err)
			}
			leave := func() {
				t.Helper()
				if err := errors.Join(os.Remove(filepath.Join(e.photos, "Archive", "A", "a.JPG")), e.db.MarkMissing(ctx, sha, e.now)); err != nil {
					t.Fatal(err)
				}
				safe("the archive's copy is gone", false)
			}
			if tc.gone {
				leave()
			}

			inner := e.s.hash
			e.s.hash = func(ctx context.Context, p string) (string, error) {
				if strings.Contains(filepath.ToSlash(p), "Archive/B/") {
					return "", &os.PathError{Op: "open", Path: p, Err: syscall.EACCES}
				}
				return inner(ctx, p)
			}
			e.now = e.now.Add(time.Hour)
			if res, err := e.s.Restore(ctx, []int64{q.ID}); err != nil || res.Done != 1 {
				t.Fatalf("restore = %+v, %v", res, err)
			}
			safe("restored, not read", false)
			if !slices.ContainsFunc(e.findings(CheckSilentDamage, catalog.FindingOpen), func(f Finding) bool { return f.Members[0].RelPath == "Archive/B/a.JPG" && f.Reason == "unreadable" }) {
				t.Error("Silent damage doesn't list the restored file before its next run")
			}
			if !tc.gone { // what a scan does once the damaged file is deleted: the asset moves to its other copy
				if err := errors.Join(os.Remove(filepath.Join(e.photos, "Archive", "A", "a.JPG")),
					e.db.SetArchivePath(ctx, sha, "Archive/B/a.JPG", e.mtime("Archive/B/a.JPG"), e.now),
					e.db.DeleteArchiveCopy(ctx, "Archive/B/a.JPG")); err != nil {
					t.Fatal(err)
				}
				safe("then the damaged copy deleted", false)
			}
			f, ok := e.silent(1)["Archive/B/a.JPG"]
			if !ok || f.Reason != "unreadable" {
				t.Errorf("finding = %+v, %v; want the restored file, unreadable", f, ok)
			}
			safe("a run couldn't read it either", false)

			e.s.hash = inner
			ff := e.silent(1) // the very next run, however long the queue
			if bytes.Equal(tc.restored, good) {
				safe("read, and it matches", true)
				if len(ff) != 0 {
					t.Errorf("findings = %+v; want none", ff)
				}
				return
			}
			safe("read, and it is damaged", false)
			if f := ff["Archive/B/a.JPG"]; f.Reason != "changed" {
				t.Errorf("finding = %+v; want it damaged", f)
			}
		})
	}
}

// A restored file nobody has reason to doubt, or whose content the archive is
// known to have, isn't listed as damaged when it can't be read.
func TestRestoredCopyWithoutDoubt(t *testing.T) {
	good, bad := pair(0)
	for _, healthyCopy := range []bool{false, true} {
		e := newEnv(t)
		e.shortCycle()
		ctx := t.Context()
		sha := e.archive("Archive/A/a.JPG", good, 0)
		e.copyOf(sha, "Archive/B/a.JPG", good)
		e.run(CheckDuplicates)
		f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
		if _, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/B/a.JPG"}}}); err != nil {
			t.Fatal(err)
		}
		q := e.quarantined()
		if healthyCopy { // damaged, and another copy matched since
			e.copyOf(sha, "Archive/C/a.JPG", good)
			e.damage("Archive/A/a.JPG", bad)
			e.silent(cycle)
		}
		e.s.hash = func(_ context.Context, p string) (string, error) {
			return "", &os.PathError{Op: "open", Path: p, Err: syscall.EACCES}
		}
		if res, err := e.s.Restore(ctx, []int64{q.ID}); err != nil || res.Done != 1 {
			t.Fatalf("restore = %+v, %v", res, err)
		}
		dd, err := e.db.ArchiveDamagesOf(ctx, sha)
		if err != nil || slices.ContainsFunc(dd, func(d catalog.ArchiveDamage) bool { return d.RelPath == q.RelPath }) {
			t.Errorf("healthy copy %v: damage = %+v, %v; want none of the restored file", healthyCopy, dd, err)
		}
	}
}

// TestUnreadableQuarantinedCopyIsNotPurged: when SD2NAS can't tell, it stays.
func TestUnreadableQuarantinedCopyIsNotPurged(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	ctx := t.Context()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/B/a.JPG", good)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if _, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/B/a.JPG"}}}); err != nil {
		t.Fatal(err)
	}
	q := e.quarantined()
	e.damage("Archive/A/a.JPG", bad)
	e.silent(cycle)
	inner := e.s.hash
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		if strings.Contains(p, "Quarantine") {
			return "", errors.New("too many open files")
		}
		return inner(ctx, p)
	}
	if res := e.purge([]int64{q.ID}); res.Done != 0 || !e.exists(q.QPath) {
		t.Fatalf("purge = %+v; want it refused", res)
	}
}

// Renaming a folder on another page keeps the damage found in it, its
// dismissal and its key: the next run lists the same finding.
func TestSilentDamageFollowsARename(t *testing.T) {
	sha, found := strings.Repeat("a", 64), strings.Repeat("b", 64)
	from, to := "Archive/2019 - Lake", "Archive/2019-08-14 - Lake"
	fd := Finding{Key: from + "/1.JPG\n" + sha + "\n" + found, Folder: from, Group: groupNoCopy, Reason: "changed",
		Members: []Member{{SHA256: sha, RelPath: from + "/1.JPG", State: StateDamaged}, {SHA256: sha, RelPath: "Archive/Other/1.JPG", State: StateUnchecked}}}
	b, err := json.Marshal(fd)
	if err != nil {
		t.Fatal(err)
	}
	out, changed, err := RewriteFinding(catalog.Finding{Key: fd.Key, Folder: from, Data: string(b)}, from, to, true)
	if err != nil || !changed {
		t.Fatalf("RewriteFinding: %v, %v", changed, err)
	}
	var got Finding
	if err := json.Unmarshal([]byte(out.Data), &got); err != nil {
		t.Fatal(err)
	}
	if want := to + "/1.JPG\n" + sha + "\n" + found; out.Key != want || out.Folder != to {
		t.Errorf("key %q, folder %q; want %q, %q", out.Key, out.Folder, want, to)
	}
	if got.Members[0].RelPath != to+"/1.JPG" || got.Members[0].State != StateDamaged || got.Members[1].RelPath != "Archive/Other/1.JPG" {
		t.Errorf("members: %+v", got.Members)
	}
}

// TestSilentDamageBesideACopyOfTheDamagedFile: somebody copied the damaged
// file and a scan catalogued the copy, so the damaged contents are known.
// That is no rename: the original contents are nowhere.
func TestSilentDamageBesideACopyOfTheDamagedFile(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.damage("Archive/A/a.JPG", bad)
	e.archive("Archive/B/a.JPG", bad, 0)
	got := e.silent(cycle)
	if f, ok := got["Archive/A/a.JPG"]; len(got) != 1 || !ok || f.Key != "Archive/A/a.JPG\n"+sha+"\n"+shaOf(bad) {
		t.Fatalf("findings = %+v; want the damaged file", got)
	}
	if sum, _ := e.s.Summary(CheckSilentDamage); *sum.Coverage != (Coverage{Files: 2, Checked: 2}) {
		t.Fatalf("coverage = %+v", sum.Coverage)
	}
	if got := e.silent(cycle); len(got) != 1 {
		t.Fatalf("a cycle later: %+v; want it still listed", got)
	}
}

// TestDamageBesideAHealthyDuplicate: the original contents turning up at
// another path don't make it a rename while the damaged contents are still
// where the copy of them is.
func TestDamageBesideAHealthyDuplicate(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/C/a.JPG", good)
	e.damage("Archive/A/a.JPG", bad)
	e.archive("Archive/B/a.JPG", bad, 0)
	if f, ok := e.silent(cycle)["Archive/A/a.JPG"]; !ok || f.Group != groupHealthy {
		t.Fatalf("finding = %+v; want the damaged file, with its healthy copy", f)
	}
}

// TestDamageEndsWithARename: what a damaged file was no longer counts once
// files were swapped and its own contents turn up under the other name.
func TestDamageEndsWithARename(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	a, bad := pair(0)
	b, _ := pair(1)
	e.archive("Archive/T/a.JPG", a, 0)
	e.archive("Archive/T/b.JPG", b, 0)
	e.damage("Archive/T/a.JPG", bad)
	if got := e.silent(cycle); len(got) != 1 {
		t.Fatalf("findings = %+v", got)
	}
	e.damage("Archive/T/a.JPG", b)
	e.damage("Archive/T/b.JPG", a)
	if got := e.silent(cycle); len(got) != 0 {
		t.Fatalf("after the swap: %+v; both are intact", got)
	}
}

// TestSilentDamageListsAMissingFile: the damaged file deleted by hand stays
// listed, since it is why a card isn't safe to format, with the copy in
// quarantine that can bring it back.
func TestSilentDamageListsAMissingFile(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	ctx := t.Context()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.copyOf(sha, "Archive/B/a.JPG", good)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if _, err := e.s.Quarantine(ctx, CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/B/a.JPG"}}}); err != nil {
		t.Fatal(err)
	}
	q := e.quarantined()
	e.damage("Archive/A/a.JPG", bad)
	key := e.silent(cycle)["Archive/A/a.JPG"].Key

	if err := os.Remove(filepath.Join(e.photos, "Archive/A/a.JPG")); err != nil {
		t.Fatal(err)
	}
	if err := e.db.MarkMissing(ctx, sha, e.now); err != nil { // the scan
		t.Fatal(err)
	}
	if f, ok := e.silent(1)["Archive/A/a.JPG"]; !ok || f.Key != key || f.Members[0].State != StateMissing || f.Group != groupHealthy ||
		len(f.Members) != 2 || !f.Members[1].Quarantined {
		t.Fatalf("finding = %+v; want it listed as missing", f)
	}
	if res := e.purge([]int64{q.ID}); res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyKeptGone {
		t.Fatalf("purge = %+v; want the last copy kept", res)
	}
	if res, err := e.s.Restore(ctx, []int64{q.ID}); err != nil || res.Done != 1 {
		t.Fatalf("restore = %+v, %v", res, err)
	}
	if got := e.silent(1); len(got) != 0 {
		t.Fatalf("restored: %+v; want nothing listed", got)
	}
}

// TestMissingFileReadsItsQuarantinedCopy: a copy nobody read since the
// damage is read even when the damaged file is gone.
func TestMissingFileReadsItsQuarantinedCopy(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	ctx := t.Context()
	good, bad := pair(0)
	sha := e.archive("Archive/A/a.JPG", good, 0)
	e.damage("Archive/A/a.JPG", bad)
	e.silent(cycle)
	if err := os.Remove(filepath.Join(e.photos, "Archive/A/a.JPG")); err != nil {
		t.Fatal(err)
	}
	p := catalog.QuarantineFile{CheckID: CheckDuplicates, Day: "2026-12-08", SHA256: sha, RelPath: "Archive/B/a.JPG",
		QPath: catalog.QuarantineRoot + "2026-12-08/B/a.JPG", Size: int64(len(good)), At: e.now}
	e.write(p.QPath, good)
	p.Mtime = e.mtime(p.QPath)
	c := catalog.ArchiveCopy{RelPath: p.RelPath, SHA256: sha, Size: p.Size, Mtime: p.Mtime, CheckedAt: e.now}
	if err := errors.Join(e.db.PutArchiveCopy(ctx, c), e.db.RecordQuarantine(ctx, catalog.QuarantineMove{File: p}), e.db.MarkMissing(ctx, sha, e.now)); err != nil {
		t.Fatal(err)
	}
	if f := e.silent(1)["Archive/A/a.JPG"]; f.Group != groupHealthy || len(f.Members) != 2 || f.Members[1].State != StateHealthy {
		t.Fatalf("finding = %+v; want the healthy copy in quarantine named", f)
	}
	// It names no kept copy, but it is the last good one.
	if res := e.purge([]int64{e.quarantined().ID}); res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyLastGood {
		t.Fatalf("purge = %+v; want the last healthy copy kept", res)
	}
}

// TestOverwrittenByAnotherFile: b moved over a. Its contents are known and
// moved, but a's are nowhere, so a counts as damaged.
func TestOverwrittenByAnotherFile(t *testing.T) {
	e := newEnv(t)
	e.shortCycle()
	a, _ := pair(0)
	b, _ := pair(1)
	e.archive("Archive/T/a.JPG", a, 0)
	e.archive("Archive/T/b.JPG", b, 0)
	e.damage("Archive/T/a.JPG", b)
	if err := os.Remove(filepath.Join(e.photos, "Archive/T/b.JPG")); err != nil {
		t.Fatal(err)
	}
	if got := e.silent(cycle); len(got) != 1 || got["Archive/T/a.JPG"].Key == "" {
		t.Fatalf("findings = %+v; want a, whose contents are lost", got)
	}
}
