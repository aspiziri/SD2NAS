package archiveops_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
)

// unmount leaves folder rel empty, as the mount point of a share that isn't
// mounted; mount puts its files back, and fails when anything was written.
func (e *env) unmount(rel string) (mount func()) {
	e.t.Helper()
	dir, away := e.abs(rel), filepath.Join(e.t.TempDir(), "away")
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

// tree is every file in the photos share, quarantine included, by its hash.
func (e *env) tree() map[string]string {
	e.t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(e.photos, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out[p] = sha(e.t, p)
		}
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// refusedRevert reverts changeset id while share isn't mounted, and checks
// that no step went back, that every file and step is as it was, and that
// the change can still be reverted. It returns the reasons.
func (e *env) refusedRevert(id int64, share string) (why []string) {
	e.t.Helper()
	files := e.tree()
	mount := e.unmount(share)
	res, err := e.ops.Revert(e.t.Context(), id)
	if err != nil || res.Done != 0 || len(res.Skipped) == 0 || res.Changeset.State != catalog.ChangeApplied {
		e.t.Fatalf("revert without the share: %+v, %v; want every step left", res, err)
	}
	for _, st := range res.Changeset.Steps {
		if st.State != catalog.StepDone {
			e.t.Errorf("step %d is %s, want it still done", st.Seq, st.State)
		}
	}
	mount()
	if got := e.tree(); !maps.Equal(got, files) {
		e.t.Fatalf("files after the refusal:\n%v\nwant\n%v", got, files)
	}
	if st := e.ops.Stuck(); len(st) != 0 {
		e.t.Errorf("stuck: %v", st)
	}
	e.scanClean()
	for _, s := range res.Skipped {
		why = append(why, s.Reason)
	}
	e.t.Logf("%q", why)
	return why
}

func TestRevertRenameFolderIntoUnmountedShare(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	l := e.lake()
	cs, err := e.ops.Preview(ctx, checks.ActionRenameFolder, l.folderID, renameInput("2015-06-18", "Lake Chelan"))
	if err != nil {
		t.Fatal(err)
	}
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 1 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	e.refusedRevert(cs.ID, "Archive")
	e.at(renamed, lake)
	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 1 {
		t.Fatalf("once mounted: %+v, %v", res, err)
	}
	e.at(lake, renamed)
}

// The changed files are there, but the folder they go back to is a share of
// its own that isn't mounted: only the write check can notice that.
func TestRevertIntoAnotherUnmountedShare(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	for _, rel := range []string{"Archive/2019/a.jpg", "Archive/2019/b.jpg", "Archive/2019/stays.jpg", "Archive/2020/c.jpg"} {
		e.archive(rel, "content of "+rel)
	}
	input, err := json.Marshal(map[string]any{"Steps": [][2]string{
		{"Archive/2019/a.jpg", "Archive/2020/a.jpg"}, {"Archive/2019/b.jpg", "Archive/2020/b.jpg"}}})
	if err != nil {
		t.Fatal(err)
	}
	id := e.findings("test", catalog.FindingInput{Key: "k", Folder: "Archive/2019", Data: `{}`})["k"]
	cs, err := e.ops.Preview(ctx, "test_rename_files", id, input)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 2 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	e.ops = e.engine() // a new start: no folder is known from the apply
	for _, why := range e.refusedRevert(cs.ID, "Archive/2019") {
		if !strings.HasPrefix(why, "Archive/2019 is empty, but SD2NAS indexed 1 file there. Is its share mounted?") {
			t.Errorf("reason = %q", why)
		}
	}
	if res, err := e.ops.Revert(ctx, cs.ID); err != nil || res.Done != 2 {
		t.Fatalf("once mounted: %+v, %v", res, err)
	}
	e.scanClean()
	if !e.exists("Archive/2019/a.jpg") || !e.exists("Archive/2019/b.jpg") {
		t.Error("the files aren't back")
	}
}

func TestRevertShiftIntoUnmountedShare(t *testing.T) {
	for _, share := range []string{"Archive", lake} {
		t.Run(share, func(t *testing.T) {
			e := newShiftEnv(t)
			orig := e.chelan()
			cs := e.shiftGoPro()
			if res, err := e.ops.Apply(t.Context(), cs.ID); err != nil || res.Done != 4 {
				t.Fatalf("apply: %+v, %v", res, err)
			}
			e.refusedRevert(cs.ID, share)
			if res, err := e.ops.Revert(t.Context(), cs.ID); err != nil || res.Done != 4 {
				t.Fatalf("once mounted: %+v, %v", res, err)
			}
			e.back(orig)
		})
	}
}

// The share drops in the middle of a revert, with a shifted file already in
// quarantine: nothing is written into the mount point, no original is lost,
// and the next start with the share mounted finishes the revert.
func TestRevertShiftWhenTheShareDrops(t *testing.T) {
	e := newShiftEnv(t)
	orig := e.chelan()
	cs := e.shiftGoPro()
	if res, err := e.ops.Apply(t.Context(), cs.ID); err != nil || res.Done != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	var mount func()
	archiveops.SetCrash(e.ops, func(p string, st catalog.ChangeStep) bool {
		if p == "aside" && st.Seq == 2 {
			mount = e.unmount(lake)
		}
		return false
	})
	_, err := e.ops.Revert(t.Context(), cs.ID)
	t.Log(err)
	if err == nil || mount == nil {
		t.Fatalf("revert: %v; want it stopped by the share", err)
	}
	mount()
	e.originalsSafe(orig, e.steps(cs.ID), "after the share dropped")
	e.ops = e.engine()
	if got, err := e.db.Changeset(t.Context(), cs.ID); err != nil || got.State != catalog.ChangeReverted {
		t.Fatalf("after the restart: %s, %v", got.State, err)
	}
	e.back(orig)
}
