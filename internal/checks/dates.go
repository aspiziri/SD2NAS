package checks

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// Check ids.
const (
	CheckBadDates    = "bad_dates"
	CheckFolderDates = "folder_dates"
)

// Reasons of a bad-dates finding.
const (
	dateFuture = "future" // more than a day after now
	dateReset  = "reset"  // before 2005, in a folder dated later: a camera clock reset
	dateNone   = "none"   // the file can carry a date but has none
)

const (
	// futureSlack is how far past now a capture time may be (time zones, a clock a little fast).
	futureSlack = 24 * time.Hour
	// resetBeforeYear: the card import's rule (ingest.ResetBeforeYear) for a reset camera clock.
	resetBeforeYear = 2005
	// minDated is how many dated files a folder needs before its dates are judged.
	minDated = 5
)

func badDatesCheck() *check {
	return &check{id: CheckBadDates, title: "Bad capture dates", headers: true, run: runBadDates,
		options: []option{{key: "no_date", def: true}}}
}

func folderDatesCheck() *check {
	return &check{id: CheckFolderDates, title: "Folder/date mismatch", headers: true, run: runFolderDates,
		options: []option{{key: "span_days", def: 31, min: 1, max: 366}}}
}

// folderDateRE is a folder name's leading date, parsed as text (§9: the
// archive has names like 2007-09-31). Day 00 or no day is a month folder.
var folderDateRE = regexp.MustCompile(`^(\d{4})-(\d{2})(?:-(\d{2}))?(?:\D|$)`)

// datedFolder is the session folder a file belongs to by date: the first
// folder below Archive/ whose name starts with a date.
type datedFolder struct {
	path      string // "Archive/…/2014-07-04 - BBQ"
	name      string
	year, mon int
	day       int    // 0: a month folder
	prefix    string // the date as written ("2014-07-04", "2020-12")
}

func folderOf(rel string) (datedFolder, bool) {
	parts := strings.Split(rel, "/")
	for i := 1; i < len(parts)-1; i++ {
		m := folderDateRE.FindStringSubmatch(parts[i])
		if m == nil {
			continue
		}
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d := 0
		prefix := m[1] + "-" + m[2]
		if m[3] != "" {
			d, _ = strconv.Atoi(m[3])
			prefix += "-" + m[3]
		}
		if mo < 1 || mo > 12 || d > 31 {
			return datedFolder{}, false
		}
		return datedFolder{path: strings.Join(parts[:i+1], "/"), name: parts[i], year: y, mon: mo, day: d, prefix: prefix}, true
	}
	return datedFolder{}, false
}

func isPhoto(k media.Kind) bool { return k == media.KindImage || k == media.KindRaw }

func runBadDates(r *run) ([]Finding, error) {
	assets, err := r.s.db.ArchivedAssets(r.dbctx)
	if err != nil {
		return nil, err
	}
	r.phase(PhaseChecking, 0)
	now := r.s.now()
	noDate := r.boolOpt("no_date")
	var out []Finding
	for _, a := range assets {
		m, ok := r.metas[a.SHA256]
		if !ok || m.Problem != catalog.ProblemNone || !isPhoto(a.Kind) || !exifFormat(a.RelPath) {
			continue
		}
		r.res.Checked++
		f := Finding{Key: a.SHA256, Folder: sessionFolder(a.RelPath),
			Members: []Member{{SHA256: a.SHA256, RelPath: a.RelPath, Size: a.Size, Kind: a.Kind, Capture: captureText(m)}}}
		switch {
		case m.CaptureSource != string(media.SourceExif):
			if !noDate {
				continue
			}
			f.Reason, f.Detail = dateNone, "No date in the file"
		case m.CaptureTime.After(now.Add(futureSlack)):
			f.Reason, f.Detail = dateFuture, "In the future"
		case m.CaptureTime.Year() < resetBeforeYear:
			if df, ok := folderOf(a.RelPath); ok && df.year <= m.CaptureTime.Year() {
				continue // an old photo in a folder of its own year
			}
			f.Reason, f.Detail = dateReset, "Camera reset date"
		default:
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

func runFolderDates(r *run) ([]Finding, error) {
	assets, err := r.s.db.ArchivedAssets(r.dbctx)
	if err != nil {
		return nil, err
	}
	set, err := r.s.db.Settings(r.dbctx)
	if err != nil {
		return nil, err
	}
	r.phase(PhaseChecking, 0)
	span := r.intOpt("span_days")

	type dated struct {
		a    catalog.Asset
		date string // the folder date (day cutoff applied), YYYY-MM-DD
	}
	folders := map[string]datedFolder{}
	files := map[string][]dated{}
	for _, a := range assets {
		m, ok := r.metas[a.SHA256]
		if !ok || m.CaptureTime.IsZero() || (m.CaptureSource != string(media.SourceExif) && m.CaptureSource != string(media.SourceMvhd)) {
			continue
		}
		df, ok := folderOf(a.RelPath)
		if !ok {
			continue
		}
		r.res.Checked++
		folders[df.path] = df
		files[df.path] = append(files[df.path], dated{a: a, date: media.FolderDate(m.CaptureTime, set.DayStartsAt)})
	}
	var out []Finding
	for _, path := range slices.Sorted(func(yield func(string) bool) {
		for p := range folders {
			if !yield(p) {
				return
			}
		}
	}) {
		df, ff := folders[path], files[path]
		if len(ff) < minDated {
			continue
		}
		from, to := df.covers(span)
		var outside []dated
		for _, d := range ff {
			if d.date < from || d.date > to {
				outside = append(outside, d)
			}
		}
		if 2*len(outside) <= len(ff) {
			continue
		}
		slices.SortFunc(outside, func(a, b dated) int { return strings.Compare(a.date+a.a.RelPath, b.date+b.a.RelPath) })
		f := Finding{Key: path, Folder: path, Reason: "mismatch", Members: []Member{}, FolderDate: df.prefix,
			Outside: len(outside), Total: len(ff), From: outside[0].date, To: outside[len(outside)-1].date}
		f.Suggest = df.suggest(f.From)
		step := max(1, len(outside)/5)
		for i := 0; i < len(outside) && len(f.Samples) < 5; i += step {
			a := outside[i].a
			f.Samples = append(f.Samples, Member{SHA256: a.SHA256, RelPath: a.RelPath, Size: a.Size, Kind: a.Kind})
		}
		out = append(out, f)
	}
	return out, nil
}

// covers is the span of folder dates (YYYY-MM-DD, inclusive) the folder's
// name allows: a day folder from the day before its date to span days
// after (a trip filed under its first day); a month folder its month, a
// day either side.
func (df datedFolder) covers(span int) (from, to string) {
	const layout = "2006-01-02"
	if df.day == 0 {
		start := time.Date(df.year, time.Month(df.mon), 1, 0, 0, 0, 0, time.UTC)
		return start.AddDate(0, 0, -1).Format(layout), start.AddDate(0, 1, 0).Format(layout)
	}
	start := time.Date(df.year, time.Month(df.mon), df.day, 0, 0, 0, 0, time.UTC) // normalises 09-31 to 10-01
	return start.AddDate(0, 0, -1).Format(layout), start.AddDate(0, 0, span).Format(layout)
}

// suggest is the folder's name with its date replaced by date (a month
// folder keeps the month form).
func (df datedFolder) suggest(date string) string {
	repl := date
	if df.day == 0 {
		repl = date[:7]
		if strings.HasSuffix(df.prefix, "-00") {
			repl += "-00"
		}
	}
	return repl + strings.TrimPrefix(df.name, df.prefix)
}
