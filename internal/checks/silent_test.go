package checks

import (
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
	if res, err := e.s.Purge(ctx, []int64{e.quarantined().ID}); err != nil || res.Done != 1 {
		t.Fatalf("purging the damaged copy = %+v, %v", res, err)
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
			res, err := e.s.Purge(ctx, []int64{q.ID})
			if err != nil || res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyLastGood || !e.exists(q.QPath) {
				t.Fatalf("purge = %+v, %v; want it refused", res, err)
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
// moved there protects nothing.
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
	if res, err := e.s.Purge(ctx, []int64{q.ID}); err != nil || res.Done != 1 {
		t.Fatalf("purge = %+v, %v", res, err)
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
	if res, err := e.s.Purge(ctx, []int64{q.ID}); err != nil || res.Done != 0 || !e.exists(q.QPath) {
		t.Fatalf("purge = %+v, %v; want it refused", res, err)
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
