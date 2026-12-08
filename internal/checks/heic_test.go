package checks

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

// scene draws a 120×80 picture: a gradient with a bright block at (bx, by);
// with bx past 60 the gradient runs the other way (another picture).
func scene(bx, by int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := range 80 {
		for x := range 120 {
			gx := x
			if bx > 60 {
				gx = 119 - x
			}
			c := color.RGBA{uint8(gx * 2), uint8(y * 3), 90, 255}
			if x >= bx && x < bx+30 && y >= by && y < by+20 {
				c = color.RGBA{250, 250, 250, 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func encode(t *testing.T, img image.Image, q int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// fakeThumbs renders the picture registered for a hash.
type fakeThumbs struct {
	dir   string
	pics  map[string][]byte
	calls int
}

func (f *fakeThumbs) Thumb(_ context.Context, sha, _ string, _ media.Kind) (string, error) {
	f.calls++
	b, ok := f.pics[sha]
	if !ok {
		return "", errors.New("no thumbnail")
	}
	p := filepath.Join(f.dir, sha+".jpg")
	return p, os.WriteFile(p, b, 0o644)
}

func TestDHash(t *testing.T) {
	a := dhash(scene(10, 10))
	b, err := jpeg.Decode(bytes.NewReader(encode(t, scene(10, 10), 40)))
	if err != nil {
		t.Fatal(err)
	}
	if d := popcount(a ^ dhash(b)); d > 4 {
		t.Fatalf("a re-encode differs by %d bits", d)
	}
	if d := popcount(a ^ dhash(scene(80, 50))); d <= maxHashDistance {
		t.Fatalf("another picture differs by only %d bits", d)
	}
}

func popcount(x uint64) int {
	n := 0
	for ; x != 0; x &= x - 1 {
		n++
	}
	return n
}

func TestHEICJPGPairs(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	heic := testHEIC(t)
	th := &fakeThumbs{dir: t.TempDir(), pics: map[string][]byte{}}
	e.s.thumbs = th
	// Each HEIC needs its own content: append a byte past the last box (ignored by the check).
	heicN := func(n byte) []byte { return append(append([]byte{}, heic...), make([]byte, int(n))...) }
	jpgSpec := func(sw string) []byte {
		b, err := mediatest.JPEG(mediatest.ExifSpec{DateTimeOriginal: "2017:06:18 10:00:00", Software: sw})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	folder := "Archive/2017-06-18 - Iceland/"
	// IMG_4012: the same picture → confident.
	h1 := e.archive(folder+"IMG_4012.HEIC", heicN(1), 0)
	j1 := e.archive(folder+"IMG_4012.jpg", jpgSpec(""), 0)
	th.pics[h1], th.pics[j1] = encode(t, scene(10, 10), 90), encode(t, scene(10, 10), 50)
	// IMG_4019: different pictures → possible.
	h2 := e.archive(folder+"IMG_4019.heic", heicN(2), 0)
	j2 := e.archive(folder+"IMG_4019.JPG", jpgSpec("Photoshop"), 0)
	th.pics[h2], th.pics[j2] = encode(t, scene(10, 10), 90), encode(t, scene(80, 50), 90)
	// IMG_4030: no thumbnail → possible.
	e.archive(folder+"IMG_4030.HEIC", heicN(3), 0)
	e.archive(folder+"IMG_4030.jpg", append(jpgSpec(""), 1), 0)
	// Not twins: another name, another folder.
	e.archive(folder+"IMG_5000.jpg", append(jpgSpec(""), 2), 0)
	e.archive("Archive/other/IMG_4012.jpg", append(jpgSpec(""), 3), 0)

	sum := e.run(CheckHEICJPG)
	if sum.Open != 3 || sum.Possible != 2 || sum.Last.Checked != 3 || sum.Last.Error != "" {
		t.Fatalf("summary = %+v, last %+v", sum, sum.Last)
	}
	byJPG := map[string]Finding{}
	for _, f := range e.findings(CheckHEICJPG, catalog.FindingOpen) {
		byJPG[f.Members[1].SHA256] = f
		if f.Folder != "Archive/2017-06-18 - Iceland" || !f.Members[0].Keep || f.Members[1].Keep || !isHEIC(f.Members[0].RelPath) {
			t.Fatalf("finding = %+v", f)
		}
	}
	if f := byJPG[j1]; f.Possible || f.Reason != pairMatch || f.Detail != "Same name · pictures match" || f.Bytes != f.Members[1].Size {
		t.Fatalf("IMG_4012 = %+v", f)
	}
	if f := byJPG[j2]; !f.Possible || f.Reason != pairDiffer || f.Members[1].Note != "written by Photoshop" {
		t.Fatalf("IMG_4019 = %+v", f)
	}
	// The hashes are stored: a second run renders only IMG_4030's HEIC again, which still fails.
	calls := th.calls
	e.run(CheckHEICJPG)
	if th.calls != calls+1 {
		t.Fatalf("second run rendered %d thumbnails", th.calls-calls)
	}

	// Quarantine the JPG of the confident pair: its content leaves the archive.
	f1 := byJPG[j1]
	res, err := e.s.Quarantine(ctx, CheckHEICJPG, []Item{{ID: f1.ID, Remove: []string{f1.Members[1].RelPath}}})
	if err != nil || res.Done != 1 {
		t.Fatalf("quarantine = %+v, %v", res, err)
	}
	if a := e.asset(j1); a.State != catalog.StateCulled {
		t.Fatalf("jpg = %+v", a)
	}
	if a := e.asset(h1); a.State != catalog.StateArchived {
		t.Fatalf("heic = %+v", a)
	}
	files, _ := e.db.QuarantineFiles(ctx)
	if len(files) != 1 || files[0].KeptSHA256 != h1 || !files[0].AssetCulled {
		t.Fatalf("quarantine = %+v", files)
	}
	// The HEIC goes: purging the JPG is refused, it is left out.
	if err := os.Remove(filepath.Join(e.photos, filepath.FromSlash(f1.Members[0].RelPath))); err != nil {
		t.Fatal(err)
	}
	plan, err := e.s.PurgePreview(ctx, []int64{files[0].ID})
	if err != nil || plan.Purgeable != 0 || len(plan.KeptGone) != 1 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}

	// Swap on the possible pair: keep the JPG, quarantine the HEIC.
	f2 := byJPG[j2]
	res, err = e.s.Quarantine(ctx, CheckHEICJPG, []Item{{ID: f2.ID, Remove: []string{f2.Members[0].RelPath}}})
	if err != nil || res.Done != 1 {
		t.Fatalf("swap = %+v, %v", res, err)
	}
	if a := e.asset(h2); a.State != catalog.StateCulled {
		t.Fatalf("heic after swap = %+v", a)
	}
}

func TestHEICJPGOtherFolders(t *testing.T) {
	e := newEnv(t)
	th := &fakeThumbs{dir: t.TempDir(), pics: map[string][]byte{}}
	e.s.thumbs = th
	jpg, err := mediatest.JPEG(mediatest.ExifSpec{Make: "Apple", Model: "iPhone 7", DateTimeOriginal: "2017:06:18 10:00:00", Width: 4032, Height: 3024})
	if err != nil {
		t.Fatal(err)
	}
	h := e.archive("Archive/2017-06-18 - Iceland/IMG_4012.HEIC", testHEIC(t), 0)
	j := e.archive("Archive/2017-06 - Phone export/export_0001.jpg", jpg, 0)
	th.pics[h], th.pics[j] = encode(t, scene(10, 10), 90), encode(t, scene(10, 10), 60)
	if sum := e.run(CheckHEICJPG); sum.Open != 0 {
		t.Fatalf("without the option: %+v", sum)
	}
	hm, err := e.db.AssetMetaOf(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	// The HEIC fixture's capture time and camera must match the JPG's (its size turned 90°) for a cross-folder pair.
	jm, _ := e.db.AssetMetaOf(t.Context(), j)
	hm.CaptureTime, hm.Camera, hm.Width, hm.Height = jm.CaptureTime, "Apple iPhone 7", 3024, 4032
	if err := e.db.PutAssetMeta(t.Context(), hm); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := e.s.SetSettings(t.Context(), CheckHEICJPG, Settings{Options: map[string]any{"other_folders": on}}); err != nil {
		t.Fatal(err)
	}
	sum := e.run(CheckHEICJPG)
	if sum.Open != 1 || sum.Possible != 1 || sum.Options["other_folders"] != true {
		t.Fatalf("with the option: %+v", sum)
	}
	f := e.findings(CheckHEICJPG, catalog.FindingOpen)[0]
	if f.Detail != "Same moment, other folder · pictures match" {
		t.Fatalf("finding = %+v", f)
	}
}

func TestMetadataPass(t *testing.T) {
	e := newEnv(t)
	jpg, err := mediatest.JPEG(mediatest.ExifSpec{Make: "NIKON", Model: "D750", DateTimeOriginal: "2019:08:10 12:00:01", Software: "Ver.1.10", Width: 6016, Height: 4016})
	if err != nil {
		t.Fatal(err)
	}
	j := e.archive("Archive/a/DSC_1.JPG", jpg, 0)
	v := e.archive("Archive/a/clip.MP4", testMP4(t), 0)
	p := e.archive("Archive/a/shot.png", png("IEND"), 0)
	e.run(CheckBroken)
	jm, _ := e.db.AssetMetaOf(t.Context(), j)
	if jm.Reader != headerReader || jm.CaptureSource != "exif" || jm.CaptureTime.Format(catalog.CaptureLayout) != "2019-08-10T12:00:01" ||
		jm.Camera != "NIKON D750" || jm.Software != "Ver.1.10" || jm.Width != 6016 || jm.Height != 4016 {
		t.Fatalf("jpg meta = %+v", jm)
	}
	vm, _ := e.db.AssetMetaOf(t.Context(), v)
	if vm.Duration != 2 || vm.Width != 64 || vm.Height != 48 {
		t.Fatalf("video meta = %+v", vm)
	}
	pm, _ := e.db.AssetMetaOf(t.Context(), p)
	if pm.CaptureSource != "" || !pm.CaptureTime.IsZero() {
		t.Fatalf("png meta = %+v", pm)
	}
	// Rows from an older reader are read again.
	jm.Reader = 1
	if err := e.db.PutAssetMeta(t.Context(), jm); err != nil {
		t.Fatal(err)
	}
	if sum := e.run(CheckBroken); sum.Last.Read != 1 {
		t.Fatalf("second run read %d", sum.Last.Read)
	}
}
