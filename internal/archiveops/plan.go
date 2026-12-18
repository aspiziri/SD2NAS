package archiveops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/staging"
)

// maxSteps bounds one changeset: one folder's files at most.
const maxSteps = 20_000

// Preview plans action actionID on finding findingID of the action's check
// with the owner's input, checks every step against the disk and the
// catalog, and stores the plan frozen (planned): Apply runs exactly it.
func (e *Engine) Preview(ctx context.Context, actionID string, findingID int64, input json.RawMessage) (catalog.Changeset, error) {
	a, f, err := e.actionOn(ctx, actionID, findingID)
	if err != nil {
		return catalog.Changeset{}, err
	}
	plan, err := a.Plan(ctx, PlanRequest{Finding: f, Input: input})
	if err != nil {
		return catalog.Changeset{}, err
	}
	if len(plan.Steps) == 0 {
		return catalog.Changeset{}, Refuse("There is nothing to change.")
	}
	if len(plan.Steps) > maxSteps {
		return catalog.Changeset{}, Refuse("That is more than %d changes at once.", maxSteps)
	}
	if err := distinct(plan.Steps); err != nil {
		return catalog.Changeset{}, err
	}
	if err := grouped(plan.Steps); err != nil {
		return catalog.Changeset{}, err
	}
	if err := e.canRewrite(a, plan.Steps); err != nil {
		return catalog.Changeset{}, err
	}
	cs := catalog.Changeset{Action: a.ID, CheckID: a.CheckID, FindingID: f.ID, FindingKey: f.Key, Title: plan.Title,
		Input: string(input), CreatedAt: e.now(), Left: plan.Left}
	for _, s := range plan.Steps {
		st, err := e.freeze(ctx, s)
		if err != nil {
			return catalog.Changeset{}, err
		}
		cs.Steps = append(cs.Steps, st)
	}
	if why, err := e.room(ctx, cs.Steps); err != nil {
		return catalog.Changeset{}, err
	} else if why != "" {
		return catalog.Changeset{}, Refuse("%s", why)
	}
	id, err := e.db.AddChangeset(ctx, cs)
	if err != nil {
		return catalog.Changeset{}, err
	}
	return e.db.Changeset(ctx, id)
}

// actionOn finds action actionID, switched on, and its check's open
// finding findingID: what a preview (or the dialog's Inspect) works from.
func (e *Engine) actionOn(ctx context.Context, actionID string, findingID int64) (Action, catalog.Finding, error) {
	if err := e.requireEnabled(ctx); err != nil {
		return Action{}, catalog.Finding{}, err
	}
	a, ok := e.actions[actionID]
	if !ok {
		return Action{}, catalog.Finding{}, fmt.Errorf("%w: action %q", ErrNotFound, actionID)
	}
	if on, err := a.enabled(ctx); err != nil {
		return Action{}, catalog.Finding{}, err
	} else if !on {
		return Action{}, catalog.Finding{}, Refuse("%s is switched off.", a.Title)
	}
	rows, err := e.db.FindingsByID(ctx, a.CheckID, []int64{findingID})
	if err != nil {
		return Action{}, catalog.Finding{}, err
	}
	f, ok := rows[findingID]
	if !ok {
		return Action{}, catalog.Finding{}, Refuse("This finding is gone. Run the check again.")
	}
	if f.State != catalog.FindingOpen {
		return Action{}, catalog.Finding{}, Refuse("This finding was dismissed or fixed already.")
	}
	return a, f, nil
}

// Inspect answers action actionID's dialog about finding findingID before
// a preview (Action.Inspect), with the owner's input so far.
func (e *Engine) Inspect(ctx context.Context, actionID string, findingID int64, input json.RawMessage) (any, error) {
	a, f, err := e.actionOn(ctx, actionID, findingID)
	if err != nil {
		return nil, err
	}
	if a.Inspect == nil {
		return nil, fmt.Errorf("%w: action %q has nothing to inspect", ErrNotFound, actionID)
	}
	return a.Inspect(ctx, PlanRequest{Finding: f, Input: input})
}

// distinct refuses steps that touch the same path, or one inside another's
// folder. A rewrite that keeps its name touches its path once.
func distinct(steps []Step) error {
	var paths []string
	for _, s := range steps {
		paths = append(paths, s.From)
		if s.To != s.From {
			paths = append(paths, s.To)
		}
	}
	for i, p := range paths {
		for _, q := range paths[i+1:] {
			if p == q || strings.HasPrefix(q, p+"/") || strings.HasPrefix(p, q+"/") {
				return Refuse("Two changes in this plan touch %s.", bare(p))
			}
		}
	}
	return nil
}

// grouped checks that each group's steps follow each other.
func grouped(steps []Step) error {
	seen := map[int]bool{}
	for i, s := range steps {
		if s.Group == 0 || i > 0 && steps[i-1].Group == s.Group {
			continue
		}
		if seen[s.Group] {
			return fmt.Errorf("archiveops: the steps of group %d don't follow each other", s.Group)
		}
		seen[s.Group] = true
	}
	return nil
}

// archivePath reports whether rel is a clean local path strictly below
// Archive/ (never "..", absolute or empty): the only kind a step may touch.
func archivePath(rel string) bool {
	return strings.HasPrefix(rel, catalog.ArchiveRoot) && len(rel) > len(catalog.ArchiveRoot) &&
		path.Clean(rel) == rel && filepath.IsLocal(filepath.FromSlash(rel)) && !strings.Contains(rel, "\\")
}

// bare is a path as the owner reads it, without "Archive/".
func bare(rel string) string { return strings.TrimPrefix(rel, catalog.ArchiveRoot) }

// freeze checks a planned step and records what it expects to find at From.
func (e *Engine) freeze(ctx context.Context, s Step) (catalog.ChangeStep, error) {
	if s.Op != catalog.OpRename && s.Op != catalog.OpRewrite {
		return catalog.ChangeStep{}, fmt.Errorf("archiveops: unknown step %q", s.Op)
	}
	if !archivePath(s.From) || !archivePath(s.To) {
		return catalog.ChangeStep{}, fmt.Errorf("archiveops: a step from %q to %q leaves Archive/", s.From, s.To)
	}
	if s.Op == catalog.OpRewrite && (s.Dir || s.Group != 0) {
		return catalog.ChangeStep{}, fmt.Errorf("archiveops: a rewrite of %q is a folder or in a group", s.From)
	}
	if s.From == s.To && s.Op != catalog.OpRewrite {
		return catalog.ChangeStep{}, Refuse("The new name is the same as the old one.")
	}
	if s.Dir && (strings.HasPrefix(s.To, s.From+"/") || strings.HasPrefix(s.From, s.To+"/")) {
		return catalog.ChangeStep{}, Refuse("A folder can't move into itself.")
	}
	name := path.Base(s.To)
	if clean, err := staging.CleanName(name); err != nil || clean != name {
		msg := "The new name can't be used."
		if err != nil {
			msg = sentence(strings.TrimPrefix(err.Error(), staging.ErrBadTitle.Error()+": "))
		}
		return catalog.ChangeStep{}, BadInput("%s", msg)
	}
	st := catalog.ChangeStep{Op: s.Op, Dir: s.Dir, From: s.From, To: s.To, Group: s.Group, Note: s.Note, State: catalog.StepPlanned,
		FindingID: s.Finding}
	why, err := e.check(ctx, &st, true, true)
	if err != nil {
		return catalog.ChangeStep{}, err
	}
	if why != "" {
		return catalog.ChangeStep{}, Refuse("%s", why)
	}
	return st, nil
}

// sentence capitalises msg and ends it with a full stop.
func sentence(msg string) string {
	if msg == "" {
		return msg
	}
	msg = strings.ToUpper(msg[:1]) + msg[1:]
	if !strings.HasSuffix(msg, ".") {
		msg += "."
	}
	return msg
}

// check is a step's checks, run when it is planned and again just before it
// runs: the source is there and holds what the step expects, and the
// destination is free. forward is the apply direction (From to To); false
// is a revert (To back to From). With freeze it records what the source
// holds in st instead of comparing. why is the reason it can't run ("" = it
// can); err is a catalog or disk failure.
func (e *Engine) check(ctx context.Context, st *catalog.ChangeStep, forward, freeze bool) (why string, err error) {
	if st.Op == catalog.OpRewrite {
		return e.checkRewrite(ctx, st, forward, freeze)
	}
	src, dst := st.From, st.To
	if !forward {
		src, dst = st.To, st.From
	}
	fi, err := os.Lstat(e.abs(src))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("%s isn't there any more.", bare(src)), nil
	case err != nil:
		return "", err
	case st.Dir && !fi.IsDir():
		return fmt.Sprintf("%s is no longer a folder.", bare(src)), nil
	case !st.Dir && !fi.Mode().IsRegular():
		return fmt.Sprintf("%s is no longer a file.", bare(src)), nil
	}
	sum, problem, err := e.contents(ctx, src, st.Dir)
	if err != nil {
		return "", err
	}
	if problem != "" {
		return problem, nil
	}
	if freeze {
		st.SHA256, st.Size, st.Files = sum.sha, sum.size, sum.files
	} else if sum.sha != st.SHA256 || sum.size != st.Size || sum.files != st.Files {
		if forward {
			return fmt.Sprintf("%s changed since the preview. Open the dialog again.", bare(src)), nil
		}
		return fmt.Sprintf("%s changed since it was moved there, so it is left as it is.", bare(src)), nil
	}
	return e.free(ctx, src, dst, st.Dir)
}

// free reports why dst can't be moved onto ("" = it can): something is
// there, a name differing only in case is there (SMB clients would see one
// folder), its folder is gone, or the catalog still lists files there.
func (e *Engine) free(ctx context.Context, src, dst string, dir bool) (string, error) {
	parent, name := path.Split(dst)
	parent = strings.TrimSuffix(parent, "/")
	pi, err := os.Stat(e.abs(parent))
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && !pi.IsDir():
		return fmt.Sprintf("%s isn't there any more.", bare(parent)+"/"), nil
	case err != nil:
		return "", err
	}
	entries, err := os.ReadDir(e.abs(parent))
	if err != nil {
		return "", err
	}
	srcParent, srcName := path.Split(src)
	for _, en := range entries {
		if !strings.EqualFold(en.Name(), name) {
			continue
		}
		if strings.TrimSuffix(srcParent, "/") == parent && en.Name() == srcName {
			continue // a change of case only: the source itself
		}
		what := "A file"
		if en.IsDir() {
			what = "A folder"
		}
		if dir {
			return fmt.Sprintf("%s named %s is already in %s. Moving into it would merge the two, which SD2NAS doesn't do: pick another name.",
				what, en.Name(), bare(parent)+"/"), nil
		}
		return fmt.Sprintf("%s named %s is already in %s.", what, en.Name(), bare(parent)+"/"), nil
	}
	var listed int
	if dir {
		ps, err := e.db.ArchivePathsUnder(ctx, dst)
		if err != nil {
			return "", err
		}
		listed = len(ps)
	} else if _, err := e.db.ArchivePathAt(ctx, dst); err == nil {
		listed = 1
	} else if !errors.Is(err, catalog.ErrNotFound) {
		return "", err
	}
	if listed > 0 {
		return fmt.Sprintf("The archive index still lists files at %s. Run the archive scan, then try again.", bare(dst)), nil
	}
	return "", nil
}

// summary is what a step's source holds.
type summary struct {
	sha   string
	size  int64
	files int
}

// contents sums up what the catalog lists at a file, or under a folder,
// and checks that the disk agrees: every catalogued file (an archived asset
// or an archive copy) is there with its size and modified time. For a
// folder, sha is a digest of the catalog's rows with their paths relative to
// the folder, so it is the same after a move. problem says why the catalog
// and the disk disagree ("" = they agree).
func (e *Engine) contents(ctx context.Context, rel string, dir bool) (summary, string, error) {
	var ps []catalog.ArchivePath
	if dir {
		var err error
		if ps, err = e.db.ArchivePathsUnder(ctx, rel); err != nil {
			return summary{}, "", err
		}
	} else {
		p, err := e.db.ArchivePathAt(ctx, rel)
		if errors.Is(err, catalog.ErrNotFound) {
			return summary{}, fmt.Sprintf("The archive index doesn't list %s. Run the archive scan, then try again.", bare(rel)), nil
		}
		if err != nil {
			return summary{}, "", err
		}
		ps = []catalog.ArchivePath{p}
	}
	h := sha256.New()
	var (
		out summary
		off int
		eg  string
	)
	for _, p := range ps {
		below := ""
		if dir {
			below = strings.TrimPrefix(p.RelPath, rel+"/")
		}
		fmt.Fprintf(h, "%s\t%s\t%d\t%d\t%s\n", below, p.SHA256, p.Size, p.Mtime, p.State)
		if p.State != catalog.StateArchived && p.State != "" {
			continue // missing (or ignored): not expected on disk
		}
		out.files++
		out.size += p.Size
		fi, err := os.Lstat(e.abs(p.RelPath))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return summary{}, "", err
		}
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != p.Size || fi.ModTime().UnixNano() != p.Mtime {
			if off == 0 {
				eg = bare(p.RelPath)
			}
			off++
		}
	}
	if !dir && len(ps) == 1 {
		out.sha = ps[0].SHA256
	} else {
		out.sha = hex.EncodeToString(h.Sum(nil))
	}
	switch {
	case off == 1:
		return out, fmt.Sprintf("%s isn't as the archive index has it. Run the archive scan, then try again.", eg), nil
	case off > 1:
		return out, fmt.Sprintf("%d files, such as %s, aren't as the archive index has them. Run the archive scan, then try again.", off, eg), nil
	}
	return out, "", nil
}
