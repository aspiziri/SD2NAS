package checks

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// Old file names (MYPR-587): archive files that still have the names they
// arrived with (IMG_1234.HEIC, 20241114_0213234323.jpg, the owner's
// earlier 2024-11-14 - 01.04.ARW) rather than SD2NAS's own
// (media.DestFileName). One finding per session folder, with its files in
// three tiers; Rename files renames the first two, Rename anyway all three.

// CheckOldNames is the Old file names check.
const CheckOldNames = "old_names"

// Tiers of a file with an old name.
const (
	tierIPhone = "iphone" // an iPhone's own name, outside Capture One's subfolders: renamed by Rename files
	tierCamera = "camera" // a camera's name in a folder with no Capture One traces: renamed by Rename files
	tierDecide = "decide" // needs the owner's decision: only Rename anyway renames it
)

// Why a file needs the owner's decision (tier 3), and why one is never renamed.
const (
	whyCaptureOne = "capture_one" // Capture One traces in the session folder (or adjustments for the file)
	whyUnknown    = "unknown"     // a name no pattern knows: perhaps one the owner gave it
	whySidecar    = "sidecar"     // a sidecar with the same name would keep the old one
	whyOddDate    = "odd_date"    // its capture date looks wrong (a reset clock, the future)
	skipNoDate    = "no_date"     // no capture time in the file (or it's broken): never renamed
	skipUnindexed = "unindexed"   // a file with the same name that isn't a known sidecar and isn't indexed: never renamed
)

// sidecarExts are the files that may share a photo's name without being
// half of a pair: a group with one needs the owner's decision. Any other
// file with the same name that the index doesn't list (a RAW copied in
// since the scan, a format SD2NAS doesn't import such as .RW2) is taken
// for the other half, and the group is never renamed.
var sidecarExts = map[string]bool{
	".xmp": true, ".aae": true, ".thm": true, ".lrv": true, ".srt": true, ".dop": true, ".pp3": true, ".json": true, ".cos": true,
}

// namePattern is an old name the check knows, matched on the name without
// its extension. iPhone patterns make tier 1 (with an Apple camera); the
// rest are cameras' and the owner's earlier names (tier 2). Confirmed:
// whether the dry run on the real archive has seen it (see the report).
type namePattern struct {
	id, example string
	iphone      bool
	re          *regexp.Regexp
}

// namePatterns, the first match wins (IMG_1234 is an iPhone's before it is a DCF name).
var namePatterns = []namePattern{
	{id: "iphone_img", example: "IMG_1234", iphone: true, re: regexp.MustCompile(`(?i)^IMG_\d{4}$`)},
	{id: "iphone_edited", example: "IMG_E1234", iphone: true, re: regexp.MustCompile(`(?i)^IMG_E\d{4}$`)},
	{id: "onedrive_ios", example: "20241114_021323432_iOS", iphone: true, re: regexp.MustCompile(`(?i)^(19|20)\d{6}_\d{6,10}_iOS$`)},
	{id: "dated_digits", example: "20241114_0213234323", iphone: true, re: regexp.MustCompile(`^(19|20)\d{6}_\d{6,10}$`)},
	{id: "sd2nas_old", example: "2024-11-14 - 01.04", re: regexp.MustCompile(`^\d{4}-\d{2}-\d{2} - \d{2}\.\d{2}(\.\d{2})?(-\d+)?$`)},
	{id: "android", example: "PXL_20241114_012345678", re: regexp.MustCompile(`(?i)^(PXL|IMG|VID)_(19|20)\d{6}_\d{6,9}(_\w+)?$`)},
	{id: "dji", example: "DJI_20241114012345_0001_D", re: regexp.MustCompile(`(?i)^DJI_\d{14}_\d{4}(_[A-Z])?$`)},
	{id: "dcf", example: "DSC01234, GOPR1234, P1010123", re: regexp.MustCompile(`(?i)^[A-Z0-9_]{4}\d{4}$`)},
}

func patternOf(stem string) (namePattern, bool) {
	for _, p := range namePatterns {
		if p.re.MatchString(stem) {
			return p, true
		}
	}
	return namePattern{}, false
}

// newName is SD2NAS's own name without its extension: "2024-11-14 01.04.22",
// a burst's "-1", a video's " - 3840w - 29.970 - 12sec". Such files aren't listed.
var newName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}\.\d{2}\.\d{2}(-\d+)?( - .+)?$`)

// shapeOf is a name as the report groups the ones no pattern knows: each digit a #.
func shapeOf(stem string) string {
	var b strings.Builder
	for _, r := range stem {
		if r >= '0' && r <= '9' {
			r = '#'
		}
		b.WriteRune(r)
	}
	s := b.String()
	if len(s) > 48 {
		s = s[:48] + "…"
	}
	return s
}

// splitName is a file name's stem and extension (".HEIC", as written).
func splitName(name string) (stem, ext string) {
	ext = path.Ext(name)
	return strings.TrimSuffix(name, ext), ext
}

// nameFile is one file of a session folder as the catalog lists it.
type nameFile struct {
	rel  string
	sha  string
	size int64
	kind media.Kind
	meta catalog.AssetMeta
	read bool // meta was read by the header pass
}

func (f nameFile) dated() bool {
	return f.read && f.meta.Problem == catalog.ProblemNone && !f.meta.CaptureTime.IsZero() &&
		(f.meta.CaptureSource == string(media.SourceExif) || f.meta.CaptureSource == string(media.SourceMvhd))
}

func isApple(camera string) bool { return strings.HasPrefix(strings.ToLower(camera), "apple") }

// c1Traces is what Capture One left in a session folder.
type c1Traces struct {
	found string          // the first trace found, as the owner reads it; "" = none
	cos   map[string]bool // lowercased names of the files it keeps adjustments for (X.cos)
}

// folderNames is everything the tiers of one session folder depend on.
type folderNames struct {
	folder  string
	files   []nameFile          // the catalogued files whose session folder it is
	entries map[string][]string // a folder's names on disk, by its rel path (the folders files are in)
	traces  c1Traces
	never   bool
	now     time.Time
}

// nameGroup is files that are renamed together: those in one folder whose
// names differ only in their extension (a RAW and its JPG, a Live Photo
// and its MOV, HEIC/JPG twins).
type nameGroup struct {
	dir     string
	stem    string
	files   []nameFile // the lead first: the RAW, else the HEIC, else a photo, else the video
	tier    string     // tierIPhone, tierCamera, tierDecide; "" = never renamed (why says why)
	why     string
	detail  string // a sidecar's extension, the Capture One trace
	pattern string // the pattern its name matched; "" = none
	apple   bool
}

func leadRank(f nameFile) int {
	switch {
	case f.kind == media.KindRaw:
		return 0
	case isHEIC(f.rel):
		return 1
	case f.kind == media.KindImage:
		return 2
	}
	return 3
}

// underCaptureOne reports whether rel sits in a Capture One subfolder of folder.
func underCaptureOne(folder, rel string) bool {
	for _, part := range strings.Split(strings.TrimPrefix(path.Dir(rel), folder), "/") {
		switch strings.ToLower(part) {
		case "capture", "selects", "trash", "output":
			return true
		}
	}
	return false
}

// classify sorts fn's files with old names into groups with their tiers,
// ordered by the lead's capture time (bursts get their -1, -2 in order).
func classify(fn folderNames) []nameGroup {
	byKey := map[string]*nameGroup{}
	var keys []string
	for _, f := range fn.files {
		dir, name := path.Split(f.rel)
		stem, _ := splitName(name)
		if newName.MatchString(stem) {
			continue
		}
		key := dir + strings.ToLower(stem)
		g, ok := byKey[key]
		if !ok {
			g = &nameGroup{dir: strings.TrimSuffix(dir, "/"), stem: stem}
			byKey[key] = g
			keys = append(keys, key)
		}
		g.files = append(g.files, f)
	}
	out := make([]nameGroup, 0, len(keys))
	for _, k := range keys {
		g := byKey[k]
		slices.SortFunc(g.files, func(a, b nameFile) int { return cmp.Or(leadRank(a)-leadRank(b), strings.Compare(a.rel, b.rel)) })
		g.tier, g.why, g.detail = tierOf(fn, g)
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b nameGroup) int {
		return cmp.Or(a.files[0].meta.CaptureTime.Compare(b.files[0].meta.CaptureTime), strings.Compare(a.files[0].rel, b.files[0].rel))
	})
	return out
}

// tierOf is g's tier, or "" and why it is never renamed.
func tierOf(fn folderNames, g *nameGroup) (tier, why, detail string) {
	if p, ok := patternOf(g.stem); ok {
		g.pattern = p.id
	}
	other := false // a camera that isn't Apple's
	for _, f := range g.files {
		if !f.dated() {
			return "", skipNoDate, ""
		}
		switch {
		case isApple(f.meta.Camera):
			g.apple = true
		case f.meta.Camera != "":
			other = true
		}
	}
	if other {
		g.apple = false
	}
	members := map[string]bool{}
	for _, f := range g.files {
		members[strings.ToLower(path.Base(f.rel))] = true
	}
	// Another file with the same name: a known sidecar (sidecarExts), or
	// else the pair's other half, which the index doesn't list (copied in
	// since the last scan, not archived, or a format SD2NAS doesn't
	// import), so nothing goes.
	prefix := strings.ToLower(g.stem) + "."
	sidecar := ""
	for _, n := range fn.entries[g.dir] {
		l := strings.ToLower(n)
		if !strings.HasPrefix(l, prefix) || members[l] {
			continue
		}
		if !sidecarExts[strings.ToLower(path.Ext(n))] {
			return "", skipUnindexed, path.Base(n)
		}
		if sidecar == "" {
			sidecar = strings.ToLower(path.Ext(n))
		}
	}
	lead := g.files[0]
	t := lead.meta.CaptureTime
	if t.After(fn.now.Add(futureSlack)) {
		return tierDecide, whyOddDate, "in the future"
	}
	if t.Year() < resetBeforeYear {
		if df, ok := folderOf(lead.rel); !ok || df.year > t.Year() {
			return tierDecide, whyOddDate, "a camera's reset date"
		}
	}
	if g.pattern == "" {
		return tierDecide, whyUnknown, ""
	}
	if sidecar != "" {
		return tierDecide, whySidecar, sidecar
	}
	for _, f := range g.files {
		if fn.traces.cos[strings.ToLower(path.Base(f.rel))] {
			return tierDecide, whyCaptureOne, "Capture One keeps adjustments for " + path.Base(f.rel)
		}
	}
	p, _ := patternOf(g.stem)
	if p.iphone && g.apple && !slices.ContainsFunc(g.files, func(f nameFile) bool { return underCaptureOne(fn.folder, f.rel) }) {
		return tierIPhone, "", ""
	}
	if fn.traces.found != "" {
		return tierDecide, whyCaptureOne, fn.traces.found
	}
	return tierCamera, "", ""
}

// renameStep is one planned rename, with the group it goes with.
type renameStep struct {
	from, to string
	group    int
	tier     string
}

// planNames picks the new names of groups (those include takes): the
// lead's capture time for every photo of a group, a video's own capture
// time and its header (video reads it; nil: the stamp only), as an import
// names them, and the first free "-n" suffix for the whole group, names
// compared case-insensitively with everything in the folder and every name
// planned before.
func planNames(fn folderNames, groups []nameGroup, include func(nameGroup) bool, video func(rel string) *media.VideoMeta) []renameStep {
	taken := map[string]map[string]bool{}
	takenIn := func(dir string) map[string]bool {
		t, ok := taken[dir]
		if !ok {
			t = map[string]bool{}
			for _, n := range fn.entries[dir] {
				t[strings.ToLower(n)] = true
			}
			taken[dir] = t
		}
		return t
	}
	var out []renameStep
	n := 0
	for _, g := range groups {
		if g.tier == "" || !include(g) {
			continue
		}
		lead := g.files[0].meta.CaptureTime
		base := make([]string, len(g.files))
		for i, f := range g.files {
			_, ext := splitName(path.Base(f.rel))
			if f.kind == media.KindVideo {
				var vm *media.VideoMeta
				if video != nil {
					vm = video(f.rel)
				}
				t := f.meta.CaptureTime
				if leadRank(g.files[0]) == 3 {
					t = lead
				}
				base[i] = media.DestFileName(t, media.KindVideo, vm, ext)
				continue
			}
			base[i] = media.DestFileName(lead, f.kind, nil, ext)
		}
		t := takenIn(g.dir)
		var names []string
		for k := 0; ; k++ {
			names = names[:0]
			mine := map[string]bool{}
			free := true
			for _, b := range base {
				nm := media.SuffixName(b, k)
				l := strings.ToLower(nm)
				if t[l] || mine[l] {
					free = false
					break
				}
				mine[l] = true
				names = append(names, nm)
			}
			if free {
				break
			}
		}
		n++
		for i, f := range g.files {
			t[strings.ToLower(names[i])] = true
			out = append(out, renameStep{from: f.rel, to: g.dir + "/" + names[i], group: n, tier: g.tier})
		}
	}
	return out
}

// NameCounts is an Old file names finding's files by tier, and what the
// dry run reports about them.
type NameCounts struct {
	IPhone    int          `json:"iphone"`
	Camera    int          `json:"camera"`
	Decide    int          `json:"decide"`
	NoDate    int          `json:"no_date"`
	Unindexed int          `json:"unindexed,omitempty"` // held back: a file with the same name isn't indexed
	Held      []NameReason `json:"held,omitempty"`      // the held-back files by the other file's extension (Detail)
	Reasons   []NameReason `json:"reasons,omitempty"`   // the decide files by reason
	Patterns  []NameMatch  `json:"patterns,omitempty"`  // files by the old-name pattern they matched
	Shapes    []NameShape  `json:"shapes,omitempty"`    // names no pattern knows, by shape
	Traces    string       `json:"traces,omitempty"`    // the Capture One trace found in the folder
	Never     bool         `json:"never,omitempty"`     // the owner said never to rename files here; set when listed
}

// NameReason is why some files need the owner's decision.
type NameReason struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
	Files  int    `json:"files"`
}

// NameMatch is the files a pattern matched, by tier.
type NameMatch struct {
	Pattern string `json:"pattern"`
	IPhone  int    `json:"iphone,omitempty"`
	Camera  int    `json:"camera,omitempty"`
	Decide  int    `json:"decide,omitempty"`
	NoDate  int    `json:"no_date,omitempty"`
}

// NameShape is names no pattern knows (or iPhone files whose names no
// iPhone pattern knows), by shape: what the dry run shows to settle the
// pattern list.
type NameShape struct {
	Shape   string `json:"shape"`
	Apple   bool   `json:"apple,omitempty"`
	Files   int    `json:"files"`
	Example string `json:"example"`
}

// maxShapes is how many shapes a finding keeps (the most files first).
const maxShapes = 12

// countNames sums up groups.
func countNames(fn folderNames, groups []nameGroup) NameCounts {
	c := NameCounts{Traces: fn.traces.found}
	reasons := map[[2]string]int{}
	held := map[string]int{}
	pats := map[string]*NameMatch{}
	shapes := map[[2]string]*NameShape{}
	for _, g := range groups {
		k := len(g.files)
		switch g.tier {
		case tierIPhone:
			c.IPhone += k
		case tierCamera:
			c.Camera += k
		case tierDecide:
			c.Decide += k
			detail := g.detail // a sidecar's extension stays: the report lists them
			if g.why == whyCaptureOne && strings.HasPrefix(detail, "Capture One keeps") {
				detail = "" // per file: summed up by reason
			}
			reasons[[2]string{g.why, detail}] += k
		default:
			if g.why == skipUnindexed {
				c.Unindexed += k
				held[strings.ToLower(path.Ext(g.detail))] += k
			} else {
				c.NoDate += k
			}
		}
		if g.pattern != "" {
			m, ok := pats[g.pattern]
			if !ok {
				m = &NameMatch{Pattern: g.pattern}
				pats[g.pattern] = m
			}
			switch g.tier {
			case tierIPhone:
				m.IPhone += k
			case tierCamera:
				m.Camera += k
			case tierDecide:
				m.Decide += k
			default:
				m.NoDate += k
			}
		}
		if p, ok := patternOf(g.stem); !ok || g.apple && !p.iphone {
			key := [2]string{shapeOf(g.stem), fmt.Sprint(g.apple)}
			s, ok := shapes[key]
			if !ok {
				s = &NameShape{Shape: key[0], Apple: g.apple, Example: g.files[0].rel}
				shapes[key] = s
			}
			s.Files += k
		}
	}
	for k, n := range reasons {
		c.Reasons = append(c.Reasons, NameReason{Reason: k[0], Detail: k[1], Files: n})
	}
	slices.SortFunc(c.Reasons, func(a, b NameReason) int { return cmp.Or(b.Files-a.Files, strings.Compare(a.Reason, b.Reason)) })
	for ext, n := range held {
		c.Held = append(c.Held, NameReason{Reason: skipUnindexed, Detail: ext, Files: n})
	}
	slices.SortFunc(c.Held, func(a, b NameReason) int { return cmp.Or(b.Files-a.Files, strings.Compare(a.Detail, b.Detail)) })
	for _, p := range namePatterns {
		if m, ok := pats[p.id]; ok {
			c.Patterns = append(c.Patterns, *m)
		}
	}
	for _, s := range shapes {
		c.Shapes = append(c.Shapes, *s)
	}
	slices.SortFunc(c.Shapes, func(a, b NameShape) int { return cmp.Or(b.Files-a.Files, strings.Compare(a.Shape, b.Shape)) })
	if len(c.Shapes) > maxShapes {
		c.Shapes = c.Shapes[:maxShapes]
	}
	return c
}

// isTrace reports whether a folder entry is a Capture One trace: a session
// database, a CaptureOne folder, or a file's adjustments (X.cos).
func isTrace(e fs.DirEntry) bool {
	if e.IsDir() {
		return strings.EqualFold(e.Name(), "CaptureOne")
	}
	switch strings.ToLower(filepath.Ext(e.Name())) {
	case ".cosessiondb", ".cos":
		return true
	}
	return false
}

// sessionSub reports whether a folder right below a session folder is one
// of its own (Capture One's Capture/, Selects/ …), as sessionFolder has it.
func sessionSub(name string) bool {
	switch strings.ToLower(name) {
	case "capture", "selects", "videos", "output", "trash", "other":
		return true
	}
	return false
}

// readTraces walks session folder rel (photos root photos) for Capture One
// traces, anywhere in it (its Capture/, Selects/ … and their CaptureOne/
// folders, not the sessions in folders below it), and in the folders above
// it up to Archive/. The index skips these files, so it is the disk that
// is read.
func readTraces(photos, rel string) (c1Traces, error) {
	t := c1Traces{cos: map[string]bool{}}
	note := func(p string) {
		if t.found == "" {
			t.found = strings.TrimPrefix(filepath.ToSlash(p), catalog.ArchiveRoot)
		}
	}
	root := filepath.Join(photos, filepath.FromSlash(rel))
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == root {
				return fs.SkipAll
			}
			return err
		}
		if p == root {
			return nil
		}
		// A folder right below the session folder is its own session
		// (sessionFolder), unless it is one of Capture One's.
		if d.IsDir() && filepath.Dir(p) == root && !isTrace(d) && !sessionSub(d.Name()) {
			return fs.SkipDir
		}
		if !isTrace(d) {
			return nil
		}
		r, _ := filepath.Rel(photos, p)
		note(r)
		if !d.IsDir() && strings.EqualFold(filepath.Ext(d.Name()), ".cos") {
			t.cos[strings.ToLower(strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())))] = true
		}
		return nil
	})
	if err != nil {
		return c1Traces{}, err
	}
	for dir := path.Dir(rel); dir != ArchiveDir && dir != "." && dir != "/"; dir = path.Dir(dir) {
		entries, err := os.ReadDir(filepath.Join(photos, filepath.FromSlash(dir)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return c1Traces{}, err
		}
		for _, e := range entries {
			if isTrace(e) {
				note(dir + "/" + e.Name())
			}
		}
	}
	return t, nil
}

// readEntries lists what is on disk in each of dirs (rel paths).
func readEntries(photos string, dirs []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, d := range dirs {
		if _, ok := out[d]; ok {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(photos, filepath.FromSlash(d)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		out[d] = names
	}
	return out, nil
}

// oldNamed reports whether rel's name is an old one (not SD2NAS's own).
func oldNamed(rel string) bool {
	stem, _ := splitName(path.Base(rel))
	return !newName.MatchString(stem)
}

// stepTitle is a rename's one-line title.
func stepTitle(folder string, steps []renameStep, anyway bool) string {
	verb := "Renamed"
	if anyway {
		verb = "Renamed (anyway)"
	}
	files := "files"
	if len(steps) == 1 {
		files = "file"
	}
	return fmt.Sprintf("%s %d %s in %s", verb, len(steps), files, path.Base(folder))
}

func toSteps(rs []renameStep) []archiveops.Step {
	out := make([]archiveops.Step, len(rs))
	for i, r := range rs {
		out[i] = archiveops.Step{Op: catalog.OpRename, From: r.from, To: r.to, Group: r.group}
	}
	return out
}
