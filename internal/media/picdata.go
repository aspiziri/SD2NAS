package media

import (
	"fmt"
	"io"

	"github.com/abema/go-mp4"
)

// Extent is a piece of a file: Len bytes from Off on.
type Extent struct{ Off, Len int64 }

// HEIFPicture returns where an HEIF file keeps its HEVC pictures (the
// "hvc1" items: an iPhone photo is a grid of them, one per tile), one list
// of extents per item, and how many bytes each length field before a NAL
// unit in them takes (1 to 4; 0: unknown, or not the same for all).
// Pictures in another format (AVIF) aren't returned.
func HEIFPicture(r io.ReaderAt, size int64) (items [][]Extent, nalLen int, err error) {
	meta, err := findMeta(r, size)
	if err != nil {
		return nil, 0, err
	}
	var iinf, iloc []byte
	lens := map[int]bool{}
	if err := eachBox(meta, func(typ string, body []byte) error {
		switch typ {
		case "iinf":
			iinf = body
		case "iloc":
			iloc = body
		case "iprp":
			return eachBox(body, func(typ string, body []byte) error {
				if typ != "ipco" {
					return nil
				}
				return eachBox(body, func(typ string, body []byte) error {
					if typ == "hvcC" && len(body) > 21 {
						lens[int(body[21]&3)+1] = true
					}
					return nil
				})
			})
		}
		return nil
	}); err != nil {
		return nil, 0, fmt.Errorf("heif meta: %w", err)
	}
	if len(lens) == 1 {
		for n := range lens {
			nalLen = n
		}
	}
	if iinf == nil || iloc == nil {
		return nil, nalLen, nil
	}
	ids, err := itemIDs(iinf, "hvc1")
	if err != nil {
		return nil, 0, fmt.Errorf("heif iinf: %w", err)
	}
	want := map[uint32]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var bad error
	err = eachLocation(iloc, func(id uint32) bool { return want[id] }, func(l itemLocation) bool {
		if l.dataRef != 0 || l.method != 0 {
			return true // not in the file's own data
		}
		var item []Extent
		for _, e := range l.extents {
			start, n, err := l.at(e, uint64(size), "the file")
			if err != nil {
				bad = err
				return false
			}
			item = append(item, Extent{int64(start), int64(n)})
		}
		items = append(items, item)
		return true
	})
	if err == nil {
		err = bad
	}
	if err != nil {
		return nil, 0, err
	}
	return items, nalLen, nil
}

// CR3Picture returns where a Canon CR3 file keeps its pictures: the samples
// of its video tracks (the full-size JPEG, the RAW data), but not those of
// its metadata track.
func CR3Picture(r io.ReaderAt, size int64) (_ []Extent, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("cr3: the parser panicked: %v", p)
		}
	}()
	rs := io.NewSectionReader(r, 0, size)
	traks, err := mp4.ExtractBox(rs, nil, mp4.BoxPath{mp4.BoxTypeMoov(), mp4.BoxTypeTrak()})
	if err != nil {
		return nil, fmt.Errorf("cr3: %w", err)
	}
	var out []Extent
	for _, trak := range traks {
		mdia, minf, stbl := mp4.BoxTypeMdia(), mp4.BoxTypeMinf(), mp4.BoxTypeStbl()
		boxes, err := mp4.ExtractBoxesWithPayload(rs, trak, []mp4.BoxPath{{mdia, mp4.BoxTypeHdlr()},
			{mdia, minf, stbl, mp4.BoxTypeStsz()}, {mdia, minf, stbl, mp4.BoxTypeStco()}, {mdia, minf, stbl, mp4.BoxTypeCo64()}})
		if err != nil {
			return nil, fmt.Errorf("cr3: %w", err)
		}
		var (
			video  bool
			sizes  []int64
			chunks []int64
		)
		for _, b := range boxes {
			switch b := b.Payload.(type) {
			case *mp4.Hdlr:
				video = string(b.HandlerType[:]) == "vide"
			case *mp4.Stsz:
				for _, n := range b.EntrySize {
					sizes = append(sizes, int64(n))
				}
				if b.SampleSize != 0 && b.SampleCount == 1 {
					sizes = []int64{int64(b.SampleSize)}
				}
			case *mp4.Stco:
				for _, off := range b.ChunkOffset {
					chunks = append(chunks, int64(off))
				}
			case *mp4.Co64:
				for _, off := range b.ChunkOffset {
					chunks = append(chunks, int64(off))
				}
			}
		}
		if !video || len(sizes) != len(chunks) {
			continue // a photo is one sample in one chunk per track
		}
		for i, off := range chunks {
			if off < 0 || off > size || sizes[i] > size-off {
				return nil, fmt.Errorf("cr3: a picture at %d of %d bytes runs past the end", off, sizes[i])
			}
			out = append(out, Extent{off, sizes[i]})
		}
	}
	return out, nil
}
