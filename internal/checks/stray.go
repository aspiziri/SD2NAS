package checks

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// Stray photos (MYPR-652): single files whose own date falls outside the
// dates their folder's name covers. Folder/date mismatch lists a folder
// when most of its files are off; this lists the few in a folder that is
// otherwise right, and those of folders too small for that check to judge.
// It reads nothing the header pass hasn't, and offers Dismiss only: the
// owner moves the files.
const CheckStrayPhotos = "stray_photos"

const strayReason = "stray"

func strayPhotosCheck() *check {
	return &check{id: CheckStrayPhotos, title: "Stray photos", headers: true, run: runStrayPhotos}
}

// runStrayPhotos lists each dated file (duplicate copies included) of a
// dated folder that falls outside it by Folder/date mismatch's rule and its
// "A dated folder covers" setting. Left out are the folders that check
// lists and the content Bad capture dates lists: both rules are applied
// here, so it doesn't matter whether or when those checks ran.
func runStrayPhotos(r *run) ([]Finding, error) {
	db := r.s.db
	assets, err := db.ArchivedAssets(r.dbctx)
	if err != nil {
		return nil, err
	}
	copies, err := db.ArchiveCopies(r.dbctx)
	if err != nil {
		return nil, err
	}
	set, err := db.Settings(r.dbctx)
	if err != nil {
		return nil, err
	}
	configs, err := db.CheckConfigs(r.dbctx)
	if err != nil {
		return nil, err
	}
	span, _ := r.s.byID[CheckFolderDates].effective(configs[CheckFolderDates].Options, r.s.log)["span_days"].(int)
	r.phase(PhaseChecking, 0)
	now := r.s.now()

	listed := map[string]bool{} // folders Folder/date mismatch lists: it judges the assets' own paths
	for path, g := range r.folderFiles(assets, set.DayStartsAt) {
		if _, ok := g.finding(span); ok {
			listed[path] = true
		}
	}
	bySHA := make(map[string]catalog.Asset, len(assets))
	bad := map[string]bool{} // content Bad capture dates lists
	for _, a := range assets {
		bySHA[a.SHA256] = a
		if reason, _ := badDateReason(a, r.metas[a.SHA256], now); reason != "" {
			bad[a.SHA256] = true
		}
	}
	all := slices.Clone(assets)
	for _, c := range copies {
		if a, ok := bySHA[c.SHA256]; ok && c.AssetState == catalog.StateArchived {
			a.RelPath, a.Size = c.RelPath, c.Size
			all = append(all, a)
		}
	}
	folders := r.folderFiles(all, set.DayStartsAt)
	fits := newFolderIndex(folders, bad, span)

	var out []Finding
	for _, path := range slices.Sorted(maps.Keys(folders)) {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		g := folders[path]
		if g.df.impossible {
			continue // Folder/date mismatch's
		}
		r.res.Checked += len(g.dated)
		if listed[path] {
			continue
		}
		out = append(out, g.strays(bad, span, fits)...)
	}
	return out, nil
}

// strays are the folder's findings: one per content, so copies of a file
// within the folder share theirs (its key is the folder and the content).
func (g *folderFiles) strays(bad map[string]bool, span int, fits folderIndex) []Finding {
	from, to := g.df.covers(span)
	at := map[string]int{}
	n := 0
	var out []Finding
	for _, d := range g.dated {
		if d.date >= from && d.date <= to || bad[d.a.SHA256] {
			continue
		}
		n++
		if i, ok := at[d.a.SHA256]; ok {
			out[i].Members = append(out[i].Members, d.member())
			continue
		}
		at[d.a.SHA256] = len(out)
		f := Finding{Key: g.df.path + "\n" + d.a.SHA256, Folder: g.df.path, Reason: strayReason, Members: []Member{d.member()},
			FolderDate: g.df.prefix, From: d.date, To: d.date, Fits: fits.find(g.df.path, d.date)}
		f.OffsetDays, _ = g.df.offset(d.date)
		out = append(out, f)
	}
	for i := range out {
		out[i].Outside, out[i].Total = n, len(g.dated)
	}
	return out
}

// folderIndex finds the folders a date may belong to.
type folderIndex struct {
	span  int
	dates map[string][]datedFolder // date -> the folders named for that day, or holding a file from it
}

func newFolderIndex(folders map[string]*folderFiles, bad map[string]bool, span int) folderIndex {
	x := folderIndex{span: span, dates: map[string][]datedFolder{}}
	for _, g := range folders {
		if g.df.impossible {
			continue
		}
		dates := map[string]bool{}
		if g.df.day != 0 {
			dates[g.df.date()] = true
		}
		for _, d := range g.dated {
			if !bad[d.a.SHA256] {
				dates[d.date] = true
			}
		}
		for date := range dates {
			x.dates[date] = append(x.dates[date], g.df)
		}
	}
	return x
}

// find is the folders but not itself that cover date and are named for that
// day or hold a file from it, best first: day folders before month folders,
// then the date closest to date.
func (x folderIndex) find(not, date string) []string {
	var found []datedFolder
	for _, df := range x.dates[date] {
		if from, to := df.covers(x.span); df.path != not && date >= from && date <= to {
			found = append(found, df)
		}
	}
	month := func(df datedFolder) int {
		if df.day == 0 {
			return 1
		}
		return 0
	}
	slices.SortFunc(found, func(a, b datedFolder) int {
		return cmp.Or(month(a)-month(b), daysBetween(a.date(), date)-daysBetween(b.date(), date), strings.Compare(a.path, b.path))
	})
	var out []string
	for _, df := range found {
		out = append(out, df.path)
	}
	return out
}
