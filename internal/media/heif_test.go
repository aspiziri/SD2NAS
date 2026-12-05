package media

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"

	mt "github.com/aspiziri/SD2NAS/internal/media/mediatest"
)

func TestIsHEIF(t *testing.T) {
	for name, want := range map[string]bool{
		"IMG_0001.HEIC": true, "a.heic": true, "b.Heif": true, "DSC00001.HIF": true,
		"a.jpg": false, "a.heic.jpg": false, "heic": false, "a.cr3": false, "": false,
	} {
		if got := IsHEIF(name); got != want {
			t.Errorf("IsHEIF(%q) = %v, want %v", name, got, want)
		}
	}
}

// The committed iPhone-shaped HEIC: its folder date must come from
// DateTimeOriginal (Dec 3, local), not the UTC time in its name (Dec 4).
func TestCaptureTimeIPhoneHEIC(t *testing.T) {
	c, err := CaptureTime(fixture(t, mt.IPhoneHEIC), KindImage)
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != SourceExif || c.Fallback != nil {
		t.Fatalf("Source = %q, Fallback = %v; want exif, nil", c.Source, c.Fallback)
	}
	if got := c.Time.Format(nameLayout); got != "2026-12-03 19.25.17" {
		t.Errorf("Time = %q, want 2026-12-03 19.25.17", got)
	}
	if c.Time.Location() != time.Local {
		t.Errorf("Location = %v, want Local", c.Time.Location())
	}
	if c.Offset != "-08:00" {
		t.Errorf("Offset = %q", c.Offset)
	}
	if !c.GPS.Equal(time.Date(2026, 12, 4, 3, 25, 17, 0, time.UTC)) {
		t.Errorf("GPS = %v", c.GPS)
	}
	if c.Camera != "Apple iPhone 16 Pro" {
		t.Errorf("Camera = %q", c.Camera)
	}
}

func heifBox(typ string, body ...[]byte) []byte {
	n := 8
	for _, b := range body {
		n += len(b)
	}
	out := binary.BigEndian.AppendUint32(nil, uint32(n))
	out = append(out, typ...)
	for _, b := range body {
		out = append(out, b...)
	}
	return out
}

func heifFullBox(typ string, version byte, body ...[]byte) []byte {
	return heifBox(typ, append([][]byte{{version, 0, 0, 0}}, body...)...)
}

// heifSpec describes a synthetic HEIF file holding one Exif item.
type heifSpec struct {
	ilocVersion byte   // 0, 1 or 2
	method      uint16 // construction method: 0 file (mdat), 1 idat, 2 item
	dataRef     uint16
	extents     int    // the payload is split over this many extents (default 1)
	itemType    string // default "Exif"
	payload     []byte // the item's bytes, offset prefix included
	extentLen   uint32 // overrides the last extent's length when non-zero
}

// heifFile builds ftyp, a meta box (iinf, iloc and, for method 1, idat)
// and an mdat that holds the payload for method 0. A hvc1 item 1 comes
// first in iinf and iloc, as in a real file; the Exif item is item 2.
func heifFile(s heifSpec) []byte {
	if s.extents == 0 {
		s.extents = 1
	}
	if s.itemType == "" {
		s.itemType = "Exif"
	}
	u16 := func(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }
	u32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	infe := func(id uint16, typ string) []byte {
		return heifFullBox("infe", 2, u16(id), u16(0), []byte(typ), []byte{0})
	}
	iinf := heifFullBox("iinf", 0, u16(2), infe(1, "hvc1"), infe(2, s.itemType))
	ftyp := heifBox("ftyp", []byte("heic"), u32(0), []byte("mif1heic"))

	build := func(base uint32) []byte {
		idField := func(id uint16) []byte {
			if s.ilocVersion == 2 {
				return u32(uint32(id))
			}
			return u16(id)
		}
		item := func(id uint16, method uint16, dataRef uint16, ext [][2]uint32) []byte {
			b := idField(id)
			if s.ilocVersion > 0 {
				b = append(b, u16(method)...)
			}
			b = append(b, u16(dataRef)...)
			b = append(b, u32(0)...) // base offset (base_offset_size 4)
			b = append(b, u16(uint16(len(ext)))...)
			for _, e := range ext {
				b = append(b, u32(e[0])...)
				b = append(b, u32(e[1])...)
			}
			return b
		}
		start := base
		if s.method == 1 {
			start = 0
		}
		var ext [][2]uint32
		p := s.payload
		for i := range s.extents {
			n := len(p) / (s.extents - i)
			ext = append(ext, [2]uint32{start, uint32(n)})
			start += uint32(n)
			p = p[n:]
		}
		if s.extentLen != 0 {
			ext[len(ext)-1][1] = s.extentLen
		}
		count := u16(2)
		if s.ilocVersion == 2 {
			count = u32(2)
		}
		iloc := heifFullBox("iloc", s.ilocVersion, []byte{0x44, 0x40}, count,
			item(1, 0, 0, [][2]uint32{{base, 1}}), item(2, s.method, s.dataRef, ext))
		children := [][]byte{u32(0), heifFullBox("pitm", 0, u16(1)), iinf, iloc}
		if s.method == 1 {
			children = append(children, heifBox("idat", s.payload))
		}
		return heifBox("meta", children...)
	}
	meta := build(0)
	base := uint32(len(ftyp) + len(meta) + 8) // the start of mdat's body
	meta = build(base)
	mdat := []byte{0} // stands in for item 1's tile
	if s.method != 1 {
		mdat = append(mdat[:0], s.payload...)
	}
	out := append(append(ftyp, meta...), heifBox("mdat", mdat)...)
	return out
}

// exifPayload is an Exif item: the 4-byte offset, then "Exif\0\0" as
// Apple writes it, then a TIFF block.
func exifPayload() []byte {
	b := binary.BigEndian.AppendUint32(nil, 6)
	b = append(b, "Exif\x00\x00"...)
	return append(b, mt.TIFF(binary.BigEndian, mt.SonyExif)...)
}

func TestReadExifHEIFLayouts(t *testing.T) {
	for _, c := range []struct {
		name string
		spec heifSpec
	}{
		{"iloc v0", heifSpec{ilocVersion: 0}},
		{"iloc v1", heifSpec{ilocVersion: 1}},
		{"iloc v2", heifSpec{ilocVersion: 2}},
		{"idat", heifSpec{ilocVersion: 1, method: 1}},
		{"three extents", heifSpec{ilocVersion: 1, extents: 3}},
		{"three extents in idat", heifSpec{ilocVersion: 1, method: 1, extents: 3}},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.spec.payload = exifPayload()
			p := writeBytes(t, t.TempDir(), "IMG_0001.HEIC", heifFile(c.spec))
			cpt, err := CaptureTime(p, KindImage)
			if err != nil {
				t.Fatal(err)
			}
			checkSonyCapture(t, cpt)
		})
	}
}

// An Exif item with no prefix before the TIFF header (offset 0).
func TestReadExifHEIFZeroOffset(t *testing.T) {
	payload := append(binary.BigEndian.AppendUint32(nil, 0), mt.TIFF(binary.LittleEndian, mt.SonyExif)...)
	p := writeBytes(t, t.TempDir(), "a.hif", heifFile(heifSpec{ilocVersion: 1, payload: payload}))
	c, err := CaptureTime(p, KindImage)
	if err != nil {
		t.Fatal(err)
	}
	checkSonyCapture(t, c)
}

// zeroWidthILOC is an HEIF file whose iloc (version 2, every field width
// 0) lists the given number of items, each with 65535 extents, and no
// entry for the Exif item: about 10 bytes of meta per item. Reading each extent consumed nothing,
// so a parser that looped over them did items*65535 steps (minutes for a
// few hundred KB, an hour for a 16 MB meta).
func zeroWidthILOC(items int) []byte {
	u16 := func(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }
	u32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	iinf := heifFullBox("iinf", 0, u16(1), heifFullBox("infe", 2, u16(2), u16(0), []byte("Exif"), []byte{0}))
	body := append([]byte{0, 0}, u32(uint32(items))...) // all widths 0, item count
	for i := range items {
		body = append(body, u32(uint32(1000+i))...) // item ID
		body = append(body, u16(0)...)              // construction method
		body = append(body, u16(0)...)              // data reference
		body = append(body, u16(0xFFFF)...)         // extent count
	}
	meta := heifBox("meta", u32(0), iinf, heifFullBox("iloc", 2, body))
	return append(heifBox("ftyp", []byte("heic"), u32(0), []byte("mif1heic")), meta...)
}

func TestReadExifHEIFErrors(t *testing.T) {
	good := heifFile(heifSpec{ilocVersion: 1, payload: exifPayload()})
	ftyp := good[:binary.BigEndian.Uint32(good)]
	for _, c := range []struct {
		name   string
		data   []byte
		noExif bool // want ErrNoHEIFExif
	}{
		{"no Exif item", heifFile(heifSpec{ilocVersion: 1, itemType: "mime", payload: exifPayload()}), true},
		{"no meta box", append(append([]byte{}, ftyp...), heifBox("mdat", exifPayload())...), true},
		{"item in another file", heifFile(heifSpec{ilocVersion: 1, dataRef: 1, payload: exifPayload()}), true},
		{"item built from items", heifFile(heifSpec{ilocVersion: 1, method: 2, payload: exifPayload()}), true},
		{"extent past the end", heifFile(heifSpec{ilocVersion: 1, payload: exifPayload(), extentLen: 1 << 20}), false},
		{"offset past the item", heifFile(heifSpec{ilocVersion: 1, payload: []byte{0, 0, 1, 0, 'M', 'M'}}), false},
		{"item shorter than its offset field", heifFile(heifSpec{ilocVersion: 1, payload: []byte{0, 0}}), false},
		{"truncated in meta", good[:len(ftyp)+40], false},
		{"box larger than the file", append(append([]byte{}, ftyp...), 0, 0, 1, 0, 'm', 'e', 't', 'a'), false},
		{"box smaller than its header", append(append([]byte{}, ftyp...), 0, 0, 0, 4, 'm', 'e', 't', 'a'), false},
		{"empty", nil, true},
		{"zero-width extents", zeroWidthILOC(30000), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := writeBytes(t, t.TempDir(), "x.heic", c.data)
			start := time.Now()
			_, err := ReadExif(p)
			// The parser's work is bounded by the meta box's size: none of
			// these files (the largest is ~300 KB) may take a noticeable time.
			if d := time.Since(start); d > time.Second {
				t.Errorf("ReadExif took %v, want well under 1s", d)
			}
			if err == nil {
				t.Fatal("ReadExif: want an error")
			}
			if c.noExif != errors.Is(err, ErrNoHEIFExif) {
				t.Errorf("err = %v; errors.Is(ErrNoHEIFExif) = %v, want %v", err, !c.noExif, c.noExif)
			}
			// CaptureTime never fails on a bad file: it falls back to mtime.
			cpt, err := CaptureTime(p, KindImage)
			if err != nil {
				t.Fatal(err)
			}
			if cpt.Source != SourceMtime || !cpt.Time.Equal(fixedMtime) || cpt.Fallback == nil {
				t.Errorf("CaptureTime = %+v, want the mtime with a Fallback", cpt)
			}
		})
	}
}
