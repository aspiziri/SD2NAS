package media

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// ErrNoHEIFExif means an HEIF file has no Exif item, or one this package
// can't locate (stored in another file or inside another item).
var ErrNoHEIFExif = errors.New("media: HEIF file has no readable Exif item")

// Bounds on what readHEIFExif reads into memory. A real meta box is a few
// KB (an iPhone's is ~4 KB) and an Exif item tens of KB.
const (
	maxHEIFMeta = 16 << 20
	maxHEIFExif = 4 << 20
)

// IsHEIF reports whether name has an HEIF extension (heic, heif, or hif,
// the Sony/Canon/Fuji name). Go can neither read its EXIF with goexif nor
// decode its HEVC pixels, so CaptureTime and the thumbnailer route these
// files themselves.
func IsHEIF(name string) bool {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) {
	case "heic", "heif", "hif":
		return true
	}
	return false
}

// readHEIFExif returns the TIFF-format EXIF block of an HEIF file (ISO/IEC
// 23008-12): the payload of the "Exif" item that the top-level meta box's
// iinf names and its iloc locates, without the item's leading 4-byte
// offset to the TIFF header. Items stored in the file (construction method
// 0) or in the meta box's idat (method 1) are supported.
func readHEIFExif(r io.ReaderAt, size int64) ([]byte, error) {
	meta, err := findMeta(r, size)
	if err != nil {
		return nil, err
	}
	var iinf, iloc, idat []byte
	err = eachBox(meta, func(typ string, body []byte) error {
		switch typ {
		case "iinf":
			iinf = body
		case "iloc":
			iloc = body
		case "idat":
			idat = body
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("heif meta: %w", err)
	}
	if iinf == nil || iloc == nil {
		return nil, ErrNoHEIFExif
	}
	id, ok, err := exifItemID(iinf)
	if err != nil {
		return nil, fmt.Errorf("heif iinf: %w", err)
	}
	if !ok {
		return nil, ErrNoHEIFExif
	}
	payload, err := readItem(r, size, iloc, idat, id)
	if err != nil {
		return nil, err
	}
	if len(payload) < 4 {
		return nil, fmt.Errorf("heif Exif item: %d bytes, too short", len(payload))
	}
	off := binary.BigEndian.Uint32(payload)
	if uint64(off) > uint64(len(payload)-4) {
		return nil, fmt.Errorf("heif Exif item: TIFF header offset %d is past its end", off)
	}
	return payload[4+off:], nil
}

// findMeta returns the body (after the FullBox version and flags) of the
// file's top-level meta box.
func findMeta(r io.ReaderAt, size int64) ([]byte, error) {
	var off int64
	for off < size {
		var hdr [16]byte
		n, err := r.ReadAt(hdr[:], off)
		if n < 8 {
			if err == nil || errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("heif box at %d: %w", off, err)
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		hdrLen := int64(8)
		switch boxSize {
		case 0: // runs to the end of the file
			boxSize = size - off
		case 1: // 64-bit size follows the type
			if n < 16 {
				return nil, fmt.Errorf("heif box %q at %d: %w", typ, off, io.ErrUnexpectedEOF)
			}
			boxSize = int64(binary.BigEndian.Uint64(hdr[8:16]))
			hdrLen = 16
		}
		if boxSize < hdrLen || boxSize > size-off {
			return nil, fmt.Errorf("heif box %q at %d: bad size %d", typ, off, boxSize)
		}
		if typ == "meta" {
			bodyLen := boxSize - hdrLen
			if bodyLen < 4 {
				return nil, fmt.Errorf("heif meta: %d bytes, too short", bodyLen)
			}
			if bodyLen > maxHEIFMeta {
				return nil, fmt.Errorf("heif meta: %d bytes, more than %d", bodyLen, maxHEIFMeta)
			}
			body := make([]byte, bodyLen)
			if _, err := r.ReadAt(body, off+hdrLen); err != nil {
				return nil, fmt.Errorf("heif meta: %w", err)
			}
			return body[4:], nil // skip version and flags
		}
		off += boxSize
	}
	return nil, ErrNoHEIFExif
}

// eachBox calls fn with the type and body of each box in b.
func eachBox(b []byte, fn func(typ string, body []byte) error) error {
	for len(b) > 0 {
		if len(b) < 8 {
			return fmt.Errorf("%d stray bytes after the last box", len(b))
		}
		size := uint64(binary.BigEndian.Uint32(b[:4]))
		typ := string(b[4:8])
		hdrLen := uint64(8)
		switch size {
		case 0:
			size = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return fmt.Errorf("box %q: %w", typ, io.ErrUnexpectedEOF)
			}
			size = binary.BigEndian.Uint64(b[8:16])
			hdrLen = 16
		}
		if size < hdrLen || size > uint64(len(b)) {
			return fmt.Errorf("box %q: bad size %d", typ, size)
		}
		if err := fn(typ, b[hdrLen:size]); err != nil {
			return err
		}
		b = b[size:]
	}
	return nil
}

// cursor reads big-endian fields from a box body. The first read past the
// end sets err, and every later read returns 0.
type cursor struct {
	b   []byte
	err error
}

// uint reads an n-byte unsigned field; n is 0 (the field is absent: 0), 1,
// 2, 4 or 8.
func (c *cursor) uint(n int) uint64 {
	if c.err != nil || n == 0 {
		return 0
	}
	if len(c.b) < n {
		c.err = io.ErrUnexpectedEOF
		return 0
	}
	var v uint64
	for _, x := range c.b[:n] {
		v = v<<8 | uint64(x)
	}
	c.b = c.b[n:]
	return v
}

// skip passes over n bytes.
func (c *cursor) skip(n uint64) {
	if c.err != nil {
		return
	}
	if n > uint64(len(c.b)) {
		c.err = io.ErrUnexpectedEOF
		return
	}
	c.b = c.b[n:]
}

// fieldSize checks a 4-bit iloc size field: 0, 4 or 8 bytes are allowed.
func (c *cursor) fieldSize(name string, n uint64) int {
	if c.err == nil && n != 0 && n != 4 && n != 8 {
		c.err = fmt.Errorf("%s %d is not 0, 4 or 8", name, n)
	}
	return int(n)
}

// exifItemID returns the ID of the first item of type "Exif" in an iinf body.
func exifItemID(iinf []byte) (uint32, bool, error) {
	ids, err := itemIDs(iinf, "Exif")
	if len(ids) == 0 {
		return 0, false, err
	}
	return ids[0], true, nil // whatever is wrong after it
}

// itemIDs returns the IDs of the items of type typ in an iinf body, in
// order. Item info entries before version 2 carry no type and are skipped.
func itemIDs(iinf []byte, typ string) ([]uint32, error) {
	c := &cursor{b: iinf}
	version := c.uint(1)
	c.uint(3) // flags
	if version == 0 {
		c.uint(2) // entry count
	} else {
		c.uint(4)
	}
	if c.err != nil {
		return nil, c.err
	}
	var ids []uint32
	err := eachBox(c.b, func(box string, body []byte) error {
		if box != "infe" {
			return nil
		}
		e := &cursor{b: body}
		v := e.uint(1)
		e.uint(3) // flags
		if v < 2 {
			return nil
		}
		var itemID uint64
		if v == 2 {
			itemID = e.uint(2)
		} else {
			itemID = e.uint(4)
		}
		e.uint(2) // protection index
		itemType := binary.BigEndian.AppendUint32(nil, uint32(e.uint(4)))
		if e.err != nil {
			return fmt.Errorf("infe: %w", e.err)
		}
		if string(itemType) == typ {
			ids = append(ids, uint32(itemID))
		}
		return nil
	})
	return ids, err
}

// itemLocation is where an iloc body says an item's data is.
type itemLocation struct {
	id      uint32
	method  uint64 // construction method; 0: base and the extents are file offsets
	dataRef uint64 // 0: in this file
	base    uint64
	extents []itemExtent
}

// itemExtent is one piece of an item; len 0 is the rest of the file (or idat).
type itemExtent struct{ off, len uint64 }

// at returns where extent e starts, and how long it is within the size
// bytes it lies in (the file, or idat); in names those bytes in an error.
func (l itemLocation) at(e itemExtent, size uint64, in string) (start, n uint64, err error) {
	start = l.base + e.off
	if start < l.base { // overflow
		return 0, 0, fmt.Errorf("heif item %d: extent offset overflows", l.id)
	}
	if start > size {
		return 0, 0, fmt.Errorf("heif item %d: extent at %d is past the end of %s", l.id, start, in)
	}
	n = e.len
	if n == 0 {
		n = size - start
	}
	if n > size-start {
		return 0, 0, fmt.Errorf("heif item %d: extent at %d of %d bytes runs past the end", l.id, start, n)
	}
	return start, n, nil
}

// eachLocation calls fn with the location of each item of an iloc body that
// want asks for, until fn returns false.
func eachLocation(iloc []byte, want func(id uint32) bool, fn func(itemLocation) bool) error {
	c := &cursor{b: iloc}
	version := c.uint(1)
	c.uint(3) // flags
	if version > 2 {
		return fmt.Errorf("heif iloc: version %d is not supported", version)
	}
	sizes := c.uint(1)
	offSize := c.fieldSize("offset_size", sizes>>4)
	lenSize := c.fieldSize("length_size", sizes&0xF)
	sizes = c.uint(1)
	baseSize := c.fieldSize("base_offset_size", sizes>>4)
	idxSize := 0
	if version > 0 {
		idxSize = c.fieldSize("index_size", sizes&0xF)
	}
	var count uint64
	if version < 2 {
		count = c.uint(2)
	} else {
		count = c.uint(4)
	}
	for i := uint64(0); i < count && c.err == nil; i++ {
		var l itemLocation
		if version < 2 {
			l.id = uint32(c.uint(2))
		} else {
			l.id = uint32(c.uint(4))
		}
		if version > 0 {
			l.method = c.uint(2) & 0xF // 12 reserved bits, then the method
		}
		l.dataRef = c.uint(2)
		l.base = c.uint(baseSize)
		extents := c.uint(2)
		// Each extent entry is a fixed width, so the whole list is checked
		// against what remains, and another item's list is skipped in one
		// step: the work stays bounded by the box's size. With every width
		// 0 an extent is the whole file, which makes more than one
		// meaningless, and the loop below would read nothing 65535 times
		// per item.
		width := uint64(idxSize + offSize + lenSize)
		if width == 0 && extents > 1 {
			return fmt.Errorf("heif iloc: item %d has %d extents of zero width", l.id, extents)
		}
		if !want(l.id) {
			c.skip(extents * width)
			continue
		}
		if extents*width > uint64(len(c.b)) {
			c.err = io.ErrUnexpectedEOF
			break
		}
		l.extents = make([]itemExtent, 0, extents)
		for j := uint64(0); j < extents; j++ {
			c.uint(idxSize)
			l.extents = append(l.extents, itemExtent{off: c.uint(offSize), len: c.uint(lenSize)})
		}
		if c.err != nil {
			break
		}
		if !fn(l) {
			return nil
		}
	}
	if c.err != nil {
		return fmt.Errorf("heif iloc: %w", c.err)
	}
	return nil
}

// readItem returns the bytes of item id as an iloc body locates them: its
// extents, in order, from the file (construction method 0) or from idat
// (method 1).
func readItem(r io.ReaderAt, size int64, iloc, idat []byte, id uint32) ([]byte, error) {
	var loc *itemLocation
	if err := eachLocation(iloc, func(i uint32) bool { return i == id }, func(l itemLocation) bool {
		loc = &l
		return false
	}); err != nil {
		return nil, err
	}
	if loc == nil {
		return nil, fmt.Errorf("%w: iloc doesn't locate item %d", ErrNoHEIFExif, id)
	}
	if loc.dataRef != 0 {
		return nil, fmt.Errorf("%w: item %d is in another file", ErrNoHEIFExif, id)
	}
	if loc.method > 1 {
		return nil, fmt.Errorf("%w: item %d has construction method %d", ErrNoHEIFExif, id, loc.method)
	}
	var out []byte
	for _, e := range loc.extents {
		avail, in := uint64(size), "the file"
		if loc.method == 1 {
			avail, in = uint64(len(idat)), "idat"
		}
		start, n, err := loc.at(e, avail, in)
		if err != nil {
			return nil, err
		}
		if uint64(len(out))+n > maxHEIFExif {
			return nil, fmt.Errorf("heif item %d: more than %d bytes", id, maxHEIFExif)
		}
		if loc.method == 1 {
			out = append(out, idat[start:start+n]...)
			continue
		}
		buf := make([]byte, n)
		if _, err := r.ReadAt(buf, int64(start)); err != nil {
			return nil, fmt.Errorf("heif item %d: %w", id, err)
		}
		out = append(out, buf...)
	}
	return out, nil
}
