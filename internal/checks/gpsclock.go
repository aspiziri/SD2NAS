package checks

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// GPS clock mismatch (MYPR-652): cameras whose clock disagrees with the GPS
// time in the same photos. Imports warn about this (ingest.CheckClock);
// this looks at the photos that are already archived, by folder and camera,
// since that is what Shift times corrects.
//
// EXIF writes the camera's local time and GPS writes UTC, so the two always
// differ by the time zone. Where the photos say which zone the camera was
// set to, the rest of the difference is the clock's error, but one that
// another time zone explains is only possible: the clock was probably right
// for another place. So is one of exactly a day, or one the photos agree on
// too loosely. Where they don't, a difference that some zone explains
// is what a right clock looks like and isn't listed, so a clock wrong by
// whole hours can't be noticed. One that no zone explains is possible.
const CheckGPSClock = "gps_clock"

// Reasons of a GPS clock finding.
const (
	clockWrong  = "clock"   // the photos name their zone, and no other explains the difference
	clockLoose  = "loose"   // possible: the same, but they agree too little on how far (old GPS fixes look like this)
	clockDay    = "day"     // possible: exactly a day, which a GPS date written in local time looks like
	clockZone   = "zone"    // possible: another zone explains it
	clockNoZone = "no_zone" // possible: the photos name no zone, and none explains it
)

const (
	// minGPS is how many photos with a GPS time of their own a camera needs in a folder.
	minGPS = 3
	// sureGPS: a clock is wrong for certain only if minGPS of them agree this
	// closely on how far. Photos taken a while after the last fix are off by
	// how old it was, and a few of those easily agree to within GPSTolerance.
	sureGPS = time.Minute
	// gpsReceiverOff: a camera this far ahead of GPS time has a wrong
	// receiver, not a wrong clock. GPS counts 1,024 weeks and starts again,
	// so an old one is 19.6 years behind; one that never had a fix says 1980.
	gpsReceiverOff = 19 * 365 * 24 * time.Hour
)

// ClockOff is how far a camera's clock was off GPS time in a folder.
type ClockOff struct {
	Seconds int64 `json:"seconds"`         // how far ahead of GPS time (negative: behind); no_zone: of UTC, the camera's zone included
	Least   int64 `json:"least,omitempty"` // no_zone: how far off it was at least, whatever its zone (seconds)
	GPS     int   `json:"gps"`             // photos with GPS time
	Off     int   `json:"off"`             // of those, the ones off by Seconds: what Shift times corrects
	Photos  int   `json:"photos"`          // the camera's dated photos in the folder
	Shift   int   `json:"shift"`           // how many files Shift times would move; 0: all are of a kind it never rewrites, or were moved before

	// After: Shift times was applied here before, and this is what is still
	// off: first what another shift can correct. Seen are all photos off by any amount (contentIDs), so that a
	// dismissal lasts until another one turns up; it isn't sent to the page.
	After bool     `json:"after,omitempty"`
	Rest  int      `json:"rest,omitempty"`  // after: photos off by another amount
	Again int64    `json:"again,omitempty"` // after: the shift applied here before that corrects these too (seconds)
	Seen  []string `json:"seen,omitempty"`
}

func gpsClockCheck() *check {
	return &check{id: CheckGPSClock, title: "GPS clock mismatch", headers: true, run: runGPSClock,
		coverage: func(ctx context.Context, db *catalog.DB) (c Coverage, err error) {
			c.Files, c.Checked, err = db.PhotosRead(ctx, headerReader)
			return c, err
		}}
}

// clockFolder is the folder a file's camera is judged in: its dated folder,
// else the one it is grouped under.
func clockFolder(rel string) string {
	if df, ok := anyFolderOf(rel); ok {
		return df.path
	}
	return sessionFolder(rel)
}

func runGPSClock(r *run) ([]Finding, error) {
	assets, err := r.s.db.ArchivedAssets(r.dbctx)
	if err != nil {
		return nil, err
	}
	set, err := r.s.db.Settings(r.dbctx)
	if err != nil {
		return nil, err
	}
	r.phase(PhaseChecking, 0)
	past, err := loadShifts(r.dbctx, r.s.db)
	if err != nil {
		return nil, err
	}
	dismissed, err := r.s.dismissedClocks(r.dbctx)
	if err != nil {
		return nil, err
	}
	type group struct {
		folder, camera string
		photos         int
		files          []shiftFile
	}
	groups := map[string]*group{}
	for _, a := range assets {
		m := r.metas[a.SHA256]
		if m.Problem != catalog.ProblemNone || !hasCapture(m) || !cameraKnown(a, m) {
			continue
		}
		folder := clockFolder(a.RelPath)
		key := folder + "\n" + m.Camera
		g := groups[key]
		if g == nil {
			g = &group{folder: folder, camera: m.Camera}
			groups[key] = g
		}
		g.files = append(g.files, shiftFile{a: a, meta: m})
		if isPhoto(a.Kind) {
			g.photos++
		}
	}
	var out []Finding
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		g := groups[key]
		ff := past.clockFiles(g.files)
		var times, movable []clockTime
		var dated []datedFile
		of := func(c *clockFile) datedFile {
			d := datedOf(c.a, c.m.CaptureTime, set.DayStartsAt)
			d.camera = g.camera
			return d
		}
		for _, c := range ff {
			if !c.gps {
				continue
			}
			r.res.Checked++
			dated = append(dated, of(c))
			if t, ok := c.counted(); ok {
				times = append(times, t)
				if neverRewritten(c.a, c.m) == "" {
					movable = append(movable, t)
				}
			}
		}
		change := stage(ff)
		var reason string
		var off ClockOff
		ok := false
		if change != 0 { // the RAW files it couldn't move mustn't hide another error behind the first
			if reason, off, ok = judgeClock(movable, true); reason != clockWrong {
				if x, y, found := again(ff, true); found {
					reason, off, ok = x, y, true
				}
			}
		}
		if !ok {
			if reason, off, ok = judgeClock(times, change != 0); change != 0 && reason != clockWrong {
				if x, y, found := again(ff, false); found {
					reason, off, ok = x, y, true
				}
			}
		}
		if !ok {
			continue
		}
		judge(ff, reason, off)
		var wrong []datedFile
		var bad []*clockFile // off by any amount
		for _, c := range ff {
			if c.off {
				wrong = append(wrong, of(c))
			}
			if t, ok := c.counted(); c.off || ok && t.reason() != "" {
				bad = append(bad, c)
			}
			if c.left == "" {
				off.Shift++
			}
		}
		off.GPS, off.Off, off.Photos = len(dated), len(wrong), g.photos
		slices.SortFunc(dated, byDate)
		slices.SortFunc(wrong, byDate)
		f := Finding{Key: key, Folder: g.folder, Reason: reason, Possible: reason != clockWrong, Members: []Member{},
			Clock: &off, Cameras: cameras(dated), Samples: samples(wrong)}
		if change != 0 {
			// What a shift left has a key of its own: a dismissal is about
			// what that shift left, and not about what a Revert brings back
			// or another shift leaves.
			f.Key = fmt.Sprintf("%s\n%d", key, change)
			off.After, off.Rest, off.Seen = true, len(bad)-len(wrong), contentIDs(bad)
			if err := r.s.keepDismissed(r.dbctx, dismissed[f.Key], &off); err != nil {
				return nil, err
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// cameraKnown: a video that names no camera isn't taken for one of the
// photos' that name none (few videos name theirs).
func cameraKnown(a catalog.Asset, m catalog.AssetMeta) bool {
	return m.Camera != "" || isPhoto(a.Kind)
}

// dismissedClocks are the dismissed GPS clock findings by key.
func (s *Service) dismissedClocks(ctx context.Context) (map[string]Finding, error) {
	rows, _, err := s.db.Findings(ctx, CheckGPSClock, catalog.FindingDismissed, -1) // -1: all
	if err != nil {
		return nil, err
	}
	out := map[string]Finding{}
	for _, row := range rows {
		if out[row.Key], err = decodeFinding(row); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// keepDismissed: what a shift left stays dismissed only as long as no
// photo is off that wasn't then. off is the finding as it is now.
func (s *Service) keepDismissed(ctx context.Context, was Finding, off *ClockOff) error {
	if was.ID == 0 || was.Clock == nil {
		return nil
	}
	for _, id := range off.Seen {
		if !slices.Contains(was.Clock.Seen, id) {
			_, err := s.db.SetFindingState(ctx, CheckGPSClock, []int64{was.ID}, []string{catalog.FindingDismissed}, catalog.FindingOpen, s.now())
			return err
		}
	}
	off.Seen = was.Clock.Seen // one that is away for now isn't new when it's back
	return nil
}

// clockTime is a photo's capture time next to its GPS time.
type clockTime struct {
	gps   time.Time
	wall  time.Duration // how far the camera's wall clock was ahead of UTC
	zone  time.Duration // the zone the photo says that clock was set to
	zoned bool          // it says one
}

// clockTimeOf is ok false for a photo without a GPS time to go by.
func clockTimeOf(m catalog.AssetMeta) (clockTime, bool) {
	if m.GPSTime.IsZero() {
		return clockTime{}, false
	}
	t := clockTime{gps: m.GPSTime, wall: time.Duration(wallSeconds(m.CaptureTime)-m.GPSTime.Unix()) * time.Second}
	if t.wall > gpsReceiverOff {
		return clockTime{}, false
	}
	if loc, ok := media.OffsetZone(m.TZOffset); ok {
		_, secs := m.GPSTime.In(loc).Zone()
		t.zone, t.zoned = time.Duration(secs)*time.Second, true
	}
	return t, true
}

// off is how far the photo's clock was ahead of GPS time (of UTC, when it
// names no zone).
func (t clockTime) off() time.Duration { return t.wall - t.zone }

// judgeClock says what is wrong with the clock of a camera whose photos
// read times, if more than half of them are off by the same amount for the
// same reason. Photos that share a GPS time count once (clockFile.counted): a few
// taken long after the last fix would otherwise all look off by the same
// amount. After a shift (after) any photo that is still off is enough, and
// the amount is the one most of those share.
func judgeClock(times []clockTime, after bool) (reason string, off ClockOff, ok bool) {
	seen := map[clockTime]bool{}
	fixes := map[time.Time]bool{}
	by := map[string][]time.Duration{}
	wrong := 0
	for _, t := range times {
		if seen[t] {
			continue
		}
		seen[t], fixes[t.gps] = true, true
		if reason := t.reason(); reason != "" {
			by[reason] = append(by[reason], t.off())
			wrong++
		}
	}
	if len(fixes) < minGPS && !after {
		return "", ClockOff{}, false
	}
	var same []time.Duration
	for _, x := range []string{clockWrong, clockDay, clockZone, clockNoZone} {
		if ds := sameAmount(by[x], media.GPSTolerance); len(ds) > len(same) {
			reason, same = x, ds
		}
	}
	most := 2*len(same) > len(seen)
	if after {
		most = 2*len(same) > wrong
	}
	if len(same) == 0 || !most && !after {
		return "", ClockOff{}, false
	}
	if reason == clockWrong {
		if sure := sameAmount(same, sureGPS); most && len(sure) >= minGPS {
			same = sure
		} else {
			reason = clockLoose
		}
	}
	d := same[len(same)/2]
	off = ClockOff{Seconds: int64(d / time.Second)}
	if reason == clockNoZone {
		off.Least = int64(zoneMiss(d) / time.Second)
	}
	return reason, off, true
}

// reason is why the photo's clock looks wrong; "" = it doesn't.
func (t clockTime) reason() string {
	fits := zoneMiss(t.wall) <= media.GPSTolerance
	switch {
	case (t.wall-t.zone).Abs() <= media.GPSTolerance && t.zoned:
		return ""
	case fits && t.zoned:
		return clockZone
	case fits:
		return ""
	case t.zoned && ((t.wall-t.zone).Abs()-24*time.Hour).Abs() <= media.GPSTolerance:
		return clockDay
	case t.zoned:
		return clockWrong
	}
	return clockNoZone
}

// mayBeRight: the clock may have been right when the photo was taken, a
// while after its fix. later is how long the camera's clock says it was
// taken after the first photo with that fix, which was off. A clock that was
// put right in between, or a corrected copy, explains the photo when its fix
// then is newer than it would be if the clock was still off.
func (t clockTime) mayBeRight(later time.Duration) bool {
	age := t.off()
	if !t.zoned {
		age = zoneAge(t.wall)
	}
	return age >= -media.GPSTolerance && age < later
}

// left says why a finding of off, for reason, isn't about the photo;
// "" = the photo is off by that amount.
func (t clockTime) left(reason string, off ClockOff) string {
	amount := time.Duration(off.Seconds) * time.Second
	miss := (t.wall - t.zone - amount).Abs()
	switch {
	case t.zoned && (t.wall-t.zone).Abs() <= media.GPSTolerance:
		return leftAgrees
	case !t.zoned && zoneMiss(t.wall) <= media.GPSTolerance:
		return leftFits
	case reason == clockNoZone: // the amount is off UTC
		miss = (t.wall - amount).Abs()
	case !t.zoned: // whatever its zone was
		miss = zoneMiss(t.wall - amount)
	}
	if miss > media.GPSTolerance {
		return leftOther
	}
	return ""
}

// sameAmount is the most of ds that lie within d of each other, in order.
func sameAmount(ds []time.Duration, d time.Duration) []time.Duration {
	slices.Sort(ds)
	var best []time.Duration
	from := 0
	for to := range ds {
		for ds[to]-ds[from] > d {
			from++
		}
		if to-from+1 > len(best) {
			best = ds[from : to+1]
		}
	}
	return best
}

// zones are the UTC offsets clocks have been set to since 1998, in quarter
// hours: every one in the time zone database, and -12 (at sea).
var zones = []int{-48, -44, -40, -38, -36, -34, -32, -28, -24, -20, -18, -16, -14, -12, -10, -8, -4, 0, 4, 8, 12, 14, 16, 18, 20, 22, 23, 24, 26,
	28, 32, 34, 35, 36, 38, 39, 40, 42, 44, 46, 48, 51, 52, 55, 56}

// zoneAge is how long after its fix a photo whose clock was d ahead of UTC
// was taken, if the clock was right for the nearest zone that allows it.
func zoneAge(d time.Duration) time.Duration {
	age := time.Duration(-1 << 63)
	for _, z := range zones {
		if a := d - time.Duration(z)*15*time.Minute; a >= -media.GPSTolerance {
			age = a // the zones are in order
		}
	}
	return age
}

// zoneMiss is how far d is from the nearest time zone's UTC offset.
func zoneMiss(d time.Duration) time.Duration {
	miss := time.Duration(1<<63 - 1)
	for _, z := range zones {
		miss = min(miss, (d - time.Duration(z)*15*time.Minute).Abs())
	}
	return miss
}
