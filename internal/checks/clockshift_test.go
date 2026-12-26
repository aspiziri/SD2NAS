package checks

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
)

const canon = "Canon EOS 6D"

// clockEnv is a folder of one camera's files, with changes recorded in the
// catalog as the engine does it (archiveops has the test with real files).
type clockEnv struct {
	*env
	folder string
	sha    map[string]string // by name
}

func newClockEnv(t *testing.T) *clockEnv {
	return &clockEnv{env: newEnv(t), folder: "Archive/2018-07-21 - Coast", sha: map[string]string{}}
}

// photo archives name, taken when its clock was ahead of UTC by ahead (zone +02:00) at 12:min GPS time.
func (e *clockEnv) photo(name string, min int, ahead time.Duration) {
	e.t.Helper()
	e.sha[name] = e.gpsPhoto(e.folder+"/"+name, canon, min, ahead, "+02:00")
}

// noGPS archives name without GPS time, its clock reading at.
func (e *clockEnv) noGPS(name, at string) {
	e.t.Helper()
	rel := e.folder + "/" + name
	e.putDated(rel, canon, "2018-07-21 "+at)
	e.sha[name] = shaOf([]byte("content of " + rel))
}

// open runs the check and returns its one open finding; nil when it lists nothing.
func (e *clockEnv) open() *Finding {
	e.t.Helper()
	switch ff := slices.Collect(maps.Values(e.gpsClocks())); len(ff) {
	case 0:
		return nil
	case 1:
		return &ff[0]
	default:
		e.t.Fatalf("findings = %+v", ff)
		return nil
	}
}

func (e *clockEnv) plan(f *Finding, secs int64) (ShiftInspect, archiveops.Plan, error) {
	e.t.Helper()
	rows, err := e.db.FindingsByID(e.t.Context(), CheckGPSClock, []int64{f.ID})
	if err != nil {
		e.t.Fatal(err)
	}
	d := shiftDeps{db: e.db, photos: e.photos, now: func() time.Time { return e.now }, clock: true}
	in, err := d.inspect(e.t.Context(), archiveops.PlanRequest{Finding: rows[f.ID]})
	if err != nil {
		e.t.Fatal(err)
	}
	p, err := d.plan(e.t.Context(), archiveops.PlanRequest{Finding: rows[f.ID], Input: shiftIn(canon, secs, "", "")})
	return in.(ShiftInspect), p, err
}

// shift plans and applies Shift times by secs on f, and returns the change and the names it moved.
func (e *clockEnv) shift(f *Finding, secs int64) (int64, []string) {
	e.t.Helper()
	ctx := e.t.Context()
	_, p, err := e.plan(f, secs)
	if err != nil {
		e.t.Fatal(err)
	}
	cs := catalog.Changeset{Action: ActionShiftClock, CheckID: CheckGPSClock, FindingID: f.ID, FindingKey: f.Key,
		Input: string(shiftIn(canon, secs, "", "")), CreatedAt: e.now}
	for i, s := range p.Steps {
		cs.Steps = append(cs.Steps, catalog.ChangeStep{Seq: i + 1, Op: catalog.OpRewrite, From: s.From, To: s.From, SHA256: e.sha[filepath.Base(s.From)]})
	}
	id, err := e.db.AddChangeset(ctx, cs)
	if err != nil {
		e.t.Fatal(err)
	}
	e.must(e.db.SetChangesetState(ctx, id, catalog.ChangePlanned, catalog.ChangeApplying))
	var moved []string
	for _, s := range cs.Steps {
		name := filepath.Base(s.From)
		m, err := e.db.AssetMetaOf(ctx, s.SHA256)
		e.must(err)
		m.CaptureTime = m.CaptureTime.Add(time.Duration(secs) * time.Second)
		a, err := e.db.AssetsByHash(ctx, []string{s.SHA256})
		e.must(err)
		was := a[s.SHA256]
		sha := shaOf([]byte(fmt.Sprintf("%s by %d", s.SHA256, id)))
		q := fmt.Sprintf("%s%d/%s", catalog.QuarantineRoot, id, name)
		e.must(e.db.SetRewriteJournal(ctx, id, s.Seq, catalog.StepPlanned, catalog.StepPending, q, sha, was.Size, ""))
		e.must(e.db.RecordRewrite(ctx, catalog.Rewritten{Changeset: id, Seq: s.Seq, Label: ShiftTimesLabel, From: s.From, To: s.From, SHA256: s.SHA256,
			Size: was.Size, NewSHA256: sha, NewSize: was.Size, Mtime: was.Mtime, QPath: q, Capture: m.CaptureTime, Meta: m, At: e.now}, RewriteFinding, f.ID))
		e.sha[name] = sha
		moved = append(moved, name)
	}
	e.must(e.db.FinishChangeset(ctx, id, catalog.ChangeApplying, catalog.ChangeApplied, e.now))
	slices.Sort(moved)
	return id, moved
}

// revert undoes change id.
func (e *clockEnv) revert(id int64) {
	e.t.Helper()
	ctx := e.t.Context()
	e.must(e.db.SetChangesetState(ctx, id, catalog.ChangeApplied, catalog.ChangeReverting))
	cs, err := e.db.Changeset(ctx, id)
	e.must(err)
	for _, s := range cs.Steps {
		a, err := e.db.AssetsByHash(ctx, []string{s.NewSHA256})
		e.must(err)
		was := a[s.NewSHA256]
		back := s.QPath + ".back"
		e.must(e.db.SetRewriteJournal(ctx, id, s.Seq, catalog.StepDone, catalog.StepUndoing, s.QPath, s.NewSHA256, s.NewSize, back))
		e.must(e.db.RecordUnrewrite(ctx, catalog.Unrewritten{Changeset: id, Seq: s.Seq, Label: ShiftTimesLabel, From: s.From, To: s.To, SHA256: s.SHA256,
			Size: was.Size, Mtime: was.Mtime, NewSHA256: s.NewSHA256, NewSize: was.Size, NewMtime: was.Mtime, QPath: s.QPath, BackQPath: back, At: e.now},
			RewriteFinding, cs.FindingID))
		e.sha[filepath.Base(s.From)] = s.SHA256
	}
	e.must(e.db.FinishChangeset(ctx, id, catalog.ChangeReverting, catalog.ChangeReverted, e.now))
}

func (e *clockEnv) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

// at is name's time by its own clock, 15:04.
func (e *clockEnv) at(name string) string {
	e.t.Helper()
	m, err := e.db.AssetMetaOf(e.t.Context(), e.sha[name])
	e.must(err)
	return m.CaptureTime.Format("15:04")
}

// off is how many minutes the clock is off GPS time in each photo that isn't right.
func (e *clockEnv) off() map[string]int {
	e.t.Helper()
	out := map[string]int{}
	for name, sha := range e.sha {
		m, err := e.db.AssetMetaOf(e.t.Context(), sha)
		e.must(err)
		if t, ok := clockTimeOf(m); ok && t.off().Abs() > 5*mn {
			out[name] = int(t.off() / mn)
		}
	}
	return out
}

// rename moves the folder, as Rename folder does it.
func (e *clockEnv) rename(from, to string, dir bool) {
	e.t.Helper()
	ctx := e.t.Context()
	id, err := e.db.AddChangeset(ctx, catalog.Changeset{Action: "rename", CheckID: CheckOldNames, CreatedAt: e.now,
		Steps: []catalog.ChangeStep{{Seq: 1, Op: catalog.OpRename, Dir: dir, From: from, To: to}}})
	e.must(err)
	e.must(os.Rename(filepath.Join(e.photos, from), filepath.Join(e.photos, to)))
	e.must(e.db.MoveStepPaths(ctx, id, 1, from, to, dir, catalog.StepPlanned, catalog.StepDone, RewriteFinding, 0))
}

func numbered(format string, n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf(format, i))
	}
	return out
}

const wrong = 3*h + 12*mn // 72 minutes ahead, in +02:00

// A file without GPS time goes along with a shift once: photos that arrive
// later need another one, which mustn't move it again. Which files were
// moved is still known after they, or their folder, got another name.
func TestShiftClockMovesAFileOnce(t *testing.T) {
	for _, how := range []string{"same names", "file renamed", "folder renamed"} {
		t.Run(how, func(t *testing.T) {
			e := newClockEnv(t)
			for i, n := range numbered("a%d.JPG", 4) {
				e.photo(n, i, wrong)
			}
			e.noGPS("x.JPG", "15:42:00")
			if _, moved := e.shift(e.open(), -72*60); !slices.Equal(moved, append(numbered("a%d.JPG", 4), "x.JPG")) || e.at("x.JPG") != "14:30" {
				t.Fatalf("the first shift moves %v, x to %s", moved, e.at("x.JPG"))
			}
			if f := e.open(); f != nil {
				t.Fatalf("after it: %+v", f)
			}
			x := "x.JPG"
			switch how {
			case "file renamed":
				x = "y.JPG"
				e.rename(e.folder+"/x.JPG", e.folder+"/y.JPG", false)
				e.sha["y.JPG"] = e.sha["x.JPG"]
				delete(e.sha, "x.JPG")
			case "folder renamed":
				e.rename(e.folder, e.folder+" 2", true)
				e.folder += " 2"
			}
			for i, n := range numbered("b%d.JPG", 5) {
				e.photo(n, 20+i, wrong)
			}
			e.noGPS("z.JPG", "15:50:00") // new, or edited and renamed: it can't be told
			f := e.open()
			if f == nil || f.Reason != clockWrong || f.Clock.Seconds != 72*60 || f.Clock.Off != 5 || f.Clock.Shift != 5 || !f.Clock.After {
				t.Fatalf("with the new photos: %+v", f)
			}
			in, _, err := e.plan(f, -72*60)
			if err != nil || in.Suggest != -72*60 {
				t.Errorf("suggests %d, %v", in.Suggest, err)
			}
			for _, sf := range in.Cameras[0].Files {
				if filepath.Base(sf.RelPath) == x && sf.Left != leftMoved {
					t.Errorf("%s: left %q", sf.RelPath, sf.Left)
				}
				if filepath.Base(sf.RelPath) == "z.JPG" && sf.Left != leftLost {
					t.Errorf("%s: left %q", sf.RelPath, sf.Left)
				}
			}
			if _, moved := e.shift(f, -72*60); !slices.Equal(moved, numbered("b%d.JPG", 5)) {
				t.Errorf("the second shift moves %v", moved)
			}
			if got := e.at(x); got != "14:30" {
				t.Errorf("%s is at %s; want 14:30", x, got)
			}
			if f := e.open(); f != nil || len(e.off()) != 0 {
				t.Errorf("at the end: %+v, off %v", f, e.off())
			}
		})
	}
}

// RAW files keep a camera listed, but nothing is left to shift: neither
// them, nor the files without GPS time that were shifted already.
func TestShiftClockOnlyRawLeft(t *testing.T) {
	e := newClockEnv(t)
	for i, n := range numbered("a%d.JPG", 4) {
		e.photo(n, i, wrong)
	}
	for i, n := range numbered("r%d.ARW", 8) {
		e.photo(n, 10+i, wrong)
	}
	for _, n := range numbered("x%d.JPG", 3) {
		e.noGPS(n, "15:42:00")
	}
	f := e.open()
	if f.Clock.Off != 12 || f.Clock.Shift != 7 {
		t.Fatalf("finding = %+v", f.Clock)
	}
	e.shift(f, -72*60)
	if f = e.open(); f == nil || f.Clock.Off != 8 || f.Clock.Shift != 0 || f.Clock.Seconds != 72*60 {
		t.Fatalf("after the shift: %+v", f)
	}
	if _, p, err := e.plan(f, -72*60); err == nil {
		t.Errorf("a second shift would move %+v", p.Steps)
	}
	if e.at("x0.JPG") != "14:30" {
		t.Errorf("x0 is at %s", e.at("x0.JPG"))
	}
}

// A shift that was reverted doesn't count, and one by a wrong amount can be
// put right, for the files without GPS time too.
func TestShiftClockAgain(t *testing.T) {
	e := newClockEnv(t)
	all := append(numbered("a%d.JPG", 4), "x.JPG")
	for i, n := range all[:4] {
		e.photo(n, i, wrong)
	}
	e.noGPS("x.JPG", "15:42:00")
	id, _ := e.shift(e.open(), -72*60)
	e.revert(id)
	if ss, err := e.db.PastSteps(t.Context()); err != nil || len(ss) != 5 || ss[0].Done || ss[0].From != e.folder+"/a0.JPG" || ss[0].SHA256 != e.sha["a0.JPG"] {
		t.Errorf("steps after the revert = %+v, %v", ss, err)
	}
	if h, err := loadShifts(t.Context(), e.db); err != nil || len(h.path) != 0 || len(h.shifted) != 0 {
		t.Errorf("the history after the revert = %v, %v", h, err)
	}
	if f := e.open(); f == nil || f.Clock.After || f.Clock.Shift != 5 {
		t.Fatalf("after the revert: %+v", f)
	}
	if _, moved := e.shift(e.open(), -60*60); !slices.Equal(moved, all) || e.at("x.JPG") != "14:42" {
		t.Fatalf("shifted again by too little: %v, x at %s", moved, e.at("x.JPG"))
	}
	f := e.open()
	if f == nil || f.Clock.Seconds != 12*60 || f.Reason != clockWrong || f.Clock.Shift != 5 {
		t.Fatalf("still 12 minutes off: %+v", f)
	}
	id, moved := e.shift(f, -12*60)
	if !slices.Equal(moved, all) || e.at("x.JPG") != "14:30" || len(e.off()) != 0 {
		t.Errorf("put right: %v, x at %s, off %v", moved, e.at("x.JPG"), e.off())
	}
	if f := e.open(); f != nil {
		t.Errorf("at the end: %+v", f)
	}
	e.revert(id)
	if f := e.open(); f == nil || f.Clock.Seconds != 12*60 || e.at("x.JPG") != "14:42" {
		t.Errorf("the second one reverted: %+v, x at %s", f, e.at("x.JPG"))
	}
}

// Photos taken some minutes after the fix they share are as wrong as the
// first of them, and go with it. When the clock was only minutes behind,
// some of them agree with GPS time by themselves: whether those are wrong
// can't be told, so they stay, and the dialog says so.
func TestShiftClockSharedFixes(t *testing.T) {
	for name, c := range map[string]struct {
		by    time.Duration
		moved int
	}{"ahead": {72 * mn, 20}, "ahead by minutes": {20 * mn, 20}, "behind": {-72 * mn, 20}, "behind by minutes": {-10 * mn, 10}} {
		t.Run(name, func(t *testing.T) {
			e := newClockEnv(t)
			for fix := range 5 {
				for k := range 4 {
					e.photo(fmt.Sprintf("f%dk%d.JPG", fix, k), 10*fix, 2*h+c.by+time.Duration(3*k)*mn)
				}
			}
			f := e.open()
			if f == nil || f.Clock.Off != c.moved || f.Clock.Shift != c.moved || f.Clock.Seconds != int64(c.by/time.Second) {
				t.Fatalf("finding = %+v", f)
			}
			left := e.lefts(f)
			for name, why := range left {
				if why != leftUnsure || !strings.HasSuffix(name, "k2.JPG") && !strings.HasSuffix(name, "k3.JPG") {
					t.Errorf("%s: left %q", name, why)
				}
			}
			if _, moved := e.shift(f, -f.Clock.Seconds); len(moved) != c.moved || len(left) != 20-c.moved {
				t.Errorf("moved %v, left %v", moved, left)
			}
			if f := e.open(); f != nil {
				t.Errorf("after the shift: %+v", f.Clock)
			}
		})
	}
	// A clock put right while the receiver kept its fix: those photos agree
	// with GPS time, and stay.
	e := newClockEnv(t)
	for i := range 4 {
		e.photo(fmt.Sprintf("a%d.JPG", i), i, 2*h-72*mn)
	}
	e.photo("right.JPG", 3, 2*h+4*mn)
	if _, moved := e.shift(e.open(), 72*60); !slices.Equal(moved, numbered("a%d.JPG", 4)) || len(e.off()) != 0 {
		t.Errorf("moved %v, off %v", moved, e.off())
	}
}

// With two errors in a folder, the check goes on listing the second after
// the first is fixed, by its own amount.
func TestGPSClockTwoErrors(t *testing.T) {
	e := newClockEnv(t)
	for i, n := range numbered("a%d.JPG", 5) {
		e.photo(n, i, wrong)
	}
	for i, n := range numbered("b%d.JPG", 4) {
		e.photo(n, 10+i, 2*h+40*mn)
	}
	e.noGPS("x.JPG", "15:42:00")
	first, _ := e.shift(e.open(), -72*60)
	f := e.open()
	if f == nil || f.Possible || f.Clock.Seconds != 40*60 || f.Clock.Off != 4 || f.Clock.Shift != 4 {
		t.Fatalf("after the first shift: %+v", f)
	}
	if in, _, _ := e.plan(f, -40*60); in.Suggest != -40*60 {
		t.Errorf("suggests %d", in.Suggest)
	}
	second, moved := e.shift(f, -40*60)
	if !slices.Equal(moved, numbered("b%d.JPG", 4)) || e.at("x.JPG") != "14:30" || len(e.off()) != 0 || e.open() != nil {
		t.Errorf("after the second: moved %v, x at %s, off %v", moved, e.at("x.JPG"), e.off())
	}
	e.revert(second)
	if f := e.open(); f == nil || f.Clock.Seconds != 40*60 || f.Clock.Off != 4 {
		t.Errorf("the second one reverted: %+v", f)
	}
	e.revert(first)
	if f := e.open(); f == nil || f.Clock.Seconds != 72*60 || f.Clock.Off != 5 || f.Clock.After {
		t.Errorf("both reverted: %+v", f)
	}
}

// RAW files that the first shift couldn't move are more than the photos with
// another error: those come first, since they can be corrected.
func TestGPSClockTwoErrorsWithRaw(t *testing.T) {
	e := newClockEnv(t)
	for i := range 5 {
		e.photo(fmt.Sprintf("p%d.JPG", i), i, wrong)
		e.photo(fmt.Sprintf("p%d.ARW", i), i, wrong)
	}
	for i, n := range numbered("b%d.JPG", 4) {
		e.photo(n, 10+i, 2*h+40*mn)
	}
	e.photo("b0.ARW", 10, 2*h+40*mn)
	e.shift(e.open(), -72*60)
	f := e.open()
	if f == nil || f.Reason != clockWrong || f.Clock.Seconds != 40*60 || f.Clock.Off != 5 || f.Clock.Shift != 4 || f.Clock.Rest != 5 {
		t.Fatalf("after the first shift: %+v", f)
	}
	if _, moved := e.shift(f, -40*60); !slices.Equal(moved, numbered("b%d.JPG", 4)) {
		t.Errorf("the second moves %v", moved)
	}
	if f = e.open(); f == nil || f.Clock.Seconds != 72*60 || f.Clock.Off != 5 || f.Clock.Shift != 0 || f.Clock.Rest != 1 {
		t.Errorf("only RAW files left: %+v", f)
	}
}

// A corrected JPG doesn't hide the RAW file next to it. Dismissing what a
// shift left lasts until another wrong photo turns up, and isn't about what
// a revert brings back.
func TestGPSClockRawPairsAndDismissal(t *testing.T) {
	e := newClockEnv(t)
	for i := range 5 {
		e.photo(fmt.Sprintf("p%d.JPG", i), i, wrong)
		e.photo(fmt.Sprintf("p%d.ARW", i), i, wrong)
	}
	id, moved := e.shift(e.open(), -72*60)
	if !slices.Equal(moved, numbered("p%d.JPG", 5)) {
		t.Fatalf("moved %v", moved)
	}
	f := e.open()
	if f == nil || f.Clock.Off != 5 || f.Clock.Shift != 0 || f.Clock.Seconds != 72*60 || !f.Clock.After {
		t.Fatalf("after the shift: %+v", f)
	}
	for _, m := range f.Samples {
		if !strings.HasSuffix(m.RelPath, ".ARW") {
			t.Errorf("shows %s", m.RelPath)
		}
	}
	if f.Clock.Seen != nil {
		t.Errorf("the page gets %v", f.Clock.Seen)
	}
	dismiss := func(f *Finding) {
		t.Helper()
		if n, err := e.s.Dismiss(t.Context(), CheckGPSClock, []int64{f.ID}); err != nil || n != 1 {
			t.Fatalf("dismiss: %d, %v", n, err)
		}
	}
	quiet := func(when string) {
		t.Helper()
		for range 2 {
			if f := e.open(); f != nil {
				t.Fatalf("%s: %+v", when, f)
			}
		}
		if ff := e.findings(CheckGPSClock, catalog.FindingDismissed); len(ff) != 1 {
			t.Fatalf("%s: dismissed %+v", when, ff)
		}
	}
	dismiss(f)
	quiet("dismissed")
	e.photo("right.JPG", 30, 2*h)
	quiet("with a new photo that is right")
	e.rename(e.folder, e.folder+" 2", true)
	e.folder += " 2"
	quiet("with the folder renamed")
	e.photo("q.JPG", 31, wrong)
	if f = e.open(); f == nil || f.Clock.Off != 6 || f.Clock.Shift != 1 {
		t.Fatalf("with another wrong photo: %+v", f)
	}
	dismiss(f)
	quiet("dismissed again")
	e.rename(e.folder, strings.TrimSuffix(e.folder, " 2"), true)
	e.folder = strings.TrimSuffix(e.folder, " 2")
	e.revert(id)
	if f = e.open(); f == nil || f.Clock.Off != 11 || f.Clock.After {
		t.Errorf("after the revert: %+v", f)
	}
}

// What is left after a shift is only definite by the same rule as before:
// a few photos with old fixes are possible, and fill in no amount.
func TestGPSClockLeftoversPossible(t *testing.T) {
	e := newClockEnv(t)
	for i, n := range numbered("a%d.JPG", 6) {
		e.photo(n, i, wrong)
	}
	e.photo("old1.JPG", 20, 2*h+9*mn)
	e.photo("old2.JPG", 21, 2*h+22*mn)
	e.shift(e.open(), -72*60)
	f := e.open()
	if f == nil || !f.Possible || f.Reason != clockLoose || f.Clock.Off != 1 {
		t.Fatalf("finding = %+v", f)
	}
	if in, _, _ := e.plan(f, -60); in.Suggest != 0 {
		t.Errorf("suggests %d", in.Suggest)
	}
}

// Three that agree aren't enough when most of those still off don't.
func TestJudgeClockAfterAShift(t *testing.T) {
	for n, want := range map[int]string{3: clockWrong, 5: clockWrong, 6: clockLoose, 7: clockLoose} {
		var times []clockTime
		for i, off := range []int{40, 40, 40, 60, 90, 110, 130}[:n] {
			times = append(times, clockTime{gps: time.Unix(int64(i)*60, 0), wall: 2*h + time.Duration(off)*mn, zone: 2 * h, zoned: true})
		}
		if reason, off, ok := judgeClock(times, true); !ok || reason != want || off.Seconds != 40*60 {
			t.Errorf("%d off: %q by %d s, %v; want %q", n, reason, off.Seconds, ok, want)
		}
	}
}

func TestShiftHistory(t *testing.T) {
	step := func(id int64, action string, secs int64, from, to, sha, now string) catalog.PastStep {
		return catalog.PastStep{Changeset: id, Action: action, Op: catalog.OpRewrite, Done: true, From: from, To: to, SHA256: sha, NewSHA256: now,
			Input: fmt.Sprintf(`{"camera":"Cam","seconds":%d}`, secs)}
	}
	rename := func(id int64, from, to string, dir bool) catalog.PastStep {
		return catalog.PastStep{Changeset: id, Op: catalog.OpRename, Done: true, From: from, To: to, Dir: dir}
	}
	date := step(10, ActionSetDate, 0, "Archive/B/c.jpg", "Archive/B/c.jpg", "c", "d")
	date.Input = `{"date":"2018-07-21T12:00:00"}`
	undone := step(12, ActionShiftClock, -60, "Archive/B/u.jpg", "Archive/B/u.jpg", "u", "u2")
	undone.Done = false
	late := step(13, ActionShiftTimes, -60, "Archive/New/v.jpg", "Archive/New/v.jpg", "v", "v2")
	late.Done = false
	hist, err := newShiftHistory([]catalog.PastStep{
		step(1, ActionShiftClock, -4320, "Archive/A/x.jpg", "Archive/A/y.jpg", "a", "b"),
		step(2, ActionShiftClock, -4320, "Archive/A/e.jpg", "Archive/A/e.jpg", "e", "e2"),
		step(3, ActionShiftTimes, 4320, "Archive/A/y.jpg", "Archive/A/y.jpg", "b", "a"), // shifted back: the same bytes as before
		step(5, ActionShiftClock, -4320, "Archive/A/y.jpg", "Archive/A/y.jpg", "a", "b"),
		rename(6, "Archive/A/y.jpg", "Archive/A/c.jpg", false),
		rename(7, "Archive/A", "Archive/B", true),
		step(8, ActionShiftTimes, 3600, "Archive/B/c.jpg", "Archive/B/c.jpg", "b", "c"),
		step(9, ActionShiftClock, -60, "Archive/B/e.jpg", "Archive/B/e.jpg", "edited", "e3"), // its content was edited since 2
		date, undone, late,
	})
	if err != nil {
		t.Fatal(err)
	}
	const by = -72 * mn
	d := earlierShift{last: 10, clock: 5, clockBy: by, by: -12 * mn, set: true}
	for _, c := range []struct {
		sha, rel string
		want     earlierShift
		ok       bool
	}{
		{"zz", "Archive/B/zz.jpg", earlierShift{}, false},
		{"a", "Archive/B/c.jpg", earlierShift{last: 3, clock: 1, clockBy: by}, true}, // its content goes before its path
		{"b", "", earlierShift{last: 5, clock: 5, clockBy: by, by: by}, true},
		{"c", "", earlierShift{last: 8, clock: 5, clockBy: by, by: -12 * mn}, true},
		{"d", "", d, true},
		{"zz", "Archive/B/c.jpg", d, true},
		{"zz", "Archive/A/y.jpg", earlierShift{}, false},
		{"e", "Archive/B/e.jpg", earlierShift{}, true}, // the original was put back
		{"e3", "", earlierShift{last: 9, clock: 9, clockBy: -mn, by: by - mn}, true},
		{"u", "", earlierShift{}, false}, // edited and renamed before, for all that is known
		{"v", "", earlierShift{}, true},  // the first shift there: it wasn't moved
	} {
		if got, ok := hist.of(c.sha, c.rel); got != c.want || ok != c.ok {
			t.Errorf("%s at %q: %+v, %v; want %+v, %v", c.sha, c.rel, got, ok, c.want, c.ok)
		}
	}
	if want := map[clockGroup]bool{{"Archive/B", "Cam"}: true}; !maps.Equal(hist.shifted, want) {
		t.Errorf("shifted: %v; want %v", hist.shifted, want)
	}
}

// lefts is why Shift times on f leaves each file alone, by name.
func (e *clockEnv) lefts(f *Finding) map[string]string {
	e.t.Helper()
	in, _, _ := e.plan(f, -f.Clock.Seconds)
	out := map[string]string{}
	for _, sf := range in.Cameras[0].Files {
		if sf.Left != "" {
			out[filepath.Base(sf.RelPath)] = sf.Left
		}
	}
	return out
}

// Copies that were corrected already, and a clock put right while the
// receiver kept its fix: a photo's own GPS time goes before what the others
// with the same GPS time say. Each photo is off by the minutes given (raw
// and jpg, by fix); the shift must move exactly the ones in moved.
func TestShiftClockOwnGPSTimeFirst(t *testing.T) {
	type photo struct {
		name     string
		fix, off int
	}
	some := func(format string, n, off int) (out []photo) {
		for i := range n {
			out = append(out, photo{fmt.Sprintf(format, i), i, off})
		}
		return out
	}
	join := func(pp ...[]photo) []photo { return slices.Concat(pp...) }
	for name, c := range map[string]struct {
		photos []photo
		secs   int64
		off    int
		moved  []string
		left   map[string]string
	}{
		"RAW files with corrected JPGs": {join(some("r%d.ARW", 5, -20), some("r%d.JPG", 5, 0)), -20 * 60, 5, nil,
			map[string]string{"r0.ARW": "RAW files are never rewritten.", "r0.JPG": leftUnsure}},
		"corrected copies, behind": {join(some("a%d.JPG", 5, -20), some("a%d-edit.JPG", 3, 0)), -20 * 60, 5, numbered("a%d.JPG", 5),
			map[string]string{"a0-edit.JPG": leftUnsure}},
		"a clock put right on an old fix": {join(some("a%d.JPG", 5, -20), []photo{{"right.JPG", 4, 0}}), -20 * 60, 5, numbered("a%d.JPG", 5),
			map[string]string{"right.JPG": leftUnsure}},
		"a clock put right, then six minutes": {join(some("a%d.JPG", 5, -20), []photo{{"right.JPG", 4, 6}}), -20 * 60, 5, numbered("a%d.JPG", 5),
			map[string]string{"right.JPG": leftUnsure}},
		"corrected copies, ahead": {join(some("a%d.JPG", 8, 72), some("a%d-edit.JPG", 3, 0)), 72 * 60, 8, numbered("a%d.JPG", 8),
			map[string]string{"a0-edit.JPG": leftAgrees}},
		"corrected copies, and photos on an old fix": {join(some("a%d.JPG", 5, 72), some("a%d-edit.JPG", 1, 0), []photo{{"b.JPG", 0, 80}, {"b-edit.JPG", 0, 8}}),
			72 * 60, 6, append(numbered("a%d.JPG", 5), "b.JPG"), map[string]string{"a0-edit.JPG": leftAgrees, "b-edit.JPG": leftAgrees}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newClockEnv(t)
			for _, p := range c.photos {
				e.photo(p.name, p.fix, 2*h+time.Duration(p.off)*mn)
			}
			f := e.open()
			if f == nil || f.Reason != clockWrong || f.Clock.Seconds != c.secs || f.Clock.Off != c.off || f.Clock.Shift != len(c.moved) {
				t.Fatalf("finding = %+v", f)
			}
			left := e.lefts(f)
			for name, want := range c.left {
				if left[name] != want {
					t.Errorf("%s: left %q; want %q", name, left[name], want)
				}
			}
			if len(c.moved) == 0 {
				if _, p, err := e.plan(f, -c.secs); err == nil {
					t.Errorf("shifts %+v", p.Steps)
				}
				return
			}
			before := e.off()
			if _, moved := e.shift(f, -c.secs); !slices.Equal(moved, c.moved) {
				t.Errorf("moved %v; want %v", moved, c.moved)
			}
			after := e.off()
			for _, p := range c.photos {
				if !slices.Contains(c.moved, p.name) && after[p.name] != before[p.name] {
					t.Errorf("%s: %d min off, was %d", p.name, after[p.name], before[p.name])
				}
			}
			if f := e.open(); f != nil {
				t.Errorf("after the shift: %+v", f.Clock)
			}
		})
	}
}

// edit is what another program does: new content at name, the same header.
func (e *clockEnv) edit(name string) {
	e.t.Helper()
	ctx := e.t.Context()
	as, err := e.db.AssetsByHash(ctx, []string{e.sha[name]})
	e.must(err)
	a := as[e.sha[name]]
	m, err := e.db.AssetMetaOf(ctx, a.SHA256)
	e.must(err)
	b := []byte("edited " + a.SHA256)
	e.must(os.WriteFile(filepath.Join(e.photos, a.RelPath), b, 0o644))
	sha := shaOf(b)
	old, err := e.db.ArchiveEntryAt(ctx, a.RelPath)
	e.must(err)
	e.must(e.db.RecordArchiveChange(ctx, old, sha, sha, int64(len(b)), a.Mtime+1, e.now))
	m.SHA256 = sha
	e.must(e.db.PutAssetMeta(ctx, m))
	e.sha[name] = sha
}

// A file without GPS time that another program edited after a shift isn't
// shifted again: its path tells, through later renames. When it was renamed
// by that program as well, nothing tells, and it is left alone.
func TestShiftClockEditedSince(t *testing.T) {
	for _, how := range []string{"edited", "edited, then renamed", "renamed, then edited", "edited, folder renamed", "edited and renamed elsewhere"} {
		t.Run(how, func(t *testing.T) {
			e := newClockEnv(t)
			for i, n := range numbered("a%d.JPG", 4) {
				e.photo(n, i, wrong)
			}
			e.noGPS("x.JPG", "15:42:00")
			e.shift(e.open(), -72*60)
			x, want := "x.JPG", leftMoved
			to := func(name string) {
				e.rename(e.folder+"/"+x, e.folder+"/"+name, false)
				e.sha[name] = e.sha[x]
				delete(e.sha, x)
				x = name
			}
			switch how {
			case "edited":
				e.edit(x)
			case "edited, then renamed":
				e.edit(x)
				to("y.JPG")
			case "renamed, then edited":
				to("y.JPG")
				e.edit(x)
			case "edited, folder renamed":
				e.edit(x)
				e.rename(e.folder, e.folder+" 2", true)
				e.folder += " 2"
			case "edited and renamed elsewhere": // a new file, as far as SD2NAS can see
				x, want = "z.JPG", leftLost
				e.noGPS(x, "14:30:00")
			}
			for i, n := range numbered("b%d.JPG", 5) {
				e.photo(n, 20+i, wrong)
			}
			f := e.open()
			if f == nil || f.Clock.Seconds != 72*60 || f.Clock.Off != 5 || f.Clock.Shift != 5 || !f.Clock.After {
				t.Fatalf("with new photos: %+v", f)
			}
			if got := e.lefts(f)[x]; got != want {
				t.Errorf("%s: left %q; want %q", x, got, want)
			}
			if _, moved := e.shift(f, -72*60); !slices.Equal(moved, numbered("b%d.JPG", 5)) || e.at(x) != "14:30" {
				t.Errorf("the second shift moves %v, %s to %s", moved, x, e.at(x))
			}
		})
	}
}

// Photos a shift skipped, or that came later, are off by the amount it
// corrected: that is said, and filled in, however few they are.
func TestGPSClockPartlyApplied(t *testing.T) {
	setup := func(t *testing.T, n int, amount time.Duration, zone string) *clockEnv {
		e := newClockEnv(t)
		for i, name := range numbered("a%d.JPG", n) {
			e.sha[name] = e.gpsPhoto(e.folder+"/"+name, canon, i, amount, zone)
		}
		return e
	}
	late := func(e *clockEnv, amount time.Duration, zone string) {
		for i, name := range numbered("late%d.JPG", 2) {
			e.sha[name] = e.gpsPhoto(e.folder+"/"+name, canon, 30+i, amount, zone)
		}
	}
	for name, c := range map[string]struct {
		ahead  time.Duration
		zone   string
		secs   int64 // the first shift
		reason string
		clock  ClockOff
	}{
		"definite":     {wrong, "+02:00", -72 * 60, clockWrong, ClockOff{Seconds: 72 * 60, Again: -72 * 60}},
		"another zone": {h, "+02:00", 3600, clockZone, ClockOff{Seconds: -3600, Again: 3600}},
		"no zone":      {h + 12*mn, "", -12 * 60, clockNoZone, ClockOff{Seconds: 72 * 60, Least: 12 * 60, Again: -12 * 60}},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, 6, c.ahead, c.zone)
			e.shift(e.open(), c.secs)
			late(e, c.ahead, c.zone)
			e.photo("old.JPG", 50, 2*h+20*mn) // an old fix
			f := e.open()
			if f == nil || f.Reason != c.reason || f.Clock.Seconds != c.clock.Seconds || f.Clock.Least != c.clock.Least || f.Clock.Again != c.clock.Again ||
				f.Clock.Off != 2 || f.Clock.Shift != 2 || f.Clock.Rest != 1 {
				t.Fatalf("finding = %+v, clock %+v", f, f.Clock)
			}
			in, _, err := e.plan(f, c.secs)
			if err != nil || in.Suggest != c.secs {
				t.Errorf("suggests %d, %v; want %d", in.Suggest, err, c.secs)
			}
			if _, moved := e.shift(f, c.secs); !slices.Equal(moved, numbered("late%d.JPG", 2)) {
				t.Errorf("moved %v", moved)
			}
			if f := e.open(); f == nil || f.Reason != clockLoose || f.Clock.Again != 0 || f.Clock.Off != 1 {
				t.Errorf("the old fix: %+v", f)
			}
		})
	}
	// Two shifts put the clock right: what both skipped is off by their sum.
	e := setup(t, 4, wrong, "+02:00")
	e.shift(e.open(), -60*60)
	e.shift(e.open(), -12*60)
	late(e, wrong, "+02:00")
	if f := e.open(); f == nil || f.Reason != clockWrong || f.Clock.Again != -72*60 || f.Clock.Off != 2 {
		t.Errorf("after two shifts: %+v", f)
	}
	// Reverted, it says nothing.
	e = setup(t, 6, wrong, "+02:00")
	id, _ := e.shift(e.open(), -72*60)
	e.revert(id)
	if f := e.open(); f == nil || f.Clock.Again != 0 || f.Clock.After {
		t.Errorf("after the revert: %+v", f)
	}
	// Photos that never agreed closely are still only possible.
	e = newClockEnv(t)
	for i, off := range []time.Duration{11, 13, 15} {
		e.photo(fmt.Sprintf("a%d.JPG", i), i, 2*h+off*mn)
	}
	e.shift(e.open(), -13*60)
	e.photo("b.JPG", 30, 2*h+15*mn)
	if f := e.open(); f == nil || f.Reason != clockLoose || f.Clock.Again != -13*60 || f.Clock.Seconds != 13*60 || f.Clock.Off != 1 {
		t.Errorf("a loose amount again: %+v", f)
	}
	// RAW files too, when there is nothing to shift.
	e = setup(t, 6, wrong, "+02:00")
	e.photo("a0.ARW", 0, wrong)
	e.shift(e.open(), -72*60)
	if f := e.open(); f == nil || f.Reason != clockWrong || f.Clock.Again != -72*60 || f.Clock.Off != 1 || f.Clock.Shift != 0 {
		t.Errorf("one RAW file left: %+v", f)
	}
}

// RAW files off by the amount corrected before don't hide what a shift can
// still correct, however little that says.
func TestGPSClockRawAgainComesLast(t *testing.T) {
	e := newClockEnv(t)
	for i := range 5 {
		e.photo(fmt.Sprintf("p%d.JPG", i), i, wrong)
		e.photo(fmt.Sprintf("p%d.ARW", i), i, wrong)
	}
	e.shift(e.open(), -72*60)
	e.photo("b0.JPG", 20, 2*h+40*mn)
	e.photo("b1.JPG", 21, 2*h+40*mn)
	if f := e.open(); f == nil || f.Clock.Seconds != 40*60 || f.Clock.Shift != 2 || f.Clock.Rest != 5 || f.Clock.Again != 0 {
		t.Errorf("finding = %+v", f)
	}
}

// Originals with corrected copies that arrive after a shift are listed: they
// are off by what it corrected.
func TestGPSClockOriginalsAfterAShift(t *testing.T) {
	e := newClockEnv(t)
	for i, n := range numbered("a%d.JPG", 5) {
		e.photo(n, i, wrong)
	}
	e.shift(e.open(), -72*60)
	for i := range 2 {
		e.photo(fmt.Sprintf("b%d.JPG", i), 20+i, wrong)
		e.photo(fmt.Sprintf("b%d-edit.JPG", i), 20+i, 2*h)
	}
	f := e.open()
	if f == nil || f.Reason != clockWrong || f.Clock.Seconds != 72*60 || f.Clock.Off != 2 || f.Clock.Rest != 0 {
		t.Fatalf("finding = %+v", f)
	}
	if _, moved := e.shift(f, -72*60); !slices.Equal(moved, numbered("b%d.JPG", 2)) || len(e.off()) != 0 || e.open() != nil {
		t.Errorf("moved %v, off %v", moved, e.off())
	}
}

// A photo taken as long after its fix as the clock was off is right once it
// was shifted, and isn't shifted again.
func TestShiftClockOldFixNotTwice(t *testing.T) {
	e := newClockEnv(t)
	for i, n := range numbered("a%d.JPG", 5) {
		e.photo(n, i, wrong)
	}
	e.photo("old.JPG", 0, wrong+72*mn)
	if _, moved := e.shift(e.open(), -72*60); len(moved) != 6 {
		t.Fatalf("moved %v", moved)
	}
	if f := e.open(); f != nil {
		t.Fatalf("after the shift: %+v", f.Clock)
	}
	for i, n := range numbered("b%d.JPG", 4) {
		e.photo(n, 20+i, wrong)
	}
	f := e.open()
	if _, moved := e.shift(f, -72*60); !slices.Equal(moved, numbered("b%d.JPG", 4)) {
		t.Errorf("the second shift moves %v", moved)
	}
}
