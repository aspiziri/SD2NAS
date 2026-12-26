package checks

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/jpeg"
	gopng "image/png"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/media"
)

// data is n bytes without a zero among them.
func data(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	for i := range b {
		b[i] |= 1
	}
	return b
}

// blank is b with n bytes from at on zeroed.
func blank(b []byte, at, n int) []byte {
	b = bytes.Clone(b)
	clear(b[at : at+n])
	return b
}

func TestHasGap(t *testing.T) {
	const k = 1 << 10
	b := data(3 << 20)
	all := []span{{0, int64(len(b))}}
	for _, tc := range []struct {
		name string
		b    []byte
		in   []span
		ends bool
		want bool
	}{
		{"no zeros", b, all, true, false},
		{"4 KB", blank(b, 8*k, 4*k), all, true, true},
		{"4 KB, not on a 4 KB boundary but on a sector's", blank(b, 8*k+512, 4*k), all, true, true},
		{"3.5 KB", blank(b, 8*k, 3584), all, true, false},
		{"8 KB off the sectors", blank(b, 8*k+100, 8*k), all, true, false},
		{"8 KB that ends off a sector", blank(b, 8*k, 8*k+100), all, true, false},
		{"a zero right before and after", blank(b, 8*k-1, 4*k+2), all, true, true},
		{"across two reads", blank(b, readStep-2*k, 4*k), all, true, true},
		{"whole reads", blank(b, readStep/2, 2*readStep), all, true, true},
		{"up to the end of the file", blank(b, len(b)-8*k, 8*k), all, true, true},
		{"outside the picture", blank(b, 64*k, 8*k), []span{{0, 64 * k}, {72 * k, 100 * k}}, true, false},
		{"over the picture's start", blank(b, 64*k, 8*k), []span{{70 * k, 100 * k}}, true, true},
		{"padding at a strip's end", blank(b, 64*k, 8*k), []span{{0, 72 * k}}, false, false},
		{"a strip's end that is too long for padding", blank(b, 64*k, 128*k), []span{{0, 192 * k}}, false, true},
		{"inside a strip", blank(b, 64*k, 8*k), []span{{0, 73 * k}}, false, true},
		{"no picture data known", blank(b, 64*k, 8*k), nil, false, false},
	} {
		got, err := hasGap(bytes.NewReader(tc.b), int64(len(tc.b)), tc.in, tc.ends)
		if err != nil || got != tc.want {
			t.Errorf("%s: %v, %v; want %v", tc.name, got, err, tc.want)
		}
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

func noisePNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := gopng.Encode(&b, noise(100, 100)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestJPEGGap(t *testing.T) {
	jpg := noiseJPEG(t)
	// A thumbnail or a maker note in the header may hold zeros, and so may
	// what a phone appends to the picture (a video).
	app := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x80, 0x00}, make([]byte, 0x7FFE)...)
	whole := append(append(app, jpg[2:]...), make([]byte, 32<<10)...)
	for _, tc := range []struct {
		name string
		b    []byte
		want bool
	}{
		{"good", jpg, false},
		{"4 KB zeroed", blank(jpg, len(jpg)/2&^4095, 4<<10), true},
		{"zeros before and after the picture", append(whole, data(100)...), false},
	} {
		if got, err := jpegGap(bytes.NewReader(tc.b), int64(len(tc.b))); err != nil || got != tc.want {
			t.Errorf("%s: %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
}

// tiffOf is tiffWithStrip with the strip's data, and a Compression tag.
func tiffOf(strip []byte, compression uint16) []byte {
	const off = 512
	b := tiffWithStrip(off, uint32(len(strip)), off+len(strip))
	binary.LittleEndian.PutUint16(b[8:], 3)
	e := b[34:]
	binary.LittleEndian.PutUint16(e[0:], 0x103)
	binary.LittleEndian.PutUint16(e[2:], 3)
	binary.LittleEndian.PutUint32(e[4:], 1)
	binary.LittleEndian.PutUint16(e[8:], compression)
	copy(b[off:], strip)
	return b
}

// planarTIFF is an 8-bit RGB TIFF, one grey level per plane, with its
// planes one after the other (planar 2), or said to be pixel by pixel (1).
func planarTIFF(planar, samples uint16) []byte {
	const w, h, at = 64, 64, 512
	b := make([]byte, at, at+3*w*h)
	le := binary.LittleEndian
	copy(b, "II*\x00")
	le.PutUint32(b[4:], 8)
	entries := []struct {
		tag, typ uint16
		n, v     uint32
	}{
		{0x100, 3, 1, w}, {0x101, 3, 1, h}, {0x102, 3, 3, 400}, {0x103, 3, 1, 1}, {0x106, 3, 1, 2},
		{0x111, 4, 3, 420}, {0x115, 3, 1, uint32(samples)}, {0x116, 3, 1, h}, {0x117, 4, 3, 440}, {0x11C, 3, 1, uint32(planar)},
	}
	le.PutUint16(b[8:], uint16(len(entries)))
	for i, e := range entries {
		p := b[10+12*i:]
		le.PutUint16(p, e.tag)
		le.PutUint16(p[2:], e.typ)
		le.PutUint32(p[4:], e.n)
		le.PutUint32(p[8:], e.v)
	}
	for i := range 3 {
		le.PutUint16(b[400+2*i:], 8)
		le.PutUint32(b[420+4*i:], uint32(at+i*w*h))
		le.PutUint32(b[440+4*i:], w*h)
		b = append(b, bytes.Repeat([]byte{byte(60 * (i + 1))}, w*h)...)
	}
	return b
}

func TestTIFFGaps(t *testing.T) {
	good, bad := data(32<<10), blank(data(32<<10), 8<<10, 4<<10)
	for _, tc := range []struct {
		name string
		b    []byte
		tiff bool // as a TIFF photo; every RAW counts whatever its compression
		raw  bool
	}{
		{"good", tiffOf(good, 5), false, false},
		{"compressed with a gap", tiffOf(bad, 5), true, true},
		{"uncompressed with a black part", tiffOf(bad, 1), false, true},
	} {
		if got, _, err := tiffGap(bytes.NewReader(tc.b), int64(len(tc.b))); err != nil || got != tc.tiff {
			t.Errorf("%s, a photo: %v, %v; want %v", tc.name, got, err, tc.tiff)
		}
		if got, ok, err := rawGap(bytes.NewReader(tc.b), int64(len(tc.b)), picTIFF); err != nil || !ok || got != tc.raw {
			t.Errorf("%s, a RAW: %v, %v, %v; want %v", tc.name, got, ok, err, tc.raw)
		}
	}
}

// TestTIFFPlanes: only the first picture's layout counts, as only that one
// is decoded.
func TestTIFFPlanes(t *testing.T) {
	const dirEnd = 10 + 12*10 // where the offset of the next directory is
	first, second := planarTIFF(1, 3), planarTIFF(2, 3)
	both := append(bytes.Clone(first), second[8:dirEnd+4]...)
	binary.LittleEndian.PutUint32(both[dirEnd:], uint32(len(first)))
	for name, tc := range map[string]struct {
		b    []byte
		want bool
	}{"pixel by pixel": {first, false}, "plane by plane": {second, true}, "the second picture's planes": {both, false}} {
		if _, odd, err := tiffGap(bytes.NewReader(tc.b), int64(len(tc.b))); err != nil || odd != tc.want {
			t.Errorf("%s: %v, %v; want %v", name, odd, err, tc.want)
		}
	}
}

// TestHEICBad: an iPhone's HEIC, and the same with zeros a video encoder never writes.
func TestHEICBad(t *testing.T) {
	good := testHEIC(t)
	bad := func(b []byte) bool {
		t.Helper()
		got, err := heicBad(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if bad(good) {
		t.Error("a good HEIC is called bad")
	}
	items, _, err := media.HEIFPicture(bytes.NewReader(good), int64(len(good)))
	if err != nil || len(items) == 0 {
		t.Fatalf("%d pictures, %v", len(items), err)
	}
	for i, item := range items {
		for _, x := range item {
			for at := x.Off; at+16 <= x.Off+x.Len; at += 8 {
				if !bad(blank(good, int(at), 16)) {
					t.Errorf("item %d: 16 zeros at %d of %d went unnoticed", i, at-x.Off, x.Len)
				}
			}
		}
	}
	if bad(append(bytes.Clone(good), make([]byte, 8<<10)...)) {
		t.Error("zeros after the picture are called bad")
	}
}

func TestPNGBadCRC(t *testing.T) {
	good := noisePNG(t)
	bad := func(b []byte) bool {
		t.Helper()
		got, err := pngBadCRC(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if bad(good) {
		t.Error("a good PNG is called bad")
	}
	flipped := bytes.Clone(good)
	flipped[len(flipped)/2] ^= 1
	if !bad(flipped) {
		t.Error("a flipped bit in the picture went unnoticed")
	}
	// A note with a wrong checksum doesn't touch the picture.
	note := append([]byte{0, 0, 0, 2}, "tEXthi"...)
	note = binary.BigEndian.AppendUint32(note, crc32.ChecksumIEEE(note[4:])+1)
	ihdr := len(pngSig) + 25
	if bad(append(append(bytes.Clone(good[:ihdr]), note...), good[ihdr:]...)) {
		t.Error("a wrong checksum outside the picture is called damage")
	}
}

// TestHasGapOverlappingPieces: pieces a crafted file names many times over
// are looked at once, and those that only touch keep their padding.
func TestHasGapOverlappingPieces(t *testing.T) {
	const k = 1 << 10
	got := disjoint([]span{{50, 60}, {0, 10}, {5, 20}, {0, 10}, {20, 30}, {52, 55}, {70, 70}})
	if want := []span{{0, 20}, {20, 30}, {50, 60}}; !slices.Equal(got, want) {
		t.Errorf("disjoint: %v, want %v", got, want)
	}
	b := blank(data(256*k), 56*k, 8*k)
	for _, tc := range []struct {
		name string
		in   []span
		want bool
	}{
		{"padding between two strips", []span{{64 * k, 128 * k}, {0, 64 * k}}, false},
		{"inside the second of two that overlap", []span{{40 * k, 128 * k}, {0, 50 * k}}, true},
		{"unsorted, the last one hit", []span{{200 * k, 210 * k}, {0, 10 * k}, {50 * k, 70 * k}}, true},
	} {
		if got, err := hasGap(bytes.NewReader(b), int64(len(b)), tc.in, false); err != nil || got != tc.want {
			t.Errorf("%s: %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}

	// 4,000 gaps and a million pieces none of them is in.
	b = bytes.Repeat(append(make([]byte, 4*k), bytes.Repeat([]byte{1}, 4*k)...), 4000)
	var in []span
	for off := int64(0); off < int64(len(b)); off += 8 * k {
		for i := range int64(250) {
			in = append(in, span{off + 4*k + 2*i, off + 4*k + 2*i + 1})
		}
	}
	start := time.Now()
	if got, err := hasGap(bytes.NewReader(b), int64(len(b)), in, true); got || err != nil {
		t.Errorf("many pieces: %v, %v", got, err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("many pieces took %v", d)
	}
}
