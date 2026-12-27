package checks

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

func testJPEG(t *testing.T) []byte {
	t.Helper()
	b, err := mediatest.JPEG(mediatest.ExifSpec{Make: "Apple", Model: "iPhone 12", DateTimeOriginal: "2017:06:18 10:00:00"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testMP4(t *testing.T) []byte {
	t.Helper()
	b, err := mediatest.MP4(mediatest.VideoSpec{Timescale: 1000, Duration: 2000, Width: 64, Height: 48, MediaTimescale: 30, SampleCount: 60, SampleDelta: 1})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testHEIC(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "heic", "20261204_032517000_iOS.heic"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// box is an ISO media box.
func box(typ string, body []byte) []byte {
	b := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(b, uint32(8+len(body)))
	copy(b[4:], typ)
	return append(b, body...)
}

// tiffWithStrip is a little-endian TIFF whose IFD0 has one strip at off, n bytes long, in a file of size bytes.
func tiffWithStrip(off, n uint32, size int) []byte {
	b := make([]byte, size)
	copy(b, "II*\x00")
	binary.LittleEndian.PutUint32(b[4:], 8)
	binary.LittleEndian.PutUint16(b[8:], 2)
	e := b[10:]
	binary.LittleEndian.PutUint16(e[0:], 0x111) // StripOffsets
	binary.LittleEndian.PutUint16(e[2:], 4)
	binary.LittleEndian.PutUint32(e[4:], 1)
	binary.LittleEndian.PutUint32(e[8:], off)
	binary.LittleEndian.PutUint16(e[12:], 0x117) // StripByteCounts
	binary.LittleEndian.PutUint16(e[14:], 4)
	binary.LittleEndian.PutUint32(e[16:], 1)
	binary.LittleEndian.PutUint32(e[20:], n)
	return b
}

// bigTIFFOf is the start of a BigTIFF whose first directory is at off, in a
// file of size bytes.
func bigTIFFOf(bo binary.ByteOrder, off uint64, size int) []byte {
	b := bytes.Repeat([]byte{7}, size)
	copy(b, "II")
	if bo == binary.BigEndian {
		copy(b, "MM")
	}
	bo.PutUint16(b[2:], 43)
	bo.PutUint16(b[4:], 8)
	bo.PutUint16(b[6:], 0)
	bo.PutUint64(b[8:], off)
	return b
}

// rawM4V is the start of the raw MPEG-4 video that ffmpeg (-f m4v) writes.
func rawM4V() []byte {
	return append([]byte("\x00\x00\x01\xB0\x01\x00\x00\x01\xB5\x89\x13\x00\x00\x01\x00\x00\x00\x01\x20\x00\xC4\x8D\x88\x00\x55\x0A\x04\x1E\x14\x43"+
		"\x00\x00\x01\xB3\x00\x10\x07\x00\x00\x01\xB6\x10\xC1\x63"), bytes.Repeat([]byte{0x33, 0x6F, 0xE3}, 100)...)
}

func png(end string) []byte {
	b := append([]byte{}, pngSig...)
	b = append(b, 0, 0, 0, 13)
	b = append(b, "IHDR"...)
	b = append(b, make([]byte, 17)...)
	b = append(b, 0, 0, 0, 0)
	b = append(b, end...)
	return append(b, 0xAE, 0x42, 0x60, 0x82)
}

func TestReadHeader(t *testing.T) {
	jpg := testJPEG(t)
	mp4 := testMP4(t)
	heic := testHEIC(t)
	noisy := bytes.Repeat([]byte{1, 2, 3, 4}, 64<<10)
	cutZeroed := append(append(append([]byte{}, jpg[:len(jpg)-2]...), noisy...), make([]byte, 80<<10)...)
	cutZeroed = append(cutZeroed, 0xFF, 0xD9)
	copy(cutZeroed[len(cutZeroed)-(70<<10):], make([]byte, 70<<10)) // the end marker is gone under the zeros too
	// A whole JPEG, then zero padding after its end marker.
	padded := append(append([]byte{}, jpg...), make([]byte, 200<<10)...)
	// The same, with the end marker's D9 first in a chunk that zerosAfterEOI
	// reads (its FF is in the next one).
	paddedEdge := append(append([]byte{}, jpg...), make([]byte, 2*tailSize)...)
	motion := append(append(append([]byte{}, jpg...), noisy...), box("ftyp", []byte("mp42"))...)
	// A motion photo whose video was cut and zero-filled: the picture is
	// whole, the file isn't.
	motionCut := append(append(append(append([]byte{}, jpg...), mp4...), noisy...), make([]byte, 200<<10)...)
	tiffEOI := tiffWithStrip(64, 100, 200<<10) // FF D9 then zeros: padding only counts after a JPEG
	tiffEOI[1000], tiffEOI[1001] = 0xFF, 0xD9
	riff := func(declared uint32, size int) []byte {
		b := make([]byte, size)
		copy(b, "RIFF")
		binary.LittleEndian.PutUint32(b[4:], declared)
		copy(b[8:], "AVI ")
		return b
	}
	cases := []struct {
		name, file string
		data       []byte
		want       string
		expected   int64
		detail     string // a part of the detail; "" = not checked
	}{
		{"empty", "a.jpg", nil, catalog.ProblemEmpty, 0, ""},
		{"jpeg", "a.JPG", jpg, "", 0, ""},
		{"jpeg cut", "a.jpg", jpg[:len(jpg)-2], catalog.ProblemTruncated, 0, ""},
		{"jpeg cut in its header", "a.jpg", jpg[:30], catalog.ProblemTruncated, -1, ""},
		{"jpeg without SOI", "a.jpg", append([]byte{0, 0}, jpg...), catalog.ProblemUnreadable, 0, ""},
		{"motion photo", "a.jpg", motion, "", 0, ""},
		{"jpeg cut, zero-filled", "a.jpg", cutZeroed, catalog.ProblemTruncated, 0, "no end marker"},
		{"jpeg padded with zeros", "a.jpg", padded, "", 0, ""},
		{"jpeg padded across a chunk edge", "a.jpg", paddedEdge, "", 0, ""},
		{"motion photo cut, zero-filled", "a.jpg", motionCut, catalog.ProblemTruncated, 0, "The last 64 KB are all zeros"},
		{"mp4", "a.mp4", mp4, "", 0, ""},
		{"mp4 with media", "a.MOV", append(append([]byte{}, mp4...), box("mdat", noisy[:4096])...), "", 0, ""},
		{"mp4 cut in mdat", "a.mp4", append(append([]byte{}, mp4...), box("mdat", noisy[:4096])...)[:len(mp4)+100], catalog.ProblemTruncated, int64(len(mp4) + 8 + 4096), ""},
		{"mp4 ending in zeros", "a.mp4", append(append([]byte{}, mp4...), box("mdat", append(append([]byte{}, noisy[:200<<10]...), make([]byte, 70<<10)...))...), catalog.ProblemTruncated, 0, "The last 64 KB are all zeros"},
		{"m4v", "a.M4V", mp4, "", 0, ""},
		{"m4v cut", "a.m4v", append(append([]byte{}, mp4...), box("mdat", noisy[:4096])...)[:len(mp4)+100], catalog.ProblemTruncated, int64(len(mp4) + 8 + 4096), ""},
		{"raw MPEG-4 m4v", "a.m4v", rawM4V(), "", 0, ""},
		{"raw MPEG-4 m4v without its opening code", "a.M4V", rawM4V()[11:], "", 0, ""},
		{"raw MPEG-4 m4v ending in zeros", "a.m4v", append(append(rawM4V(), noisy...), make([]byte, 70<<10)...), catalog.ProblemTruncated, 0, "The last 64 KB are all zeros"},
		{"raw MPEG-4 cut before the video's description", "a.m4v", rawM4V()[:18], catalog.ProblemUnreadable, 0, ""},
		{"raw MPEG-4 without the video's description", "a.m4v", rawM4V()[30:], catalog.ProblemUnreadable, 0, ""},
		{"m4v whose first box looks like a start code", "a.m4v", append(box("free", append([]byte("\x00\x00\x01\x20"), make([]byte, 0x120-12)...)), box("mdat", noisy[:100])...), catalog.ProblemUnreadable, 0, "No video header"},
		{"m4v that is something else", "a.m4v", []byte("hello world, not a video at all"), catalog.ProblemUnreadable, 0, ""},
		{"m4v of three bytes", "a.m4v", []byte{0, 0, 1}, catalog.ProblemTruncated, 0, ""},
		{"raw MPEG-4 named mp4", "a.mp4", rawM4V(), catalog.ProblemUnreadable, 0, ""},
		{"mov without moov", "a.mov", append(box("ftyp", []byte("qt  ")), box("mdat", noisy[:100])...), catalog.ProblemUnreadable, 0, ""},
		{"mov cut before moov", "a.mov", append(box("ftyp", []byte("qt  ")), box("mdat", noisy[:4096])...)[:300], catalog.ProblemTruncated, 12 + 8 + 4096, ""},
		{"not a video", "a.mp4", []byte("hello world, not a video at all"), catalog.ProblemUnreadable, 0, ""},
		{"heic", "a.HEIC", heic, "", 0, ""},
		{"heic cut", "a.heic", heic[:len(heic)-200], catalog.ProblemTruncated, int64(len(heic)), ""},
		{"heic that is a jpeg", "a.heic", jpg, catalog.ProblemUnreadable, 0, ""},
		{"png", "a.png", png("IEND"), "", 0, ""},
		{"png cut", "a.png", png("IDAT"), catalog.ProblemTruncated, 0, ""},
		{"gif", "a.gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00\x3B"), "", 0, ""},
		{"gif cut", "a.gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00\x00"), catalog.ProblemTruncated, 0, ""},
		{"tiff", "a.ARW", tiffWithStrip(64, 100, 164), "", 0, ""},
		{"tiff cut", "a.nef", tiffWithStrip(64, 1000, 164), catalog.ProblemTruncated, 1064, ""},
		{"tiff photo", "a.TIFF", tiffWithStrip(64, 100, 164), "", 0, ""},
		{"tiff photo cut", "a.tiff", tiffWithStrip(64, 1000, 164), catalog.ProblemTruncated, 1064, ""},
		{"tiff ending in zeros", "a.nef", tiffWithStrip(64, 100, 200<<10), catalog.ProblemTruncated, 0, "The last 64 KB are all zeros"},
		{"tiff with FF D9 before its zeros", "a.nef", tiffEOI, catalog.ProblemTruncated, 0, "The last 64 KB are all zeros"},
		{"BigTIFF", "a.tif", bigTIFFOf(binary.LittleEndian, 16, 200), "", 0, notRead},
		{"BigTIFF, big-endian", "a.tiff", bigTIFFOf(binary.BigEndian, 5<<10, 9<<10), "", 0, notRead},
		{"BigTIFF DNG", "a.dng", bigTIFFOf(binary.LittleEndian, 192, 200), "", 0, notRead},
		{"BigTIFF cut", "a.tif", bigTIFFOf(binary.LittleEndian, 5<<30, 200), catalog.ProblemTruncated, 0, "The file ends before its image directory."},
		{"BigTIFF cut, by a byte", "a.tif", bigTIFFOf(binary.BigEndian, 193, 200), catalog.ProblemTruncated, 0, ""},
		{"BigTIFF cut in its header", "a.tif", bigTIFFOf(binary.LittleEndian, 16, 200)[:12], catalog.ProblemTruncated, 0, "The file ends inside its own header."},
		{"BigTIFF with other offsets", "a.tif", append([]byte("II+\x00\x04\x00\x00\x00"), make([]byte, 100)...), catalog.ProblemUnreadable, 0, ""},
		{"tiff without header", "a.dng", jpg, catalog.ProblemUnreadable, 0, ""},
		{"exif-only arw", "a.arw", mediatest.ARW(mediatest.ExifSpec{Make: "SONY", Model: "ILCE-7M4"}), "", 0, ""},
		{"avi", "a.avi", riff(100, 108), "", 0, ""},
		{"avi cut", "a.avi", riff(1000, 108), catalog.ProblemTruncated, 1008, ""},
		{"unknown format", "a.cr3", heic[:0:0], catalog.ProblemEmpty, 0, ""},
	}
	dir := t.TempDir()
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(dir, string(rune('a'+i))+c.file)
			if err := os.WriteFile(p, c.data, 0o644); err != nil {
				t.Fatal(err)
			}
			h, err := readHeader(p)
			if err != nil {
				t.Fatal(err)
			}
			if h.Problem != c.want || (c.expected >= 0 && h.Expected != c.expected) || (c.expected < 0 && h.Expected <= 0) ||
				!strings.Contains(h.Detail, c.detail) {
				t.Fatalf("readHeader = %+v; want problem %q, expected size %d, detail with %q", h, c.want, c.expected, c.detail)
			}
			if h.Problem != "" && h.Detail == "" {
				t.Fatal("a problem without a detail")
			}
		})
	}
	if _, err := readHeader(filepath.Join(dir, "gone.jpg")); err != errGone {
		t.Fatalf("a missing file: %v, want errGone", err)
	}
}
