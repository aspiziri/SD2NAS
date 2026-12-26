package media

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestHEIFPicture(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "heic", "20261204_032517000_iOS.heic"))
	if err != nil {
		t.Fatal(err)
	}
	items, nalLen, err := HEIFPicture(bytes.NewReader(b), int64(len(b)))
	if err != nil || nalLen != 4 || len(items) == 0 {
		t.Fatalf("%d items, NAL length %d, %v; want the grid's tiles and 4", len(items), nalLen, err)
	}
	for i, item := range items {
		var data []byte
		for _, e := range item {
			data = append(data, b[e.Off:e.Off+e.Len]...)
		}
		// Each tile is a run of length-prefixed NAL units that fills it.
		units := 0
		for len(data) > 4 {
			n := int(binary.BigEndian.Uint32(data))
			if n > len(data)-4 {
				t.Fatalf("item %d: a unit of %d bytes with %d left", i, n, len(data)-4)
			}
			data = data[4+n:]
			units++
		}
		if units == 0 || len(data) != 0 {
			t.Errorf("item %d: %d units and %d bytes left; want whole units", i, units, len(data))
		}
	}
	// A picture that isn't in the file's own data has no place in it.
	for _, s := range []struct {
		spec heifSpec
		want int
	}{{heifSpec{}, 2}, {heifSpec{ilocVersion: 1, method: 1}, 1}, {heifSpec{dataRef: 1}, 1}} {
		s.spec.itemType, s.spec.payload = "hvc1", []byte("....payload")
		b := heifFile(s.spec)
		if items, _, err := HEIFPicture(bytes.NewReader(b), int64(len(b))); err != nil || len(items) != s.want {
			t.Errorf("method %d, data reference %d: %d items, %v; want %d", s.spec.method, s.spec.dataRef, len(items), err, s.want)
		}
	}
	// An extent past the end of the file is an error, not a range to read.
	cut := heifFile(heifSpec{payload: []byte("....payload")})
	cut = cut[:len(cut)-len("....payload")-1]
	if _, _, err := HEIFPicture(bytes.NewReader(cut), int64(len(cut))); err == nil {
		t.Error("a file cut short gave no error")
	}
}

// cr3 builds a CR3's layout: a track per part, one sample in one chunk each.
func cr3(parts []cr3Part) []byte {
	u32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	build := func(base uint64) []byte {
		var traks [][]byte
		for _, p := range parts {
			hdlr := heifFullBox("hdlr", 0, u32(0), []byte(p.handler), make([]byte, 12), []byte{0})
			stsz := heifFullBox("stsz", 0, u32(0), u32(1), u32(uint32(len(p.data))))
			co64 := heifFullBox("co64", 0, u32(1), binary.BigEndian.AppendUint64(nil, base))
			base += uint64(len(p.data))
			traks = append(traks, heifBox("trak", heifBox("mdia", hdlr, heifBox("minf", heifBox("stbl", stsz, co64)))))
		}
		return append(heifBox("ftyp", []byte("crx "), u32(1), []byte("crx isom")), heifBox("moov", traks...)...)
	}
	head := build(0)
	var data [][]byte
	for _, p := range parts {
		data = append(data, p.data)
	}
	return append(build(uint64(len(head)+8)), heifBox("mdat", data...)...)
}

type cr3Part struct {
	handler string
	data    []byte
}

func TestCR3Picture(t *testing.T) {
	b := cr3([]cr3Part{{"vide", []byte("a full-size JPEG")}, {"vide", []byte("the RAW data")}, {"meta", []byte("settings")}})
	parts, err := CR3Picture(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range parts {
		got = append(got, string(b[p.Off:p.Off+p.Len]))
	}
	if want := []string{"a full-size JPEG", "the RAW data"}; !reflect.DeepEqual(got, want) {
		t.Errorf("pictures %q, want %q", got, want)
	}
	short := b[:len(b)-len("the RAW data")-len("settings")]
	if _, err := CR3Picture(bytes.NewReader(short), int64(len(short))); err == nil {
		t.Error("a picture past the end of the file gave no error")
	}
}
