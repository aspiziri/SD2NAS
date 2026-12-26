package checks

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"hash/crc32"
	"io"
	"slices"

	"github.com/aspiziri/SD2NAS/internal/media"
)

// Damage that shows in a photo's data without decoding it: blank gaps, a
// PNG's checksums, zeros that HEVC never writes.

// span is the bytes [from, to) of a file.
type span struct{ from, to int64 }

// A gap is a run of zeros as a disk or a copy leaves one: whole sectors, at
// least gapMin bytes. Compressed picture data never looks like that, but may
// have a zero or two right beside the gap (gapSlack).
const (
	sector   = 512
	gapMin   = 4 << 10
	gapSlack = 2
	// padMin is what a run of zeros at the end of a RAW strip or preview
	// must exceed to count: cameras fill the last block up.
	padMin = 64 << 10
)

// readStep is how much of a file is read at a time.
const readStep = 1 << 20

// hasGap reports whether the file has a gap inside one of the pieces of
// picture data. ends: the pieces end where the picture does, so zeros up to
// their end count too, however few.
func hasGap(r io.ReaderAt, size int64, data []span, ends bool) (bool, error) {
	if len(data) == 0 {
		return false, nil
	}
	data = disjoint(data)
	found := false
	judge := func(run span) { // the runs come in order

		from, to := (run.from+sector-1)/sector*sector, run.to/sector*sector
		if to-from < gapMin || from-run.from > gapSlack || run.to-to > gapSlack {
			return
		}
		for len(data) > 0 && data[0].to <= from {
			data = data[1:] // before this gap, so before the next ones too
		}
		for _, d := range data {
			if d.from >= to {
				return
			}
			lo, hi := max(from, d.from), min(to, d.to)
			if hi-lo >= sector && (ends || d.to-hi > gapSlack || hi-lo >= padMin) {
				found = true
				return
			}
		}
	}
	buf := make([]byte, readStep)
	start := int64(-1) // of the run being read
	for off := int64(0); off < size && !found; {
		b := buf[:min(readStep, size-off)]
		if _, err := r.ReadAt(b, off); err != nil {
			return false, err
		}
		for i := 0; i < len(b); {
			if start < 0 {
				z := bytes.IndexByte(b[i:], 0)
				if z < 0 {
					break
				}
				i += z
				start = off + int64(i)
			}
			for i < len(b) && b[i] == 0 {
				i++
			}
			if i < len(b) {
				if at := off + int64(i); at-start >= gapMin {
					judge(span{start, at})
				}
				start = -1
			}
		}
		off += int64(len(b))
	}
	if start >= 0 {
		judge(span{start, size})
	}
	return found, nil
}

// disjoint returns data in order, with pieces that overlap made one: a file
// can name the same bytes many times over. Pieces that only touch stay
// apart, since each may end in padding.
func disjoint(data []span) []span {
	data = slices.SortedFunc(slices.Values(data), func(a, b span) int { return cmp.Compare(a.from, b.from) })
	n := 0
	for _, d := range data {
		switch {
		case d.to <= d.from:
		case n > 0 && d.from < data[n-1].to:
			data[n-1].to = max(data[n-1].to, d.to)
		default:
			data[n] = d
			n++
		}
	}
	return data[:n]
}

// picture formats, by what a file starts with.
type picFormat int

const (
	picOther picFormat = iota
	picJPEG
	picPNG
	picGIF
	picTIFF // also the TIFF-shaped RAWs
	picBMFF // HEIC, CR3
)

func formatOf(r io.ReaderAt, size int64) (picFormat, error) {
	if size < 12 {
		return picOther, nil
	}
	b, err := readAt(r, 0, 12)
	if err != nil {
		return picOther, err
	}
	switch {
	case b[0] == 0xFF && b[1] == 0xD8:
		return picJPEG, nil
	case bytes.HasPrefix(b, pngSig):
		return picPNG, nil
	case string(b[:4]) == "GIF8":
		return picGIF, nil
	case string(b[:4]) == "II*\x00", string(b[:4]) == "MM\x00*":
		return picTIFF, nil
	case string(b[4:8]) == "ftyp":
		return picBMFF, nil
	}
	return picOther, nil
}

// jpegGap looks for a gap between the start of a JPEG's first scan and its
// end marker.
func jpegGap(r io.ReaderAt, size int64) (bool, error) {
	scan, h, err := jpegScan(r, size)
	if err != nil || h.Problem != "" {
		return false, err
	}
	end := size
	buf := make([]byte, readStep+1)
	for off := scan; off < size; off += readStep {
		b := buf[:min(readStep+1, size-off)]
		if _, err := r.ReadAt(b, off); err != nil {
			return false, err
		}
		if i := bytes.Index(b, []byte{0xFF, 0xD9}); i >= 0 {
			end = off + int64(i)
			break
		}
	}
	return hasGap(r, size, []span{{scan, end}}, true)
}

// rawGap looks for a gap in the pictures inside a RAW file. ok is false when
// it found no picture data to look at.
func rawGap(r io.ReaderAt, size int64, format picFormat) (gap, ok bool, err error) {
	var data []span
	switch format {
	case picTIFF:
		t, h, err := walkTIFF(r, size)
		if err != nil || h.Problem != "" {
			return false, false, err
		}
		for _, p := range t.data {
			data = append(data, p.span)
		}
	case picBMFF:
		parts, err := media.CR3Picture(r, size)
		if err != nil {
			return false, false, nil // laid out in a way SD2NAS doesn't know
		}
		for _, p := range parts {
			data = append(data, span{p.Off, p.Off + p.Len})
		}
	}
	gap, err = hasGap(r, size, data, false)
	return gap, len(data) > 0, err
}

// tiffGap looks for a gap in the compressed picture data of a TIFF photo.
// Uncompressed data may well be zeros: that is black. odd says that it is in
// a form the decoders may object to though it is good: fax-compressed (black
// and white scans), or with its colour planes apart, which Go's decoder reads
// as if they weren't.
func tiffGap(r io.ReaderAt, size int64) (gap, odd bool, err error) {
	t, h, err := walkTIFF(r, size)
	if err != nil || h.Problem != "" {
		return false, false, err
	}
	odd = t.planar
	var data []span
	for _, p := range t.data {
		if p.compression > 1 {
			data = append(data, p.span)
		}
		odd = odd || p.compression >= 2 && p.compression <= 4
	}
	gap, err = hasGap(r, size, data, false)
	return gap, odd, err
}

// heicBad looks for what can't be in an HEIC file's HEVC data: a gap, or
// three zero bytes in a row inside a NAL unit (an encoder puts a 3 after two
// zeros).
func heicBad(r io.ReaderAt, size int64) (bool, error) {
	items, nalLen, err := media.HEIFPicture(r, size)
	if err != nil {
		return false, nil // the decoder judges a file laid out in a way SD2NAS doesn't know
	}
	var data []span
	for _, item := range items {
		for _, e := range item {
			data = append(data, span{e.Off, e.Off + e.Len})
		}
	}
	if gap, err := hasGap(r, size, data, false); gap || err != nil {
		return gap, err
	}
	if nalLen == 0 {
		return false, nil
	}
	left := size // a file can name the same bytes many times over
	for _, item := range items {
		var n int64
		for _, e := range item {
			n += e.Len
			if left -= e.Len; left < 0 {
				return false, nil
			}
		}
		b := make([]byte, 0, n)
		for _, e := range item {
			b = b[:int64(len(b))+e.Len]
			if _, err := r.ReadAt(b[int64(len(b))-e.Len:], e.Off); err != nil {
				return false, err
			}
		}
		for len(b) > nalLen {
			var l uint64
			for _, x := range b[:nalLen] {
				l = l<<8 | uint64(x)
			}
			b = b[nalLen:]
			if l > uint64(len(b)) {
				return true, nil // the units don't add up
			}
			if bytes.Contains(b[:l], []byte{0, 0, 0}) {
				return true, nil
			}
			b = b[l:]
		}
	}
	return false, nil
}

// pngBadCRC reports whether a chunk of a PNG that the picture needs (its
// type starts with a capital) doesn't match its checksum.
func pngBadCRC(r io.ReaderAt, size int64) (bool, error) {
	buf := make([]byte, 64<<10)
	for off := int64(len(pngSig)); size-off >= 12; {
		h, err := readAt(r, off, 8)
		if err != nil {
			return false, err
		}
		n := int64(binary.BigEndian.Uint32(h))
		if n > size-off-12 {
			return false, nil // the chunks don't add up: the decoder says so too
		}
		if h[4] >= 'A' && h[4] <= 'Z' {
			sum := crc32.NewIEEE()
			sum.Write(h[4:])
			if _, err := io.CopyBuffer(sum, onlyReader{io.NewSectionReader(r, off+8, n)}, buf); err != nil {
				return false, err
			}
			want, err := readAt(r, off+8+n, 4)
			if err != nil {
				return false, err
			}
			if sum.Sum32() != binary.BigEndian.Uint32(want) {
				return true, nil
			}
		}
		if string(h[4:]) == "IEND" {
			return false, nil
		}
		off += 12 + n
	}
	return false, nil
}

// onlyReader hides WriteTo, so that io.CopyBuffer uses its buffer.
type onlyReader struct{ io.Reader }
