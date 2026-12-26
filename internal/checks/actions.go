package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// Actions the checks offer on their findings (MYPR-586). Each is a planner
// the changeset engine runs; the engine knows no check.
const ActionRenameFolder = "rename_folder"

// Actions returns every check's actions, for the changeset engine. Those
// that plan from the files read the catalog db and the photos root; Shift
// times and Set date compare photos' pictures through thumbs (nil: they
// refuse photos).
func Actions(db *catalog.DB, photosRoot string, thumbs Thumbnailer) []archiveops.Action {
	names := planDeps{db: db, photos: photosRoot, now: time.Now}
	return []archiveops.Action{
		{ID: ActionRenameFolder, CheckID: CheckFolderDates, Title: "Rename folder", Plan: planRenameFolder},
		{ID: ActionRenameFiles, CheckID: CheckOldNames, Title: "Rename files", Plan: names.plan(false),
			Enabled: names.enabled, Recheck: names.recheck(false)},
		{ID: ActionRenameAnyway, CheckID: CheckOldNames, Title: "Rename anyway", Plan: names.plan(true),
			Enabled: names.enabled, Recheck: names.recheck(true)},
		shiftAction(db, photosRoot, thumbs),
		shiftClockAction(db, photosRoot, thumbs),
		setDateAction(db, photosRoot, thumbs),
	}
}

// RenameFolderInput is the owner's input to Rename folder: the new date
// (YYYY-MM-DD, or YYYY-MM for a month folder) and the title after it.
type RenameFolderInput struct {
	Date  string `json:"date"`
	Title string `json:"title"`
}

// planRenameFolder renames a folder/date mismatch's folder: the date its
// name starts with is replaced, and the title after it may change too. The
// folder stays where it is; a folder already at the new name is refused by
// the engine (that would be a merge).
func planRenameFolder(_ context.Context, req archiveops.PlanRequest) (archiveops.Plan, error) {
	var in RenameFolderInput
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return archiveops.Plan{}, archiveops.BadInput("Send the new date and title.")
	}
	df, ok := anyFolderOf(req.Finding.Key + "/x") // a date that can't exist is one to rename
	if !ok || df.path != req.Finding.Key {
		return archiveops.Plan{}, archiveops.Refuse("This folder's name doesn't start with a date, so it can't be renamed here.")
	}
	date := strings.TrimSpace(in.Date)
	if !validFolderDate(date) {
		return archiveops.Plan{}, archiveops.BadInput("Use a date such as 2015-06-18, or 2015-06 for a month folder.")
	}
	name := RenamedFolder(df.name, df.prefix, date, strings.TrimSpace(in.Title))
	if i := strings.IndexAny(name, `/\`); i >= 0 {
		return archiveops.Plan{}, archiveops.BadInput("The title contains %q, which can't be used in a folder name.", name[i:i+1])
	}
	if name == df.name {
		return archiveops.Plan{}, archiveops.BadInput("The new name is the same as the old one.")
	}
	to := path.Join(path.Dir(df.path), name)
	return archiveops.Plan{
		Title: fmt.Sprintf("Renamed folder %s to %s", df.name, name),
		Steps: []archiveops.Step{{Op: catalog.OpRename, Dir: true, From: df.path, To: to}},
	}, nil
}

// folderDateInput is a date the owner may give a folder: a day, a month, or
// a month the archive's old way (day 00).
var folderDateInput = regexp.MustCompile(`^(\d{4})-(\d{2})(?:-(\d{2}))?$`)

func validFolderDate(date string) bool {
	m := folderDateInput.FindStringSubmatch(date)
	if m == nil || m[1] < "1900" {
		return false
	}
	if m[3] == "" || m[3] == "00" {
		return m[2] >= "01" && m[2] <= "12"
	}
	_, err := time.Parse(dateLayout, date)
	return err == nil
}

// SplitFolderName splits a dated folder's name after its date prefix into
// the separator and the title: "2014-07-04 - BBQ" is " - " and "BBQ".
func SplitFolderName(name, prefix string) (sep, title string) {
	rest := strings.TrimPrefix(name, prefix)
	title = strings.TrimLeft(rest, " -_")
	return rest[:len(rest)-len(title)], title
}

// RenamedFolder is the folder name with its date prefix replaced by date and
// its title by title, keeping the separator it had (" - " when it had
// none); an empty title leaves just the date.
func RenamedFolder(name, prefix, date, title string) string {
	sep, _ := SplitFolderName(name, prefix)
	if title == "" {
		return date
	}
	if sep == "" {
		sep = " - "
	}
	return date + sep + title
}

// RewriteFinding moves the archive paths a stored finding names from from
// (a file, or with dir a folder and everything in it) to to: its members,
// samples, suggested folders, folder and key (a key of several parts, one a
// line, part by part). The changeset engine calls it, through the catalog,
// when it moves files.
func RewriteFinding(f catalog.Finding, from, to string, dir bool) (catalog.Finding, bool, error) {
	var data map[string]json.RawMessage
	if err := json.Unmarshal([]byte(f.Data), &data); err != nil {
		return f, false, fmt.Errorf("finding %d: %w", f.ID, err)
	}
	move := func(p string) (string, bool) {
		switch {
		case p == from:
			return to, true
		case dir && strings.HasPrefix(p, from+"/"):
			return to + p[len(from):], true
		}
		return p, false
	}
	changed := false
	for _, field := range []string{"members", "samples"} {
		raw, ok := data[field]
		if !ok {
			continue
		}
		var ms []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &ms); err != nil {
			return f, false, fmt.Errorf("finding %d %s: %w", f.ID, field, err)
		}
		moved := false
		for _, m := range ms {
			var rel string
			if err := json.Unmarshal(m["rel_path"], &rel); err != nil {
				continue
			}
			if np, ok := move(rel); ok {
				b, err := json.Marshal(np)
				if err != nil {
					return f, false, err
				}
				m["rel_path"], moved = b, true
			}
		}
		if moved {
			b, err := json.Marshal(ms)
			if err != nil {
				return f, false, err
			}
			data[field], changed = b, true
		}
	}
	if raw, ok := data["fits"]; ok {
		var fits []string
		if err := json.Unmarshal(raw, &fits); err != nil {
			return f, false, fmt.Errorf("finding %d fits: %w", f.ID, err)
		}
		if moveEach(fits, move) {
			b, err := json.Marshal(fits)
			if err != nil {
				return f, false, err
			}
			data["fits"], changed = b, true
		}
	}
	out := f
	for _, field := range []*string{&out.Folder, &out.Key} {
		if *field == from { // whole: a folder's name may hold a newline
			*field, changed = to, true
			continue
		}
		parts := strings.Split(*field, "\n")
		if moveEach(parts, move) {
			*field, changed = strings.Join(parts, "\n"), true
		}
	}
	if !changed {
		return f, false, nil
	}
	for field, v := range map[string]string{"folder": out.Folder, "key": out.Key} {
		if _, ok := data[field]; ok {
			b, err := json.Marshal(v)
			if err != nil {
				return f, false, err
			}
			data[field] = b
		}
	}
	b, err := json.Marshal(data)
	if err != nil {
		return f, false, err
	}
	out.Data = string(b)
	return out, true, nil
}

// moveEach moves each of paths that move moves, in place, and reports
// whether any did.
func moveEach(paths []string, move func(string) (string, bool)) bool {
	moved := false
	for i, p := range paths {
		if np, ok := move(p); ok {
			paths[i], moved = np, true
		}
	}
	return moved
}
