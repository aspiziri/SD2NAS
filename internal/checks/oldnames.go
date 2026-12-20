package checks

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// Actions of the Old file names check.
const (
	ActionRenameFiles  = "rename_files"        // the iPhone and camera tiers
	ActionRenameAnyway = "rename_files_anyway" // every tier: the owner decided
)

// optRename is the check's own switch for its Rename buttons: off until
// the owner has looked over a dry run (MYPR-587).
const optRename = "rename"

func oldNamesCheck() *check {
	return &check{id: CheckOldNames, title: "Old file names", headers: true, run: runOldNames,
		options: []option{{key: optRename, def: false}}}
}

// maxExamples is how many renames a finding shows.
const maxExamples = 4

func runOldNames(r *run) ([]Finding, error) {
	db := r.s.db
	assets, err := db.ArchivedAssets(r.dbctx)
	if err != nil {
		return nil, err
	}
	copies, err := db.ArchiveCopies(r.dbctx)
	if err != nil {
		return nil, err
	}
	never, err := db.RenameNever(r.dbctx)
	if err != nil {
		return nil, err
	}
	rules := media.DefaultRules()
	byFolder := map[string][]nameFile{}
	add := func(rel, sha string, size int64, kind media.Kind) {
		r.res.Checked++
		if !oldNamed(rel) {
			return
		}
		m, ok := r.metas[sha]
		folder := sessionFolder(rel)
		byFolder[folder] = append(byFolder[folder], nameFile{rel: rel, sha: sha, size: size, kind: kind, meta: m, read: ok})
	}
	for _, a := range assets {
		if strings.HasPrefix(a.RelPath, catalog.ArchiveRoot) {
			add(a.RelPath, a.SHA256, a.Size, a.Kind)
		}
	}
	for _, c := range copies {
		kind, ok := rules.KindOf(c.RelPath)
		if ok && c.AssetState == catalog.StateArchived && strings.HasPrefix(c.RelPath, catalog.ArchiveRoot) {
			add(c.RelPath, c.SHA256, c.Size, kind)
		}
	}
	folders := slices.Sorted(func(yield func(string) bool) {
		for f := range byFolder {
			if !yield(f) {
				return
			}
		}
	})
	r.phase(PhaseChecking, len(folders))
	var out []Finding
	for _, folder := range folders {
		if err := r.wait(); err != nil {
			return nil, err
		}
		r.step(folder)
		fn, err := readFolderNames(r.s.photos, folder, byFolder[folder], never[folder], r.s.now())
		if err != nil {
			r.s.log.Warn("old file names: read a folder", "folder", folder, "err", err)
			continue
		}
		groups := classify(fn)
		if len(groups) == 0 {
			continue
		}
		out = append(out, namesFinding(fn, groups))
	}
	return out, nil
}

// readFolderNames reads what the tiers of session folder folder depend on
// from the disk: its folders' names and its Capture One traces.
func readFolderNames(photos, folder string, files []nameFile, never bool, now time.Time) (folderNames, error) {
	fn := folderNames{folder: folder, files: files, never: never, now: now}
	var dirs []string
	for _, f := range files {
		dirs = append(dirs, path.Dir(f.rel))
	}
	var err error
	if fn.entries, err = readEntries(photos, dirs); err != nil {
		return folderNames{}, err
	}
	if fn.traces, err = readTraces(photos, folder); err != nil {
		return folderNames{}, err
	}
	return fn, nil
}

// namesFinding is folder fn's finding: its files by tier, with a few
// example renames.
func namesFinding(fn folderNames, groups []nameGroup) Finding {
	counts := countNames(fn, groups)
	f := Finding{Key: fn.folder, Folder: fn.folder, Reason: CheckOldNames, Members: []Member{}, Names: &counts}
	steps := planNames(fn, groups, func(g nameGroup) bool { return g.tier != tierDecide }, nil)
	if len(steps) == 0 {
		steps = planNames(fn, groups, func(nameGroup) bool { return true }, nil)
	}
	files := map[string]nameFile{}
	for _, g := range groups {
		for _, x := range g.files {
			files[x.rel] = x
		}
	}
	for _, s := range steps {
		x := files[s.from]
		if x.kind == media.KindVideo { // named from its header, which the plan reads
			continue
		}
		f.Samples = append(f.Samples, Member{SHA256: x.sha, RelPath: x.rel, Size: x.size, Kind: x.kind, NewName: path.Base(s.to), Capture: captureText(x.meta)})
		if len(f.Samples) == maxExamples {
			break
		}
	}
	return f
}

// planDeps is what the Old file names actions read: the catalog and the
// disk, as they are when the owner previews or applies.
type planDeps struct {
	db     *catalog.DB
	photos string
	now    func() time.Time
}

// folder reads session folder folder's files with old names from the
// catalog and the disk, and sorts them into tiers.
func (d planDeps) folder(ctx context.Context, folder string) (folderNames, []nameGroup, error) {
	never, err := d.db.RenameNever(ctx)
	if err != nil {
		return folderNames{}, nil, err
	}
	ps, err := d.db.ArchivePathsUnder(ctx, folder)
	if err != nil {
		return folderNames{}, nil, err
	}
	rules := media.DefaultRules()
	var files []nameFile
	for _, p := range ps {
		if p.State != catalog.StateArchived && p.State != "" || sessionFolder(p.RelPath) != folder || !oldNamed(p.RelPath) {
			continue
		}
		kind, ok := rules.KindOf(p.RelPath)
		if !ok {
			continue
		}
		f := nameFile{rel: p.RelPath, sha: p.SHA256, size: p.Size, kind: kind}
		f.meta, err = d.db.AssetMetaOf(ctx, p.SHA256)
		switch {
		case err == nil:
			f.read = true
		case !errors.Is(err, catalog.ErrNotFound):
			return folderNames{}, nil, err
		}
		files = append(files, f)
	}
	fn, err := readFolderNames(d.photos, folder, files, never[folder], d.now())
	if err != nil {
		return folderNames{}, nil, err
	}
	return fn, classify(fn), nil
}

// video reads a video's header for its name; nil when it can't be read
// (an import names it with the stamp only then).
func (d planDeps) video(rel string) *media.VideoMeta {
	vm, err := media.ReadVideoMeta(filepath.Join(d.photos, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	return vm
}

func included(anyway bool) func(nameGroup) bool {
	return func(g nameGroup) bool {
		return g.tier == tierIPhone || g.tier == tierCamera || anyway && g.tier == tierDecide
	}
}

const msgNever = "You chose never to rename files in this folder."

// plan renames a finding's folder's files: the iPhone and camera tiers, or
// with anyway every file with a capture time. Pairs share a group.
func (d planDeps) plan(anyway bool) func(context.Context, archiveops.PlanRequest) (archiveops.Plan, error) {
	return func(ctx context.Context, req archiveops.PlanRequest) (archiveops.Plan, error) {
		fn, groups, err := d.folder(ctx, req.Finding.Key)
		if err != nil {
			return archiveops.Plan{}, err
		}
		if fn.never {
			return archiveops.Plan{}, archiveops.Refuse(msgNever)
		}
		steps := planNames(fn, groups, included(anyway), d.video)
		if len(steps) == 0 {
			return archiveops.Plan{}, archiveops.Refuse("No file here can be renamed this way now. Run the check again.")
		}
		return archiveops.Plan{Title: stepTitle(fn.folder, steps, anyway), Steps: toSteps(steps)}, nil
	}
}

// recheck is asked just before a planned rename is applied: every file it
// renames must still be in a tier it renames (Capture One may have opened
// the folder since the preview), and the owner mustn't have said never.
func (d planDeps) recheck(anyway bool) func(context.Context, catalog.Changeset) (string, error) {
	return func(ctx context.Context, cs catalog.Changeset) (string, error) {
		fn, groups, err := d.folder(ctx, cs.FindingKey)
		if err != nil {
			return "", err
		}
		if fn.never {
			return msgNever, nil
		}
		of := map[string]nameGroup{}
		for _, g := range groups {
			for _, f := range g.files {
				of[f.rel] = g
			}
		}
		ok := included(anyway)
		planned := map[int][]string{} // a group's planned files (a step of its own: its own group)
		for i, st := range cs.Steps {
			k := st.Group
			if k == 0 {
				k = -1 - i
			}
			planned[k] = append(planned[k], st.From)
		}
		for _, st := range cs.Steps {
			g, found := of[st.From]
			switch {
			case !found:
				// Gone or renamed since: the step's own checks skip it (and its group with it).
				continue
			case !ok(g):
				return fmt.Sprintf("%s can't be renamed this way any more: %s. Open the dialog again.", bare(st.From), whyText(g)), nil
			}
			k := st.Group
			if k == 0 {
				k = -1 - slices.IndexFunc(cs.Steps, func(o catalog.ChangeStep) bool { return o.Seq == st.Seq })
			}
			// The pair must be the one previewed: a partner catalogued
			// since would be left with its old name.
			for _, f := range g.files {
				if !slices.Contains(planned[k], f.rel) {
					return fmt.Sprintf("%s now goes with %s, which the preview didn't rename. Open the dialog again.",
						bare(st.From), path.Base(f.rel)), nil
				}
			}
		}
		return "", nil
	}
}

// whyText words why a group isn't in the iPhone or camera tier.
func whyText(g nameGroup) string {
	switch g.why {
	case whyCaptureOne:
		if strings.HasPrefix(g.detail, "Capture One keeps") {
			return g.detail
		}
		return "Capture One files are in its folder (" + g.detail + ")"
	case whyUnknown:
		return "its name isn't one SD2NAS knows"
	case whySidecar:
		return fmt.Sprintf("a sidecar (%s) has the same name", g.detail)
	case whyOddDate:
		return "its capture date looks wrong (" + g.detail + ")"
	case skipNoDate:
		return "it has no capture time"
	case skipUnindexed:
		return fmt.Sprintf("%s has the same name and isn't in the archive index (run the archive scan; a kind SD2NAS doesn't import stays this way, so rename the pair by hand)", g.detail)
	}
	return "it needs your decision"
}

// enabled reads the check's own switch for its Rename buttons.
func (d planDeps) enabled(ctx context.Context) (bool, error) {
	cfgs, err := d.db.CheckConfigs(ctx)
	if err != nil {
		return false, err
	}
	on, _ := oldNamesCheck().effective(cfgs[CheckOldNames].Options, slog.Default())[optRename].(bool)
	return on, nil
}

func bare(rel string) string { return strings.TrimPrefix(rel, catalog.ArchiveRoot) }

// SetRenameNever records, for the folder of Old file names finding id
// (open or dismissed), the owner's "never rename files in this folder"
// (never) and dismisses it, or forgets it and opens it again. The decision
// is kept outside the finding (catalog.SetRenameNever).
func (s *Service) SetRenameNever(ctx context.Context, id int64, never bool) error {
	rows, err := s.db.FindingsByID(ctx, CheckOldNames, []int64{id})
	if err != nil {
		return err
	}
	f, ok := rows[id]
	if !ok || f.State != catalog.FindingOpen && f.State != catalog.FindingDismissed {
		return badRequest("This finding is gone. Run the check again.")
	}
	if err := s.db.SetRenameNever(ctx, f.Key, never, s.now()); err != nil {
		return err
	}
	from, to := catalog.FindingOpen, catalog.FindingDismissed
	if !never {
		from, to = to, from
	}
	if _, err := s.db.SetFindingState(ctx, CheckOldNames, []int64{id}, []string{from}, to, s.now()); err != nil {
		return err
	}
	return s.refresh(context.WithoutCancel(ctx))
}

// reportFindings is the most findings the dry-run report reads.
const reportFindings = 100_000

// NamesReport is the Old file names dry run as text: the tiers' totals,
// why files need a decision, the name patterns found, the names no pattern
// knows, and every folder's counts, from the last run's open and dismissed
// findings. The owner reads it before turning the Rename buttons on.
func (s *Service) NamesReport(ctx context.Context) (string, error) {
	sum, err := s.Summary(CheckOldNames)
	if err != nil {
		return "", err
	}
	never, err := s.db.RenameNever(ctx)
	if err != nil {
		return "", err
	}
	var all []Finding
	for _, st := range []string{catalog.FindingOpen, catalog.FindingDismissed} {
		rows, _, err := s.db.Findings(ctx, CheckOldNames, st, reportFindings)
		if err != nil {
			return "", err
		}
		for _, row := range rows {
			f, err := decodeFinding(row)
			if err != nil {
				return "", err
			}
			if f.Names == nil {
				continue
			}
			f.Names.Never = never[f.Key]
			all = append(all, f)
		}
	}
	slices.SortFunc(all, func(a, b Finding) int { return strings.Compare(a.Folder, b.Folder) })
	return namesReport(sum, all), nil
}

// patternTitle is a pattern as the report names it.
func patternTitle(id string) string {
	for _, p := range namePatterns {
		if p.id == id {
			kind := "camera"
			if p.iphone {
				kind = "iPhone"
			}
			return fmt.Sprintf("%s (%s, e.g. %s)", p.id, kind, p.example)
		}
	}
	return id
}

var reasonTitles = map[string]string{
	whyCaptureOne: "Capture One traces in the folder",
	whyUnknown:    "a name no pattern knows",
	whySidecar:    "a sidecar file with the same name",
	whyOddDate:    "a capture date that looks wrong",
}

func namesReport(sum Summary, ff []Finding) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintln(&b, "SD2NAS · Old file names · dry run")
	if sum.Last != nil {
		fmt.Fprintf(&b, "Last run %s · %d files looked at · %d folders with old names\n",
			sum.Last.FinishedAt.Local().Format("2006-01-02 15:04"), sum.Last.Checked, len(ff))
	} else {
		fmt.Fprintln(&b, "The check hasn't run yet.")
	}
	var tot NameCounts
	reasons := map[string]int{} // by reason, a sidecar's with its extension
	held := map[string]int{}    // held back, by the other file's extension
	pats := map[string]*NameMatch{}
	type shapeKey struct {
		shape string
		apple bool
	}
	shapes := map[shapeKey]*NameShape{}
	nevers := 0
	for _, f := range ff {
		n := f.Names
		if n.Never {
			nevers++
			continue
		}
		tot.IPhone += n.IPhone
		tot.Camera += n.Camera
		tot.Decide += n.Decide
		tot.NoDate += n.NoDate
		tot.Unindexed += n.Unindexed
		for _, r := range n.Reasons {
			k := r.Reason
			if r.Reason == whySidecar && r.Detail != "" {
				k += "\x00" + r.Detail
			}
			reasons[k] += r.Files
		}
		for _, h := range n.Held {
			held[h.Detail] += h.Files
		}
		for _, m := range n.Patterns {
			p, ok := pats[m.Pattern]
			if !ok {
				p = &NameMatch{Pattern: m.Pattern}
				pats[m.Pattern] = p
			}
			p.IPhone += m.IPhone
			p.Camera += m.Camera
			p.Decide += m.Decide
			p.NoDate += m.NoDate
		}
		for _, sh := range n.Shapes {
			k := shapeKey{sh.Shape, sh.Apple}
			x, ok := shapes[k]
			if !ok {
				x = &NameShape{Shape: sh.Shape, Apple: sh.Apple, Example: sh.Example}
				shapes[k] = x
			}
			x.Files += sh.Files
		}
	}
	fmt.Fprintln(&b, "\nFiles by tier (folders you said never to rename aren't counted)")
	fmt.Fprintf(w, "  iPhone (Rename files)\t%d\n", tot.IPhone)
	fmt.Fprintf(w, "  Camera, no Capture One (Rename files)\t%d\n", tot.Camera)
	fmt.Fprintf(w, "  Needs your decision (Rename anyway)\t%d\n", tot.Decide)
	fmt.Fprintf(w, "  Never renamed: no capture time\t%d\n", tot.NoDate)
	fmt.Fprintf(w, "  Not renamed yet: a file with the same name isn't indexed\t%d\n", tot.Unindexed)
	fmt.Fprintf(w, "  Folders you said never to rename\t%d\n", nevers)
	w.Flush()

	fmt.Fprintln(&b, "\nNeeds your decision, by reason (files)")
	rs := slices.Sorted(func(yield func(string) bool) {
		for r := range reasons {
			if !yield(r) {
				return
			}
		}
	})
	for _, r := range rs {
		why, detail, _ := strings.Cut(r, "\x00")
		title := cmp.Or(reasonTitles[why], why)
		if detail != "" {
			title += " (" + detail + ")"
		}
		fmt.Fprintf(w, "  %s\t%d\n", title, reasons[r])
	}
	if len(rs) == 0 {
		fmt.Fprintln(w, "  none")
	}
	w.Flush()

	fmt.Fprintln(&b, "\nNot renamed yet, by the extension of the same-name file the index doesn't list (files)")
	hs := slices.Sorted(func(yield func(string) bool) {
		for h := range held {
			if !yield(h) {
				return
			}
		}
	})
	for _, h := range hs {
		fmt.Fprintf(w, "  %s\t%d\n", cmp.Or(h, "(no extension)"), held[h])
	}
	if len(hs) == 0 {
		fmt.Fprintln(w, "  none")
	}
	w.Flush()

	fmt.Fprintln(&b, "\nName patterns found (files: iPhone / camera / decide / not renamed)")
	for _, p := range namePatterns {
		m, ok := pats[p.id]
		if !ok {
			fmt.Fprintf(w, "  %s\tnot seen\n", patternTitle(p.id))
			continue
		}
		fmt.Fprintf(w, "  %s\t%d / %d / %d / %d\n", patternTitle(p.id), m.IPhone, m.Camera, m.Decide, m.NoDate)
	}
	w.Flush()

	fmt.Fprintln(&b, "\nNames no pattern knows, and iPhone files no iPhone pattern knows (# = a digit)")
	sl := make([]NameShape, 0, len(shapes))
	for _, x := range shapes {
		sl = append(sl, *x)
	}
	slices.SortFunc(sl, func(a, b NameShape) int {
		if a.Files != b.Files {
			return b.Files - a.Files
		}
		return strings.Compare(a.Shape, b.Shape)
	})
	if len(sl) > 60 {
		sl = sl[:60]
	}
	for _, x := range sl {
		who := "other"
		if x.Apple {
			who = "Apple"
		}
		fmt.Fprintf(w, "  %s\t%s\t%d\te.g. %s\n", x.Shape, who, x.Files, bare(x.Example))
	}
	if len(sl) == 0 {
		fmt.Fprintln(w, "  none")
	}
	w.Flush()

	fmt.Fprintln(&b, "\nFolders (files: iPhone / camera / decide / not renamed)")
	for _, f := range ff {
		n := f.Names
		line := fmt.Sprintf("  %s\t%d / %d / %d / %d", bare(f.Folder), n.IPhone, n.Camera, n.Decide, n.NoDate+n.Unindexed)
		switch {
		case n.Never:
			line += "\tnever (your decision)"
		case f.State == catalog.FindingDismissed:
			line += "\tdismissed"
		}
		if n.Traces != "" {
			line += "\tCapture One: " + n.Traces
		}
		fmt.Fprintln(w, line)
	}
	w.Flush()
	return b.String()
}
