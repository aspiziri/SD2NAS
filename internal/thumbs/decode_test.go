package thumbs

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"log/slog"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	mt "github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

// wantIs checks that err wraps want (nil: that there is none).
func wantIs(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: %v, want %v", what, err, want)
	}
}

// noise is a picture that doesn't compress away: damage has data to hit.
func noise(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rand.New(rand.NewSource(1)).Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 0xFF
	}
	return img
}

func noiseJPEG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, noise(400, 300), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// overwritten is b with 4 KB of something else in the middle.
func overwritten(b []byte) []byte {
	b = bytes.Clone(b)
	at := len(b) / 2 &^ 4095
	rand.New(rand.NewSource(2)).Read(b[at : at+4096])
	return b
}

// recoded is the baseline JPEG b with the start-of-frame marker of another
// kind, after a fill byte.
func recoded(b []byte, marker byte) []byte {
	at := bytes.Index(b, []byte{0xFF, 0xC0})
	return slices.Concat(b[:at], []byte{0xFF, 0xFF, marker}, b[at+2:])
}

func TestDecodeStrictArgsAndExitStatus(t *testing.T) {
	var log bytes.Buffer
	c, args := fakeCache(t, "decoded", Config{Log: slog.New(slog.NewTextHandler(&log, nil))})
	// A name ffmpeg could take for a pattern, and one that isn't a JPEG's.
	p := writeSource(t, t.TempDir(), "IMG%03d.png", noiseJPEG(t))
	wantIs(t, "a picture that decodes with a warning", c.DecodeStrict(t.Context(), p), nil)
	if log.Len() != 0 {
		t.Errorf("a good file's warnings were logged: %s", &log)
	}
	wantArgs(t, args, []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-xerror", "-threads", "1", "-err_detect", "explode",
		"-max_pixels", "132000000", "-f", "image2", "-pattern_type", "none", "-c:v", "mjpeg", "-i", "file:" + p,
		"-frames:v", "1", "-an", "-sn", "-dn", "-progress", "pipe:1", "-f", "null", "-"})
}

func TestDecodeStrictVerdicts(t *testing.T) {
	jpg := noiseJPEG(t)
	for _, tc := range []struct {
		mode, says string
		data       []byte
		want       error
	}{
		{"says", "Error submitting packet to decoder: Invalid data found when processing input", jpg, ErrUndecodable},
		{"says", "Error submitting packet to decoder: Not yet implemented in FFmpeg, patches welcome", jpg, ErrUnsupported},
		{"decoded-nothing", "", jpg, ErrUndecodable},
		{"decoded", "", hugePNG(20000, 20000), ErrTooLarge},
		{"decoded", "", []byte("not a picture"), ErrUnsupported},
		{"decoded", "", []byte{0xFF, 0xD8, 0xFF}, ErrUndecodable}, // too short to tell
		{"decoded", "", nil, ErrUndecodable},
		{"decoded", "", recoded(jpg, 0xC9), ErrUnsupported}, // arithmetic-coded
		{"decoded", "", recoded(jpg, 0xC2), nil},
		{"killed", "", jpg, ErrCutShort},
	} {
		if tc.mode == "killed" && runtime.GOOS == "windows" {
			continue // no signals: it can't be told from a failure
		}
		c, _ := fakeCache(t, tc.mode, Config{})
		t.Setenv("SD2NAS_FAKE_SAYS", tc.says)
		err := c.DecodeStrict(t.Context(), writeSource(t, t.TempDir(), "a.jpg", tc.data))
		wantIs(t, tc.mode+" "+tc.says, err, tc.want)
		if tc.want != ErrUndecodable && errors.Is(err, ErrUndecodable) {
			t.Errorf("%s: %v also says the file is bad", tc.mode, err)
		}
	}
}

func TestDecodersTimeOutAndStop(t *testing.T) {
	p := writeSource(t, t.TempDir(), "a.jpg", noiseJPEG(t))
	for name, decode := range map[string]func(*Cache, context.Context, string) error{
		"strict": (*Cache).DecodeStrict, "heif": (*Cache).DecodeHEIF, "previews": (*Cache).DecodePreviews,
	} {
		c, _ := fakeCache(t, "hang", Config{Timeout: 50 * time.Millisecond})
		err := decode(c, t.Context(), p)
		wantIs(t, name+" past its time", err, ErrCutShort)
		if errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v reads as the caller's own deadline", name, err)
		}
		c, _ = fakeCache(t, "hang", Config{})
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(50*time.Millisecond, cancel)
		wantIs(t, name+" when stopped", decode(c, ctx, p), context.Canceled)
	}
}

// TestDecodersNeedTheirTool: a missing tool is nobody's damaged picture.
func TestDecodersNeedTheirTool(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	c := newCache(t, Config{FFmpeg: gone, HEIF: gone, Exiftool: gone})
	p := writeSource(t, t.TempDir(), "a.jpg", noiseJPEG(t))
	for name, err := range map[string]error{"strict": c.DecodeStrict(t.Context(), p), "heif": c.DecodeHEIF(t.Context(), p),
		"previews": c.DecodePreviews(t.Context(), p)} {
		wantIs(t, name+" without its tool", err, ErrUnavailable)
		for _, about := range []error{nil, ErrUndecodable, ErrUnsupported, ErrTooLarge, ErrCutShort, ErrNoImage} {
			if errors.Is(err, about) {
				t.Errorf("%s without its tool: %v, which reads as %v", name, err, about)
			}
		}
	}
}

// TestDecodersNeedTheCacheFolder: nor is a cache folder that is gone, or full.
func TestDecodersNeedTheCacheFolder(t *testing.T) {
	c, _ := fakeCache(t, "exif-preview", Config{})
	if err := os.RemoveAll(c.cfg.Dir); err != nil {
		t.Fatal(err)
	}
	p := writeSource(t, t.TempDir(), "a.arw", []byte("x"))
	wantIs(t, "heif", c.DecodeHEIF(t.Context(), p), ErrUnavailable)
	wantIs(t, "previews", c.DecodePreviews(t.Context(), p), ErrUnavailable)
}

func TestDecodeHEIFVerdicts(t *testing.T) {
	for _, tc := range []struct {
		mode, says string
		want       error
	}{
		{"heif", "", nil},
		{"heif-empty", "", ErrUndecodable},
		{"says", "Could not decode HEIF image : Decoder plugin generated an error: Unexpected end of file", ErrUndecodable},
		{"says", "Could not decode HEIF image : Memory allocation error: Security limit exceeded: All", ErrTooLarge},
		{"says", "Could not decode HEIF image : Unsupported feature: Unsupported codec", ErrUnsupported},
		{"says", "libpng error: Incorrect data in iCCP\nError while encoding image\ncould not write image", nil},
	} {
		c, _ := fakeCache(t, tc.mode, Config{})
		t.Setenv("SD2NAS_FAKE_SAYS", tc.says)
		err := c.DecodeHEIF(t.Context(), writeSource(t, t.TempDir(), "a.heic", []byte("x")))
		wantIs(t, tc.mode+" "+tc.says, err, tc.want)
		if tc.want != ErrUndecodable && errors.Is(err, ErrUndecodable) {
			t.Errorf("%s: %v also says the file is bad", tc.says, err)
		}
		if left, err := filepath.Glob(filepath.Join(c.cfg.Dir, "*.tmp")); err != nil || len(left) != 0 {
			t.Errorf("%s: left behind %v, %v", tc.mode, left, err)
		}
	}
}

func TestDecodePreviewsWithoutAny(t *testing.T) {
	c, _ := fakeCache(t, "exif-none", Config{})
	p := writeSource(t, t.TempDir(), "a.arw", []byte("x"))
	wantIs(t, "no preview", c.DecodePreviews(t.Context(), p), ErrNoImage)
	c, _ = fakeCache(t, "exif-error", Config{})
	wantIs(t, "exiftool objects", c.DecodePreviews(t.Context(), p), ErrUndecodable)
	c, _ = fakeCache(t, "exif-full-huge", Config{})
	wantIs(t, "only a full-size preview, too large", c.DecodePreviews(t.Context(), p), ErrTooLarge)
	c, _ = fakeCache(t, "exif-short", Config{})
	wantIs(t, "a preview of 3 bytes", c.DecodePreviews(t.Context(), p), ErrUndecodable)
	// exiftool dies on the file, also in a process of its own.
	c, _ = fakeCache(t, "die", Config{})
	wantIs(t, "exiftool dies", c.DecodePreviews(t.Context(), p), ErrCutShort)
	if runtime.GOOS != "windows" {
		c, _ = fakeCache(t, "killed", Config{})
		wantIs(t, "exiftool is killed", c.DecodePreviews(t.Context(), p), ErrCutShort)
		wantIs(t, "a lone exiftool is killed", c.DecodePreviews(t.Context(), writeSource(t, t.TempDir(), "a\nb.arw", []byte("x"))), ErrCutShort)
	}
}

func TestDecodeGo(t *testing.T) {
	c := newCache(t, Config{})
	jpg := noiseJPEG(t)
	// A marker nobody knows, as a decoder that lost its place meets.
	lost := append(bytes.Clone(jpg[:len(jpg)-2]), 0xFF, 0xC8, 0, 4, 0, 0)
	var p, g bytes.Buffer
	if err := errors.Join(png.Encode(&p, noise(50, 50)), gif.Encode(&g, noise(50, 50), nil)); err != nil {
		t.Fatal(err)
	}
	flipped := bytes.Clone(p.Bytes())
	flipped[len(flipped)/2] ^= 1
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"jpeg", jpg, nil},
		{"png", p.Bytes(), nil},
		{"gif", g.Bytes(), nil},
		{"jpeg cut short", jpg[:len(jpg)/2], ErrUndecodable},
		{"jpeg with an unknown marker", lost, ErrUndecodable},
		{"arithmetic-coded jpeg", recoded(jpg, 0xC9), ErrUnsupported},
		{"png with a wrong checksum", flipped, ErrUndecodable},
		{"another format", []byte("not a picture at all"), ErrUnsupported},
		{"too large", hugePNG(20000, 20000), ErrTooLarge},
	} {
		wantIs(t, tc.name, c.DecodeGo(t.Context(), writeSource(t, t.TempDir(), "a", tc.data)), tc.want)
	}
	if err := c.DecodeGo(t.Context(), filepath.Join(t.TempDir(), "gone")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

// TestRealDecoders: the shipped tools accept good pictures and object to
// the same ones with 4 KB overwritten.
func TestRealDecoders(t *testing.T) {
	needTool(t, "ffmpeg")
	needTool(t, "exiftool")
	needTool(t, "heif-thumbnailer")
	c := newCache(t, Config{})
	dir := t.TempDir()
	jpg := noiseJPEG(t)
	wantIs(t, "good JPEG", c.DecodeStrict(t.Context(), writeSource(t, dir, "good 100%d.jpg", jpg)), nil)
	wantIs(t, "overwritten JPEG", c.DecodeStrict(t.Context(), writeSource(t, dir, "bad.jpg", overwritten(jpg))), ErrUndecodable)
	// Within the limit, though not once ffmpeg has rounded the sides up.
	var large bytes.Buffer
	if err := jpeg.Encode(&large, image.NewGray(image.Rect(0, 0, 12000, 10000)), nil); err != nil {
		t.Fatal(err)
	}
	wantIs(t, "120 megapixels", c.DecodeStrict(t.Context(), writeSource(t, dir, "large.jpg", large.Bytes())), nil)
	var g bytes.Buffer
	if err := gif.Encode(&g, noise(200, 200), nil); err != nil {
		t.Fatal(err)
	}
	wantIs(t, "good GIF", c.DecodeStrict(t.Context(), writeSource(t, dir, "good.gif", g.Bytes())), nil)

	raw := filepath.Join(dir, "good.arw")
	writeARW(t, raw, jpg, 1)
	wantIs(t, "good preview", c.DecodePreviews(t.Context(), raw), nil)
	raw = filepath.Join(dir, "bad.arw")
	writeARW(t, raw, overwritten(jpg), 1)
	wantIs(t, "overwritten preview", c.DecodePreviews(t.Context(), raw), ErrUndecodable)

	raw = filepath.Join(dir, "short.arw")
	writeARW(t, raw, []byte{0xFF, 0xD8, 0xFF}, 1)
	wantIs(t, "preview of 3 bytes", c.DecodePreviews(t.Context(), raw), ErrUndecodable)

	heic, err := os.ReadFile(filepath.Join("..", "..", "testdata", filepath.FromSlash(mt.IPhoneHEIC)))
	if err != nil {
		t.Fatal(err)
	}
	wantIs(t, "good HEIC", c.DecodeHEIF(t.Context(), writeSource(t, dir, "good.heic", heic)), nil)
	wantIs(t, "HEIC cut short", c.DecodeHEIF(t.Context(), writeSource(t, dir, "bad.heic", heic[:len(heic)/2])), ErrUndecodable)
	if left, err := os.ReadDir(c.cfg.Dir); err != nil || slices.ContainsFunc(left, func(e os.DirEntry) bool { return strings.HasSuffix(e.Name(), ".tmp") }) {
		t.Errorf("left behind %v, %v", left, err)
	}
}
