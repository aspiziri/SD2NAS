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

// duplicated archives content i with n extra copies, moves these to
// quarantine and returns their rows by path. The copy kept is
// Archive/<i>/keep.JPG.
func (e *env) duplicated(i, n int) []catalog.QuarantineFile {
	e.t.Helper()
	good, _ := pair(i)
	keep := fmt.Sprintf("Archive/%d/keep.JPG", i)
	sha := e.archive(keep, good, 0)
	var remove []string
	for k := range n {
		rel := fmt.Sprintf("Archive/%d/x%d.JPG", i, k)
		e.copyOf(sha, rel, good)
		remove = append(remove, rel)
	}
	e.run(CheckDuplicates)
	for _, f := range e.findings(CheckDuplicates, catalog.FindingOpen) {
		if f.Members[0].SHA256 != sha {
			continue
		}
		if res, err := e.s.Quarantine(e.t.Context(), CheckDuplicates, []Item{{ID: f.ID, Remove: remove}}); err != nil || res.Done != n {
			e.t.Fatalf("quarantine = %+v, %v", res, err)
		}
	}
	qs, err := e.db.QuarantinedCopiesOf(e.t.Context(), sha)
	if err != nil || len(qs) != n {
		e.t.Fatalf("quarantined = %+v, %v", qs, err)
	}
	return qs
}

func idsOf(fs ...catalog.QuarantineFile) (ids []int64) {
	for _, f := range fs {
		ids = append(ids, f.ID)
	}
	return ids
}

// settledOrRestorable checks that every file of fs is either purged (no
// row, no file) or can be restored, and returns how many were purged.
func (e *env) settledOrRestorable(fs []catalog.QuarantineFile) (purged int) {
	e.t.Helper()
	for _, f := range fs {
		rows, err := e.db.QuarantineFilesByID(e.t.Context(), []int64{f.ID})
		if err != nil {
			e.t.Fatal(err)
		}
		if there := e.exists(f.QPath); there != (len(rows) == 1) {
			e.t.Errorf("%s: on disk %v, listed %v", f.RelPath, there, len(rows) == 1)
		}
		if len(rows) == 0 {
			purged++
			continue
		}
		if res, err := e.s.Restore(e.t.Context(), []int64{f.ID}); err != nil || res.Done != 1 || !e.exists(f.RelPath) {
			e.t.Errorf("%s can't be restored: %+v, %v", f.RelPath, res, err)
		}
	}
	return purged
}

// TestPurgeReadsTheKeptCopy: the kept copy went bad and no check ran since,
// so the quarantined file is the only good one. An earlier clean read of the
// kept copy is no proof.
func TestPurgeReadsTheKeptCopy(t *testing.T) {
	for _, readBefore := range []bool{false, true} {
		e := newEnv(t)
		e.shortCycle()
		ctx := t.Context()
		q := e.duplicated(0, 1)
		if readBefore {
			e.silent(cycle)
			if fs, _ := e.db.ArchiveFilesOf(ctx, q[0].SHA256); fs[0].VerifiedAt.IsZero() {
				t.Fatal("the kept copy was never read")
			}
		}
		_, bad := pair(0)
		e.damage("Archive/0/keep.JPG", bad)

		reads := 0
		inner := e.s.hash
		e.s.hash = func(ctx context.Context, p string) (string, error) { reads++; return inner(ctx, p) }
		plan, err := e.s.PurgePreview(ctx, idsOf(q...))
		if err != nil || plan.Purgeable != 1 || plan.Reads != 1 || plan.ReadBytes != q[0].Size || reads != 0 {
			t.Fatalf("preview = %+v, %v after %d reads; want it to announce one read and do none", plan, err, reads)
		}
		res := e.purge(idsOf(q...))
		if res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyLastGood || !e.exists(q[0].QPath) {
			t.Fatalf("read before %v: purge = %+v; want the good file kept", readBefore, res)
		}
		// Silent damage lists it without another run.
		ff := e.findings(CheckSilentDamage, catalog.FindingOpen)
		if len(ff) != 1 || ff[0].Members[0].RelPath != "Archive/0/keep.JPG" || ff[0].Group != groupHealthy {
			t.Fatalf("findings = %+v; want the damage it met", ff)
		}
		if n := e.settledOrRestorable(q); n != 0 {
			t.Fatalf("%d purged", n)
		}
	}
}

// TestPurgeReadsEachKeptCopyOnce: one read per kept copy however many files
// rely on it, and these go right after it, before the next one is read.
func TestPurgeReadsEachKeptCopyOnce(t *testing.T) {
	e := newEnv(t)
	q := append(e.duplicated(0, 3), e.duplicated(1, 2)...)
	var log []string
	inner := e.s.hash
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		left := 0
		for _, f := range q {
			if e.exists(f.QPath) {
				left++
			}
		}
		log = append(log, fmt.Sprintf("%s with %d left", filepath.Base(filepath.Dir(p)), left))
		return inner(ctx, p)
	}
	if res := e.purge(idsOf(q...)); res.Done != 5 || res.Files != 5 || len(res.Left) != 0 || res.Stopped || res.Error != "" {
		t.Fatalf("purge = %+v", res)
	}
	if !slices.Equal(log, []string{"0 with 5 left", "1 with 2 left"}) && !slices.Equal(log, []string{"1 with 5 left", "0 with 3 left"}) {
		t.Fatalf("reads: %q", log)
	}
}

// TestPurgeStop: a stop during a read leaves that file and the rest
// restorable, and what was deleted before is purged for good.
func TestPurgeStop(t *testing.T) {
	e := newEnv(t)
	q := append(e.duplicated(0, 2), e.duplicated(1, 2)...)
	inner, reads := e.s.hash, 0
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		if reads++; reads == 2 {
			if st := e.s.Status(); st.Running == nil || st.Running.Check != PurgeJob || st.Running.Phase != PhasePurging || st.Running.Done != 2 || st.Running.Total != 4 {
				t.Errorf("progress = %+v", st.Running)
			}
			if err := e.s.Cancel(PurgeJob); err != nil {
				t.Error(err)
			}
			<-ctx.Done()
			return "", ctx.Err()
		}
		return inner(ctx, p)
	}
	if res := e.purge(idsOf(q...)); !res.Stopped || res.Error != "" || res.Done != 2 || res.Files != 4 || len(res.Left) != 0 {
		t.Fatalf("purge = %+v", res)
	}
	e.s.hash = inner
	if n := e.settledOrRestorable(q); n != 2 {
		t.Fatalf("%d purged; want 2", n)
	}
	if err := e.s.Cancel(PurgeJob); !errors.Is(err, ErrNotQueued) {
		t.Fatalf("stop without a purge: %v", err)
	}
}

// TestPurgeShutdown: SD2NAS closing during a purge says so in its result.
func TestPurgeShutdown(t *testing.T) {
	e := newEnv(t)
	q := append(e.duplicated(0, 1), e.duplicated(1, 1)...)
	inner, reads := e.s.hash, 0
	reading := make(chan struct{})
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		if reads++; reads == 2 {
			close(reading)
			<-ctx.Done()
			return "", ctx.Err()
		}
		return inner(ctx, p)
	}
	if err := e.s.Purge(t.Context(), idsOf(q...)); err != nil {
		t.Fatal(err)
	}
	<-reading
	e.s.Close()
	e.s = e.service()
	if res := e.purgeResult(); !res.Stopped || res.Error != msgInterrupted || res.Done != 1 {
		t.Fatalf("purge = %+v", res)
	}
	if n := e.settledOrRestorable(q); n != 1 {
		t.Fatalf("%d purged; want 1", n)
	}
}

// TestPurgeCrash: a kill between a file's deletion and its record. The next
// start takes that file off the list; it touches neither the files the purge
// hadn't reached nor ones it wasn't asked for.
func TestPurgeCrash(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	q := e.duplicated(0, 3)
	other := e.duplicated(1, 1)
	id, err := e.db.StartCheckRun(ctx, PurgeJob, TriggerManual, e.now)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(purgeNote{IDs: idsOf(q...)})
	if err := e.db.NoteCheckRun(ctx, id, string(b)); err != nil {
		t.Fatal(err)
	}
	for _, f := range []catalog.QuarantineFile{q[0], other[0]} {
		if err := os.Remove(filepath.Join(e.photos, f.QPath)); err != nil {
			t.Fatal(err)
		}
	}
	e.s.Close()
	e.s = e.service()
	if res := e.purgeResult(); !res.Stopped || res.Error != msgInterrupted || res.Files != 3 {
		t.Fatalf("purge = %+v", res)
	}
	if n := e.settledOrRestorable(q); n != 1 {
		t.Fatalf("%d purged; want the one that was deleted", n)
	}
	if rows, err := e.db.QuarantineFilesByID(ctx, idsOf(other...)); err != nil || len(rows) != 1 {
		t.Fatalf("a file the purge wasn't asked for = %+v, %v; want it untouched", rows, err)
	}
	if st := e.s.Status(); st.Quarantine.Files != 1 {
		t.Fatalf("totals = %+v", st.Quarantine)
	}
}

// TestPurgeWaits: like a check run, a purge waits while an import or promote
// is active, and while the owner paused it.
func TestPurgeWaits(t *testing.T) {
	e := newEnv(t)
	q := e.duplicated(0, 1)
	until := func(what string, ok func(Status) bool) {
		t.Helper()
		for range 400 {
			if ok(e.s.Status()) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("never %s: %+v", what, e.s.Status().Running)
	}
	e.busy.Store(true)
	if err := e.s.Purge(t.Context(), idsOf(q...)); err != nil {
		t.Fatal(err)
	}
	until("waiting", func(st Status) bool { return st.Running != nil && st.Running.PausedBy == "busy" })
	if err := e.s.Purge(t.Context(), idsOf(q...)); !errors.Is(err, ErrPurging) {
		t.Fatalf("a second purge = %v; want it refused", err)
	}
	if _, err := e.s.Pause(); err != nil {
		t.Fatal(err)
	}
	e.busy.Store(false)
	until("paused", func(st Status) bool { return st.Running != nil && st.Running.PausedBy == "user" })
	time.Sleep(20 * time.Millisecond)
	if !e.exists(q[0].QPath) {
		t.Fatal("it purged while paused")
	}
	if _, err := e.s.Resume(); err != nil {
		t.Fatal(err)
	}
	if res := e.purgeResult(); res.Done != 1 {
		t.Fatalf("purge = %+v", res)
	}
}

// TestPurgeGoesBeforeQueuedChecks, and can be taken off the queue.
func TestPurgeGoesBeforeQueuedChecks(t *testing.T) {
	e := newEnv(t)
	q := e.duplicated(0, 1)
	e.busy.Store(true)
	for _, id := range []string{CheckDuplicates, CheckBroken} {
		if _, err := e.s.Run(id); err != nil {
			t.Fatal(err)
		}
	}
	for e.s.Status().Running == nil {
		time.Sleep(time.Millisecond)
	}
	if err := e.s.Purge(t.Context(), idsOf(q...)); err != nil {
		t.Fatal(err)
	}
	if st := e.s.Status(); !slices.Equal(st.Queued, []string{PurgeJob, CheckBroken}) {
		t.Fatalf("queue = %v", st.Queued)
	}
	if err := e.s.Cancel(PurgeJob); err != nil {
		t.Fatal(err)
	}
	e.busy.Store(false)
	if err := e.s.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !e.exists(q[0].QPath) {
		t.Fatal("purged after it was taken off the queue")
	}
	if err := e.s.Purge(t.Context(), []int64{q[0].ID + 100}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("purging an unknown file = %v", err)
	}
}

// TestPurgeWhileTheOwnerActs: quarantine and restore work while a purge
// reads, and it notices what they and the owner changed meanwhile.
func TestPurgeWhileTheOwnerActs(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(e *env, q catalog.QuarantineFile)
		left string // the reason it stays; "" = it isn't in quarantine any more
	}{
		{"the file is restored", func(e *env, q catalog.QuarantineFile) {
			if res, err := e.s.Restore(e.t.Context(), []int64{q.ID}); err != nil || res.Done != 1 {
				e.t.Errorf("restore = %+v, %v", res, err)
			}
		}, ""},
		{"the kept copy goes", func(e *env, q catalog.QuarantineFile) {
			if err := os.Remove(filepath.Join(e.photos, "Archive/0/keep.JPG")); err != nil {
				e.t.Error(err)
			}
		}, whyKeptChanged},
		{"the kept copy leaves the catalog", func(e *env, q catalog.QuarantineFile) {
			if err := e.db.MarkMissing(e.t.Context(), q.SHA256, e.now); err != nil {
				e.t.Error(err)
			}
		}, whyKeptChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			q := e.duplicated(0, 1)[0]
			// Between the read and the deletion: when purgeFile asks for the lock.
			inner := e.s.hash
			done := make(chan struct{})
			e.s.hash = func(ctx context.Context, p string) (string, error) {
				sum, err := inner(ctx, p)
				if strings.HasSuffix(p, "0/keep.JPG") && tc.left == "" {
					tc.do(e, q)
				} else if strings.HasSuffix(p, "0/keep.JPG") {
					e.s.act.Lock()
					go func() {
						defer close(done)
						defer e.s.act.Unlock()
						for { // until the read is recorded
							if fs, err := e.db.ArchiveFilesOf(context.Background(), q.SHA256); err != nil || !fs[0].VerifiedAt.IsZero() {
								break
							}
							time.Sleep(time.Millisecond)
						}
						time.Sleep(20 * time.Millisecond) // the purge is at the lock now
						tc.do(e, q)
					}()
				}
				return sum, err
			}
			res := e.purge(idsOf(q))
			if tc.left == "" {
				if res.Done != 0 || res.Missing != 0 || len(res.Left) != 0 || !e.exists(q.RelPath) {
					t.Fatalf("purge = %+v; want the restored file left alone", res)
				}
				return
			}
			<-done
			if res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != tc.left || !e.exists(q.QPath) {
				t.Fatalf("purge = %+v; want it left: %s", res, tc.left)
			}
		})
	}
}

// TestKeptCopyReasons: a kept copy that was only touched, or that SD2NAS
// can't open, isn't called damaged; nor is it relied on.
func TestKeptCopyReasons(t *testing.T) {
	touch := func(e *env) {
		p := filepath.Join(e.photos, "Archive/0/keep.JPG")
		if err := os.Chtimes(p, e.now, e.now); err != nil {
			e.t.Fatal(err)
		}
	}
	deny := func(e *env) {
		inner := e.s.hash
		e.s.hash = func(ctx context.Context, p string) (string, error) {
			if strings.HasSuffix(p, "keep.JPG") {
				return "", &os.PathError{Op: "open", Path: p, Err: syscall.EACCES}
			}
			return inner(ctx, p)
		}
	}
	for _, tc := range []struct {
		name string
		do   func(e *env)
		why  string
	}{{"touched", touch, whyKeptChanged}, {"not readable", deny, whyKeptUnread}} {
		t.Run("purge, "+tc.name, func(t *testing.T) {
			e := newEnv(t)
			q := e.duplicated(0, 1)
			tc.do(e)
			if res := e.purge(idsOf(q...)); res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != tc.why || !e.exists(q[0].QPath) {
				t.Fatalf("purge = %+v; want %q", res, tc.why)
			}
			if ds, err := e.db.ArchiveDamages(t.Context()); err != nil || len(ds) != 0 {
				t.Fatalf("damage = %+v, %v", ds, err)
			}
			if plan, err := e.s.PurgePreview(t.Context(), idsOf(q...)); err != nil || (tc.why == whyKeptChanged) != (len(plan.KeptChanged) == 1) {
				t.Fatalf("preview = %+v, %v", plan, err)
			}
		})
		t.Run("quarantine, "+tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.shortCycle()
			good, bad := pair(0)
			sha := e.archive("Archive/0/keep.JPG", good, 0)
			e.copyOf(sha, "Archive/0/b.JPG", good)
			e.copyOf(sha, "Archive/0/bad.JPG", good)
			e.damage("Archive/0/bad.JPG", bad) // so the copy to keep is read
			e.silent(cycle)
			e.run(CheckDuplicates)
			tc.do(e)
			f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
			res, err := e.s.Quarantine(t.Context(), CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/0/b.JPG", "Archive/0/bad.JPG"}}})
			if err != nil || res.Done != 0 || len(res.Left) != 2 || res.Left[0].Reason != tc.why {
				t.Fatalf("quarantine = %+v, %v; want %q", res, err, tc.why)
			}
		})
	}
}

// TestPurgeOutOfReach: a quarantine folder that isn't there (the share
// dropped) doesn't make its files "already gone".
func TestPurgeOutOfReach(t *testing.T) {
	e := newEnv(t)
	q := e.duplicated(0, 1)
	root := filepath.Join(e.photos, "Management/SD2NAS/Quarantine")
	if err := os.Rename(root, root+".away"); err != nil {
		t.Fatal(err)
	}
	if res := e.purge(idsOf(q...)); res.Done != 0 || res.Missing != 0 || len(res.Left) != 1 {
		t.Fatalf("purge = %+v; want it left", res)
	}
	if err := os.Rename(root+".away", root); err != nil {
		t.Fatal(err)
	}
	// One that is really gone only comes off the list.
	if err := os.Remove(filepath.Join(e.photos, q[0].QPath)); err != nil {
		t.Fatal(err)
	}
	if res := e.purge(idsOf(q...)); res.Done != 0 || res.Missing != 1 || e.s.Status().Quarantine.Files != 0 {
		t.Fatalf("purge = %+v; want it taken off the list", res)
	}
}

// TestBrokenFilesNeverCullsADamagedFile: quarantining a broken file marks
// its content as dealt with, so a card holding it is safe to format. A file
// that broke in the archive isn't what the card holds: it stays, whether
// Silent damage found it already or not, and the others still go.
func TestBrokenFilesNeverCullsADamagedFile(t *testing.T) {
	for _, known := range []bool{true, false} {
		e := newEnv(t)
		e.shortCycle()
		ctx := t.Context()
		pic := testJPEG(t)
		sha := e.archive("Archive/a/bad.jpg", pic, 0)
		cut := e.archive("Archive/b/cut.jpg", pic[:len(pic)-2], 0) // broken when it was imported
		half := slices.Clone(pic)
		clear(half[len(half)/2:])
		e.damage("Archive/a/bad.jpg", half)
		if known {
			e.silent(cycle)
		}
		e.run(CheckBroken)
		var items []Item
		for _, f := range e.findings(CheckBroken, catalog.FindingOpen) {
			items = append(items, Item{ID: f.ID, Remove: []string{f.Members[0].RelPath}})
		}
		if len(items) != 2 {
			t.Fatalf("known %v: broken files = %+v; want both", known, items)
		}
		slices.SortFunc(items, func(a, b Item) int { return strings.Compare(a.Remove[0], b.Remove[0]) }) // the refused one first
		res, err := e.s.Quarantine(ctx, CheckBroken, items)
		if err != nil || res.Done != 1 || len(res.Left) != 1 || res.Left[0] != (Left{RelPath: "Archive/a/bad.jpg", Reason: whyDamaged}) {
			t.Fatalf("known %v: quarantine = %+v, %v", known, res, err)
		}
		if a := e.asset(sha); a.State != catalog.StateArchived || !e.exists("Archive/a/bad.jpg") {
			t.Fatalf("known %v: the damaged file's asset = %+v; want it as it was", known, a)
		}
		if a := e.asset(cut); a.State != catalog.StateCulled || e.exists("Archive/b/cut.jpg") {
			t.Fatalf("known %v: the other file's asset = %+v; want it culled", known, a)
		}
		if ff := e.findings(CheckSilentDamage, catalog.FindingOpen); len(ff) != 1 || ff[0].Members[0].RelPath != "Archive/a/bad.jpg" {
			t.Fatalf("known %v: silent damage lists %+v", known, ff)
		}
		if ff := e.findings(CheckBroken, catalog.FindingOpen); len(ff) != 1 {
			t.Fatalf("known %v: broken files still open: %+v; want the refused one", known, ff)
		}
	}
}

// TestCullReadsTheFile: one that can't be read, or that was edited since the
// check ran, isn't culled either.
func TestCullReadsTheFile(t *testing.T) {
	e := newEnv(t)
	pic := testJPEG(t)
	sha := e.archive("Archive/b/cut.jpg", pic[:len(pic)-2], 0)
	e.run(CheckBroken)
	f := e.findings(CheckBroken, catalog.FindingOpen)[0]
	inner := e.s.hash
	e.s.hash = func(_ context.Context, p string) (string, error) {
		return "", &os.PathError{Op: "open", Path: p, Err: syscall.EACCES}
	}
	item := []Item{{ID: f.ID, Remove: []string{"Archive/b/cut.jpg"}}}
	if res, err := e.s.Quarantine(t.Context(), CheckBroken, item); err != nil || res.Done != 0 || len(res.Left) != 1 || res.Left[0].Reason != whyUnread {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	e.s.hash = inner
	if a := e.asset(sha); a.State != catalog.StateArchived {
		t.Fatalf("asset = %+v", a)
	}
	if res, err := e.s.Quarantine(t.Context(), CheckBroken, item); err != nil || res.Done != 1 {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
}

// bothDamaged is a content whose archive copy (Archive/0/keep.JPG) and
// quarantined one are damaged in different ways. known: the checks read both
// since.
func (e *env) bothDamaged(known bool) (q catalog.QuarantineFile, better []byte) {
	e.t.Helper()
	e.shortCycle()
	q = e.duplicated(0, 1)[0]
	good, _ := pair(0)
	better = append([]byte{'X'}, good[1:]...)
	e.damage("Archive/0/keep.JPG", make([]byte, len(good)))
	e.damage(q.QPath, better)
	if known {
		e.silent(cycle)
	}
	return q, better
}

// leftFor purges q and checks that it stays, for that reason.
func (e *env) leftFor(q catalog.QuarantineFile, why string) {
	e.t.Helper()
	if res := e.purge(idsOf(q)); res.Done != 0 || res.Missing != 0 || len(res.Left) != 1 || res.Left[0].Reason != why || !e.exists(q.QPath) {
		e.t.Fatalf("purge = %+v; want it left: %s", res, why)
	}
}

// TestPurgeKeepsBothDamagedCopies: with both copies damaged, SD2NAS can't
// tell which is better, so it deletes neither unless they are identical.
// What the reason tells the owner to do works.
func TestPurgeKeepsBothDamagedCopies(t *testing.T) {
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprintf("known %v", known), func(t *testing.T) {
			e := newEnv(t)
			q, better := e.bothDamaged(known)
			e.leftFor(q, whyBothBad)
			// Now that both were read, the preview says so.
			plan, err := e.s.PurgePreview(t.Context(), idsOf(q))
			if err != nil || plan.Purgeable != 0 || len(plan.LastGood) != 0 || len(plan.BothDamaged) != 1 {
				t.Fatalf("preview = %+v, %v", plan, err)
			}
			// "If this one is better, restore it."
			if n := e.settledOrRestorable([]catalog.QuarantineFile{q}); n != 0 {
				t.Fatalf("%d purged", n)
			}
			if b, err := os.ReadFile(filepath.Join(e.photos, q.RelPath)); err != nil || string(b) != string(better) {
				t.Fatalf("restored %q, %v; want the better copy", b, err)
			}
			if ff := e.findings(CheckSilentDamage, catalog.FindingOpen); len(ff) != 2 {
				t.Fatalf("findings = %+v; want both copies listed as damaged", ff)
			}
		})
	}
	t.Run("deleted by hand", func(t *testing.T) {
		e := newEnv(t)
		q, _ := e.bothDamaged(false)
		e.leftFor(q, whyBothBad)
		if err := os.Remove(filepath.Join(e.photos, q.QPath)); err != nil {
			t.Fatal(err)
		}
		if plan, err := e.s.PurgePreview(t.Context(), idsOf(q)); err != nil || plan.Missing != 1 {
			t.Fatalf("preview = %+v, %v", plan, err)
		}
		if res := e.purge(idsOf(q)); res.Missing != 1 || len(res.Left) != 0 || !e.exists("Archive/0/keep.JPG") {
			t.Fatalf("purge = %+v; want it taken off the list", res)
		}
		if n := e.settledOrRestorable([]catalog.QuarantineFile{q}); n != 1 {
			t.Fatal("it is still listed")
		}
	})
	// The archive's copy changed since the check read it: what is there now counts.
	t.Run("identical by now", func(t *testing.T) {
		e := newEnv(t)
		q, better := e.bothDamaged(true)
		e.damage("Archive/0/keep.JPG", better)
		if res := e.purge(idsOf(q)); res.Done != 1 || !e.exists("Archive/0/keep.JPG") {
			t.Fatalf("purge = %+v; want one of two identical files deleted", res)
		}
	})
	t.Run("no longer identical", func(t *testing.T) {
		e := newEnv(t)
		q, better := e.bothDamaged(false)
		e.damage("Archive/0/keep.JPG", better)
		e.silent(cycle)
		e.damage("Archive/0/keep.JPG", make([]byte, len(better)))
		e.leftFor(q, whyBothBad)
	})
	t.Run("the disk can't read either", func(t *testing.T) {
		e := newEnv(t)
		q, _ := e.bothDamaged(false)
		e.s.hash = func(_ context.Context, p string) (string, error) {
			return "", &os.PathError{Op: "read", Path: p, Err: syscall.EIO}
		}
		e.leftFor(q, whyBothBad)
	})
	t.Run("the identical copy goes before the deletion", func(t *testing.T) {
		e := newEnv(t)
		q, better := e.bothDamaged(true)
		e.damage("Archive/0/keep.JPG", better)
		inner := e.s.hash
		e.s.hash = func(ctx context.Context, p string) (string, error) {
			sum, err := inner(ctx, p)
			if strings.HasSuffix(p, "keep.JPG") {
				if err := os.Remove(p); err != nil {
					t.Error(err)
				}
			}
			return sum, err
		}
		e.leftFor(q, whyKeptChanged)
	})
}

// TestPurgeKeepsTheOnlyDamagedCopy: the archive's damaged copy is gone, so
// the damaged one in quarantine is all there is.
func TestPurgeKeepsTheOnlyDamagedCopy(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	q, better := e.bothDamaged(true)
	// Its row names no kept copy, as after Broken files.
	old := q.ID
	q.ID, q.KeptSHA256, q.KeptRelPath, q.CheckID = 0, "", "", CheckBroken
	if err := errors.Join(e.db.DropQuarantine(ctx, old), os.Remove(filepath.Join(e.photos, "Archive/0/keep.JPG")),
		e.db.PutArchiveCopy(ctx, catalog.ArchiveCopy{RelPath: q.RelPath, SHA256: q.SHA256, Size: q.Size, Mtime: q.Mtime, CheckedAt: e.now}),
		e.db.RecordQuarantine(ctx, catalog.QuarantineMove{File: q}), e.db.MarkMissing(ctx, q.SHA256, e.now)); err != nil {
		t.Fatal(err)
	}
	q = e.quarantined()
	e.leftFor(q, whyOnlyBad)
	if plan, err := e.s.PurgePreview(ctx, idsOf(q)); err != nil || plan.Purgeable != 0 || len(plan.KeptGone) != 1 {
		t.Fatalf("preview = %+v, %v", plan, err)
	}
	if n := e.settledOrRestorable([]catalog.QuarantineFile{q}); n != 0 {
		t.Fatalf("%d purged", n)
	}
	if b, err := os.ReadFile(filepath.Join(e.photos, q.RelPath)); err != nil || string(b) != string(better) {
		t.Fatalf("restored %q, %v", b, err)
	}
	// Back in the archive, it is known to be damaged at once.
	dd, err := e.db.ArchiveDamagesOf(ctx, q.SHA256)
	if err != nil || !slices.ContainsFunc(dd, func(d catalog.ArchiveDamage) bool { return d.RelPath == q.RelPath && d.Live }) {
		t.Fatalf("damage = %+v, %v; want the restored file", dd, err)
	}
}

// TestPurgeStopAtTheLock: Stop pressed while the purge waits for a running
// quarantine, right before a deletion. It must not delete that file after.
func TestPurgeStopAtTheLock(t *testing.T) {
	e := newEnv(t)
	q := e.duplicated(0, 2)
	inner := e.s.hash
	done := make(chan struct{})
	e.s.hash = func(ctx context.Context, p string) (string, error) {
		e.s.act.Lock() // the quarantine
		go func() {
			defer close(done)
			defer e.s.act.Unlock()
			for { // until the read is recorded
				if fs, err := e.db.ArchiveFilesOf(context.Background(), q[0].SHA256); err != nil || !fs[0].VerifiedAt.IsZero() {
					break
				}
				time.Sleep(time.Millisecond)
			}
			time.Sleep(20 * time.Millisecond) // the purge is at the lock now
			if err := e.s.Cancel(PurgeJob); err != nil {
				t.Error(err)
			}
		}()
		return inner(ctx, p)
	}
	res := e.purge(idsOf(q...))
	<-done
	e.s.hash = inner
	if !res.Stopped || res.Error != "" || res.Done != 0 || len(res.Left) != 0 {
		t.Fatalf("purge = %+v; want nothing deleted after Stop", res)
	}
	if n := e.settledOrRestorable(q); n != 0 {
		t.Fatalf("%d purged", n)
	}
}
