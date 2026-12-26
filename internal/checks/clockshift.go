package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// What GPS clock mismatch (gpsclock.go) and its Shift times share: which of
// a camera's files in a folder a finding is about, given what earlier
// changes already moved.

// earlierShift is what applied changes did to a file's capture time. Those
// that were reverted don't count.
type earlierShift struct {
	last  int64         // the newest change that moved it; 0: none
	clock int64         // the newest Shift times on a GPS clock finding; 0: none
	by    time.Duration // how far all of them moved it
	set   bool          // Set date wrote a time into it: by says nothing about its clock
}

// shiftHistory tells a file's earlier shifts by its content, so a renamed
// file or folder keeps them.
type shiftHistory map[string][]pastShift // by the content a change left

type pastShift struct {
	change int64
	from   string // the content before it
	clock  bool
	by     time.Duration
	set    bool
}

func loadShifts(ctx context.Context, db *catalog.DB) (shiftHistory, error) {
	rr, err := db.AppliedRewrites(ctx)
	if err != nil {
		return nil, err
	}
	h := shiftHistory{}
	for _, r := range rr {
		var in struct {
			Seconds *int64 `json:"seconds"`
			Date    string `json:"date"`
		}
		if r.Action != ActionShiftTimes && r.Action != ActionShiftClock && r.Action != ActionSetDate {
			continue
		}
		if err := json.Unmarshal([]byte(r.Input), &in); err != nil {
			return nil, fmt.Errorf("the input of change %d: %w", r.Changeset, err)
		}
		p := pastShift{change: r.Changeset, from: r.SHA256, clock: r.Action == ActionShiftClock, set: in.Date != "" || in.Seconds == nil}
		if !p.set {
			p.by = time.Duration(*in.Seconds) * time.Second
		}
		h[r.NewSHA256] = append(h[r.NewSHA256], p) // the oldest first
	}
	return h, nil
}

// of follows content sha back through the changes that made it, each older
// than the one after it (a shift there and back can make the same content twice).
func (h shiftHistory) of(sha string) earlierShift {
	var e earlierShift
	before := int64(1<<63 - 1)
	for {
		pp := h[sha]
		i := len(pp) - 1
		for i >= 0 && pp[i].change >= before {
			i--
		}
		if i < 0 {
			return e
		}
		p := pp[i]
		e.last = max(e.last, p.change)
		if p.clock {
			e.clock = max(e.clock, p.change)
		}
		e.by += p.by
		e.set = e.set || p.set
		sha, before = p.from, p.change
	}
}

// clockFile is one of a camera's dated files in a folder.
type clockFile struct {
	a       catalog.Asset
	m       catalog.AssetMeta
	earlier earlierShift
	t       clockTime // its time next to GPS time, as sameFix settled it
	gps     bool      // it has a GPS time to go by
	off     bool      // it shows the finding's difference
	left    string    // why Shift times leaves it alone; "" = it doesn't
}

// clockFiles are the camera's files ff, ready to be judged.
func (h shiftHistory) clockFiles(ff []shiftFile) []*clockFile {
	out := make([]*clockFile, 0, len(ff))
	for _, f := range ff {
		c := &clockFile{a: f.a, m: f.meta, earlier: h.of(f.a.SHA256)}
		if isPhoto(f.a.Kind) && f.meta.Problem == catalog.ProblemNone {
			c.t, c.gps = clockTimeOf(f.meta)
		}
		out = append(out, c)
	}
	sameFix(out)
	return out
}

// maxFixAge: a photo that agrees with GPS time isn't judged by one that far
// before it: its clock was put right in between, more likely than the
// receiver kept an old fix so long that it only seems to agree.
const maxFixAge = 30 * time.Minute

// sameFix judges photos that share a GPS time by the first of them: the
// receiver hadn't a new fix yet, so that one is the closest to it, and the
// clock was as wrong for the others. How far they are apart is told by the
// times the camera wrote: a JPG that was shifted since says nothing about
// the RAW file next to it.
func sameFix(ff []*clockFile) {
	type fix struct {
		at    time.Time
		zoned bool
	}
	first := map[fix]time.Duration{}
	each := func(do func(c *clockFile, k fix, was time.Duration)) {
		for _, c := range ff {
			if c.gps && !c.earlier.set {
				do(c, fix{c.t.gps, c.t.zoned}, c.t.off()-c.earlier.by)
			}
		}
	}
	each(func(_ *clockFile, k fix, was time.Duration) {
		if d, ok := first[k]; !ok || was < d {
			first[k] = was
		}
	})
	each(func(c *clockFile, k fix, was time.Duration) {
		later := was - first[k]
		if later > maxFixAge && (clockTime{wall: was + c.t.zone, zone: c.t.zone, zoned: c.t.zoned}).reason() == "" {
			return
		}
		c.t.wall -= later
	})
}

// Why Shift times on a GPS clock finding leaves a file alone.
const (
	leftAgrees = "The time already agrees with GPS time."
	leftFits   = "No time zone is given, and the time fits one, so the clock may have been right."
	leftOther  = "The clock was off by a different amount."
	leftMoved  = "There is no GPS time to go by, and Shift times or Set date already moved it."
)

// judge marks which of a camera's files a finding of off, for reason, is
// about, and which of them Shift times leaves alone. A file without GPS
// time goes with the others, but only once: an earlier change that moved it
// put it right, unless most of the photos moved with it are still off.
func judge(ff []*clockFile, reason string, off ClockOff) {
	still := map[int64]int{} // by change: photos it moved that are off, less those that aren't
	for _, c := range ff {
		if !c.gps {
			continue
		}
		c.left = c.t.left(reason, off)
		c.off = c.left == ""
		if c.off {
			still[c.earlier.last]++
		} else {
			still[c.earlier.last]--
		}
	}
	for _, c := range ff {
		if !c.gps && c.earlier.last != 0 && still[c.earlier.last] <= 0 {
			c.left = leftMoved
		}
		if why := neverRewritten(c.a, c.m); why != "" {
			c.left = why
		}
	}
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
