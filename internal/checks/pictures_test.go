package checks

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
	"github.com/aspiziri/SD2NAS/internal/thumbs"
)

// fakeDecoder answers for a file as said for its name, nil when nothing is.
type fakeDecoder struct {
	strict, goErr, heif, previews map[string]error
	read                          []string          // names DecodeStrict was asked for, in order
	during                        func(name string) // called by each DecodeStrict
}

func (d *fakeDecoder) DecodeStrict(_ context.Context, p string) error {
	d.read = append(d.read, filepath.Base(p))
	if d.during != nil {
		d.during(filepath.Base(p))
	}
	return d.strict[filepath.Base(p)]
}
func (d *fakeDecoder) DecodeGo(_ context.Context, p string) error { return d.goErr[filepath.Base(p)] }
func (d *fakeDecoder) DecodeHEIF(_ context.Context, p string) error {
	return d.heif[filepath.Base(p)]
}
func (d *fakeDecoder) DecodePreviews(_ context.Context, p string) error {
	return d.previews[filepath.Base(p)]
}

var errBad = thumbs.ErrUndecodable

// pictures gives e a decoder, and lists findings at once.
func (e *env) pictures() *fakeDecoder {
	d := &fakeDecoder{strict: map[string]error{}, goErr: map[string]error{}, heif: map[string]error{}, previews: map[string]error{}}
	e.s.decoder, e.s.listEvery = d, 0
	return d
}

// photo is a whole JPEG of its own.
func photo(t *testing.T, i int) []byte { return append(testJPEG(t), byte(i), 0xFF, 0xD9) }

// listed returns the paths of the open findings, by path.
func (e *env) listed(id string) map[string]Finding {
	e.t.Helper()
	out := map[string]Finding{}
	for _, f := range e.findings(id, catalog.FindingOpen) {
		out[strings.TrimPrefix(f.Members[0].RelPath, "Archive/T/")] = f
	}
	return out
}

func (e *env) wantListed(when, id string, names ...string) map[string]Finding {
	e.t.Helper()
	got := e.listed(id)
	if len(got) != len(names) {
		e.t.Fatalf("%s: %s lists %v, want %v", when, id, got, names)
	}
	for _, n := range names {
		if _, ok := got[n]; !ok {
			e.t.Fatalf("%s: %s lists %v, want %v", when, id, got, names)
		}
	}
	return got
}

func TestJudgePicture(t *testing.T) {
	jpg := noiseJPEG(t)
	gap := blank(jpg, len(jpg)/2&^4095, 4<<10)
	raw, rawBad := tiffOf(data(32<<10), 7), tiffOf(blank(data(32<<10), 8<<10, 4<<10), 7)
	png := noisePNG(t)
	pngBad := bytes.Clone(png)
	pngBad[len(pngBad)/2] ^= 1
	heic := testHEIC(t)
	heicBad := blank(heic, len(heic)-60, 16)
	const (
		ok, damaged, possible, unchecked = catalog.PictureOK, catalog.PictureDamaged, catalog.PicturePossible, catalog.PictureUnchecked
	)
	large, form, slow, none := thumbs.ErrTooLarge, thumbs.ErrUnsupported, thumbs.ErrCutShort, thumbs.ErrNoImage
	for _, tc := range []struct {
		name    string
		b       []byte
		a, b2   error // of the first decoder (ffmpeg, heif-thumbnailer, the previews') and Go's
		verdict string
		why     string
	}{
		{"good.jpg", jpg, nil, errBad, ok, ""}, // Go isn't asked when nothing is wrong
		{"both.jpg", jpg, errBad, errBad, damaged, "decode"},
		{"ffmpeg-gap.jpg", gap, errBad, nil, damaged, "decode,gap"},
		{"go-gap.jpg", gap, nil, errBad, damaged, "decode,gap"},
		{"gap.jpg", gap, nil, nil, possible, "gap"},
		{"ffmpeg.jpg", jpg, errBad, nil, possible, "decode"},
		{"large.jpg", gap, large, nil, unchecked, "too_large"},
		{"neither.jpg", jpg, errBad, form, unchecked, "unsupported"},
		{"form.jpg", jpg, form, nil, unchecked, "unsupported"},
		{"form-gap.jpg", gap, errBad, form, damaged, "decode,gap"},
		{"slow.jpg", jpg, slow, nil, unchecked, "timeout"},
		{"slow-go.jpg", jpg, slow, errBad, possible, "decode"},

		{"good.png", png, nil, nil, ok, ""},
		{"checksum.png", pngBad, nil, nil, damaged, "decode"},
		{"other.png", png, nil, errBad, possible, "decode"},
		{"form.png", png, nil, form, unchecked, "unsupported"},
		{"large.png", png, nil, large, unchecked, "too_large"},

		{"good.tif", raw, errBad, nil, ok, ""}, // ffmpeg isn't asked
		{"form.tif", raw, nil, form, ok, ""},
		{"go.tif", raw, nil, errBad, ok, ""},
		{"both.tif", raw, errBad, errBad, damaged, "decode"},
		{"neither.tif", raw, errBad, form, unchecked, "unsupported"},
		{"gap.tif", rawBad, nil, nil, possible, "gap"},
		{"gap-both.tif", rawBad, nil, errBad, damaged, "decode,gap"},

		{"good.heic", heic, nil, nil, ok, ""},
		{"decode.heic", heic, errBad, nil, possible, "decode"},
		{"zeros.heic", heicBad, nil, nil, possible, "gap"},
		{"both.heic", heicBad, errBad, nil, possible, "decode,gap"}, // never more than possible
		{"large.heic", heic, large, nil, unchecked, "too_large"},

		{"good.arw", raw, nil, nil, ok, ""},
		{"gap.arw", rawBad, nil, nil, possible, "gap"},
		{"preview.arw", raw, errBad, nil, possible, "preview"},
		{"both.arw", rawBad, errBad, nil, possible, "preview,gap"},
		{"none.arw", raw, none, nil, ok, ""},
		{"none-gap.arw", rawBad, none, nil, possible, "gap"},
		{"slow.arw", raw, slow, nil, unchecked, "timeout"},
		{"empty.arw", tiffOf(nil, 7)[:8:8], none, nil, unchecked, "unsupported"},
	} {
		p := filepath.Join(t.TempDir(), tc.name)
		if err := os.WriteFile(p, append(tc.b, make([]byte, max(0, 64-len(tc.b)))...), 0o644); err != nil {
			t.Fatal(err)
		}
		all := map[string]error{tc.name: tc.a}
		s := &Service{decoder: &fakeDecoder{strict: all, heif: all, previews: all, goErr: map[string]error{tc.name: tc.b2}}}
		kind, _ := media.DefaultRules().KindOf(tc.name)
		verdict, why, err := s.judgePicture(t.Context(), p, kind)
		if err != nil || verdict != tc.verdict || why != tc.why {
			t.Errorf("%s: %s %q, %v; want %s %q", tc.name, verdict, why, err, tc.verdict, tc.why)
		}
	}
}

// TestDamagedPicturesFindsWhatBrokenFilesMisses is the gap in the issue: a
// JPEG with 4 KB zeroed in the middle looks whole.
func TestDamagedPicturesFindsWhatBrokenFilesMisses(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	d.goErr["zeroed.JPG"], d.goErr["good.JPG"] = errBad, nil
	jpg := noiseJPEG(t)
	e.archive("Archive/T/good.JPG", jpg, 0)
	bad := e.archive("Archive/T/zeroed.JPG", blank(jpg, len(jpg)/2&^4095, 4<<10), 0)
	e.copyOf(bad, "Archive/U/copy.JPG", blank(jpg, len(jpg)/2&^4095, 4<<10))
	e.archive("Archive/T/short.JPG", jpg[:len(jpg)/2], 0) // Broken files lists it
	e.archive("Archive/T/clip.MP4", testMP4(t), 0)

	e.run(CheckBroken)
	e.wantListed("the header check", CheckBroken, "short.JPG")
	sum := e.run(CheckDamagedPictures)
	f := e.wantListed("the picture check", CheckDamagedPictures, "zeroed.JPG")["zeroed.JPG"]
	if f.Possible || f.Reason != "decode,gap" || f.Detail != "The picture can't be read all the way through." || f.Folder != "Archive/T" || f.Key != bad {
		t.Errorf("finding %+v", f)
	}
	if len(f.Members) != 2 || f.Members[1].RelPath != "Archive/U/copy.JPG" {
		t.Errorf("files %+v; want the photo and its copy", f.Members)
	}
	if c := sum.Coverage; c == nil || c.Files != 2 || c.Checked != 2 || c.Unchecked != 0 || sum.Last.Error != "" || sum.Last.TimeUp || sum.Open != 1 || sum.Possible != 0 {
		t.Errorf("summary %+v, coverage %+v; want both photos checked", sum, c)
	}

	// Once per content: another run reads nothing, and a dismissal stays.
	d.read = nil
	if n, err := e.s.Dismiss(t.Context(), CheckDamagedPictures, []int64{f.ID}); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	sum = e.run(CheckDamagedPictures)
	if len(d.read) != 0 || sum.Open != 0 || sum.Dismissed != 1 {
		t.Errorf("another run read %v and lists %+v; want nothing read and the finding dismissed", d.read, sum)
	}
	// A new photo is all the next one reads.
	e.archive("Archive/T/new.JPG", photo(t, 1), 0)
	e.run(CheckDamagedPictures)
	if !slices.Equal(d.read, []string{"new.JPG"}) {
		t.Errorf("a run after an import read %v, want the new photo", d.read)
	}
	if _, err := e.s.Quarantine(t.Context(), CheckDamagedPictures, nil); !errors.Is(err, ErrBadRequest) {
		t.Errorf("quarantine: %v; the check offers none", err)
	}
}

// TestDamagedPicturesDetails: what each kind says, and that HEIC and RAW
// are never more than possible.
func TestDamagedPicturesDetails(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	d.strict["a.JPG"] = errBad
	d.heif["b.HEIC"] = errBad
	d.previews["c.ARW"], d.previews["e.ARW"] = errBad, errBad
	d.strict["f.JPG"] = thumbs.ErrTooLarge
	gap := blank(data(32<<10), 8<<10, 4<<10)
	e.archive("Archive/T/a.JPG", photo(t, 1), 0)
	e.archive("Archive/T/b.HEIC", testHEIC(t), 0)
	e.archive("Archive/T/c.ARW", tiffOf(data(32<<10), 7), 0)
	e.archive("Archive/T/d.ARW", tiffOf(gap, 7), 0)
	e.archive("Archive/T/e.ARW", append(tiffOf(gap, 7), 1), 0)
	e.archive("Archive/T/f.JPG", photo(t, 2), 0)
	sum := e.run(CheckDamagedPictures)
	got := e.wantListed("all kinds", CheckDamagedPictures, "a.JPG", "b.HEIC", "c.ARW", "d.ARW", "e.ARW")
	for name, want := range map[string]string{
		"a.JPG":  "It opens, but part of the picture may be wrong.",
		"b.HEIC": "SD2NAS can't read this HEIC picture all the way through. Another app may still open it.",
		"c.ARW":  "The preview inside this RAW file is damaged. No blank gaps were found, but the RAW picture itself wasn't opened.",
		"d.ARW":  "Part of this RAW file is blank, so part of the picture may be missing. The RAW picture itself wasn't opened.",
		"e.ARW":  "Part of this RAW file is blank, and the preview inside it is damaged. The RAW picture itself wasn't opened.",
	} {
		if f := got[name]; !f.Possible || f.Detail != want {
			t.Errorf("%s: possible %v, %q; want possible, %q", name, f.Possible, f.Detail, want)
		}
	}
	if c := sum.Coverage; c.Files != 6 || c.Checked != 6 || c.Unchecked != 1 || sum.Open != 5 || sum.Possible != 5 {
		t.Errorf("summary %+v, coverage %+v; want the photo that is too large counted as one SD2NAS can't tell", sum, c)
	}
}

// TestDamagedPicturesNeverJudgesASilentlyDamagedFile: results are stored by
// content hash, so one from a file that no longer holds its content would
// mark the good photo as damaged, even once it is restored.
func TestDamagedPicturesNeverJudgesASilentlyDamagedFile(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	good := noiseJPEG(t)
	bad := blank(good, len(good)/2&^4095, 4<<10)
	d.goErr["a.JPG"] = errBad
	sha := e.archive("Archive/T/a.JPG", good, 0)
	e.damage("Archive/T/a.JPG", bad)
	e.run(CheckDamagedPictures)
	e.wantListed("the damaged file", CheckDamagedPictures)
	e.wantListed("the damaged file", CheckSilentDamage, "a.JPG")
	if len(d.read) != 0 {
		t.Errorf("decoded %v; a file that doesn't match its hash says nothing about the photo", d.read)
	}

	// A copy that still holds the content is what gets checked.
	e.copyOf(sha, "Archive/U/copy.JPG", good)
	sum := e.run(CheckDamagedPictures)
	if !slices.Equal(d.read, []string{"copy.JPG"}) || sum.Coverage.Checked != 1 {
		t.Errorf("decoded %v, coverage %+v; want the healthy copy", d.read, sum.Coverage)
	}
	e.wantListed("with a healthy copy", CheckDamagedPictures)

	// Restored, it is a good photo.
	e.damage("Archive/T/a.JPG", good)
	e.run(CheckSilentDamage)
	e.run(CheckDamagedPictures)
	e.wantListed("restored", CheckDamagedPictures)
	e.wantListed("restored", CheckSilentDamage)
}

// TestDamagedPicturesReadsAgainBeforeItBlamesThePhoto: the file goes bad, or
// is edited, right after it was read and matched.
func TestDamagedPicturesReadsAgainBeforeItBlamesThePhoto(t *testing.T) {
	good := noiseJPEG(t)
	bad := blank(good, len(good)/2&^4095, 4<<10)
	for _, tc := range []struct {
		name   string
		change func(e *env)
		silent []string
	}{
		{"it goes bad", func(e *env) { e.damage("Archive/T/a.JPG", bad) }, []string{"a.JPG"}},
		{"it is edited", func(e *env) {
			later := time.Unix(0, e.mtime("Archive/T/a.JPG")).Add(time.Second)
			e.damage("Archive/T/a.JPG", bad)
			if err := os.Chtimes(filepath.Join(e.photos, "Archive/T/a.JPG"), later, later); err != nil {
				e.t.Error(err)
			}
		}, nil},
		{"it goes away", func(e *env) {
			if err := os.Remove(filepath.Join(e.photos, "Archive/T/a.JPG")); err != nil {
				e.t.Error(err)
			}
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			d := e.pictures()
			d.strict["a.JPG"], d.goErr["a.JPG"] = errBad, errBad
			d.during = func(string) { tc.change(e) }
			e.archive("Archive/T/a.JPG", good, 0)
			sum := e.run(CheckDamagedPictures)
			if len(d.read) != 1 || sum.Coverage.Checked != 0 || sum.Last.Error != "" {
				t.Errorf("decoded %v, coverage %+v, last %+v; want no result for the photo", d.read, sum.Coverage, sum.Last)
			}
			e.wantListed("afterwards", CheckDamagedPictures)
			e.wantListed("afterwards", CheckSilentDamage, tc.silent...)
			if tc.silent == nil {
				return
			}
			// Restored, the photo has no result left over from the bad file.
			e.damage("Archive/T/a.JPG", good)
			e.run(CheckSilentDamage)
			if sum, _ := e.s.Summary(CheckDamagedPictures); sum.Coverage.Files != 1 || sum.Coverage.Checked != 0 {
				t.Errorf("restored: coverage %+v; want the photo still to be checked", sum.Coverage)
			}
		})
	}
}

// TestDamagedPicturesListsWhileItRuns: what it found shows during the run,
// Stop keeps it, and the next run goes on from there.
func TestDamagedPicturesListsWhileItRuns(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	d.strict["1.JPG"], d.strict["3.JPG"] = errBad, errBad
	for i := range 4 {
		e.archive("Archive/T/"+string(rune('0'+i))+".JPG", photo(t, i), 0)
	}
	var during []string
	var at Progress
	d.during = func(name string) {
		if name != "2.JPG" {
			return
		}
		for n := range e.listed(CheckDamagedPictures) {
			during = append(during, n)
		}
		at = *e.s.Status().Running
		if sum, _ := e.s.Summary(CheckDamagedPictures); sum.Possible != 1 {
			t.Errorf("summary while it runs: %+v", sum)
		}
		if err := e.s.Cancel(CheckDamagedPictures); err != nil {
			t.Error(err)
		}
	}
	sum := e.run(CheckDamagedPictures)
	if !slices.Equal(during, []string{"1.JPG"}) || at.Phase != PhaseDecoding || at.Done != 2 || at.Total != 4 {
		t.Errorf("while it ran: %v at %+v; want the first found, 2 of 4 done", during, at)
	}
	if !sum.Last.Stopped || sum.Last.TimeUp || sum.Coverage.Files != 4 || sum.Coverage.Checked < 2 || sum.Coverage.Checked > 3 {
		t.Errorf("after Stop: %+v, coverage %+v", sum.Last, sum.Coverage)
	}
	e.wantListed("after Stop", CheckDamagedPictures, "1.JPG")

	d.read = nil
	from := sum.Coverage.Checked
	d.during = func(string) {
		if p := e.s.Status().Running; p.Done < from || p.Total != 4 {
			t.Errorf("the next run is at %d of %d; want it to start at %d", p.Done, p.Total, from)
		}
	}
	sum = e.run(CheckDamagedPictures)
	if len(d.read) != 4-from || sum.Last.Stopped || sum.Coverage.Checked != 4 {
		t.Errorf("the next run read %v, coverage %+v; want only what was left", d.read, sum.Coverage)
	}
	e.wantListed("the end", CheckDamagedPictures, "1.JPG", "3.JPG")
}

// TestDamagedPicturesListsWhatACrashLeft: a result stored right before
// SD2NAS was killed is listed as soon as the next run starts reading.
func TestDamagedPicturesListsWhatACrashLeft(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	sha := e.archive("Archive/T/0.JPG", photo(t, 0), 0)
	e.archive("Archive/T/1.JPG", photo(t, 1), 0)
	if err := e.db.PutPictureCheck(t.Context(), catalog.PictureCheck{SHA256: sha, Decoder: pictureDecoder, CheckedAt: e.now,
		Verdict: catalog.PictureDamaged, Detail: whyDecode}); err != nil {
		t.Fatal(err)
	}
	listed := false
	d.during = func(string) { _, listed = e.listed(CheckDamagedPictures)["0.JPG"] }
	e.run(CheckDamagedPictures)
	if !listed || !slices.Equal(d.read, []string{"1.JPG"}) {
		t.Errorf("listed while it ran: %v, read %v; want the stored result listed before the photo left to read", listed, d.read)
	}
}

// TestDamagedPicturesListsBeforeItWaits: a paused run may wait for hours.
func TestDamagedPicturesListsBeforeItWaits(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	e.s.listEvery = time.Hour
	d.strict["1.JPG"] = errBad
	for i := range 3 {
		e.archive("Archive/T/"+string(rune('0'+i))+".JPG", photo(t, i), 0)
	}
	d.during = func(name string) {
		if name == "1.JPG" {
			if _, err := e.s.Pause(); err != nil {
				t.Error(err)
			}
		}
	}
	if _, err := e.s.Run(CheckDamagedPictures); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(e.listed(CheckDamagedPictures)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the paused run never listed what it found")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if p := e.s.Status().Running; p == nil || p.PausedBy != "user" || p.Done != 2 {
		t.Errorf("status %+v; want it paused at 2", p)
	}
	if _, err := e.s.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if sum, _ := e.s.Summary(CheckDamagedPictures); sum.Coverage.Checked != 3 {
		t.Errorf("coverage %+v after it went on", sum.Coverage)
	}
}

// TestDamagedPicturesTimeLimit: a run ends by itself once its minutes are
// up, not counting the time it waited; the next one goes on.
func TestDamagedPicturesTimeLimit(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	d.strict["0.JPG"] = errBad
	d.during = func(string) { e.now = e.now.Add(6 * time.Minute) }
	for i := range 5 {
		e.archive("Archive/T/"+string(rune('0'+i))+".JPG", photo(t, i), 0)
	}
	if _, err := e.s.SetSettings(t.Context(), CheckDamagedPictures, Settings{Options: map[string]any{"minutes": float64(10)}}); err != nil {
		t.Fatal(err)
	}
	waits := 0
	e.s.busy = func() bool { // an import that takes an hour, before the second photo
		if len(d.read) == 1 && waits < 3 {
			waits++
			e.now = e.now.Add(20 * time.Minute)
			return true
		}
		return false
	}
	sum := e.run(CheckDamagedPictures)
	if !sum.Last.TimeUp || sum.Last.Stopped || sum.Last.Error != "" || sum.Coverage.Checked != 2 {
		t.Fatalf("after 10 minutes at 6 a photo: %+v, coverage %+v; want 2 checked and the time up", sum.Last, sum.Coverage)
	}
	e.wantListed("when the time is up", CheckDamagedPictures, "0.JPG")
	e.run(CheckDamagedPictures)
	sum = e.run(CheckDamagedPictures)
	if sum.Last.TimeUp || sum.Coverage.Checked != 5 || !slices.Equal(d.read, []string{"0.JPG", "1.JPG", "2.JPG", "3.JPG", "4.JPG"}) {
		t.Errorf("after three runs: %+v, coverage %+v, read %v; want each photo read once", sum.Last, sum.Coverage, d.read)
	}
}

// TestDamagedPicturesFailsWithoutItsTool: a missing ffmpeg is no reason to
// call photos damaged, or checked.
func TestDamagedPicturesFailsWithoutItsTool(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	d.strict["0.JPG"] = errBad
	d.strict["1.JPG"] = errors.New(`ffmpeg: exec: "ffmpeg": executable file not found in $PATH`)
	for i := range 3 {
		e.archive("Archive/T/"+string(rune('0'+i))+".JPG", photo(t, i), 0)
	}
	e.s.listEvery = time.Hour
	sum := e.run(CheckDamagedPictures)
	if !strings.Contains(sum.Last.Error, "ffmpeg") || sum.Coverage.Checked != 1 {
		t.Errorf("last %+v, coverage %+v; want the run to fail at the second photo", sum.Last, sum.Coverage)
	}
	e.wantListed("what it found first", CheckDamagedPictures, "0.JPG")

	e.s.decoder = nil
	if sum = e.run(CheckDamagedPictures); sum.Last.Error == "" {
		t.Error("a run without a decoder didn't fail")
	}
}

// TestDamagedPicturesPhases: the UI shows the phases a check goes through.
func TestDamagedPicturesPhases(t *testing.T) {
	e := newEnv(t)
	d := e.pictures()
	e.archive("Archive/T/0.JPG", photo(t, 0), 0)
	var got []string
	d.during = func(string) { got = e.s.Status().Running.Phases }
	e.run(CheckDamagedPictures)
	if want := []string{PhaseIndex, PhaseHeaders, PhaseDecoding, PhaseChecking}; !reflect.DeepEqual(got, want) {
		t.Errorf("phases %v, want %v", got, want)
	}
}

// TestDamagedPicturesWithTheRealTools: good photos of each kind pass, and
// the same with 4 KB blanked or overwritten are listed.
func TestDamagedPicturesWithTheRealTools(t *testing.T) {
	needTool(t, "ffmpeg")
	needTool(t, "exiftool")
	needTool(t, "heif-thumbnailer")
	e := newEnv(t)
	c, err := thumbs.New(thumbs.Config{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	e.s.decoder = c
	jpg, png, heic, raw := noiseJPEG(t), noisePNG(t), testHEIC(t), tiffOf(data(32<<10), 7)
	at := len(jpg) / 2 &^ 4095
	over := bytes.Clone(jpg)
	copy(over[at:], data(4<<10))
	flipped := bytes.Clone(png)
	flipped[len(flipped)/2] ^= 1
	e.archive("Archive/T/good.JPG", jpg, 0)
	e.archive("Archive/T/good.PNG", png, 0)
	e.archive("Archive/T/good.HEIC", heic, 0)
	e.archive("Archive/T/good.ARW", raw, 0)
	e.archive("Archive/T/blank.JPG", blank(jpg, at, 4<<10), 0)
	e.archive("Archive/T/over.JPG", over, 0)
	e.archive("Archive/T/flipped.PNG", flipped, 0)
	e.archive("Archive/T/zeros.HEIC", blank(heic, len(heic)-60, 16), 0)
	e.archive("Archive/T/blank.ARW", blank(raw, 8<<10, 4<<10), 0)
	sum := e.run(CheckDamagedPictures)
	if sum.Last.Error != "" || sum.Coverage.Checked != 9 || sum.Coverage.Unchecked != 0 {
		t.Fatalf("last %+v, coverage %+v; want all nine checked", sum.Last, sum.Coverage)
	}
	got := e.wantListed("with the real tools", CheckDamagedPictures, "blank.JPG", "over.JPG", "flipped.PNG", "zeros.HEIC", "blank.ARW")
	for name, possible := range map[string]bool{"over.JPG": false, "flipped.PNG": false, "zeros.HEIC": true, "blank.ARW": true} {
		if got[name].Possible != possible {
			t.Errorf("%s: possible %v, want %v", name, got[name].Possible, possible)
		}
	}
}
