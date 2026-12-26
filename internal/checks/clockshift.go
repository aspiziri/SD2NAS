package checks

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// What GPS clock mismatch (gpsclock.go) and its Shift times share: which of
// a camera's files in a folder a finding is about, given what earlier
// changes already moved.

// earlierShift is what applied changes did to a file's capture time. Those
// that were reverted don't count.
type earlierShift struct {
	last    int64         // the newest change that moved it; 0: none
	clock   int64         // the newest Shift times on a GPS clock finding; 0: none
	clockBy time.Duration // how far that one moved it
	by      time.Duration // how far all of them moved it
	set     bool          // Set date wrote a time into it: by says nothing about its clock
}

// shiftHistory tells a file's earlier shifts by its content, so a renamed
// file or folder keeps them, and one that another program edited since by
// the path the change left it at, through later renames.
type shiftHistory struct {
	content map[string]earlierShift // by SHA-256
	path    map[string]pathShift    // by where the file is now
	shifted map[clockGroup]bool     // folders and cameras that had a Shift times
}

type pathShift struct {
	earlierShift
	camera string
	times  bool // Shift times moved it, for camera
}

// clockGroup is a folder's files of one camera, as the check groups them.
type clockGroup struct{ folder, camera string }

func loadShifts(ctx context.Context, db *catalog.DB) (shiftHistory, error) {
	steps, err := db.PastSteps(ctx)
	if err != nil {
		return shiftHistory{}, err
	}
	return newShiftHistory(steps)
}

// newShiftHistory follows the files through steps, which come in the order
// the changes were made.
func newShiftHistory(steps []catalog.PastStep) (shiftHistory, error) {
	h := shiftHistory{content: map[string]earlierShift{}, path: map[string]pathShift{}, shifted: map[clockGroup]bool{}}
	for _, s := range steps {
		if s.Op == catalog.OpRename {
			h.rename(s)
			continue
		}
		if s.Op != catalog.OpRewrite || s.Action != ActionShiftTimes && s.Action != ActionShiftClock && s.Action != ActionSetDate {
			continue
		}
		var in struct {
			Camera  string `json:"camera"`
			Seconds *int64 `json:"seconds"`
			Date    string `json:"date"`
		}
		if err := json.Unmarshal([]byte(s.Input), &in); err != nil {
			return h, fmt.Errorf("the input of change %d: %w", s.Changeset, err)
		}
		e, ok := h.of(s.SHA256, s.From)
		if ok || s.Done || !h.shifted[clockGroup{clockFolder(s.From), in.Camera}] {
			h.content[s.SHA256] = e // a file with it now wasn't moved by this step
		}
		if !s.Done {
			continue
		}
		p := h.path[s.From]
		e.last = s.Changeset
		if in.Date != "" || in.Seconds == nil {
			e.set = true
		} else {
			by := time.Duration(*in.Seconds) * time.Second
			e.by += by
			if s.Action == ActionShiftClock {
				e.clock, e.clockBy = s.Changeset, by
			}
		}
		h.content[s.NewSHA256] = e
		p.earlierShift = e
		if s.Action != ActionSetDate {
			p.camera, p.times = in.Camera, true
			h.shifted[clockGroup{clockFolder(s.To), in.Camera}] = true
		}
		delete(h.path, s.From)
		h.path[s.To] = p
	}
	for rel, p := range h.path { // where they are now
		if p.times {
			h.shifted[clockGroup{clockFolder(rel), p.camera}] = true
		}
	}
	return h, nil
}

func (h shiftHistory) rename(s catalog.PastStep) {
	if !s.Dir {
		if p, ok := h.path[s.From]; ok {
			delete(h.path, s.From)
			h.path[s.To] = p
		}
		return
	}
	moved := map[string]pathShift{}
	for rel, p := range h.path {
		if below, ok := strings.CutPrefix(rel, s.From+"/"); ok {
			delete(h.path, rel)
			moved[s.To+"/"+below] = p
		}
	}
	maps.Copy(h.path, moved)
	for g := range maps.Clone(h.shifted) {
		if g.folder == s.From || strings.HasPrefix(g.folder, s.From+"/") {
			delete(h.shifted, g)
			g.folder = s.To + g.folder[len(s.From):]
			h.shifted[g] = true
		}
	}
}

// of is what earlier changes did to the file at rel with content sha. ok is
// false when no change knows the content or the path: it was never moved,
// or it was edited and renamed since.
func (h shiftHistory) of(sha, rel string) (e earlierShift, ok bool) {
	if e, ok := h.content[sha]; ok {
		return e, true
	}
	p, ok := h.path[rel]
	return p.earlierShift, ok
}

// clockFile is one of a camera's dated files in a folder.
type clockFile struct {
	a       catalog.Asset
	m       catalog.AssetMeta
	earlier earlierShift
	lost    bool      // Shift times ran on its folder and camera, and whether it moved this file can't be told
	gps     bool      // it has a GPS time to go by
	t       clockTime // its own time next to GPS time
	fix     clockTime // the same as the first photo with that GPS time tells it (sameFix)
	unsure  bool      // fix is off, and its own time may still be right
	off     bool      // it shows the finding's difference
	left    string    // why Shift times leaves it alone; "" = it doesn't
}

// clockFiles are the camera's files ff, ready to be judged.
func (h shiftHistory) clockFiles(ff []shiftFile) []*clockFile {
	out := make([]*clockFile, 0, len(ff))
	for _, f := range ff {
		c := &clockFile{a: f.a, m: f.meta}
		var ok bool
		if c.earlier, ok = h.of(f.a.SHA256, f.a.RelPath); !ok {
			c.lost = h.shifted[clockGroup{clockFolder(f.a.RelPath), f.meta.Camera}]
		}
		if isPhoto(f.a.Kind) && f.meta.Problem == catalog.ProblemNone {
			c.t, c.gps = clockTimeOf(f.meta)
			c.fix = c.t
		}
		out = append(out, c)
	}
	for _, same := range sameFix(out) {
		for _, c := range same {
			c.fix = c.like(same[0])
			c.unsure = c.fix.reason() != "" && c.t.mayBeRight(c.t.wall-c.fix.wall)
		}
	}
	return out
}

// sameFix are the photos that share a GPS time, by that time, each in the
// order they were taken: the receiver hadn't a new fix yet, so the first is
// the closest to it, and the others look further off than the clock was.
// How far they are apart is told by the times the camera wrote: a JPG that
// was shifted since says nothing about the RAW file next to it.
func sameFix(ff []*clockFile) map[fixKey][]*clockFile {
	out := map[fixKey][]*clockFile{}
	for _, c := range ff {
		if c.gps && !c.earlier.set {
			k := fixKey{c.t.gps, c.t.zoned}
			out[k] = append(out[k], c)
		}
	}
	for _, same := range out {
		slices.SortStableFunc(same, func(a, b *clockFile) int { return cmp.Compare(a.was(), b.was()) })
	}
	return out
}

type fixKey struct {
	at    time.Time
	zoned bool
}

// was is how far off the camera wrote c's time.
func (c *clockFile) was() time.Duration { return c.t.off() - c.earlier.by }

// like is c's time if it had been taken when p was, which has the same GPS time.
func (c *clockFile) like(p *clockFile) clockTime {
	t := c.t
	t.wall -= c.was() - p.was()
	return t
}

// counted is the time that says how c's clock was. A photo that agrees with
// GPS time is right, whatever the others with its GPS time say; one that may
// be right (unsure) doesn't count.
func (c *clockFile) counted() (clockTime, bool) {
	switch {
	case !c.gps || c.unsure:
		return clockTime{}, false
	case c.t.reason() == "":
		return c.t, true
	}
	return c.fix, true
}

// Why Shift times on a GPS clock finding leaves a file alone.
const (
	leftAgrees = "The time already agrees with GPS time."
	leftFits   = "No time zone is given, and the time fits one, so the clock may have been right."
	leftOther  = "The clock was off by a different amount."
	leftUnsure = "The time may already be right: another photo with the same GPS time is off, but SD2NAS can't tell whether this one is."
	leftMoved  = "There is no GPS time to go by, and Shift times or Set date already moved it."
	leftLost   = "There is no GPS time to go by. Shift times already moved this camera's files here, and SD2NAS can't tell whether this was one of them."
)

// judge marks which of a camera's files a finding of off, for reason, is
// about, and which of them Shift times leaves alone. A photo's own GPS time
// comes first; only one that neither agrees with it nor is off by that
// amount is judged by the others with its GPS time. A file without GPS time
// goes with the others, but only once: an earlier change that moved it put
// it right, unless most of the photos moved with it are still off.
func judge(ff []*clockFile, reason string, off ClockOff) {
	same := sameFix(ff)
	still := map[int64]int{} // by change: photos it moved that are off, less those that aren't
	for _, c := range ff {
		if !c.gps {
			continue
		}
		c.left = c.why(same[fixKey{c.t.gps, c.t.zoned}], reason, off)
		c.off = c.left == ""
		switch {
		case c.off:
			still[c.earlier.last]++
		case !c.unsure:
			still[c.earlier.last]--
		}
	}
	for _, c := range ff {
		switch {
		case c.gps:
		case c.lost:
			c.left = leftLost
		case c.earlier.last != 0 && still[c.earlier.last] <= 0:
			c.left = leftMoved
		}
		if why := neverRewritten(c.a, c.m); why != "" {
			c.left = why
		}
	}
}

// why says why a finding of off, for reason, isn't about photo c; "" = it
// is. same are the photos with its GPS time.
func (c *clockFile) why(same []*clockFile, reason string, off ClockOff) string {
	switch own := c.t.left(reason, off); {
	case c.unsure:
		return leftUnsure
	case c.t.reason() == "":
		return own
	case c.earlier.clock != 0 && c.fix.reason() == "": // the shift put it right: it was only taken long after its fix
		return c.fix.left(reason, off)
	case own == "":
		return ""
	}
	if !c.earlier.set {
		for _, p := range same {
			if p.was() <= c.was() && c.like(p).left(reason, off) == "" {
				return ""
			}
		}
	}
	return c.fix.left(reason, off)
}

// again finds photos that are off by what an earlier Shift times corrected
// in others of ff: it skipped them, or they came later. That says more than
// how many of them agree. movable: only among the files a shift can rewrite.
func again(ff []*clockFile, movable bool) (reason string, off ClockOff, ok bool) {
	var best []clockTime
	var by time.Duration
	tried := map[time.Duration]bool{}
	for _, m := range ff {
		if m.earlier.clock == 0 || m.earlier.set {
			continue
		}
		for _, d := range []time.Duration{m.earlier.clockBy, m.earlier.by} { // it was moved more than once: by all of them too
			if d == 0 || tried[d] {
				continue
			}
			tried[d] = true
			var hit []clockTime
			for _, c := range ff {
				if movable && neverRewritten(c.a, c.m) != "" {
					continue
				}
				if t, ok := c.offBy(-d); ok {
					hit = append(hit, t)
				}
			}
			if len(hit) > len(best) {
				best, by = hit, d
			}
		}
	}
	if len(best) == 0 {
		return "", ClockOff{}, false
	}
	slices.SortFunc(best, func(a, b clockTime) int { return cmp.Compare(a.off(), b.off()) })
	t := best[len(best)/2]
	off = ClockOff{Seconds: int64(-by / time.Second), Again: int64(by / time.Second)}
	switch reason = t.reason(); reason {
	case clockNoZone: // the amount is off UTC
		off.Seconds, off.Least = int64(t.off()/time.Second), int64(zoneMiss(t.off())/time.Second)
	case clockWrong:
		if !agreed(ff, by) {
			reason = clockLoose
		}
	}
	return reason, off, true
}

// offBy: the photo is off by amount, by its own time or by the first with
// its GPS time. t is the time that says so.
func (c *clockFile) offBy(amount time.Duration) (t clockTime, ok bool) {
	if !c.gps || c.unsure || c.t.reason() == "" || c.earlier.clock != 0 && c.fix.reason() == "" {
		return clockTime{}, false
	}
	for _, t := range []clockTime{c.t, c.fix} {
		miss := (t.off() - amount).Abs()
		if !t.zoned { // the shift would make it fit a zone
			miss = zoneMiss(t.wall - amount)
		}
		if t.reason() != "" && miss <= media.GPSTolerance {
			return t, true
		}
	}
	return clockTime{}, false
}

// agreed: the photos show for certain that the clock was off by -by, those
// a shift by that much corrected included.
func agreed(ff []*clockFile, by time.Duration) bool {
	fixes := map[fixKey]time.Duration{}
	for _, c := range ff {
		if !c.gps || !c.fix.zoned || c.earlier.set {
			continue
		}
		was := c.fix.off()
		if c.earlier.clock != 0 && (c.earlier.by == by || c.earlier.clockBy == by) {
			was -= by
		}
		if (was + by).Abs() <= sureGPS {
			fixes[fixKey{c.t.gps, true}] = was
		}
	}
	return len(sameAmount(slices.Collect(maps.Values(fixes)), sureGPS)) >= minGPS
}

// stage is the newest Shift times applied to GPS clock findings of these
// files; 0: none.
func stage(ff []*clockFile) (change int64) {
	for _, c := range ff {
		change = max(change, c.earlier.clock)
	}
	return change
}

// contentIDs are the photos' contents, shortened, in order.
func contentIDs(ff []*clockFile) []string {
	var out []string
	for _, c := range ff {
		out = append(out, c.a.SHA256[:16])
	}
	slices.Sort(out)
	return out
}
