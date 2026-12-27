package archiveops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archivefs"
	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// Skip is a step that didn't run, and why.
type Skip struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// Result is what an apply or a revert did.
type Result struct {
	Changeset catalog.Changeset `json:"changeset"`
	Done      int               `json:"done"`    // steps applied (or reverted)
	Skipped   []Skip            `json:"skipped"` // steps that no longer held
	Warning   string            `json:"warning,omitempty"`

	back map[int]bool // the steps this revert moved back (and Done counts), by seq
}

// wentBack records that this revert moved step seq back.
func (r *Result) wentBack(seq int) {
	if r.back == nil {
		r.back = map[int]bool{}
	}
	r.back[seq] = true
}

// forwardAgain records that step seq moved forward again: if this revert
// had moved it back, Done no longer counts it.
func (r *Result) forwardAgain(seq int) {
	if r.back[seq] {
		delete(r.back, seq)
		r.Done--
	}
}

// Apply runs planned changeset id exactly as previewed. Each step is
// checked again just before it runs; one that no longer holds is skipped
// and reported, never planned again, and so is the rest of its group. The
// finding is fixed once a step is done.
func (e *Engine) Apply(ctx context.Context, id int64) (Result, error) {
	if err := e.requireEnabled(ctx); err != nil {
		return Result{}, err
	}
	e.lockFor("apply", id)
	defer e.mu.Unlock()
	cs, err := e.db.Changeset(ctx, id)
	if errors.Is(err, catalog.ErrNotFound) {
		return Result{}, Refuse("This preview is gone. Open the dialog again.")
	}
	if err != nil {
		return Result{}, err
	}
	if cs.State != catalog.ChangePlanned {
		return Result{}, Refuse("This change was applied already.")
	}
	a, ok := e.actions[cs.Action]
	if !ok {
		return Result{}, Refuse("SD2NAS no longer knows this change. Open the dialog again.")
	}
	if on, err := a.enabled(ctx); err != nil {
		return Result{}, err
	} else if !on {
		return Result{}, Refuse("%s is switched off.", a.Title)
	}
	release, err := e.begin(cs)
	if err != nil {
		return Result{}, err
	}
	defer release()
	ctx = context.WithoutCancel(ctx) // a closed request must not stop a change half way
	if a.Recheck != nil {
		why, err := a.Recheck(ctx, cs)
		if err != nil {
			return Result{}, err
		}
		if why != "" {
			return Result{}, Refuse("%s", why)
		}
	}
	if why, err := e.room(ctx, cs.Steps); err != nil {
		return Result{}, err
	} else if why != "" {
		return Result{}, Refuse("%s", why)
	}
	if err := e.db.SetChangesetState(ctx, id, catalog.ChangePlanned, catalog.ChangeApplying); err != nil {
		return Result{}, err
	}
	e.log.Info("archive change: applying", "changeset", id, "action", cs.Action, "title", cs.Title, "steps", len(cs.Steps))
	defer e.endSession() // rewrite steps share one exiftool process
	res := Result{Skipped: []Skip{}}
	for _, g := range groups(cs.Steps) {
		if err := e.applyGroup(ctx, id, cs.FindingID, g, &res); err != nil {
			return res, e.failed(ctx, id, err)
		}
	}
	out, err := e.finishApply(ctx, id, res)
	if err != nil {
		return out, e.failed(ctx, id, err)
	}
	return out, nil
}

// fixesOf is the finding step st fixes, whose stored paths its moves leave
// as they are: its own when a change fixes several (MYPR-608), else the
// changeset's, fixes.
func fixesOf(fixes int64, st catalog.ChangeStep) int64 {
	if st.FindingID != 0 {
		return st.FindingID
	}
	return fixes
}

// lockFor takes the engine's lock for an apply or revert of changeset id,
// saying in the log when it has to wait for another change first: an
// apply that waits there is otherwise silent.
func (e *Engine) lockFor(what string, id int64) {
	if e.mu.TryLock() {
		return
	}
	e.log.Warn("archive change: waiting for another change to finish", "changeset", id, "for", what)
	start := time.Now()
	e.mu.Lock()
	e.log.Info("archive change: the other change finished", "changeset", id, "for", what, "waited", time.Since(start).Round(time.Second))
}

// failed settles changeset id after an apply or revert failed part way (a
// catalog failure, not a stop), as the next start would, so it doesn't stay
// applying or reverting while index passes run.
func (e *Engine) failed(ctx context.Context, id int64, err error) error {
	if errors.Is(err, errCrashed) {
		return err
	}
	e.log.Error("archive change failed part way; settling it now", "changeset", id, "err", err)
	cs, gerr := e.db.Changeset(ctx, id)
	if gerr != nil {
		e.markStuck(id)
		return errors.Join(err, gerr)
	}
	if cs.State != catalog.ChangeApplying && cs.State != catalog.ChangeReverting {
		return err
	}
	if serr := e.settleChangeset(ctx, cs); serr != nil {
		e.markStuck(id)
		return errors.Join(err, serr)
	}
	return err
}

// begin marks the engine applying, refuses while an index pass or a check
// runs (each works from the paths it read at its start, and a check would
// store its findings with the old paths over the engine's rewrite; both
// wait before reading while we apply, so one side always sees the other),
// and takes the folder locks of every step's paths.
func (e *Engine) begin(cs catalog.Changeset) (release func(), err error) {
	e.applying.Store(true)
	ok := false
	defer func() {
		if !ok {
			e.applying.Store(false)
		}
	}()
	if e.scanning != nil && e.scanning() {
		return nil, busy("The archive scan is running. Try again when it finishes.")
	}
	if e.checking != nil {
		switch e.checking() {
		case CheckRunning:
			return nil, busy("A check is running. Try again when it finishes.")
		case CheckQueued:
			return nil, busy("A check is queued to run. Try again when it finishes, or take it off the queue on the Checks page.")
		case CheckPaused:
			return nil, busy("A check is paused. Resume it or stop it on the Checks page, then try again.")
		case CheckWaiting:
			return nil, busy("A check is waiting for an import or promote to finish. Try again when the check has finished.")
		}
	}
	var names []string
	for _, st := range cs.Steps {
		for _, p := range []string{st.From, st.To} {
			if e.held != nil && e.held(p) {
				return nil, busy("A promote is writing into %s. Try again when it finishes.", bare(p))
			}
			names = append(names, lockNames(p, st.Dir)...)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	unlock := func() {}
	if e.lock != nil && len(names) > 0 {
		if unlock, err = e.lock(names); err != nil {
			return nil, busy("Another change is using this folder (a promote, or a move into quarantine). Try again in a moment.")
		}
	}
	ok = true
	return func() { unlock(); e.applying.Store(false) }, nil
}

// lockNames are the archive folder names whose locks cover rel: every
// folder from the one right below Archive/ down to rel's own folder, and
// rel itself when it is a folder. A promote target can be any of them, and
// name locks only clash on the exact name.
func lockNames(rel string, dir bool) []string {
	parts := strings.Split(strings.TrimPrefix(rel, catalog.ArchiveRoot), "/")
	n := len(parts)
	if dir {
		n++
	}
	var out []string
	for i := 1; i < n; i++ {
		out = append(out, catalog.ArchiveRoot+strings.Join(parts[:i], "/"))
	}
	return out
}

func (e *Engine) stop(point string, st catalog.ChangeStep) bool {
	return e.crash != nil && e.crash(point, st)
}

// move renames src to dst, never over anything.
func (e *Engine) move(src, dst string, dir bool) error {
	if dir {
		return e.fs.MoveDir(e.abs(src), e.abs(dst))
	}
	return e.fs.Move(e.abs(src), e.abs(dst))
}

// moveReason words a failed move for the owner.
func moveReason(dst string, err error) string {
	var empty *archivefs.EmptyError
	switch {
	case errors.As(err, &empty):
		return empty.Error()
	case errors.Is(err, archivefs.ErrTaken):
		return fmt.Sprintf("Something appeared at %s just before the move.", bare(dst))
	case errors.Is(err, syscall.EXDEV):
		return "It would move to another disk, which SD2NAS doesn't do."
	}
	return "It couldn't be moved: " + err.Error()
}

// groups splits steps into runs that go together: a group's steps, or a step on its own.
func groups(steps []catalog.ChangeStep) [][]catalog.ChangeStep {
	var out [][]catalog.ChangeStep
	for i := 0; i < len(steps); {
		j := i + 1
		if g := steps[i].Group; g != 0 {
			for j < len(steps) && steps[j].Group == g {
				j++
			}
		}
		out = append(out, steps[i:j])
		i = j
	}
	return out
}

// partner words why a step of a group didn't run: the other step (at
// path), which couldn't, and why.
func partner(path, why string, revert bool) string {
	if revert {
		return fmt.Sprintf("It goes with %s, which can't go back: %s", bare(path), why)
	}
	return fmt.Sprintf("It goes with %s, which can't be renamed: %s", bare(path), why)
}

// applyGroup runs a group's planned steps together: each is checked first,
// and if one no longer holds, none runs. A step that fails to move after
// the others did (something appeared in its way) puts them back.
func (e *Engine) applyGroup(ctx context.Context, id, fixes int64, g []catalog.ChangeStep, res *Result) error {
	if len(g) == 1 {
		return e.applyStep(ctx, id, fixes, g[0], res)
	}
	for i := range g {
		st := g[i]
		why, err := e.check(ctx, &st, true, false)
		if err != nil {
			why = "It couldn't be checked: " + err.Error()
		}
		if why == "" {
			continue
		}
		for _, o := range g {
			reason := why
			if o.Seq != st.Seq {
				reason = partner(st.From, why, false)
			}
			e.log.Warn("archive change: a step was skipped", "changeset", id, "path", o.From, "why", reason)
			res.Skipped = append(res.Skipped, Skip{From: o.From, To: o.To, Reason: reason})
			if err := e.db.SetStepState(ctx, id, o.Seq, catalog.StepPlanned, catalog.StepSkipped, reason); err != nil {
				return err
			}
		}
		return nil
	}
	for i, st := range g {
		done, skipped := res.Done, len(res.Skipped)
		if err := e.applyStep(ctx, id, fixes, st, res); err != nil {
			return err
		}
		if res.Done > done || len(res.Skipped) == skipped {
			continue
		}
		why := res.Skipped[len(res.Skipped)-1].Reason
		for _, o := range g[i+1:] {
			reason := partner(st.From, why, false)
			e.log.Warn("archive change: a step was skipped", "changeset", id, "path", o.From, "why", reason)
			res.Skipped = append(res.Skipped, Skip{From: o.From, To: o.To, Reason: reason})
			if err := e.db.SetStepState(ctx, id, o.Seq, catalog.StepPlanned, catalog.StepSkipped, reason); err != nil {
				return err
			}
		}
		for k := i - 1; k >= 0; k-- {
			o := g[k]
			var back Result
			if err := e.revertStep(ctx, id, fixes, o, &back); err != nil {
				return err
			}
			if back.Done == 1 {
				res.Done--
				res.Skipped = append(res.Skipped, Skip{From: o.From, To: o.To, Reason: partner(st.From, why, false) + " So it was put back."})
				continue
			}
			e.log.Error("archive change: a step of a group couldn't be put back after its partner failed", "changeset", id,
				"from", o.From, "to", o.To, "partner", st.From, "why", back.Skipped)
			res.Skipped = append(res.Skipped, back.Skipped...)
		}
		return nil
	}
	return nil
}

// applyStep runs one planned step: check, journal as pending, move, then
// record the paths and the step as done in one transaction. Only a stop
// (or a catalog failure after a move that can't be moved back) returns an
// error; anything else skips the step with a reason.
func (e *Engine) applyStep(ctx context.Context, id, fixes int64, st catalog.ChangeStep, res *Result) error {
	fixes = fixesOf(fixes, st)
	if st.Op == catalog.OpRewrite {
		return e.applyRewrite(ctx, id, fixes, st, res)
	}
	skip := func(from, reason string) error {
		e.log.Warn("archive change: a step was skipped", "changeset", id, "path", st.From, "why", reason)
		res.Skipped = append(res.Skipped, Skip{From: st.From, To: st.To, Reason: reason})
		return e.db.SetStepState(ctx, id, st.Seq, from, catalog.StepSkipped, reason)
	}
	why, err := e.check(ctx, &st, true, false)
	if err != nil {
		return skip(catalog.StepPlanned, "It couldn't be checked: "+err.Error())
	}
	if why != "" {
		return skip(catalog.StepPlanned, why)
	}
	if err := e.db.SetStepState(ctx, id, st.Seq, catalog.StepPlanned, catalog.StepPending, ""); err != nil {
		return err
	}
	if e.stop(pointPending, st) {
		return errCrashed
	}
	if err := e.move(st.From, st.To, st.Dir); err != nil {
		e.log.Warn("archive change: a step was not moved", "changeset", id, "from", st.From, "to", st.To, "err", err)
		return skip(catalog.StepPending, moveReason(st.To, err))
	}
	if e.stop(pointMoved, st) {
		return errCrashed
	}
	if err := e.db.MoveStepPaths(ctx, id, st.Seq, st.From, st.To, st.Dir, catalog.StepPending, catalog.StepDone, e.rewrite, fixes); err != nil {
		if back := e.move(st.To, st.From, st.Dir); back != nil {
			// Left pending: the next start sees it moved and records it.
			e.log.Error("archive change: recording a move failed, and moving it back failed too", "changeset", id,
				"from", st.From, "to", st.To, "err", err, "back", back)
			return fmt.Errorf("%w; and moving %s back failed: %v", err, bare(st.To), back)
		}
		e.log.Error("archive change: recording a move failed; it was moved back", "changeset", id, "from", st.From, "err", err)
		reason := "The archive index couldn't record it, so it was moved back: " + err.Error()
		if errors.Is(err, catalog.ErrPathTaken) {
			reason = fmt.Sprintf("The archive index still lists files at %s, so it was moved back. Run the archive scan, then try again.", bare(st.To))
		}
		return skip(catalog.StepPending, reason)
	}
	res.Done++
	e.log.Info("archive change", "changeset", id, "from", st.From, "to", st.To)
	if e.stop(pointDone, st) {
		return errCrashed
	}
	return nil
}

// finishApply ends an applying changeset: applied (and its finding fixed)
// when a step is done, with the undo log written; skipped when none is.
func (e *Engine) finishApply(ctx context.Context, id int64, res Result) (Result, error) {
	cs, err := e.db.Changeset(ctx, id)
	if err != nil {
		return res, err
	}
	to := catalog.ChangeSkipped
	if slices.ContainsFunc(cs.Steps, func(s catalog.ChangeStep) bool { return s.State == catalog.StepDone }) {
		to = catalog.ChangeApplied
	}
	if err := e.db.FinishChangeset(ctx, id, catalog.ChangeApplying, to, e.now()); err != nil {
		return res, err
	}
	e.log.Info("archive change: finished", "changeset", id, "state", to, "done", res.Done, "skipped", len(res.Skipped))
	if cs, err = e.db.Changeset(ctx, id); err != nil {
		return res, err
	}
	if e.stop(pointFinished, catalog.ChangeStep{}) {
		return res, errCrashed
	}
	if to == catalog.ChangeApplied {
		if err := e.logApplied(ctx, &cs); err != nil {
			res.Warning = "The undo log couldn't be written (" + err.Error() + "). Revert still works from the Fixed tab, and SD2NAS tries again at its next start."
		}
	}
	res.Changeset = cs
	e.notify()
	return res, nil
}

// logApplied writes applied changeset cs's undo log and records where.
func (e *Engine) logApplied(ctx context.Context, cs *catalog.Changeset) error {
	rel, err := e.writeLog(*cs, false)
	if err != nil {
		e.log.Error("archive change: write the undo log", "changeset", cs.ID, "err", err)
		return err
	}
	if err := e.db.SetChangesetLog(ctx, cs.ID, rel); err != nil {
		e.log.Error("archive change: record the undo log", "changeset", cs.ID, "log", rel, "err", err)
		return err
	}
	cs.Log = rel
	return nil
}

// Revert undoes applied changeset id, newest step first. A step whose
// result has changed or moved since, or whose old place is taken, is left
// as it is and reported; Revert stays available for it.
func (e *Engine) Revert(ctx context.Context, id int64) (Result, error) {
	if err := e.requireEnabled(ctx); err != nil {
		return Result{}, err
	}
	e.lockFor("revert", id)
	defer e.mu.Unlock()
	cs, err := e.db.Changeset(ctx, id)
	if errors.Is(err, catalog.ErrNotFound) {
		return Result{}, ErrNotFound
	}
	if err != nil {
		return Result{}, err
	}
	switch cs.State {
	case catalog.ChangeApplied:
	case catalog.ChangeReverted:
		return Result{}, Refuse("This change was reverted already.")
	default:
		if e.isStuck(id) {
			return Result{}, Refuse("%s", Interrupted(id))
		}
		return Result{}, Refuse("This change isn't applied, so there is nothing to revert.")
	}
	release, err := e.begin(cs)
	if err != nil {
		return Result{}, err
	}
	defer release()
	ctx = context.WithoutCancel(ctx)
	if err := e.db.SetChangesetState(ctx, id, catalog.ChangeApplied, catalog.ChangeReverting); err != nil {
		return Result{}, err
	}
	e.log.Info("archive change: reverting", "changeset", id, "action", cs.Action, "title", cs.Title, "steps", len(cs.Steps))
	res := Result{Skipped: []Skip{}}
	if err := e.revertSteps(ctx, cs, &res); err != nil {
		return res, e.revertFailed(ctx, id, err)
	}
	out, err := e.finishRevert(ctx, id, res)
	if err != nil {
		return out, e.revertFailed(ctx, id, err)
	}
	return out, nil
}

// revertFailed is failed for a revert. When that couldn't settle it, the
// owner is told what will (the log has err).
func (e *Engine) revertFailed(ctx context.Context, id int64, err error) error {
	err = e.failed(ctx, id, err)
	if e.isStuck(id) {
		return Refuse("%s", Interrupted(id))
	}
	return err
}

// revertSteps undoes cs's done steps, newest first. A group's done steps
// go back together: if one can't, none does.
func (e *Engine) revertSteps(ctx context.Context, cs catalog.Changeset, res *Result) error {
	gs := groups(cs.Steps)
	for i := len(gs) - 1; i >= 0; i-- {
		var done []catalog.ChangeStep
		for _, st := range gs[i] {
			if st.State == catalog.StepDone {
				done = append(done, st)
			}
		}
		if len(done) > 1 {
			if why, held := e.groupHeld(ctx, done); held != nil {
				for _, o := range done {
					reason := why
					if o.Seq != held.Seq {
						reason = partner(held.To, why, true)
					}
					res.Skipped = append(res.Skipped, Skip{From: o.To, To: o.From, Reason: reason})
					if err := e.db.SetStepState(ctx, cs.ID, o.Seq, catalog.StepDone, catalog.StepDone, reason); err != nil {
						return err
					}
				}
				continue
			}
		}
		for k := len(done) - 1; k >= 0; k-- {
			before, skipped := res.Done, len(res.Skipped)
			if err := e.revertStep(ctx, cs.ID, cs.FindingID, done[k], res); err != nil {
				return err
			}
			if res.Done > before || len(res.Skipped) == skipped {
				continue
			}
			// done[k] couldn't go back (something appeared in its way after
			// the checks): the group stays where the change put it.
			if err := e.keepGroup(ctx, cs, done, k, res.Skipped[len(res.Skipped)-1].Reason, res); err != nil {
				return err
			}
			break
		}
	}
	return e.rejoinGroups(ctx, cs.ID, cs.FindingID, res)
}

// rejoinGroups moves forward again the undone steps of any group whose
// other steps stayed done (a stop during keepGroup's redo, or a redo that
// couldn't move then), so no group is left split: a step of a group goes
// back only with the rest of it.
func (e *Engine) rejoinGroups(ctx context.Context, id, fixes int64, res *Result) error {
	cs, err := e.db.Changeset(ctx, id)
	if err != nil {
		return err
	}
	for _, g := range groups(cs.Steps) {
		var held *catalog.ChangeStep
		for i := range g {
			if g[i].State == catalog.StepDone {
				held = &g[i]
				break
			}
		}
		if held == nil || len(g) < 2 {
			continue
		}
		reason := fmt.Sprintf("It goes with %s, which stayed where the change put it.", bare(held.To))
		for _, st := range g {
			if st.State != catalog.StepUndone {
				continue
			}
			ok, err := e.redoStep(ctx, id, fixes, st, reason)
			if err != nil {
				return err
			}
			if ok {
				res.forwardAgain(st.Seq)
				res.Skipped = append(res.Skipped, Skip{From: st.To, To: st.From, Reason: reason + " So it was moved forward again."})
				continue
			}
			e.log.Error("archive change: a group stays split: a step couldn't follow its partner forward again", "changeset", id,
				"from", st.From, "to", st.To, "partner", held.To)
		}
	}
	return nil
}

// keepGroup leaves a group where the change put it after its step done[k]
// failed to go back for why: the steps that went back already (done[k+1:],
// newest first) move forward again, and those not tried yet stay, each
// with the reason.
func (e *Engine) keepGroup(ctx context.Context, cs catalog.Changeset, done []catalog.ChangeStep, k int, why string, res *Result) error {
	reason := partner(done[k].To, why, true)
	for _, o := range done[k+1:] {
		ok, err := e.redoStep(ctx, cs.ID, cs.FindingID, o, reason)
		if err != nil {
			return err
		}
		if ok {
			res.forwardAgain(o.Seq)
			res.Skipped = append(res.Skipped, Skip{From: o.To, To: o.From, Reason: reason + " So it was moved forward again."})
			continue
		}
		e.log.Error("archive change: a step of a group went back, and couldn't follow its partner forward again", "changeset", cs.ID,
			"from", o.From, "to", o.To, "partner", done[k].To)
		res.Skipped = append(res.Skipped, Skip{From: o.To, To: o.From, Reason: reason + " It went back by itself, and couldn't be moved forward again."})
	}
	for _, o := range done[:k] {
		res.Skipped = append(res.Skipped, Skip{From: o.To, To: o.From, Reason: reason})
		if err := e.db.SetStepState(ctx, cs.ID, o.Seq, catalog.StepDone, catalog.StepDone, reason); err != nil {
			return err
		}
	}
	return nil
}

// redoStep moves an undone step forward again (From to To), journalled as
// redoing, with the catalog in step as applyStep does, and records it done
// with reason. false: it couldn't (it stays undone, and the log says why).
// A stop part way is settled at the next start: redoing becomes done if it
// moved, undone if not, and revertSteps then rejoins the group.
func (e *Engine) redoStep(ctx context.Context, id, fixes int64, st catalog.ChangeStep, reason string) (bool, error) {
	fixes = fixesOf(fixes, st)
	why, err := e.check(ctx, &st, true, false)
	if err != nil || why != "" {
		e.log.Warn("archive change: a step can't move forward again", "changeset", id, "from", st.From, "why", why, "err", err)
		return false, nil
	}
	if err := e.db.SetStepState(ctx, id, st.Seq, catalog.StepUndone, catalog.StepRedoing, ""); err != nil {
		return false, err
	}
	if e.stop(pointPending, st) {
		return false, errCrashed
	}
	if err := e.move(st.From, st.To, st.Dir); err != nil {
		e.log.Warn("archive change: a step was not moved forward again", "changeset", id, "from", st.From, "err", err)
		return false, e.db.SetStepState(ctx, id, st.Seq, catalog.StepRedoing, catalog.StepUndone, "")
	}
	if e.stop(pointMoved, st) {
		return false, errCrashed
	}
	if err := e.db.MoveStepPaths(ctx, id, st.Seq, st.From, st.To, st.Dir, catalog.StepRedoing, catalog.StepDone, e.rewrite, fixes); err != nil {
		if back := e.move(st.To, st.From, st.Dir); back != nil {
			return false, fmt.Errorf("%w; and moving %s back failed: %v", err, bare(st.To), back)
		}
		return false, e.db.SetStepState(ctx, id, st.Seq, catalog.StepRedoing, catalog.StepUndone, "")
	}
	return true, e.db.SetStepState(ctx, id, st.Seq, catalog.StepDone, catalog.StepDone, reason)
}

// groupHeld checks a group's done steps before they go back: the first one
// that can't, and why; nil when they all can.
func (e *Engine) groupHeld(ctx context.Context, done []catalog.ChangeStep) (string, *catalog.ChangeStep) {
	for i := range done {
		st := done[i]
		why, err := e.check(ctx, &st, false, false)
		if err != nil {
			why = "It couldn't be checked: " + err.Error()
		}
		if why != "" {
			return why, &done[i]
		}
	}
	return "", nil
}

// revertStep moves one done step back: check, journal as undoing, move,
// then record the paths and the step as undone in one transaction. A step
// that can't go back stays done, with the reason.
func (e *Engine) revertStep(ctx context.Context, id, fixes int64, st catalog.ChangeStep, res *Result) error {
	fixes = fixesOf(fixes, st)
	if st.Op == catalog.OpRewrite {
		return e.revertRewrite(ctx, id, fixes, st, res)
	}
	keep := func(from, reason string) error {
		e.log.Warn("archive change: a step was not reverted", "changeset", id, "path", st.To, "why", reason)
		res.Skipped = append(res.Skipped, Skip{From: st.To, To: st.From, Reason: reason})
		return e.db.SetStepState(ctx, id, st.Seq, from, catalog.StepDone, reason)
	}
	why, err := e.check(ctx, &st, false, false)
	if err != nil {
		return keep(catalog.StepDone, "It couldn't be checked: "+err.Error())
	}
	if why != "" {
		return keep(catalog.StepDone, why)
	}
	if err := e.db.SetStepState(ctx, id, st.Seq, catalog.StepDone, catalog.StepUndoing, ""); err != nil {
		return err
	}
	if e.stop(pointPending, st) {
		return errCrashed
	}
	if err := e.move(st.To, st.From, st.Dir); err != nil {
		e.log.Warn("archive change: a step was not moved back", "changeset", id, "from", st.To, "to", st.From, "err", err)
		if errors.Is(err, archivefs.ErrBothNames) {
			return err // left undoing: settled from what is on disk
		}
		return keep(catalog.StepUndoing, moveReason(st.From, err))
	}
	if e.stop(pointMoved, st) {
		return errCrashed
	}
	if err := e.db.MoveStepPaths(ctx, id, st.Seq, st.To, st.From, st.Dir, catalog.StepUndoing, catalog.StepUndone, e.rewrite, fixes); err != nil {
		if back := e.move(st.From, st.To, st.Dir); back != nil {
			e.log.Error("archive change: recording a revert failed, and moving it back failed too", "changeset", id,
				"from", st.To, "to", st.From, "err", err, "back", back)
			return fmt.Errorf("%w; and moving %s back failed: %v", err, bare(st.From), back)
		}
		reason := "The archive index couldn't record it, so it was left as it is: " + err.Error()
		if errors.Is(err, catalog.ErrPathTaken) {
			reason = fmt.Sprintf("The archive index lists files at %s, so it was left as it is. Run the archive scan, then try again.", bare(st.From))
		}
		return keep(catalog.StepUndoing, reason)
	}
	res.Done++
	res.wentBack(st.Seq)
	e.log.Info("archive change reverted", "changeset", id, "from", st.To, "to", st.From)
	if e.stop(pointDone, st) {
		return errCrashed
	}
	return nil
}

// finishRevert ends a reverting changeset: reverted (its finding open
// again) when no step is still done, else applied again, with the steps
// that stayed and why (a change that fixed several findings opens again
// each whose step went back).
func (e *Engine) finishRevert(ctx context.Context, id int64, res Result) (Result, error) {
	cs, err := e.db.Changeset(ctx, id)
	if err != nil {
		return res, err
	}
	state := catalog.ChangeReverted
	if slices.ContainsFunc(cs.Steps, func(s catalog.ChangeStep) bool { return s.State == catalog.StepDone }) {
		state = catalog.ChangeApplied
		err = e.db.RevertedPart(ctx, id, e.now()) // a finding whose own file is back opens again
	} else {
		err = e.db.FinishChangeset(ctx, id, catalog.ChangeReverting, catalog.ChangeReverted, e.now())
	}
	if err != nil {
		return res, err
	}
	e.log.Info("archive change: revert finished", "changeset", id, "state", state, "reverted", res.Done, "not_reverted", len(res.Skipped))
	if cs, err = e.db.Changeset(ctx, id); err != nil {
		return res, err
	}
	if res.Done > 0 {
		if _, err := e.writeLog(cs, true); err != nil {
			e.log.Error("archive change: write the revert log", "changeset", id, "err", err)
			res.Warning = "The revert log couldn't be written (" + err.Error() + ")."
		}
	}
	res.Changeset = cs
	e.notify()
	return res, nil
}

// recover finishes what a stop left: each pending (or undoing) step is
// looked up on disk and recorded as moved or not; then an applying
// changeset with every step run is finished as applied, and one with steps
// that never ran is rolled back, so it ends fully applied or fully reverted.
// A reverting changeset is reverted the rest of the way.
func (e *Engine) recover(ctx context.Context) error {
	open, err := e.db.ChangesetsInState(ctx, catalog.ChangeApplying, catalog.ChangeReverting)
	if err != nil {
		return err
	}
	for _, cs := range open {
		if err := e.settleChangeset(ctx, cs); err != nil {
			return err
		}
	}
	// Every applied change has its undo log (safety rule 7), even one a
	// stop interrupted between applying and writing it.
	unlogged, err := e.db.AppliedWithoutLog(ctx)
	if err != nil {
		return err
	}
	for _, cs := range unlogged {
		if err := e.logApplied(ctx, &cs); err == nil {
			e.log.Warn("archive change: wrote the undo log a stop left unwritten", "changeset", cs.ID, "log", cs.Log)
		}
	}
	return nil
}

// settleChangeset finishes an applying or reverting changeset that was
// interrupted (a stop, or a failure part way): see recover. One with a step
// that can't be settled is left as it is and listed by Stuck.
func (e *Engine) settleChangeset(ctx context.Context, cs catalog.Changeset) error {
	stuck := false
	for _, st := range cs.Steps {
		if st.Op == catalog.OpRewrite && (st.State == catalog.StepPending || st.State == catalog.StepUndoing) {
			stuck = !e.settleRewrite(ctx, cs, st) || stuck
			continue
		}
		switch st.State {
		case catalog.StepPending:
			stuck = !e.settle(ctx, cs.ID, cs.FindingID, st, true) || stuck
		case catalog.StepUndoing:
			stuck = !e.settle(ctx, cs.ID, cs.FindingID, st, false) || stuck
		case catalog.StepRedoing:
			stuck = !e.settle(ctx, cs.ID, cs.FindingID, st, true) || stuck
		}
	}
	if stuck {
		e.log.Error("archive change: a stop left a step that can't be settled; the change stays as it is until it is sorted out by hand",
			"changeset", cs.ID, "state", cs.State)
		e.markStuck(cs.ID)
		return nil
	}
	cs, err := e.db.Changeset(ctx, cs.ID)
	if err != nil {
		return err
	}
	res := Result{Skipped: []Skip{}}
	if cs.State == catalog.ChangeReverting {
		if err := e.revertSteps(ctx, cs, &res); err != nil {
			return err
		}
		if _, err := e.finishRevert(ctx, cs.ID, res); err != nil {
			return err
		}
		e.log.Warn("archive change: finished a revert a stop interrupted", "changeset", cs.ID)
		return nil
	}
	// A group left with done and skipped steps (a stop while applyGroup put
	// a step back after its partner was skipped) goes back whole, as a
	// group with steps that never ran does.
	if err := e.unsplit(ctx, cs); err != nil {
		return err
	}
	if cs, err = e.db.Changeset(ctx, cs.ID); err != nil {
		return err
	}
	if !slices.ContainsFunc(cs.Steps, func(s catalog.ChangeStep) bool { return s.State == catalog.StepPlanned }) {
		if _, err := e.finishApply(ctx, cs.ID, res); err != nil {
			return err
		}
		e.log.Warn("archive change: finished a change a stop interrupted after its last step", "changeset", cs.ID)
		return nil
	}
	// Steps never ran: undo the ones that did.
	if err := e.revertSteps(ctx, cs, &res); err != nil {
		return err
	}
	if cs, err = e.db.Changeset(ctx, cs.ID); err != nil {
		return err
	}
	switch {
	case slices.ContainsFunc(cs.Steps, func(s catalog.ChangeStep) bool { return s.State == catalog.StepDone }):
		_, err = e.finishApply(ctx, cs.ID, res) // a step that can't go back: keep what is done, with its undo log
	case res.Done > 0:
		err = e.db.FinishChangeset(ctx, cs.ID, catalog.ChangeApplying, catalog.ChangeReverted, e.now())
	default:
		err = e.db.FinishChangeset(ctx, cs.ID, catalog.ChangeApplying, catalog.ChangeSkipped, e.now())
	}
	if err != nil {
		return err
	}
	e.log.Warn("archive change: a stop interrupted a change; what it had done was undone", "changeset", cs.ID, "undone", res.Done)
	return nil
}

// unsplit moves back the done steps of each of applying changeset cs's
// groups that also has skipped steps: a group is applied whole or not at
// all. A step that can't go back stays done, with the reason (and Revert
// later brings it back by itself).
func (e *Engine) unsplit(ctx context.Context, cs catalog.Changeset) error {
	for _, g := range groups(cs.Steps) {
		if len(g) < 2 || !slices.ContainsFunc(g, func(s catalog.ChangeStep) bool { return s.State == catalog.StepSkipped }) {
			continue
		}
		for k := len(g) - 1; k >= 0; k-- {
			if g[k].State != catalog.StepDone {
				continue
			}
			var back Result
			if err := e.revertStep(ctx, cs.ID, cs.FindingID, g[k], &back); err != nil {
				return err
			}
			if back.Done == 1 {
				e.log.Warn("archive change: put back a step whose partner was skipped, which a stop left done", "changeset", cs.ID, "from", g[k].From)
			} else {
				e.log.Error("archive change: a group stays split: a step whose partner was skipped couldn't go back", "changeset", cs.ID,
					"from", g[k].From, "to", g[k].To, "why", back.Skipped)
			}
		}
	}
	return nil
}

// settle records whether an interrupted step's move happened: moved, it is
// recorded (done, or undone for a revert); not moved, it goes back to
// planned (or done). false when the disk shows neither.
func (e *Engine) settle(ctx context.Context, id, fixes int64, st catalog.ChangeStep, forward bool) bool {
	fixes = fixesOf(fixes, st)
	src, dst := st.From, st.To
	journal, moved, notMoved := catalog.StepPending, catalog.StepDone, catalog.StepPlanned
	if st.State == catalog.StepRedoing { // a step that went back, following its group forward again
		journal, notMoved = catalog.StepRedoing, catalog.StepUndone
	}
	if !forward {
		src, dst = st.To, st.From
		journal, moved, notMoved = catalog.StepUndoing, catalog.StepUndone, catalog.StepDone
	}
	if !archivePath(src) || !archivePath(dst) {
		e.log.Error("archive change: a step has a path outside Archive/", "changeset", id, "seq", st.Seq)
		return false
	}
	si, serr := os.Lstat(e.abs(src))
	di, derr := os.Lstat(e.abs(dst))
	var err error
	switch {
	case errors.Is(serr, fs.ErrNotExist) && derr == nil:
		err = e.db.MoveStepPaths(ctx, id, st.Seq, src, dst, st.Dir, journal, moved, e.rewrite, fixes)
	case serr == nil && errors.Is(derr, fs.ErrNotExist):
		err = e.db.SetStepState(ctx, id, st.Seq, journal, notMoved, "")
	case serr == nil && derr == nil && !st.Dir && os.SameFile(si, di):
		// Stopped between Move's link and remove: the second name goes.
		if err = os.Remove(e.abs(dst)); err == nil {
			err = e.db.SetStepState(ctx, id, st.Seq, journal, notMoved, "")
		}
	default:
		e.log.Error("archive change: an interrupted step is in neither place", "changeset", id, "from", src, "to", dst,
			"src", serr, "dst", derr)
		return false
	}
	if err != nil {
		e.log.Error("archive change: settle an interrupted step", "changeset", id, "from", src, "to", dst, "err", err)
		return false
	}
	e.log.Warn("archive change: settled a step a stop interrupted", "changeset", id, "from", src, "to", dst,
		"moved", errors.Is(serr, fs.ErrNotExist))
	return true
}
