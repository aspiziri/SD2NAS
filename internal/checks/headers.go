package checks

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// headerReader is the version of what the header pass learns; asset_meta
// rows from an older reader are read again. 2: also the EXIF or video
// header (readMeta). 3: zeros right after a JPEG's end marker are padding,
// not a file cut short. 4: a BigTIFF isn't a broken file. 5: also a photo's
// GPS time and time zone. 6: a raw MPEG-4 .m4v isn't a broken file.
const headerReader = 6

// tailSize is how much of a file's end is read: the JPEG end marker, PNG's
// IEND, a zero-filled tail.
const tailSize = 64 << 10

// header is what readHeader learned about one file.
type header struct {
	Problem  string // catalog.Problem*
	Detail   string // a sentence for the owner; without a Problem only notRead
	Expected int64  // truncated: the size the layout asks for; 0 = unknown
	Ended    bool   // JPEG: the end marker was found (zeros right after it are padding)
	Failed   error  // why it couldn't be opened or read, which says nothing about its contents
}

// errGone: the file wasn't there to read (the indexer's business, not a broken file).
var errGone = errors.New("checks: the file is gone")

// readHeader reads the start, the layout and the end of the file at p and
// says whether it looks broken: empty, cut short, or not readable as the
// format its extension names. It reads a few KB per file, plus the whole
// entropy-coded data of a JPEG whose last 64 KB hold no end marker.
func readHeader(p string) (header, error) {
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return header{}, errGone
	}
	if err != nil {
		return failed("It can't be opened: %v", err), nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return failed("It can't be read: %v", err), nil
	}
	size := fi.Size()
	if size == 0 {
		return header{Problem: catalog.ProblemEmpty, Detail: "The file is empty (0 bytes)."}, nil
	}
	h, err := readFormat(f, size, strings.ToLower(strings.TrimPrefix(filepath.Ext(p), ".")))
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return header{Problem: catalog.ProblemTruncated, Detail: "The file ends inside its own header."}, nil
		}
		return failed("It can't be read: %v", err), nil
	}
	if h.Problem != "" {
		return h, nil
	}
	if size > 2*tailSize {
		tail := make([]byte, tailSize)
		if _, err := f.ReadAt(tail, size-tailSize); err != nil {
			return failed("It can't be read: %v", err), nil
		}
		if allZero(tail) {
			padded := false
			if h.Ended {
				if padded, err = zerosAfterEOI(f, size-tailSize); err != nil {
					return failed("It can't be read: %v", err), nil
				}
			}
			if !padded {
				return header{Problem: catalog.ProblemTruncated, Detail: "The last 64 KB are all zeros: the copy probably stopped part way."}, nil
			}
		}
	}
	return h, nil
}

// zerosAfterEOI reports whether the zeros that fill the file from end on
// start right after a JPEG end marker: padding after a whole picture. Data
// between the marker and the zeros (a motion photo's video, a trailer)
// means a copy that stopped part way.
func zerosAfterEOI(r io.ReaderAt, end int64) (bool, error) {
	buf := make([]byte, tailSize+1)
	for end > 1 {
		start := max(0, end-tailSize-1) // one byte more: the FF before a D9 at the chunk's start
		b := buf[:end-start]
		if _, err := r.ReadAt(b, start); err != nil {
			return false, err
		}
		for i := len(b) - 1; i >= 1; i-- {
			if b[i] != 0 {
				return b[i] == 0xD9 && b[i-1] == 0xFF, nil
			}
		}
		end = start + 1 // b[0] is read again, as the last byte of the next chunk
	}
	return false, nil
}

func unreadable(format string, args ...any) header {
	return header{Problem: catalog.ProblemUnreadable, Detail: fmt.Sprintf(format, args...)}
}

// failed is unreadable for an error, not for what the file holds.
func failed(format string, err error) header {
	h := unreadable(format, err)
	h.Failed = err
	return h
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// readFormat dispatches on the extension. An error is a read failure.
func readFormat(r io.ReaderAt, size int64, ext string) (header, error) {
	switch ext {
	case "jpg", "jpeg":
		return readJPEG(r, size)
	case "heic", "heif", "hif":
		return readBMFF(r, size, "meta", "image")
	case "m4v":
		if raw, err := rawMPEG4(r, size); err != nil || raw {
			return header{}, err
		}
		return readBMFF(r, size, "moov", "video")
	case "mp4", "mov", "cr3":
		return readBMFF(r, size, "moov", "video")
	case "png":
		return readPNG(r, size)
	case "gif":
		return readGIF(r, size)
	case "tif", "tiff", "arw", "cr2", "nef", "dng":
		return readTIFF(r, size)
	case "avi":
		return readAVI(r, size)
	}
	return header{}, nil
}

func readAt(r io.ReaderAt, off int64, n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := r.ReadAt(b, off); err != nil {
		return nil, err
	}
	return b, nil
}

// readJPEG walks the segments up to the first scan, then looks for the end
// marker: in the last 64 KB, else (a file with data after its image, such
// as a motion photo, or zero padding) anywhere after the scan.
func readJPEG(r io.ReaderAt, size int64) (header, error) {
	scan, h, err := jpegScan(r, size)
	if err != nil || h.Problem != "" {
		return h, err
	}
	from := max(scan, size-tailSize)
	ok, err := findEOI(r, from, size)
	if err != nil || ok {
		return header{Ended: ok}, err
	}
	if from > scan {
		if ok, err = findEOI(r, scan, from+1); err != nil || ok {
			return header{Ended: ok}, err
		}
	}
	return header{Problem: catalog.ProblemTruncated, Detail: "The picture is cut off: the JPEG has no end marker."}, nil
}

// jpegScan walks a JPEG's segments and returns where the data of its first
// scan starts, or a header that says why it has none.
func jpegScan(r io.ReaderAt, size int64) (int64, header, error) {
	if size < 4 {
		return 0, header{Problem: catalog.ProblemTruncated, Detail: "The file is too short to be a JPEG."}, nil
	}
	b, err := readAt(r, 0, 2)
	if err != nil {
		return 0, header{}, err
	}
	if b[0] != 0xFF || b[1] != 0xD8 {
		return 0, unreadable("It isn't a JPEG: it has no start marker."), nil
	}
	off := int64(2)
	scan := int64(-1)
	for i := 0; i < 1000 && scan < 0; i++ {
		m, err := readAt(r, off, 2)
		if err != nil {
			return 0, header{}, err
		}
		if m[0] != 0xFF {
			return 0, unreadable("Its JPEG header is damaged."), nil
		}
		if m[1] == 0xFF { // fill byte
			off++
			continue
		}
		marker := m[1]
		off += 2
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue // no length
		}
		if marker == 0xD9 {
			return 0, unreadable("It has no image data: the JPEG ends before its first scan."), nil
		}
		l, err := readAt(r, off, 2)
		if err != nil {
			return 0, header{}, err
		}
		n := int64(binary.BigEndian.Uint16(l))
		if n < 2 {
			return 0, unreadable("Its JPEG header is damaged."), nil
		}
		if off+n > size {
			return 0, header{Problem: catalog.ProblemTruncated, Detail: "The file ends inside its JPEG header.", Expected: off + n}, nil
		}
		off += n
		if marker == 0xDA {
			scan = off
		}
	}
	if scan < 0 {
		return 0, unreadable("Its JPEG header is damaged."), nil
	}
	return scan, header{}, nil
}

// findEOI reports whether FF D9 occurs in [from, to). Inside entropy-coded
// data FF is always followed by 00 or a restart marker, so FF D9 after the
// scan is the end of the image.
func findEOI(r io.ReaderAt, from, to int64) (bool, error) {
	const chunk = 1 << 20
	buf := make([]byte, chunk+1)
	for off := from; off < to; off += chunk {
		n := min(int64(chunk+1), to-off)
		b := buf[:n]
		if _, err := r.ReadAt(b, off); err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		if bytes.Contains(b, []byte{0xFF, 0xD9}) {
			return true, nil
		}
	}
	return false, nil
}

// readBMFF walks the top-level boxes of an ISO media file (HEIF, MP4, MOV,
// CR3): a box running past the end is a file cut short; need is the box
// the format can't do without (meta for HEIF, moov for video).
func readBMFF(r io.ReaderAt, size int64, need, what string) (header, error) {
	off := int64(0)
	seen := map[string]bool{}
	for i := 0; off < size && i < 10000; i++ {
		if size-off < 8 {
			return header{Problem: catalog.ProblemTruncated, Detail: "The file ends inside a box header."}, nil
		}
		b, err := readAt(r, off, 8)
		if err != nil {
			return header{}, err
		}
		n := int64(binary.BigEndian.Uint32(b[:4]))
		typ := string(b[4:8])
		if !printable(typ) {
			if i == 0 {
				return unreadable("It isn't an ISO media file (%s): it has no box header.", what), nil
			}
			return unreadable("Its box layout is damaged at byte %d.", off), nil
		}
		if i == 0 && typ != "ftyp" && (need == "meta" || !firstBoxes[typ]) {
			return unreadable("It isn't an ISO media file (%s): it doesn't start with ftyp.", what), nil
		}
		hdr := int64(8)
		switch n {
		case 0: // to the end of the file
			n = size - off
		case 1:
			l, err := readAt(r, off+8, 8)
			if err != nil {
				return header{}, err
			}
			n = int64(binary.BigEndian.Uint64(l))
			hdr = 16
		}
		if n < hdr {
			return unreadable("Its box layout is damaged at byte %d.", off), nil
		}
		seen[typ] = true
		if off+n > size {
			if !seen[need] && typ != need {
				return header{Problem: catalog.ProblemTruncated, Detail: fmt.Sprintf("The file is cut short, and its %s header (%s) is missing.", what, need), Expected: off + n}, nil
			}
			return header{Problem: catalog.ProblemTruncated, Detail: fmt.Sprintf("The file is cut short: its %s box runs past the end.", typ), Expected: off + n}, nil
		}
		off += n
	}
	if !seen[need] {
		if need == "moov" {
			return unreadable("No video header (moov) found: the recording probably never finished."), nil
		}
		return unreadable("No image header (%s) found.", need), nil
	}
	return header{}, nil
}

// rawMPEG4 reports whether r is an MPEG-4 video stream without the MP4 file
// around it, which .m4v is also used for: it starts with a start code
// (00 00 01 and a type), and one near the start opens the description of the
// video (type 20 to 2F). The stream says neither its length nor its date, so
// one that was cut short isn't noticed.
func rawMPEG4(r io.ReaderAt, size int64) (bool, error) {
	b, err := readAt(r, 0, int(min(size, 4<<10)))
	if err != nil {
		return false, err
	}
	code := []byte{0, 0, 1}
	if !bytes.HasPrefix(b, code) || len(b) >= 8 && firstBoxes[string(b[4:8])] { // or a box of 256 to 511 bytes
		return false, nil
	}
	for {
		i := bytes.Index(b, code)
		if i < 0 || i+3 >= len(b) {
			return false, nil
		}
		if b[i+3]&0xF0 == 0x20 {
			return true, nil
		}
		b = b[i+3:]
	}
}

// firstBoxes are the boxes an old QuickTime file may start with instead of ftyp.
var firstBoxes = map[string]bool{"ftyp": true, "moov": true, "mdat": true, "wide": true, "free": true, "skip": true, "pnot": true, "uuid": true}

func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7E {
			if s[i] != 0xA9 { // QuickTime's © atoms
				return false
			}
		}
	}
	return true
}

var pngSig = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}

func readPNG(r io.ReaderAt, size int64) (header, error) {
	if size < int64(len(pngSig))+12 {
		return header{Problem: catalog.ProblemTruncated, Detail: "The file is too short to be a PNG."}, nil
	}
	b, err := readAt(r, 0, len(pngSig))
	if err != nil {
		return header{}, err
	}
	if !bytes.Equal(b, pngSig) {
		return unreadable("It isn't a PNG: it has no PNG signature."), nil
	}
	t, err := readAt(r, size-12, 12)
	if err != nil {
		return header{}, err
	}
	if string(t[4:8]) != "IEND" {
		return header{Problem: catalog.ProblemTruncated, Detail: "The picture is cut off: the PNG has no end chunk."}, nil
	}
	return header{}, nil
}

func readGIF(r io.ReaderAt, size int64) (header, error) {
	if size < 14 {
		return header{Problem: catalog.ProblemTruncated, Detail: "The file is too short to be a GIF."}, nil
	}
	b, err := readAt(r, 0, 6)
	if err != nil {
		return header{}, err
	}
	if string(b) != "GIF87a" && string(b) != "GIF89a" {
		return unreadable("It isn't a GIF: it has no GIF signature."), nil
	}
	t, err := readAt(r, size-1, 1)
	if err != nil {
		return header{}, err
	}
	if t[0] != 0x3B {
		return header{Problem: catalog.ProblemTruncated, Detail: "The picture is cut off: the GIF has no end marker."}, nil
	}
	return header{}, nil
}

func readAVI(r io.ReaderAt, size int64) (header, error) {
	if size < 12 {
		return header{Problem: catalog.ProblemTruncated, Detail: "The file is too short to be an AVI."}, nil
	}
	b, err := readAt(r, 0, 12)
	if err != nil {
		return header{}, err
	}
	if string(b[:4]) != "RIFF" || string(b[8:12]) != "AVI " {
		return unreadable("It isn't an AVI: it has no RIFF header."), nil
	}
	want := int64(binary.LittleEndian.Uint32(b[4:8])) + 8
	if want > size {
		return header{Problem: catalog.ProblemTruncated, Detail: "The video is cut short.", Expected: want}, nil
	}
	return header{}, nil
}

// TIFF tags that point at image data, as offset/length pairs.
var tiffData = [][2]uint16{{0x111, 0x117}, {0x144, 0x145}, {0x201, 0x202}}

const (
	tagCompression = 0x103
	tagSamples     = 0x115 // per pixel
	tagPlanar      = 0x11C // 1: pixel by pixel, 2: plane by plane
	tagSubIFDs     = 0x14A
	maxIFDs        = 16
	maxIFDCount    = 4096
)

// readTIFF reads a TIFF-based file (TIFF and the TIFF-shaped RAWs: ARW,
// CR2, NEF, DNG): the header, then IFD0, its SubIFDs and the next IFDs,
// and checks that every strip, tile and embedded preview they point at
// lies inside the file.
func readTIFF(r io.ReaderAt, size int64) (header, error) {
	_, h, err := walkTIFF(r, size)
	return h, err
}

// walkTIFF is readTIFF, with what the walk met.
func walkTIFF(r io.ReaderAt, size int64) (*tiffWalk, header, error) {
	if size < 8 {
		return nil, header{Problem: catalog.ProblemTruncated, Detail: "The file is too short to be a TIFF or RAW."}, nil
	}
	b, err := readAt(r, 0, 8)
	if err != nil {
		return nil, header{}, err
	}
	var bo binary.ByteOrder
	switch {
	case string(b[:4]) == "II*\x00":
		bo = binary.LittleEndian
	case string(b[:4]) == "MM\x00*":
		bo = binary.BigEndian
	case bytes.HasPrefix(b, bigTIFFLittle):
		return bigTIFF(r, size, binary.LittleEndian)
	case bytes.HasPrefix(b, bigTIFFBig):
		return bigTIFF(r, size, binary.BigEndian)
	default:
		return nil, unreadable("It isn't a TIFF or RAW file: it has no TIFF header."), nil
	}
	t := &tiffWalk{r: r, size: size, bo: bo, seen: map[int64]bool{}}
	t.queue = append(t.queue, int64(bo.Uint32(b[4:8])))
	for len(t.queue) > 0 && len(t.seen) < maxIFDs {
		off := t.queue[0]
		t.queue = t.queue[1:]
		if off == 0 || t.seen[off] {
			continue
		}
		t.seen[off] = true
		if h, err := t.ifd(off); err != nil || h.Problem != "" {
			return t, h, err
		}
	}
	if t.end > size {
		return t, header{Problem: catalog.ProblemTruncated, Detail: "The image data runs past the end of the file.", Expected: t.end}, nil
	}
	return t, header{}, nil
}

// How a BigTIFF starts, the TIFF for files over 4 GB: version 43, offsets
// of 8 bytes.
var bigTIFFLittle, bigTIFFBig = []byte("II+\x00\x08\x00\x00\x00"), []byte("MM\x00+\x00\x08\x00\x00")

// notRead is the detail of a file that isn't broken, but whose date and
// camera SD2NAS can't read: not finding a date there doesn't mean it has none.
const notRead = "SD2NAS can't read a BigTIFF's date."

// bigTIFF is walkTIFF for a BigTIFF. SD2NAS doesn't know its directories,
// so it only looks whether the first one is there.
func bigTIFF(r io.ReaderAt, size int64, bo binary.ByteOrder) (*tiffWalk, header, error) {
	b, err := readAt(r, 8, 8)
	if err != nil {
		return nil, header{}, err
	}
	if off := bo.Uint64(b); off > uint64(size)-8 {
		return nil, header{Problem: catalog.ProblemTruncated, Detail: "The file ends before its image directory."}, nil
	}
	return &tiffWalk{r: r, size: size, bo: bo}, header{Detail: notRead}, nil
}

type tiffWalk struct {
	r     io.ReaderAt
	size  int64
	bo    binary.ByteOrder
	queue []int64
	seen  map[int64]bool
	end   int64 // the furthest byte any image data needs
	data  []tiffPart
	// planar: the first picture's colour planes are stored one after the
	// other ("per channel"), not pixel by pixel.
	planar bool
}

// tiffPart is one strip, tile or embedded preview.
type tiffPart struct {
	span
	compression int64 // the directory's Compression tag; 0 = none given
}

var tiffTypeSize = map[uint16]int64{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8, 13: 4}

func (t *tiffWalk) ifd(off int64) (header, error) {
	if off < 8 || off+2 > t.size {
		return header{Problem: catalog.ProblemTruncated, Detail: "The file ends before its image directory.", Expected: off + 2}, nil
	}
	c, err := readAt(t.r, off, 2)
	if err != nil {
		return header{}, err
	}
	n := int64(t.bo.Uint16(c))
	if n > maxIFDCount {
		return unreadable("Its image directory is damaged."), nil
	}
	end := off + 2 + 12*n + 4
	if end > t.size {
		return header{Problem: catalog.ProblemTruncated, Detail: "The file ends inside its image directory.", Expected: end}, nil
	}
	raw, err := readAt(t.r, off+2, int(12*n+4))
	if err != nil {
		return header{}, err
	}
	vals := map[uint16][]int64{}
	for i := int64(0); i < n; i++ {
		e := raw[12*i : 12*i+12]
		tag, typ, count := t.bo.Uint16(e[0:2]), t.bo.Uint16(e[2:4]), int64(t.bo.Uint32(e[4:8]))
		if tag != tagSubIFDs && tag != tagCompression && tag != tagSamples && tag != tagPlanar && !isDataTag(tag) {
			continue
		}
		if (typ != 3 && typ != 4 && typ != 13) || count == 0 || count > maxIFDCount {
			continue
		}
		vs, err := t.values(e[8:12], typ, count)
		if err != nil {
			return header{}, err
		}
		if vs == nil {
			return header{Problem: catalog.ProblemTruncated, Detail: "The file ends inside its image directory."}, nil
		}
		vals[tag] = vs
	}
	one := func(tag uint16) int64 {
		if v := vals[tag]; len(v) > 0 {
			return v[0]
		}
		return 0
	}
	compression := one(tagCompression)
	if len(t.seen) == 1 {
		t.planar = one(tagPlanar) == 2 && one(tagSamples) > 1
	}
	for _, p := range tiffData {
		offs, lens := vals[p[0]], vals[p[1]]
		for i := 0; i < len(offs) && i < len(lens); i++ {
			t.end = max(t.end, offs[i]+lens[i])
			t.data = append(t.data, tiffPart{span{offs[i], offs[i] + lens[i]}, compression})
		}
	}
	t.queue = append(t.queue, vals[tagSubIFDs]...)
	t.queue = append(t.queue, int64(t.bo.Uint32(raw[12*n:])))
	return header{}, nil
}

func isDataTag(tag uint16) bool {
	for _, p := range tiffData {
		if tag == p[0] || tag == p[1] {
			return true
		}
	}
	return false
}

// values reads an entry's SHORT or LONG values: inline when they fit in 4
// bytes, else at the offset given. nil: they lie past the end.
func (t *tiffWalk) values(inline []byte, typ uint16, count int64) ([]int64, error) {
	sz := tiffTypeSize[typ]
	b := inline
	if sz*count > 4 {
		off := int64(t.bo.Uint32(inline))
		if off+sz*count > t.size {
			return nil, nil
		}
		var err error
		if b, err = readAt(t.r, off, int(sz*count)); err != nil {
			return nil, err
		}
	}
	out := make([]int64, count)
	for i := range count {
		if sz == 2 {
			out[i] = int64(t.bo.Uint16(b[2*i:]))
		} else {
			out[i] = int64(t.bo.Uint32(b[4*i:]))
		}
	}
	return out, nil
}
