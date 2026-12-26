package checks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// unmount leaves folder rel empty, as the mount point of a share that isn't
// mounted; mount puts its files back, and fails when anything was written.
func (e *env) unmount(rel string) (mount func()) {
	e.t.Helper()
	dir, away := filepath.Join(e.photos, filepath.FromSlash(rel)), filepath.Join(e.t.TempDir(), "away")
	if err := errors.Join(os.Rename(dir, away), os.Mkdir(dir, 0o755)); err != nil {
		e.t.Fatal(err)
	}
	return func() {
		e.t.Helper()
		if err := errors.Join(os.Remove(dir), os.Rename(away, dir)); err != nil {
			e.t.Fatal(err)
		}
	}
}

// inQuarantine quarantines photo Archive/2019/B/x.jpg, one of two copies.
func (e *env) inQuarantine() catalog.QuarantineFile {
	e.t.Helper()
	pic := testJPEG(e.t)
	sha := e.archive("Archive/2019/A/x.jpg", pic, 0)
	e.copyOf(sha, "Archive/2019/B/x.jpg", pic)
	e.archive("Archive/2020/y.jpg", []byte("another photo"), 0)
	e.run(CheckDuplicates)
	f := e.findings(CheckDuplicates, catalog.FindingOpen)[0]
	if res, err := e.s.Quarantine(e.t.Context(), CheckDuplicates, []Item{{ID: f.ID, Remove: []string{"Archive/2019/B/x.jpg"}}}); err != nil || res.Done != 1 {
		e.t.Fatalf("quarantine = %+v, %v", res, err)
	}
	return e.quarantined()
}

// A file restored while its share isn't mounted would be hidden by the share
// once that is back: it stays in quarantine.
func TestRestoreIntoUnmountedShare(t *testing.T) {
	for _, share := range []string{"Archive", "Archive/2019"} {
		t.Run(share, func(t *testing.T) {
			e := newEnv(t)
			q := e.inQuarantine()
			mount := e.unmount(share)
			res, err := e.s.Restore(t.Context(), []int64{q.ID})
			if err != nil || res.Done != 0 || len(res.Left) != 1 {
				t.Fatalf("restore = %+v, %v; want it left", res, err)
			}
			if why := res.Left[0].Reason; !strings.HasPrefix(why, share+" is empty") || !strings.Contains(why, "Is its share mounted?") {
				t.Errorf("reason = %q", why)
			}
			if !e.exists(q.QPath) || e.quarantined().ID != q.ID {
				t.Error("the file left quarantine")
			}
			mount()
			if res, err := e.s.Restore(t.Context(), []int64{q.ID}); err != nil || res.Done != 1 {
				t.Fatalf("once mounted: %+v, %v", res, err)
			}
			if !e.exists(q.RelPath) {
				t.Error("the file isn't back")
			}
		})
	}
}

// Restoring into a folder that's gone, because its last file went into
// quarantine or the owner removed it, makes the folder again.
func TestRestoreMakesItsFolderAgain(t *testing.T) {
	e := newEnv(t)
	q := e.inQuarantine()
	if err := os.RemoveAll(filepath.Join(e.photos, "Archive/2019/B")); err != nil {
		t.Fatal(err)
	}
	if res, err := e.s.Restore(t.Context(), []int64{q.ID}); err != nil || res.Done != 1 || !e.exists(q.RelPath) {
		t.Fatalf("restore = %+v, %v", res, err)
	}
}

// A stop left a file half-quarantined and at the next start its share isn't
// mounted: the file waits in quarantine until a start that finds the share.
func TestPendingRecoveryWaitsForTheShare(t *testing.T) {
	e := newEnv(t)
	pic := testJPEG(t)
	e.archive("Archive/b/y.jpg", []byte("another photo"), 0)
	q, a, qabs := pendingIntent(t, e, "Archive/a/x.jpg", pic)
	if err := os.Rename(a, qabs); err != nil {
		t.Fatal(err)
	}
	mount := e.unmount("Archive")
	e.service() // a start without the share
	if !e.exists(q.QPath) {
		t.Fatal("the file left quarantine")
	}
	if rows, err := e.db.PendingQuarantine(t.Context()); err != nil || len(rows) != 1 {
		t.Fatalf("pending rows = %+v, %v; want the one", rows, err)
	}
	mount()
	e.service()
	wantRecovered(t, e, q, pic)
}
