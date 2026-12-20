package checks

import (
	"cmp"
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
	// minUTCDay is how many files the first day of a folder needs before an
	// off-by-one-day UTC name is listed: one stray photo can't trigger it.
	minUTCDay = 2
)

// Reasons of a folder/date mismatch finding.
const (
	folderMismatch = "mismatch" // most files fall outside the folder's dates
	folderUTC      = "utc"      // a day folder named after its photos' UTC date, a day off
)

// Groups of a folder/date mismatch finding, the most urgent first.
const (
	groupYear  = "year"  // 11 calendar months or more off
	groupMonth = "month" // 32 days to 10 months off (a month folder: a month or more)
	groupDays  = "days"  // 2 to 31 days off
	groupUTC   = "utc"   // off by one day: named after the UTC date
)

// yearMonths is how many calendar months off a folder is a wrong year: the
// review page words 11 to 13 months as "a year", so a year typo that is
// also a few days or weeks off (a day early in UTC, a trip filed under its
// last day) is grouped the way its line reads.
const yearMonths = 11

func badDatesCheck() *check {
	return &check{id: CheckBadDates, title: "Bad capture dates", headers: true, run: runBadDates,
		options: []option{{key: "no_date", def: true}}}
}

func folderDatesCheck() *check {
	return &check{id: CheckFolderDates, title: "Folder/date mismatch", headers: true, grouped: true, run: runFolderDates,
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

	folders := map[string]datedFolder{}
	files := map[string][]datedFile{}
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
		d := datedOf(a, m.CaptureTime, set.DayStartsAt)
		d.camera = m.Camera
		files[df.path] = append(files[df.path], d)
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
		slices.SortFunc(ff, func(a, b datedFile) int { return strings.Compare(a.date+a.a.RelPath, b.date+b.a.RelPath) })
		if f, ok := mismatchFinding(df, ff, span); ok {
			out = append(out, f)
		} else if f, ok := utcFinding(df, ff); ok {
			out = append(out, f)
		}
	}
	return out, nil
}

// datedFile is one dated file of a session folder.
type datedFile struct {
	a      catalog.Asset
	camera string // the EXIF or video header's camera; "" = none
	date   string // the folder date (day cutoff applied), YYYY-MM-DD
	day    string // the wall-clock calendar date, YYYY-MM-DD
	utc    string // the UTC calendar date, YYYY-MM-DD
	at     string // the capture wall clock, catalog.CaptureLayout
}

func datedOf(a catalog.Asset, t time.Time, dayStartsAt time.Duration) datedFile {
	return datedFile{a: a, date: media.FolderDate(t, dayStartsAt), day: t.Format(dateLayout), utc: t.UTC().Format(dateLayout),
		at: t.Format(catalog.CaptureLayout)}
}

const dateLayout = "2006-01-02"

// mismatchFinding lists df when more than half of its files ff (sorted by
// date) fall outside the dates its name covers.
func mismatchFinding(df datedFolder, ff []datedFile, span int) (Finding, bool) {
	if len(ff) < minDated {
		return Finding{}, false
	}
	from, to := df.covers(span)
	var outside []datedFile
	for _, d := range ff {
		if d.date < from || d.date > to {
			outside = append(outside, d)
		}
	}
	if 2*len(outside) <= len(ff) {
		return Finding{}, false
	}
	f := folderFinding(df, folderMismatch, outside, ff)
	f.OffsetDays, f.Group = df.offset(f.From)
	return f, true
}

// utcFinding lists a day folder named a day off its first photos' date,
// where that day off is the UTC date of one of them that isn't explained
// by its wall clock (a party past midnight): the folder was named from an
// iPhone's file names, which are UTC. ff is sorted by date.
func utcFinding(df datedFolder, ff []datedFile) (Finding, bool) {
	if df.day == 0 || len(ff) < minUTCDay {
		return Finding{}, false
	}
	first := ff[0].date
	n := 0
	for n < len(ff) && ff[n].date == first {
		n++
	}
	day := df.date()
	if n < minUTCDay || daysBetween(day, first) != 1 {
		return Finding{}, false
	}
	if !slices.ContainsFunc(ff[:n], func(d datedFile) bool { return d.utc == day && d.day != day }) {
		return Finding{}, false
	}
	f := folderFinding(df, folderUTC, ff[:n], ff)
	f.OffsetDays, f.Group = 1, groupUTC
	return f, true
}

// folderFinding is df's finding for its files off its date (sorted by
// date) out of all its dated files: their dates, up to five samples spread
// over them, the name the earliest of them suggests, and every dated file
// by camera.
func folderFinding(df datedFolder, reason string, off, all []datedFile) Finding {
	f := Finding{Key: df.path, Folder: df.path, Reason: reason, Members: []Member{}, FolderDate: df.prefix,
		Outside: len(off), Total: len(all), From: off[0].date, To: off[len(off)-1].date, Cameras: cameras(all)}
	f.Suggest = df.suggest(f.From)
	step := max(1, len(off)/5)
	for i := 0; i < len(off) && len(f.Samples) < 5; i += step {
		a := off[i].a
		f.Samples = append(f.Samples, Member{SHA256: a.SHA256, RelPath: a.RelPath, Size: a.Size, Kind: a.Kind, Capture: off[i].at})
	}
	return f
}

// cameras groups a folder's dated files (sorted by date) by camera, each
// with its date range: the earliest camera first, then by name.
func cameras(ff []datedFile) []Camera {
	at := map[string]int{}
	var out []Camera
	for _, d := range ff {
		i, ok := at[d.camera]
		if !ok {
			i = len(out)
			at[d.camera] = i
			out = append(out, Camera{Camera: d.camera, From: d.date})
		}
		c := &out[i]
		c.Files++
		c.From, c.To = min(c.From, d.date), max(c.To, d.date)
	}
	slices.SortStableFunc(out, func(a, b Camera) int {
		return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.Camera, b.Camera))
	})
	return out
}

// covers is the span of folder dates (YYYY-MM-DD, inclusive) the folder's
// name allows: a day folder from the day before its date to span days
// after (a trip filed under its first day); a month folder its month, a
// day either side.
func (df datedFolder) covers(span int) (from, to string) {
	const layout = dateLayout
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

// date is a day folder's date, YYYY-MM-DD (2007-09-31 reads as 2007-10-01),
// or a month folder's first day.
func (df datedFolder) date() string {
	return time.Date(df.year, time.Month(df.mon), max(df.day, 1), 0, 0, 0, 0, time.UTC).Format(dateLayout)
}

// offset is how far the date from (YYYY-MM-DD) is off df's name, in days,
// and the group that puts it in. A month folder counts its days from its
// first day. Both kinds are a wrong year from yearMonths calendar months
// off, as the review page words it; below that a day folder is a wrong
// month from 32 days, and a month folder from a month however few days
// that is.
func (df datedFolder) offset(from string) (days int, group string) {
	days = daysBetween(df.date(), from)
	t, _ := time.Parse(dateLayout, from)
	months := abs((t.Year()-df.year)*12 + int(t.Month()) - df.mon)
	switch {
	case months >= yearMonths:
		return days, groupYear
	case df.day == 0 && months >= 1, df.day != 0 && days >= 32:
		return days, groupMonth
	}
	return days, groupDays
}

// daysBetween is how many days a is from b (both YYYY-MM-DD), never negative.
func daysBetween(a, b string) int {
	ta, _ := time.Parse(dateLayout, a)
	tb, _ := time.Parse(dateLayout, b)
	return abs(int(tb.Sub(ta).Hours()) / 24)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
