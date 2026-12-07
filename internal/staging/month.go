package staging

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// MonthRequest names what Move to month moves (MYPR-491): staged files, or
// every staged file of some folders. Exactly one of the two.
type MonthRequest struct {
	SHAs      []string
	FolderIDs []int64
}

// MonthTarget is a month folder that files go to.
type MonthTarget struct {
	Name  string `json:"name"`
	ID    int64  `json:"id"`    // 0 while it doesn't exist
	New   bool   `json:"new"`   // Move to month creates it
	Files int    `json:"files"` // how many of the files go there
}

// MonthSource is a folder Move to month leaves with no files, so removes.
type MonthSource struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Title string `json:"title"` // SplitName's title: what is lost with the folder ("" for a bare date)
}

// MonthPlan is what Move to month would do: the confirm dialog shows it.
type MonthPlan struct {
	Moving  int           `json:"moving"`
	InPlace int           `json:"in_place"` // already in their month folder, left alone
	Skipped int           `json:"skipped"`  // no capture time and no folder date, left alone
	Targets []MonthTarget `json:"targets"`  // ordered by name
	Emptied []MonthSource `json:"emptied"`  // ordered by name
}

// MonthResult is what Move to month did.
type MonthResult struct {
	Moved   int      `json:"moved"`
	Skipped int      `json:"skipped"`
	Folders []Folder `json:"folders"` // the month folders files went to, by name
	Removed []int64  `json:"removed"` // source folders left empty and removed
}

// monthMove is a file Move to month moves.
type monthMove struct {
	located
	date  string // the folder date it adds to its month folder (moveDate); "" adds none
	month string // its month folder's name
}

// monthPlan is what Move to month will do, read from the catalog.
type monthPlan struct {
	moves    []monthMove      // in locate's order
	inPlace  int              // files already in their month folder
	skipped  int              // files with neither a capture time nor a folder date
	existing map[string]int64 // month folder name → its row
	fresh    []string         // month folders to create, sorted
}

func (p monthPlan) same(q monthPlan) bool {
	if len(p.moves) != len(q.moves) || p.inPlace != q.inPlace || p.skipped != q.skipped ||
		!maps.Equal(p.existing, q.existing) || !slices.Equal(p.fresh, q.fresh) {
		return false
	}
	for i, m := range p.moves {
		n := q.moves[i]
		if m.asset.SHA256 != n.asset.SHA256 || m.folder.ID != n.folder.ID || m.month != n.month {
			return false
		}
	}
	return true
}

// monthFiles turns req into the hashes it covers, and the folders it names.
func (s *Service) monthFiles(ctx context.Context, req MonthRequest) ([]string, []int64, error) {
	if (len(req.SHAs) > 0) == (len(req.FolderIDs) > 0) {
		return nil, nil, fmt.Errorf("%w: give either files or folders to move", ErrBadRequest)
	}
	shas, ids := req.SHAs, uniqueIDs(req.FolderIDs)
	if len(ids) > 0 {
		rows, err := s.rows(ctx, ids)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rows {
			assets, err := s.db.AssetsUnder(ctx, prefixOf(r.Name), catalog.StateStaged)
			if err != nil {
				return nil, nil, err
			}
			for _, a := range assets {
				shas = append(shas, a.SHA256)
			}
		}
		if len(shas) == 0 {
			return nil, nil, fmt.Errorf("%w: there are no files in those folders to move", ErrBadRequest)
		}
	}
	shas, err := checkSHAs(shas)
	return shas, ids, err
}

// planMonths works out where files (located, all staged) go: each to the
// month folder of its own folder date, the capture date with the day
// cutoff, else its folder's date (moveDate). A folder that spans months is
// split.
func (s *Service) planMonths(ctx context.Context, files []located, cutoff time.Duration) (monthPlan, error) {
	all, err := s.db.StagingFolders(ctx)
	if err != nil {
		return monthPlan{}, err
	}
	byName := map[string]int64{}
	for _, r := range all {
		byName[r.Name] = r.ID
	}
	p := monthPlan{existing: map[string]int64{}}
	for _, f := range files {
		date := moveDate(f.asset, f.folder, cutoff)
		var month string
		switch d := folderDate(f.folder); {
		case date != "":
			month = MonthFolder(date)
		case strings.HasSuffix(d, "-00"):
			month = MonthFolder(d) // no capture time, in "2024-05-00 - Misc": May, but no day to add
		default:
			p.skipped++
			continue
		}
		if f.folder.Name == month {
			p.inPlace++
			continue
		}
		p.moves = append(p.moves, monthMove{located: f, date: date, month: month})
		if id, ok := byName[month]; ok {
			p.existing[month] = id
		} else if !slices.Contains(p.fresh, month) {
			p.fresh = append(p.fresh, month)
		}
	}
	slices.Sort(p.fresh)
	return p, nil
}

// PreviewMonth says what MoveToMonth would do with req, changing nothing.
func (s *Service) PreviewMonth(ctx context.Context, req MonthRequest) (MonthPlan, error) {
	shas, _, err := s.monthFiles(ctx, req)
	if err != nil {
		return MonthPlan{}, err
	}
	settings, err := s.db.Settings(ctx)
	if err != nil {
		return MonthPlan{}, err
	}
	files, err := s.locate(ctx, shas)
	if err != nil {
		return MonthPlan{}, err
	}
	p, err := s.planMonths(ctx, files, settings.DayStartsAt)
	if err != nil {
		return MonthPlan{}, err
	}
	out := MonthPlan{Moving: len(p.moves), InPlace: p.inPlace, Skipped: p.skipped, Targets: []MonthTarget{}, Emptied: []MonthSource{}}
	count := map[string]int{}
	leaving := map[int64]int{} // source folder → how many of its files move
	sources := map[int64]catalog.StagingFolder{}
	for _, m := range p.moves {
		count[m.month]++
		leaving[m.folder.ID]++
		sources[m.folder.ID] = m.folder
	}
	for _, name := range slices.Sorted(maps.Keys(count)) {
		id := p.existing[name]
		out.Targets = append(out.Targets, MonthTarget{Name: name, ID: id, New: id == 0, Files: count[name]})
	}
	for _, src := range sortedRows(sources) {
		left, err := s.db.AssetsUnder(ctx, prefixOf(src.Name), catalog.StateStaged)
		if err != nil {
			return MonthPlan{}, err
		}
		if len(left) == leaving[src.ID] {
			_, title := SplitName(src.Name)
			out.Emptied = append(out.Emptied, MonthSource{ID: src.ID, Name: src.Name, Title: title})
		}
	}
	return out, nil
}

// MoveToMonth moves staged files into the month folder ("YYYY-MM-00") of
// each one's folder date (planMonths), creating the month folders that
// don't exist, and removes the source folders it leaves empty (MYPR-491).
// Files already in their month folder, and files with no date at all,
// stay where they are. A partial failure reports what moved, as Move does.
func (s *Service) MoveToMonth(ctx context.Context, req MonthRequest) (MonthResult, error) {
	shas, ids, err := s.monthFiles(ctx, req)
	if err != nil {
		return MonthResult{}, err
	}
	settings, err := s.db.Settings(ctx)
	if err != nil {
		return MonthResult{}, err
	}
	files, err := s.locate(ctx, shas)
	if err != nil {
		return MonthResult{}, err
	}
	first, err := s.planMonths(ctx, files, settings.DayStartsAt)
	if err != nil {
		return MonthResult{}, err
	}
	extra := append(slices.Clone(ids), slices.Collect(maps.Values(first.existing))...)
	files, locked, release, err := s.lockLocated(ctx, shas, extra...)
	if err != nil {
		return MonthResult{}, err
	}
	defer release()
	// The folders asked for must still hold exactly the files read before
	// the lock: an import that finished meanwhile added some.
	asked := map[string]bool{}
	for _, h := range shas {
		asked[h] = true
	}
	for _, id := range ids {
		assets, err := s.db.AssetsUnder(ctx, prefixOf(locked[id].Name), catalog.StateStaged)
		if err != nil {
			return MonthResult{}, err
		}
		for _, a := range assets {
			if !asked[a.SHA256] {
				return MonthResult{}, ErrChanged
			}
		}
	}
	p, err := s.planMonths(ctx, files, settings.DayStartsAt)
	if err != nil {
		return MonthResult{}, err
	}
	if !p.same(first) {
		return MonthResult{}, ErrChanged
	}
	defer s.changed()

	res := MonthResult{Skipped: p.skipped, Folders: []Folder{}, Removed: []int64{}}
	touched := map[string]bool{filepath.Join(s.photosRoot, Dir): true}
	dest := map[string]catalog.StagingFolder{} // month folder name → its row
	for name, id := range p.existing {
		dest[name] = locked[id]
	}
	created := map[string]time.Time{} // a new month folder is as old as the oldest folder its files come from
	for _, m := range p.moves {
		if c, ok := created[m.month]; !ok || m.folder.CreatedAt.Before(c) {
			created[m.month] = m.folder.CreatedAt
		}
	}
	var fresh []catalog.StagingFolder
	// dropFresh removes the new month folders no file ended up in.
	dropFresh := func() error {
		var errs []error
		for _, row := range fresh {
			if _, err := s.dropIfEmpty(ctx, row, touched); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	for _, name := range p.fresh {
		row, releaseNew, err := s.newFolder(ctx, name, nil, created[name])
		if err != nil {
			return res, errors.Join(err, dropFresh(), syncDirs(touched))
		}
		defer releaseNew()
		fresh = append(fresh, row)
		dest[name] = row
	}

	added := map[int64][]string{} // month folder id → the dates of the files moved into it
	var moveErr error
	for _, m := range p.moves {
		target := dest[m.month]
		from := s.abs(m.asset.RelPath)
		dir := filepath.Join(s.folderDir(target.Name), filepath.FromSlash(path.Dir(m.rel)))
		to, err := s.moveFile(ctx, from, dir, path.Base(m.rel), m.asset.SHA256)
		// moveFile returns the new path along with an error when the copy was
		// verified but the original could not be removed: the file is at to now,
		// so record that before returning the error.
		if err != nil && to == "" {
			moveErr = fmt.Errorf("moved %d of %d files: %w", res.Moved, len(p.moves), err)
			break
		}
		touched[filepath.Dir(from)], touched[filepath.Dir(to)] = true, true
		newRel, relErr := s.relOf(to)
		if relErr == nil {
			relErr = s.db.MoveAsset(ctx, m.asset.SHA256, newRel, s.now())
		}
		if relErr != nil {
			moveErr = errors.Join(err, fmt.Errorf("moved %s but could not record it (a rescan repairs this): %w", m.asset.RelPath, relErr))
			break
		}
		res.Moved++
		if m.date != "" {
			added[target.ID] = append(added[target.ID], m.date)
		}
		if err != nil {
			moveErr = fmt.Errorf("moved %d of %d files: %w", res.Moved, len(p.moves), err)
			break
		}
	}
	// Even after a failure, record the dates of the files that did move.
	names := slices.Sorted(maps.Keys(dest))
	var datesErr error
	for _, name := range names {
		row := dest[name]
		if len(added[row.ID]) == 0 {
			continue
		}
		if err := s.db.SetStagingFolderInfo(ctx, row.ID, unionDates([]catalog.StagingFolder{row}, added[row.ID]...), time.Time{}); err != nil {
			datesErr = errors.Join(datesErr, err)
		}
	}
	if moveErr != nil || datesErr != nil {
		return res, errors.Join(moveErr, datesErr, dropFresh(), syncDirs(touched))
	}
	isDest := map[int64]bool{}
	for _, row := range dest {
		isDest[row.ID] = true
	}
	for _, src := range sortedRows(locked) {
		if isDest[src.ID] {
			continue // it has the files moved into it
		}
		removed, err := s.dropIfEmpty(ctx, src, touched)
		if err != nil {
			return res, errors.Join(err, syncDirs(touched))
		}
		if removed {
			res.Removed = append(res.Removed, src.ID)
		}
	}
	if err := syncDirs(touched); err != nil {
		return res, err
	}
	for _, name := range names {
		f, err := s.summary(ctx, dest[name].ID)
		if err != nil {
			return res, err
		}
		res.Folders = append(res.Folders, f)
	}
	return res, nil
}
