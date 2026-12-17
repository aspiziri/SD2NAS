package archiveops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// Rewrite steps (MYPR-588). A rewrite changes a file's content in place,
// for one purpose so far: shifting the capture dates of one camera's files
// (Shift times on an archive folder). For each file:
//
//  1. pending: journalled with the quarantine path its original goes to;
//  2. exiftool writes a new copy next to the original (a dot file the
//     indexer skips), its modified time set to the original's;
//  3. the action's Verify compares the copy with the original; a copy it
//     refuses is deleted and the step skipped;
//  4. the copy's hash and size are journalled (copied);
//  5. the original moves into quarantine, never over anything (quarantined);
//  6. the copy moves to To, the original's place or its new name (moved);
//  7. the catalog records it all in one transaction (done): the paths, the
//     content change (the old fingerprints and ingest history follow the
//     new hash), its header data, and the original's quarantine row.
//
// A stop anywhere is settled at the next start by what is on disk: the
// original is put back at From and the copy removed, so the step is
// planned again and the change is rolled back like any interrupted change.
// The original is always at From or in quarantine, never lost.
//
// Revert: the edited file goes to quarantine (aside), the original comes
// back from quarantine to From (moved), and the catalog follows (undone).
// It refuses when the file changed since, or its original was purged.

// rewriteTimeout bounds one exiftool run: a large video is copied whole.
const rewriteTimeout = 30 * time.Minute

// canRewrite checks that a plan's rewrite steps can run: the action says
// how, and exiftool is there.
func (e *Engine) canRewrite(a Action, steps []Step) error {
	for _, s := range steps {
		if s.Op != catalog.OpRewrite {
			continue
		}
		if a.Rewrite == nil {
			return fmt.Errorf("archiveops: action %q plans rewrites but has no Rewrite", a.ID)
		}
		if _, err := exec.LookPath(e.exiftool); err != nil {
			return Refuse("exiftool isn't available, so SD2NAS can't rewrite files: %v.", err)
		}
		return nil
	}
	return nil
}

// room says why the rewrites still planned in steps don't fit ("" = they
// do): each keeps its original in quarantine, so the share needs their
// size free above the free-space reserve.
func (e *Engine) room(ctx context.Context, steps []catalog.ChangeStep) (string, error) {
	var need uint64
	for _, st := range steps {
		if st.Op == catalog.OpRewrite && st.State == catalog.StepPlanned {
			need += uint64(st.Size)
		}
	}
	return e.roomFor(ctx, need)
}

func (e *Engine) roomFor(ctx context.Context, need uint64) (string, error) {
	if need == 0 || e.freeSpace == nil {
		return "", nil
	}
	set, err := e.db.Settings(ctx)
	if err != nil {
		return "", err
	}
	free, err := e.freeSpace(e.photos)
	if err != nil {
		return "", err
	}
	switch {
	case free < set.ReserveBytes:
		return fmt.Sprintf("The new copies need %s while the originals are kept in quarantine, and only %s is free: less than the %s free-space reserve (Settings).",
			gb(need), gb(free), gb(set.ReserveBytes)), nil
	case free < need+set.ReserveBytes:
		return fmt.Sprintf("The new copies need %s while the originals are kept in quarantine, and only %s is free above the %s free-space reserve (Settings).",
			gb(need), gb(free-set.ReserveBytes), gb(set.ReserveBytes)), nil
	}
	return "", nil
}

// gb words a byte count for the owner.
func gb(n uint64) string {
	switch {
	case n >= 1_000_000_000:
		return strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64) + " GB"
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + " MB"
	}
	return strconv.FormatFloat(float64(n)/1e3, 'f', 0, 64) + " KB"
}

// checkRewrite is check for a rewrite step. Forward: From is its asset's
// own path (no other copy of its content is in the archive), on disk as
// the catalog has it, holding what the step expects (or, with freeze,
// recorded), and To is free when the file is renamed. Back: To holds the
// new content as the catalog has it, the original is in quarantine with
// its size, and From is free when the file was renamed.
func (e *Engine) checkRewrite(ctx context.Context, st *catalog.ChangeStep, forward, freeze bool) (string, error) {
	src := st.From
	if !forward {
		src = st.To
	}
	fi, err := os.Lstat(e.abs(src))
	switch {
	case errors.Is(err, fs.ErrNotExist) && !forward:
		return e.movedSince(ctx, st)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("%s isn't there any more.", bare(src)), nil
	case err != nil:
		return "", err
	case !fi.Mode().IsRegular():
		return fmt.Sprintf("%s is no longer a file.", bare(src)), nil
	}
	p, err := e.db.ArchivePathAt(ctx, src)
	if errors.Is(err, catalog.ErrNotFound) {
		return fmt.Sprintf("The archive index doesn't list %s. Run the archive scan, then try again.", bare(src)), nil
	}
	if err != nil {
		return "", err
	}
	if p.State != catalog.StateArchived {
		return fmt.Sprintf("%s is another copy of a file in the archive. Remove the duplicate first.", bare(src)), nil
	}
	if fi.Size() != p.Size || fi.ModTime().UnixNano() != p.Mtime {
		return fmt.Sprintf("%s isn't as the archive index has it. Run the archive scan, then try again.", bare(src)), nil
	}
	copies, err := e.db.ArchiveCopiesOf(ctx, p.SHA256)
	if err != nil {
		return "", err
	}
	if len(copies) > 0 {
		return fmt.Sprintf("Another copy of %s is in the archive at %s. Remove the duplicate first.", bare(src), bare(copies[0].RelPath)), nil
	}
	switch {
	case forward && freeze:
		st.SHA256, st.Size, st.Files = p.SHA256, p.Size, 1
	case forward && (p.SHA256 != st.SHA256 || p.Size != st.Size):
		return fmt.Sprintf("%s changed since the preview. Open the dialog again.", bare(src)), nil
	case !forward && (p.SHA256 != st.NewSHA256 || p.Size != st.NewSize):
		return fmt.Sprintf("%s changed since it was shifted, so it is left as it is.", bare(src)), nil
	}
	if !forward {
		qi, err := os.Lstat(e.abs(st.QPath))
		if err != nil || !qi.Mode().IsRegular() || qi.Size() != st.Size {
			return fmt.Sprintf("Its original isn't in quarantine any more (%s), so it can't go back.", st.QPath), nil
		}
	}
	if st.To == st.From {
		return "", nil
	}
	if forward {
		return e.free(ctx, st.From, st.To, false)
	}
	return e.free(ctx, st.To, st.From, false)
}

// movedSince words why a done rewrite can't go back when its file isn't
// at To: the catalog says where its content went (a later Rename folder,
// or a file rename), so the owner knows to revert that change first.
func (e *Engine) movedSince(ctx context.Context, st *catalog.ChangeStep) (string, error) {
	found, err := e.db.AssetsByHash(ctx, []string{st.NewSHA256})
	if err != nil {
		return "", err
	}
	if a, ok := found[st.NewSHA256]; ok && a.State == catalog.StateArchived && a.RelPath != "" && a.RelPath != st.To {
		return fmt.Sprintf("%s was moved to %s after this change (by a later change such as Rename folder, or by hand). Revert that change first, then this one.",
			bare(st.To), bare(a.RelPath)), nil
	}
	return fmt.Sprintf("%s isn't there any more.", bare(st.To)), nil
}

// tempPath is where step st's new copy is written: a dot file next to the
// original (the indexer skips dot files), named for the changeset and the
// step, with the original's extension (exiftool writes by type).
func tempPath(id int64, st catalog.ChangeStep) string {
	dir, name := path.Split(st.From)
	return fmt.Sprintf("%s.sd2nas-%d-%d%s", dir, id, st.Seq, path.Ext(name))
}

// quarantineFor is a free quarantine path for archive file rel:
// Quarantine/<day>/<rel below Archive/>, with -1, -2 … when taken.
func (e *Engine) quarantineFor(rel string) (string, error) {
	base := catalog.QuarantineRoot + e.now().Local().Format("2006-01-02") + "/" + strings.TrimPrefix(rel, catalog.ArchiveRoot)
	dir, name := path.Split(base)
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 0; n < 10000; n++ {
		p := base
		if n > 0 {
			p = fmt.Sprintf("%s%s-%d%s", dir, stem, n, ext)
		}
		if _, err := os.Lstat(e.abs(p)); errors.Is(err, fs.ErrNotExist) {
			return p, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free name for %s in quarantine", rel)
}

// quarantinePath reports whether q is a clean local path below the quarantine folder.
func quarantinePath(q string) bool {
	return strings.HasPrefix(q, catalog.QuarantineRoot) && path.Clean(q) == q && filepath.IsLocal(filepath.FromSlash(q)) && !strings.Contains(q, "\\")
}

// moveInto moves file src to dst (below the photos root), making dst's
// folder first, never over anything.
func (e *Engine) moveInto(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(e.abs(dst)), 0o777); err != nil {
		return err
	}
	return MoveNoReplace(e.abs(src), e.abs(dst))
}

// applyRewrite runs one planned rewrite step (see the top of this file).
// Like applyStep, only a stop or a failure that leaves the disk unsettled
// returns an error; anything else skips the step with a reason.
func (e *Engine) applyRewrite(ctx context.Context, id, fixes int64, st catalog.ChangeStep, res *Result) error {
	skip := func(from, reason string) error {
		res.Skipped = append(res.Skipped, Skip{From: st.From, To: st.To, Reason: reason})
		return e.db.SetStepState(ctx, id, st.Seq, from, catalog.StepSkipped, reason)
	}
	cs, err := e.db.Changeset(ctx, id)
	if err != nil {
		return err
	}
	a, ok := e.actions[cs.Action]
	if !ok || a.Rewrite == nil {
		return skip(catalog.StepPlanned, "SD2NAS no longer knows how to rewrite this file.")
	}
	why, err := e.checkRewrite(ctx, &st, true, false)
	if err != nil {
		return skip(catalog.StepPlanned, "It couldn't be checked: "+err.Error())
	}
	if why != "" {
		return skip(catalog.StepPlanned, why)
	}
	// Size and modified time can stay the same through an edit (exiftool
	// -P over SMB): the original's bytes are checked before it moves, so
	// what goes to quarantine is exactly the content the catalog records.
	if sum, _, err := hashFile(e.abs(st.From)); err != nil {
		return skip(catalog.StepPlanned, "It couldn't be read: "+err.Error())
	} else if sum != st.SHA256 {
		return skip(catalog.StepPlanned, fmt.Sprintf("%s changed since the archive scan read it (its content isn't what the index has). Run the archive scan, then try again.", bare(st.From)))
	}
	if why, err := e.roomFor(ctx, uint64(st.Size)); err != nil || why != "" {
		if err != nil {
			why = "The free space couldn't be checked: " + err.Error()
		}
		return skip(catalog.StepPlanned, why)
	}
	qpath, err := e.quarantineFor(st.From)
	if err != nil {
		return skip(catalog.StepPlanned, "No place in quarantine: "+err.Error())
	}
	if err := e.db.SetRewriteJournal(ctx, id, st.Seq, catalog.StepPlanned, catalog.StepPending, qpath, "", 0, ""); err != nil {
		return err
	}
	st.QPath = qpath
	if e.stop(pointPending, st) {
		return errCrashed
	}
	tmp := tempPath(id, st)
	drop := func(reason string) error {
		if err := os.Remove(e.abs(tmp)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			e.log.Error("archive change: remove a rewrite's copy", "path", tmp, "err", err)
		}
		return skip(catalog.StepPending, reason)
	}
	sum, size, why, err := e.writeCopy(ctx, cs, a, st, tmp)
	if err != nil {
		return drop("Its new copy couldn't be written: " + err.Error())
	}
	if why != "" {
		e.log.Warn("archive change: a rewritten copy was refused", "changeset", id, "path", st.From, "why", why)
		return drop(why)
	}
	verified, err := e.verifyCopy(ctx, cs, a, st, tmp, sum)
	if err != nil {
		return drop("Its new copy couldn't be checked: " + err.Error())
	}
	if verified.Why != "" {
		e.log.Warn("archive change: a rewritten copy was refused", "changeset", id, "path", st.From, "why", verified.Why)
		return drop(verified.Why)
	}
	if err := e.db.SetRewriteJournal(ctx, id, st.Seq, catalog.StepPending, catalog.StepPending, qpath, sum, size, ""); err != nil {
		return err
	}
	st.NewSHA256, st.NewSize = sum, size
	if e.stop(pointCopied, st) {
		return errCrashed
	}
	if err := e.moveInto(st.From, qpath); err != nil {
		e.log.Warn("archive change: an original was not moved to quarantine", "changeset", id, "from", st.From, "err", err)
		return drop(moveReason(qpath, err))
	}
	if e.stop(pointQuarantined, st) {
		return errCrashed
	}
	if err := MoveNoReplace(e.abs(tmp), e.abs(st.To)); err != nil {
		e.log.Warn("archive change: a rewritten copy was not moved into place", "changeset", id, "to", st.To, "err", err)
		if back := MoveNoReplace(e.abs(qpath), e.abs(st.From)); back != nil {
			// Left pending: the next start puts the original back.
			return fmt.Errorf("moving the copy to %s failed: %v; and moving the original back failed too: %w", bare(st.To), err, back)
		}
		return drop(moveReason(st.To, err))
	}
	if e.stop(pointMoved, st) {
		return errCrashed
	}
	rw := catalog.Rewritten{Changeset: id, Seq: st.Seq, Label: a.Rewrite.Label, From: st.From, To: st.To, SHA256: st.SHA256,
		Size: st.Size, NewSHA256: sum, NewSize: size, QPath: qpath, Capture: verified.Capture, Meta: verified.Meta, At: e.now()}
	if fi, err := os.Lstat(e.abs(st.To)); err == nil {
		rw.Mtime = fi.ModTime().UnixNano()
	}
	if err := e.db.RecordRewrite(ctx, rw, e.rewrite, fixes); err != nil {
		e.log.Error("archive change: recording a rewrite failed; putting the original back", "changeset", id, "path", st.From, "err", err)
		if back := e.unswap(st, tmp); back != nil {
			return fmt.Errorf("%w; and putting the original back failed: %v", err, back)
		}
		reason := "The archive index couldn't record it, so the original was put back: " + err.Error()
		if errors.Is(err, catalog.ErrPathTaken) {
			reason = fmt.Sprintf("The archive index still lists files at %s, so the original was put back. Run the archive scan, then try again.", bare(st.To))
		}
		return drop(reason)
	}
	res.Done++
	e.log.Info("archive change: rewrote a file", "changeset", id, "from", st.From, "to", st.To, "sha256", sum, "original", qpath)
	if e.stop(pointDone, st) {
		return errCrashed
	}
	return nil
}

// unswap undoes a rewrite whose copy is in place but not recorded: the
// copy at To moves back to tmp (dropped by the caller) and the original
// comes back from quarantine.
func (e *Engine) unswap(st catalog.ChangeStep, tmp string) error {
	if err := MoveNoReplace(e.abs(st.To), e.abs(tmp)); err != nil {
		return err
	}
	return MoveNoReplace(e.abs(st.QPath), e.abs(st.From))
}

// writeCopy runs exiftool to write step st's new copy at tmp, gives it the
// original's modified time and hashes it. why is a reason to refuse it.
func (e *Engine) writeCopy(ctx context.Context, cs catalog.Changeset, a Action, st catalog.ChangeStep, tmp string) (sum string, size int64, why string, err error) {
	args, err := a.Rewrite.Args(cs, st)
	if err != nil {
		return "", 0, "", err
	}
	orig := e.abs(st.From)
	fi, err := os.Lstat(orig)
	if err != nil {
		return "", 0, "", err
	}
	if err := os.Remove(e.abs(tmp)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", 0, "", err // a copy an earlier attempt left
	}
	cctx, cancel := context.WithTimeout(ctx, rewriteTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, e.exiftool, append(append([]string{}, args...), "-o", e.abs(tmp), orig)...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return "", 0, "exiftool couldn't rewrite it: " + strings.TrimSpace(firstLine(out.String(), err.Error())), nil
	}
	ti, err := os.Lstat(e.abs(tmp))
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0, "exiftool found nothing to change in it.", nil
	}
	if err != nil {
		return "", 0, "", err
	}
	if !ti.Mode().IsRegular() {
		return "", 0, "", fmt.Errorf("%s is not a file", tmp)
	}
	if err := os.Chtimes(e.abs(tmp), fi.ModTime(), fi.ModTime()); err != nil {
		return "", 0, "", err
	}
	sum, size, err = hashFile(e.abs(tmp))
	if err != nil {
		return "", 0, "", err
	}
	if sum == st.SHA256 {
		return "", 0, "exiftool found nothing to change in it.", nil
	}
	return sum, size, "", nil
}

// firstLine is the first non-empty line of s, else def.
func firstLine(s, def string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return def
}

// verifyCopy reads every tag of the original and of the copy with
// exiftool and asks the action's Verify.
func (e *Engine) verifyCopy(ctx context.Context, cs catalog.Changeset, a Action, st catalog.ChangeStep, tmp, sum string) (Verified, error) {
	tags, err := e.readTags(ctx, e.abs(st.From), e.abs(tmp))
	if err != nil {
		return Verified{}, err
	}
	v, err := a.Rewrite.Verify(ctx, VerifyRequest{Changeset: cs, Step: st, Original: e.abs(st.From), Copy: e.abs(tmp),
		NewSHA256: sum, Before: tags[0], After: tags[1]})
	if err != nil {
		return Verified{}, err
	}
	if v.Why == "" && v.Meta.Reader != 0 {
		v.Meta.SHA256 = sum // recorded with the new content (a zero reader: nothing to record)
	}
	return v, nil
}

// readTags reads every tag of files with exiftool (-j -a -G1 -n), keyed
// "Group:Tag", without SourceFile and the System group (the file's name,
// folder and times).
func (e *Engine) readTags(ctx context.Context, files ...string) ([]map[string]any, error) {
	cctx, cancel := context.WithTimeout(ctx, rewriteTimeout)
	defer cancel()
	args := append([]string{"-j", "-a", "-G1", "-n", "-api", "LargeFileSupport=1"}, files...)
	cmd := exec.CommandContext(cctx, e.exiftool, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("exiftool: %s", firstLine(stderr.String(), err.Error()))
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var all []map[string]any
	if err := dec.Decode(&all); err != nil {
		return nil, fmt.Errorf("exiftool: %w", err)
	}
	if len(all) != len(files) {
		return nil, fmt.Errorf("exiftool read %d files, not %d", len(all), len(files))
	}
	for _, m := range all {
		delete(m, "SourceFile")
		for k := range m {
			if strings.HasPrefix(k, "System:") {
				delete(m, k)
			}
		}
	}
	return all, nil
}

// hashFile is the SHA-256 and size of file p.
func hashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// revertRewrite moves one done rewrite back: the edited file goes to
// quarantine, the original comes back from quarantine, and the catalog
// follows. A step that can't go back stays done, with the reason.
func (e *Engine) revertRewrite(ctx context.Context, id, fixes int64, st catalog.ChangeStep, res *Result) error {
	keep := func(from, reason string) error {
		res.Skipped = append(res.Skipped, Skip{From: st.To, To: st.From, Reason: reason})
		return e.db.SetStepState(ctx, id, st.Seq, from, catalog.StepDone, reason)
	}
	if !quarantinePath(st.QPath) {
		return keep(catalog.StepDone, "Its original's place in quarantine isn't recorded, so it can't go back.")
	}
	why, err := e.checkRewrite(ctx, &st, false, false)
	if err != nil {
		return keep(catalog.StepDone, "It couldn't be checked: "+err.Error())
	}
	if why != "" {
		return keep(catalog.StepDone, why)
	}
	if ok, err := e.db.QuarantinedBy(ctx, id, st.QPath); err != nil {
		return keep(catalog.StepDone, "It couldn't be checked: "+err.Error())
	} else if !ok {
		return keep(catalog.StepDone, "Its original was purged from quarantine, so it can't go back.")
	}
	if sum, _, err := hashFile(e.abs(st.QPath)); err != nil {
		return keep(catalog.StepDone, "Its original in quarantine couldn't be read: "+err.Error())
	} else if sum != st.SHA256 {
		return keep(catalog.StepDone, "Its original in quarantine changed, so it is left as it is.")
	}
	label := ""
	if cs, err := e.db.Changeset(ctx, id); err == nil {
		if a, ok := e.actions[cs.Action]; ok && a.Rewrite != nil {
			label = a.Rewrite.Label
		}
	}
	if label == "" {
		return keep(catalog.StepDone, "SD2NAS no longer knows this change, so it can't go back.")
	}
	back, err := e.quarantineFor(st.To)
	if err != nil {
		return keep(catalog.StepDone, "No place in quarantine: "+err.Error())
	}
	if err := e.db.SetRewriteJournal(ctx, id, st.Seq, catalog.StepDone, catalog.StepUndoing, st.QPath, st.NewSHA256, st.NewSize, back); err != nil {
		return err
	}
	st.BackQPath = back
	if e.stop(pointPending, st) {
		return errCrashed
	}
	edited, err := os.Lstat(e.abs(st.To))
	if err != nil {
		return keep(catalog.StepUndoing, "It couldn't be read: "+err.Error())
	}
	if err := e.moveInto(st.To, back); err != nil {
		e.log.Warn("archive change: an edited file was not moved to quarantine", "changeset", id, "from", st.To, "err", err)
		return keep(catalog.StepUndoing, moveReason(back, err))
	}
	if e.stop(pointAside, st) {
		return errCrashed
	}
	if err := MoveNoReplace(e.abs(st.QPath), e.abs(st.From)); err != nil {
		e.log.Warn("archive change: an original was not moved back", "changeset", id, "to", st.From, "err", err)
		if b := MoveNoReplace(e.abs(back), e.abs(st.To)); b != nil {
			return fmt.Errorf("moving the original back to %s failed: %v; and moving the edited file back failed too: %w", bare(st.From), err, b)
		}
		return keep(catalog.StepUndoing, moveReason(st.From, err))
	}
	if e.stop(pointMoved, st) {
		return errCrashed
	}
	if err := e.recordUnrewrite(ctx, id, fixes, label, st, edited.ModTime().UnixNano()); err != nil {
		e.log.Error("archive change: recording a revert of a rewrite failed; leaving it as it was", "changeset", id, "path", st.To, "err", err)
		if b := errors.Join(MoveNoReplace(e.abs(st.From), e.abs(st.QPath)), MoveNoReplace(e.abs(back), e.abs(st.To))); b != nil {
			return fmt.Errorf("%w; and moving the files back failed: %v", err, b)
		}
		return keep(catalog.StepUndoing, "The archive index couldn't record it, so it was left as it is: "+err.Error())
	}
	res.Done++
	res.wentBack(st.Seq)
	e.log.Info("archive change reverted: a rewritten file is back", "changeset", id, "path", st.From, "edited", back)
	if e.stop(pointDone, st) {
		return errCrashed
	}
	return nil
}

// recordUnrewrite records a reverted rewrite whose files are where the
// revert put them; editedMtime is the edited file's modified time.
func (e *Engine) recordUnrewrite(ctx context.Context, id, fixes int64, label string, st catalog.ChangeStep, editedMtime int64) error {
	fi, err := os.Lstat(e.abs(st.From))
	if err != nil {
		return err
	}
	return e.db.RecordUnrewrite(ctx, catalog.Unrewritten{Changeset: id, Seq: st.Seq, Label: label, From: st.From, To: st.To,
		SHA256: st.SHA256, Size: st.Size, Mtime: fi.ModTime().UnixNano(), NewSHA256: st.NewSHA256, NewSize: st.NewSize,
		NewMtime: editedMtime, QPath: st.QPath, BackQPath: st.BackQPath, At: e.now()}, e.rewrite, fixes)
}

// settleRewrite settles a rewrite step a stop interrupted, from what is on
// disk. Pending (applying): whatever stage it reached, the original goes
// back to From and the copy is removed, so the step is planned again.
// Undoing (reverting): when the original is back at From the revert is
// recorded; otherwise the edited file goes back to To and the step is done
// again. false when the disk shows something it can't account for.
func (e *Engine) settleRewrite(ctx context.Context, cs catalog.Changeset, st catalog.ChangeStep) bool {
	if !archivePath(st.From) || !archivePath(st.To) || st.QPath != "" && !quarantinePath(st.QPath) ||
		st.BackQPath != "" && !quarantinePath(st.BackQPath) {
		e.log.Error("archive change: a rewrite step has a path outside its folders", "changeset", cs.ID, "seq", st.Seq)
		return false
	}
	var err error
	if st.State == catalog.StepPending {
		err = e.settleRewriteApply(ctx, cs.ID, st)
	} else {
		err = e.settleRewriteRevert(ctx, cs, st)
	}
	if err != nil {
		e.log.Error("archive change: an interrupted rewrite can't be settled; it stays as it is", "changeset", cs.ID,
			"from", st.From, "to", st.To, "qpath", st.QPath, "err", err)
		return false
	}
	return true
}

func (e *Engine) settleRewriteApply(ctx context.Context, id int64, st catalog.ChangeStep) error {
	tmp := e.abs(tempPath(id, st))
	from, to := e.abs(st.From), e.abs(st.To)
	if st.QPath != "" {
		q := e.abs(st.QPath)
		qi, qerr := os.Lstat(q)
		fi, ferr := os.Lstat(from)
		switch {
		case errors.Is(qerr, fs.ErrNotExist): // the original never left From
		case qerr != nil:
			return qerr
		case ferr == nil && os.SameFile(qi, fi):
			// Stopped between MoveNoReplace's link and remove: the quarantine name goes.
			if err := os.Remove(q); err != nil {
				return err
			}
		default:
			// The original is in quarantine. What is at To is the copy:
			// still linked to tmp, or (tmp gone) holding the journalled hash.
			if st.To != st.From && ferr == nil {
				return fmt.Errorf("%s is taken, and its original is in quarantine", st.From)
			}
			if ti, terr := os.Lstat(to); terr == nil {
				mi, merr := os.Lstat(tmp)
				switch {
				case merr == nil && os.SameFile(ti, mi):
				default:
					sum, _, err := hashFile(to)
					if err != nil {
						return err
					}
					if st.NewSHA256 == "" || sum != st.NewSHA256 {
						return fmt.Errorf("%s isn't the rewritten copy, and its original is in quarantine", st.To)
					}
				}
				if err := os.Remove(to); err != nil {
					return err
				}
			} else if !errors.Is(terr, fs.ErrNotExist) {
				return terr
			}
			if err := MoveNoReplace(q, from); err != nil {
				return err
			}
			e.log.Warn("archive change: put back an original a stop left in quarantine", "changeset", id, "path", st.From)
		}
	}
	if _, err := os.Lstat(from); err != nil {
		return fmt.Errorf("the original isn't at %s: %w", st.From, err)
	}
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return e.db.SetStepState(ctx, id, st.Seq, catalog.StepPending, catalog.StepPlanned, "")
}

func (e *Engine) settleRewriteRevert(ctx context.Context, cs catalog.Changeset, st catalog.ChangeStep) error {
	if st.BackQPath == "" {
		return e.db.SetStepState(ctx, cs.ID, st.Seq, catalog.StepUndoing, catalog.StepDone, "")
	}
	b, from, to, q := e.abs(st.BackQPath), e.abs(st.From), e.abs(st.To), e.abs(st.QPath)
	bi, berr := os.Lstat(b)
	if errors.Is(berr, fs.ErrNotExist) { // nothing moved yet
		return e.db.SetStepState(ctx, cs.ID, st.Seq, catalog.StepUndoing, catalog.StepDone, "")
	}
	if berr != nil {
		return berr
	}
	if ti, err := os.Lstat(to); err == nil && os.SameFile(bi, ti) {
		// Stopped while the edited file moved aside: its quarantine name goes.
		if err := os.Remove(b); err != nil {
			return err
		}
		return e.db.SetStepState(ctx, cs.ID, st.Seq, catalog.StepUndoing, catalog.StepDone, "")
	}
	fi, ferr := os.Lstat(from)
	qi, qerr := os.Lstat(q)
	switch {
	case ferr == nil && qerr == nil && os.SameFile(fi, qi):
		if err := os.Remove(q); err != nil {
			return err
		}
	case ferr == nil && errors.Is(qerr, fs.ErrNotExist): // the original is back
	case errors.Is(ferr, fs.ErrNotExist) && qerr == nil:
		// The original is still in quarantine: the edited file goes back.
		if err := MoveNoReplace(b, to); err != nil {
			return err
		}
		e.log.Warn("archive change: put an edited file back that a stop left in quarantine", "changeset", cs.ID, "path", st.To)
		return e.db.SetStepState(ctx, cs.ID, st.Seq, catalog.StepUndoing, catalog.StepDone, "")
	default:
		return fmt.Errorf("the original is neither at %s nor in quarantine (%v, %v)", st.From, ferr, qerr)
	}
	label := ""
	if a, ok := e.actions[cs.Action]; ok && a.Rewrite != nil {
		label = a.Rewrite.Label
	}
	if label == "" {
		return fmt.Errorf("action %q no longer rewrites", cs.Action)
	}
	return e.recordUnrewrite(ctx, cs.ID, cs.FindingID, label, st, bi.ModTime().UnixNano())
}
