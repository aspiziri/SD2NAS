package checks

import (
	"context"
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
	type group struct {
		folder, camera string
		photos         int
		dated          []datedFile // those with GPS time
		times          []clockTime // theirs
	}
	groups := map[string]*group{}
	for _, a := range assets {
		m := r.metas[a.SHA256]
		if !isPhoto(a.Kind) || m.Problem != catalog.ProblemNone || !hasCapture(m) {
			continue
		}
		folder := clockFolder(a.RelPath)
		key := folder + "\n" + m.Camera
		g := groups[key]
		if g == nil {
			g = &group{folder: folder, camera: m.Camera}
			groups[key] = g
		}
		g.photos++
		t, ok := clockTimeOf(m)
		if !ok {
			continue
		}
		r.res.Checked++
		d := datedOf(a, m.CaptureTime, set.DayStartsAt)
		d.camera = m.Camera
		g.dated, g.times = append(g.dated, d), append(g.times, t)
	}
	var out []Finding
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		g := groups[key]
		reason, off, ok := judgeClock(g.times)
		if !ok {
			continue
		}
		var wrong []datedFile
		for i, t := range g.times {
			if t.left(reason, off) == "" {
				wrong = append(wrong, g.dated[i])
			}
		}
		off.GPS, off.Off, off.Photos = len(g.dated), len(wrong), g.photos
		slices.SortFunc(g.dated, byDate)
		slices.SortFunc(wrong, byDate)
		out = append(out, Finding{Key: key, Folder: g.folder, Reason: reason, Possible: reason != clockWrong, Members: []Member{},
			Clock: &off, Cameras: cameras(g.dated), Samples: samples(wrong)})
	}
	return out, nil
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

// judgeClock says what is wrong with the clock of a camera whose photos
// read times, if more than half of them are off by the same amount for the
// same reason. Photos that share a GPS time count once: the receiver hadn't
// a new fix yet, so the first one is closest to it, and a few photos taken
// long after the last fix would otherwise all look off by the same amount.
func judgeClock(times []clockTime) (reason string, off ClockOff, ok bool) {
	fixes := map[time.Time]clockTime{}
	for _, t := range times {
		if first, seen := fixes[t.gps]; !seen || t.wall-t.zone < first.wall-first.zone {
			fixes[t.gps] = t
		}
	}
	if len(fixes) < minGPS {
		return "", ClockOff{}, false
	}
	by := map[string][]time.Duration{}
	for _, t := range fixes {
		if reason := t.reason(); reason != "" {
			by[reason] = append(by[reason], t.wall-t.zone)
		}
	}
	for reason, ds := range by {
		same := sameAmount(ds, media.GPSTolerance)
		if 2*len(same) <= len(fixes) {
			continue
		}
		if reason == clockWrong {
			if sure := sameAmount(same, sureGPS); len(sure) >= minGPS {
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
	return "", ClockOff{}, false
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

// Why Shift times leaves a photo with GPS time alone.
const (
	leftAgrees = "The time already agrees with GPS time."
	leftFits   = "No time zone is given, and the time fits one, so the clock may have been right."
	leftOther  = "The clock was off by a different amount."
)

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

// zoneMiss is how far d is from the nearest time zone's UTC offset.
func zoneMiss(d time.Duration) time.Duration {
	miss := time.Duration(1<<63 - 1)
	for _, z := range zones {
		miss = min(miss, (d - time.Duration(z)*15*time.Minute).Abs())
	}
	return miss
}
