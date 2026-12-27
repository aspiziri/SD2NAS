package archiveops_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// shareName names a share that drops: the whole photos share, Archive/, or a
// folder in it.
func shareName(rel string) string {
	if rel == "" {
		return "the whole share"
	}
	return rel
}

// dropAt drops share once, at stage of the move is picks. mount puts it back,
// and fails when anything was written under its mount point.
func (e *env) dropAt(share, stage string, is func(src, dst string) bool) (mount func()) {
	var back func()
	archiveops.SetAtMove(e.ops, func(at, src, dst string) {
		if back == nil && at == stage && is(src, dst) {
			back = e.unmount(share)
		}
	})
	return func() {
		e.t.Helper()
		if back == nil {
			e.t.Fatal("the share never dropped")
		}
		back()
	}
}

// finishRevert checks how a revert that share dropped in ended (res, err),
// mounts the share, and finishes the revert as the owner is told to: by a
// restart when it was interrupted, else by another Revert.
func (e *env) finishRevert(id int64, res archiveops.Result, err error, mount func()) {
	e.t.Helper()
	ctx := e.t.Context()
	e.t.Logf("done %d, %v, skipped %+v, warning %q", res.Done, err, res.Skipped, res.Warning)
	cs, derr := e.db.Changeset(ctx, id)
	if derr != nil {
		e.t.Fatal(derr)
	}
	stuck := slices.Contains(e.ops.Stuck(), id)
	if stuck != (cs.State == catalog.ChangeReverting) || stuck != (err != nil) {
		e.t.Fatalf("stuck %v, state %s, error %v: they don't agree", stuck, cs.State, err)
	}
	if !stuck {
		mount()
		if res, err := e.ops.Revert(ctx, id); err != nil || len(res.Skipped) != 0 {
			e.t.Fatalf("revert again: %+v, %v", res, err)
		}
		return
	}
	want := fmt.Sprintf("change %d was interrupted. Check that the archive's share is mounted, then restart SD2NAS to finish it. If this message stays, see the log.", id)
	if !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), want) {
		e.t.Errorf("the revert says %v, want %q", err, want)
	}
	if _, err := e.ops.Revert(ctx, id); !errors.Is(err, archiveops.ErrRefused) || !strings.Contains(err.Error(), want) {
		e.t.Errorf("Revert again says %v, want %q", err, want)
	}
	// Restarted too early, it stays interrupted.
	e.ops = e.engine()
	if !slices.Contains(e.ops.Stuck(), id) {
		e.t.Error("restarted without the share, the change is no longer listed as interrupted")
	}
	mount()
	e.ops = e.engine()
	if cs, err := e.db.Changeset(ctx, id); err != nil || cs.State != catalog.ChangeReverted {
		e.t.Fatalf("after the restart: %s, %v; want it reverted", cs.State, err)
	}
}

// once checks that no file is left under a second name nobody lists.
func (e *env) once() {
	e.t.Helper()
	at := map[string]string{}
	for p, sum := range e.tree() {
		if o, ok := at[sum]; ok {
			e.t.Errorf("one file at both %s and %s", o, p)
		}
		at[sum] = p
	}
}

// The Reviewer's case and its neighbours: a share drops just before, during
// or just after one of the two moves that put a shifted file back.
func TestRevertShiftWhenTheShareDropsInAMove(t *testing.T) {
	for _, share := range []string{"", "Archive", lake} {
		for _, move := range []string{"edited file aside", "original back"} {
			for _, stage := range []string{"before", "landed", "after"} {
				t.Run(shareName(share)+", "+move+", "+stage, func(t *testing.T) {
					e := newShiftEnv(t)
					orig := e.chelan()
					cs := e.shiftGoPro()
					if res, err := e.ops.Apply(t.Context(), cs.ID); err != nil || res.Done != 4 {
						t.Fatalf("apply: %+v, %v", res, err)
					}
					st := e.steps(cs.ID)[1]
					mount := e.dropAt(share, stage, func(src, dst string) bool {
						if move == "original back" {
							return src == e.abs(st.QPath)
						}
						return src == e.abs(st.To)
					})
					res, err := e.ops.Revert(t.Context(), cs.ID)
					e.finishRevert(cs.ID, res, err, func() {
						mount()
						e.originalsSafe(orig, e.steps(cs.ID), "once mounted")
					})
					e.back(orig)
					e.once()
				})
			}
		}
	}
}

// The same for the one move that puts a renamed file back.
func TestRevertRenameWhenTheShareDropsInAMove(t *testing.T) {
	for _, share := range []string{"", "Archive", "Archive/X"} {
		for _, stage := range []string{"before", "landed", "after"} {
			t.Run(shareName(share)+", "+stage, func(t *testing.T) {
				e := newEnv(t)
				ctx := t.Context()
				for _, n := range []string{"a", "b", "c", "stays"} {
					e.archive("Archive/X/"+n+".jpg", "content of "+n)
				}
				id := e.findings("test", catalog.FindingInput{Key: "k", Folder: "Archive/X", Data: `{}`})["k"]
				in, err := json.Marshal(map[string]any{"Steps": [][2]string{{"Archive/X/a.jpg", "Archive/X/a2.jpg"},
					{"Archive/X/b.jpg", "Archive/X/b2.jpg"}, {"Archive/X/c.jpg", "Archive/X/c2.jpg"}}})
				must(t, err)
				before := e.tree()
				cs, err := e.ops.Preview(ctx, "test_rename_files", id, in)
				must(t, err)
				if res, err := e.ops.Apply(ctx, cs.ID); err != nil || res.Done != 3 {
					t.Fatalf("apply: %+v, %v", res, err)
				}
				mount := e.dropAt(share, stage, func(src, _ string) bool { return src == e.abs("Archive/X/b2.jpg") })
				res, err := e.ops.Revert(ctx, cs.ID)
				e.finishRevert(cs.ID, res, err, mount)
				after := e.tree()
				for p, sum := range before {
					if after[p] != sum {
						t.Errorf("%s isn't back", p)
					}
				}
				for _, n := range []string{"a2", "b2", "c2"} {
					if e.exists("Archive/X/" + n + ".jpg") {
						t.Errorf("%s.jpg is still there", n)
					}
				}
				if st := e.ops.Stuck(); len(st) != 0 {
					t.Errorf("stuck: %v", st)
				}
				e.scanClean()
				e.once()
			})
		}
	}
}

// An interrupted revert whose files the owner sorted out by hand isn't
// listed as interrupted for ever.
func TestInterruptedRevertWithTheEditedFileDeleted(t *testing.T) {
	e := newShiftEnv(t)
	e.chelan()
	cs := e.shiftGoPro()
	if res, err := e.ops.Apply(t.Context(), cs.ID); err != nil || res.Done != 4 {
		t.Fatalf("apply: %+v, %v", res, err)
	}
	st := e.steps(cs.ID)[1]
	archiveops.SetCrash(e.ops, func(p string, s catalog.ChangeStep) bool { return p == "pending" && s.Seq == st.Seq })
	if _, err := e.ops.Revert(t.Context(), cs.ID); !errors.Is(err, archiveops.ErrCrashed) {
		t.Fatalf("revert: %v, want it stopped", err)
	}
	must(t, os.Remove(e.abs(st.To)))
	e.ops = e.engine()
	if got := e.ops.Stuck(); len(got) != 0 {
		t.Fatalf("stuck = %v", got)
	}
	if !e.exists(st.QPath) {
		t.Error("the original left quarantine")
	}
}
