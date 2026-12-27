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
	"sync"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archivefs"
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

// exifTimeout bounds one exiftool command on a file of size bytes: a write
// copies the file whole, and a read of a large video walks it, so the
// limit grows with the size (2 minutes, plus a minute per 500 MB). A
// command that runs past it is killed, so a hung exiftool holds the
// engine and the folder's locks only that long. A variable for tests.
var exifTimeout = func(size int64) time.Duration {
	return 2*time.Minute + time.Duration(size/500_000_000)*time.Minute
}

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

// watchEvery is how often a file that is taking long says so in the log. A variable for tests.
var watchEvery = time.Minute

// watch logs, every watchEvery while a file of changeset id is being
// rewritten, what it is doing and for how long: a slow exiftool, a
// thumbnail waiting its turn or a slow disk never makes an apply silent.
// The function it returns sets the stage; "" stops the watch.
func (e *Engine) watch(id int64, path string) func(stage string) {
	var mu sync.Mutex
	current := "starting"
	start := time.Now()
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(watchEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				mu.Lock()
				now := current
				mu.Unlock()
				e.log.Warn("archive change: still working on a file", "changeset", id, "path", path, "stage", now,
					"for", time.Since(start).Round(time.Second))
			}
		}
	}()
	stopped := false
	return func(stage string) {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		if stage == "" {
			stopped = true
			close(done)
			return
		}
		current = stage
	}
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
	return e.fs.MoveInto(e.abs(src), e.abs(dst))
}

// applyRewrite runs one planned rewrite step (see the top of this file).
// Like applyStep, only a stop or a failure that leaves the disk unsettled
// returns an error; anything else skips the step with a reason.
func (e *Engine) applyRewrite(ctx context.Context, id, fixes int64, st catalog.ChangeStep, res *Result) error {
	stage := e.watch(id, st.From)
	defer stage("")
	skip := func(from, reason string) error {
		e.log.Warn("archive change: a step was skipped", "changeset", id, "path", st.From, "why", reason)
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
	stage("checking it against the archive index")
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
	stage("reading the original")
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
	stage("writing the shifted copy with exiftool")
	if err := e.fs.CanWrite(e.abs(tmp)); err != nil {
		return drop(moveReason(tmp, err))
	}
	sum, size, before, why, err := e.writeCopy(ctx, cs, a, st, tmp)
	if err != nil {
		return drop("Its new copy couldn't be written: " + err.Error())
	}
	if why != "" {
		return drop(why)
	}
	stage("checking the shifted copy (tags, picture, video data)")
	verified, err := e.verifyCopy(ctx, cs, a, st, tmp, sum, before)
	if err != nil {
		return drop("Its new copy couldn't be checked: " + err.Error())
	}
	if verified.Why != "" {
		if verified.Detail != "" && verified.Detail != verified.Why {
			e.log.Warn("archive change: every difference of a refused copy", "changeset", id, "path", st.From, "differences", verified.Detail)
		}
		return drop(verified.Why)
	}
	if err := e.db.SetRewriteJournal(ctx, id, st.Seq, catalog.StepPending, catalog.StepPending, qpath, sum, size, ""); err != nil {
		return err
	}
	st.NewSHA256, st.NewSize = sum, size
	if e.stop(pointCopied, st) {
		return errCrashed
	}
	stage("moving the original to quarantine and the copy into place")
	if err := e.moveInto(st.From, qpath); err != nil {
		e.log.Warn("archive change: an original was not moved to quarantine", "changeset", id, "from", st.From, "err", err)
		return drop(moveReason(qpath, err))
	}
	if e.stop(pointQuarantined, st) {
		return errCrashed
	}
	if err := e.fs.Move(e.abs(tmp), e.abs(st.To)); err != nil {
		e.log.Warn("archive change: a rewritten copy was not moved into place", "changeset", id, "to", st.To, "err", err)
		if back := e.fs.Move(e.abs(qpath), e.abs(st.From)); back != nil {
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
	if err := e.fs.Move(e.abs(st.To), e.abs(tmp)); err != nil {
		return err
	}
	return e.fs.Move(e.abs(st.QPath), e.abs(st.From))
}

// writeCopy runs exiftool to write step st's new copy at tmp, gives it the
// original's modified time and hashes it. why is a reason to refuse it.
func (e *Engine) writeCopy(ctx context.Context, cs catalog.Changeset, a Action, st catalog.ChangeStep, tmp string) (sum string, size int64, before Tags, why string, err error) {
	orig := e.abs(st.From)
	fi, err := os.Lstat(orig)
	if err != nil {
		return "", 0, nil, "", err
	}
	if err := os.Remove(e.abs(tmp)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", 0, nil, "", err // a copy an earlier attempt left
	}
	read, err := e.readTags(ctx, fi.Size(), orig)
	if err != nil {
		return "", 0, nil, "", err
	}
	before = read[0]
	args, err := a.Rewrite.Args(cs, st, before)
	if err != nil {
		return "", 0, nil, sentence(err.Error()), nil
	}
	cctx, cancel := context.WithTimeout(ctx, exifTimeout(fi.Size()))
	defer cancel()
	_, stderr, err := e.session().run(cctx, append(append([]string{}, args...), "-o", e.abs(tmp), orig))
	if err != nil {
		return "", 0, nil, "", err
	}
	ti, err := os.Lstat(e.abs(tmp))
	if errors.Is(err, fs.ErrNotExist) {
		if msg := firstError(stderr); msg != "" {
			return "", 0, nil, "exiftool couldn't rewrite it: " + msg, nil
		}
		return "", 0, nil, "exiftool found nothing to change in it.", nil
	}
	if err != nil {
		return "", 0, nil, "", err
	}
	if !ti.Mode().IsRegular() {
		return "", 0, nil, "", fmt.Errorf("%s is not a file", tmp)
	}
	if e.afterCopy != nil {
		e.afterCopy(e.abs(tmp)) // tests: as if exiftool had written this
	}
	if err := os.Chtimes(e.abs(tmp), fi.ModTime(), fi.ModTime()); err != nil {
		return "", 0, nil, "", err
	}
	sum, size, err = hashFile(e.abs(tmp))
	if err != nil {
		return "", 0, nil, "", err
	}
	if sum == st.SHA256 {
		return "", 0, nil, "exiftool found nothing to change in it.", nil
	}
	return sum, size, before, "", nil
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

// firstError is the first line of exiftool's stderr that reports an
// error ("Error: …"), or "" when there is none (warnings aren't errors).
func firstError(stderr string) string {
	for _, l := range strings.Split(stderr, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "Error") {
			return l
		}
	}
	return ""
}

// session is the apply's exiftool process (exifSession), started on first use.
func (e *Engine) session() *exifSession {
	if e.exif == nil {
		e.exif = &exifSession{cmd: e.exiftool}
	}
	return e.exif
}

// endSession stops the apply's exiftool, if it started one.
func (e *Engine) endSession() {
	if e.exif != nil {
		e.log.Info("archive change: exiftool for this change", "started", e.exif.starts, "commands", e.exif.seq)
		e.exif.close()
		e.exif = nil
	}
}

// verifyCopy reads every tag of the copy with exiftool and asks the
// action's Verify, with the original's tags read before the copy was written.
func (e *Engine) verifyCopy(ctx context.Context, cs catalog.Changeset, a Action, st catalog.ChangeStep, tmp, sum string, before Tags) (Verified, error) {
	after, err := e.readTags(ctx, st.Size, e.abs(tmp))
	if err != nil {
		return Verified{}, err
	}
	v, err := a.Rewrite.Verify(ctx, VerifyRequest{Changeset: cs, Step: st, Original: e.abs(st.From), Copy: e.abs(tmp),
		NewSHA256: sum, Before: before.Values(), After: after[0].Values(), Tags: before})
	if err != nil {
		return Verified{}, err
	}
	if v.Why == "" && v.Meta.Reader != 0 {
		v.Meta.SHA256 = sum // recorded with the new content (a zero reader: nothing to record)
	}
	return v, nil
}

// Tag is one tag exiftool read from a file: its value, and the family 0
// and family 2 groups it belongs to ("EXIF" and "Time" for
// IFD0:ModifyDate).
type Tag struct {
	Group0, Group2 string
	Value          any
}

// Tags are every tag exiftool read from a file, keyed
// "Group0:Group1:Name" ("EXIF:IFD0:ModifyDate"), without SourceFile and
// the System group (the file's name, folder and times).
type Tags map[string]Tag

// Values is t's values by key, as Verify compares them.
func (t Tags) Values() map[string]any {
	out := make(map[string]any, len(t))
	for k, v := range t {
		out[k] = v.Value
	}
	return out
}

// readTags reads every tag of files with exiftool (-j -a -G0:1:2 -n),
// through the apply's exiftool process.
func (e *Engine) readTags(ctx context.Context, size int64, files ...string) ([]Tags, error) {
	cctx, cancel := context.WithTimeout(ctx, exifTimeout(size))
	defer cancel()
	out, stderr, err := e.session().run(cctx, append(append([]string{}, TagArgs...), files...))
	if err != nil {
		return nil, err
	}
	tags, err := ParseTags(out)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, firstLine(stderr, ""))
	}
	if len(tags) != len(files) {
		return nil, fmt.Errorf("exiftool read %d files, not %d: %s", len(tags), len(files), firstLine(stderr, ""))
	}
	return tags, nil
}

// TagArgs are exiftool's arguments for the read ParseTags reads.
// -b gives binary tags (an embedded thumbnail or preview) as "base64:…",
// so Verify compares their bytes, not only their length.
var TagArgs = []string{"-j", "-a", "-b", "-G0:1:2", "-n", "-api", "LargeFileSupport=1"}

// ParseTags reads exiftool's JSON (TagArgs) into one Tags per file.
func ParseTags(out []byte) ([]Tags, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var all []map[string]any
	if err := dec.Decode(&all); err != nil {
		return nil, fmt.Errorf("exiftool read nothing: %w", err)
	}
	tags := make([]Tags, len(all))
	for i, m := range all {
		tags[i] = Tags{}
		for k, v := range m {
			if k == "SourceFile" {
				continue
			}
			// "Family0:Family1:Family2:Name"; family 1 is left out when it
			// is family 0's name ("QuickTime:Time:CreateDate").
			parts := strings.Split(k, ":")
			if len(parts) < 3 {
				continue
			}
			name, g2 := parts[len(parts)-1], parts[len(parts)-2]
			g0, g1 := parts[0], parts[0]
			if len(parts) > 3 {
				g1 = strings.Join(parts[1:len(parts)-2], ":")
			}
			if g1 == "System" {
				continue
			}
			// Keyed with family 0 too: a family 1 group can sit under two
			// family 0 groups (FLIR's maker notes and its APP1 segment),
			// and each tag must be kept and compared on its own.
			tags[i][g0+":"+g1+":"+name] = Tag{Group0: g0, Group2: g2, Value: v}
		}
	}
	return tags, nil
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
		e.log.Warn("archive change: a step was not reverted", "changeset", id, "path", st.To, "why", reason)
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
	if why, err := e.indexedAgain(ctx, st.SHA256); err != nil {
		return keep(catalog.StepDone, "It couldn't be checked: "+err.Error())
	} else if why != "" {
		return keep(catalog.StepDone, why)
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
		if errors.Is(err, archivefs.ErrBothNames) {
			return err // left undoing: settled from what is on disk
		}
		return keep(catalog.StepUndoing, moveReason(back, err))
	}
	if e.stop(pointAside, st) {
		return errCrashed
	}
	if err := e.fs.Move(e.abs(st.QPath), e.abs(st.From)); err != nil {
		e.log.Warn("archive change: an original was not moved back", "changeset", id, "to", st.From, "err", err)
		if b := e.fs.Move(e.abs(back), e.abs(st.To)); b != nil {
			return fmt.Errorf("moving the original back to %s failed: %v; and moving the edited file back failed too: %w", bare(st.From), err, b)
		}
		return keep(catalog.StepUndoing, moveReason(st.From, err))
	}
	if e.stop(pointMoved, st) {
		return errCrashed
	}
	if err := e.recordUnrewrite(ctx, id, fixes, label, st, edited.ModTime().UnixNano()); err != nil {
		e.log.Error("archive change: recording a revert of a rewrite failed; leaving it as it was", "changeset", id, "path", st.To, "err", err)
		if b := errors.Join(e.fs.Move(e.abs(st.From), e.abs(st.QPath)), e.fs.Move(e.abs(back), e.abs(st.To))); b != nil {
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

// indexedAgain says why an original with content sha can't go back: the
// catalog holds each content once, and since the change it listed this one
// again as a file of its own (the owner copied the original somewhere).
func (e *Engine) indexedAgain(ctx context.Context, sha string) (string, error) {
	found, err := e.db.AssetsByHash(ctx, []string{sha})
	if err != nil {
		return "", err
	}
	a, ok := found[sha]
	if !ok {
		return "", nil
	}
	const (
		before = "The photo as it was before the change is"
		left   = "SD2NAS can't list it twice, so this file stays as it is and its original stays in quarantine."
	)
	switch {
	case a.State == catalog.StateArchived:
		return fmt.Sprintf("%s in the archive again, at %s. %s", before, bare(a.RelPath), left), nil
	case a.State == catalog.StateStaged:
		return fmt.Sprintf("%s in Staging again, at %s. %s", before, a.RelPath, left), nil
	case a.RelPath != "":
		return fmt.Sprintf("%s listed by itself since, last seen at %s. %s", before, bare(a.RelPath), left), nil
	}
	return fmt.Sprintf("%s listed by itself since. %s", before, left), nil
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
			// Stopped between Move's link and remove: the quarantine name goes.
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
			if err := e.fs.Move(q, from); err != nil {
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
	if errors.Is(berr, fs.ErrNotExist) {
		// Nothing moved yet, if the disk is there to tell: the edited file is
		// in its place, or (someone removed it) its original is in quarantine.
		_, terr := os.Lstat(to)
		_, qerr := os.Lstat(q)
		if terr != nil && qerr != nil {
			return fmt.Errorf("neither the edited file nor its original can be seen; is the share mounted? (%v, %v)", terr, qerr)
		}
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
		if err := e.fs.Move(b, to); err != nil {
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
	return e.recordUnrewrite(ctx, cs.ID, fixesOf(cs.FindingID, st), label, st, bi.ModTime().UnixNano())
}
