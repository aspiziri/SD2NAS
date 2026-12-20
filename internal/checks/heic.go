package checks

import (
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"math/bits"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// CheckHEICJPG is the HEIC/JPG twins check.
const CheckHEICJPG = "heic_jpg"

// maxHashDistance is the most bits two pictures' dHash may differ by and
// still count as the same picture (of 64; a JPG re-encode of a HEIC is
// typically 0–4, a different burst frame or an edit far more).
const maxHashDistance = 10

// Reasons of a HEIC/JPG finding.
const (
	pairMatch     = "match"      // same name (or same moment), pictures match: confident
	pairDiffer    = "differ"     // the pictures differ: the JPG may be edited
	pairLarger    = "larger"     // the JPG has more pixels than the HEIC
	pairUncertain = "unverified" // the pictures couldn't be compared
)

// heicJPGCheck: JPG copies of HEIC originals (MYPR-493: a one-time
// conversion wrote each JPG next to its HEIC with the same base name). A
// pair is confirmed by comparing the thumbnails; the HEIC is kept.
func heicJPGCheck() *check {
	return &check{id: CheckHEICJPG, title: "HEIC/JPG twins", headers: true, pics: true, act: actCull, run: runHEICJPG,
		options: []option{{key: "other_folders", def: false}}}
}

func isHEIC(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".heic", ".heif", ".hif":
		return true
	}
	return false
}

func isJPG(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".jpg", ".jpeg":
		return true
	}
	return false
}

// twinKey is a file's folder and base name, case-insensitively.
func twinKey(rel string) string {
	return strings.ToLower(strings.TrimSuffix(rel, path.Ext(rel)))
}

type twin struct {
	heic, jpg catalog.Asset
	elsewhere bool // matched across folders by capture time, camera and size
}

func runHEICJPG(r *run) ([]Finding, error) {
	assets, err := r.s.db.ArchivedAssets(r.dbctx)
	if err != nil {
		return nil, err
	}
	var heics, jpgs []catalog.Asset
	for _, a := range assets {
		switch {
		case isHEIC(a.RelPath):
			heics = append(heics, a)
		case isJPG(a.RelPath):
			jpgs = append(jpgs, a)
		}
	}
	r.res.Checked = len(heics)
	byKey := map[string]catalog.Asset{}
	for _, h := range heics {
		if _, dup := byKey[twinKey(h.RelPath)]; !dup {
			byKey[twinKey(h.RelPath)] = h
		}
	}
	var pairs []twin
	pairedHEIC := map[string]bool{}
	var loose []catalog.Asset // JPGs without a same-name HEIC
	for _, j := range jpgs {
		if h, ok := byKey[twinKey(j.RelPath)]; ok && h.SHA256 != j.SHA256 {
			pairs = append(pairs, twin{heic: h, jpg: j})
			pairedHEIC[h.SHA256] = true
			continue
		}
		loose = append(loose, j)
	}
	if r.boolOpt("other_folders") {
		pairs = append(pairs, r.pairElsewhere(heics, loose, pairedHEIC)...)
	}

	r.phase(PhasePictures, len(pairs))
	var out []Finding
	for _, p := range pairs {
		if err := r.wait(); err != nil {
			return nil, err
		}
		r.step(p.jpg.RelPath)
		out = append(out, r.pairFinding(p))
	}
	r.phase(PhaseChecking, 0)
	return out, nil
}

// pairElsewhere pairs HEICs and JPGs in different folders that share the
// capture second, the camera and the size (turned 90° allowed), when
// exactly one of each does.
func (r *run) pairElsewhere(heics, jpgs []catalog.Asset, paired map[string]bool) []twin {
	key := func(a catalog.Asset) string {
		m, ok := r.metas[a.SHA256]
		if !ok || m.CaptureTime.IsZero() || m.Camera == "" {
			return ""
		}
		return m.CaptureTime.Format(time.DateTime) + "|" + m.Camera
	}
	hs := map[string][]catalog.Asset{}
	for _, h := range heics {
		if k := key(h); k != "" && !paired[h.SHA256] {
			hs[k] = append(hs[k], h)
		}
	}
	js := map[string][]catalog.Asset{}
	for _, j := range jpgs {
		if k := key(j); k != "" {
			js[k] = append(js[k], j)
		}
	}
	var out []twin
	for k, h := range hs {
		j := js[k]
		if len(h) != 1 || len(j) != 1 || !sameSize(r.metas[h[0].SHA256], r.metas[j[0].SHA256]) {
			continue
		}
		out = append(out, twin{heic: h[0], jpg: j[0], elsewhere: sessionFolder(h[0].RelPath) != sessionFolder(j[0].RelPath)})
	}
	slices.SortFunc(out, func(a, b twin) int { return strings.Compare(a.jpg.RelPath, b.jpg.RelPath) })
	return out
}

func sameSize(a, b catalog.AssetMeta) bool {
	if a.Width == 0 || b.Width == 0 {
		return true // unknown: the pictures decide
	}
	return (a.Width == b.Width && a.Height == b.Height) || (a.Width == b.Height && a.Height == b.Width)
}

// pairFinding compares one pair and words it.
func (r *run) pairFinding(p twin) Finding {
	hm, jm := r.metas[p.heic.SHA256], r.metas[p.jpg.SHA256]
	f := Finding{Key: p.heic.SHA256 + ":" + p.jpg.SHA256, Folder: sessionFolder(p.heic.RelPath), Bytes: p.jpg.Size,
		Members: []Member{
			{SHA256: p.heic.SHA256, RelPath: p.heic.RelPath, Size: p.heic.Size, Kind: p.heic.Kind, Keep: true,
				Width: hm.Width, Height: hm.Height, Capture: captureText(hm)},
			{SHA256: p.jpg.SHA256, RelPath: p.jpg.RelPath, Size: p.jpg.Size, Kind: p.jpg.Kind,
				Width: jm.Width, Height: jm.Height, Capture: captureText(jm)},
		}}
	if jm.Software != "" && jm.Software != hm.Software {
		f.Members[1].Note = "written by " + jm.Software
	}
	same := "Same name"
	if p.elsewhere {
		same = "Same moment, other folder"
	} else if twinKey(p.heic.RelPath) != twinKey(p.jpg.RelPath) {
		same = "Same moment"
	}
	dist, err := r.distance(p.heic, p.jpg)
	switch {
	case hm.Width > 0 && jm.Width > 0 && jm.Width*jm.Height > hm.Width*hm.Height:
		f.Possible, f.Reason = true, pairLarger
		f.Detail = "The JPG is larger than the HEIC: it may be an edit."
	case err != nil:
		f.Possible, f.Reason = true, pairUncertain
		f.Detail = same + " · the pictures couldn't be compared"
		r.s.log.Warn("compare a HEIC/JPG pair", "jpg", p.jpg.RelPath, "err", err)
	case dist > maxHashDistance:
		f.Possible, f.Reason = true, pairDiffer
		f.Detail = "Pictures differ: the JPG may be edited"
	default:
		f.Reason, f.Detail = pairMatch, same+" · pictures match"
	}
	if p.elsewhere {
		f.Possible = true
	}
	return f
}

func captureText(m catalog.AssetMeta) string {
	if m.CaptureTime.IsZero() {
		return ""
	}
	return m.CaptureTime.Format(catalog.CaptureLayout)
}

// captureOf is a's capture time for a finding's member, for the viewer
// (MYPR-616): what the header pass read, else what the catalog recorded at
// import; "" for neither.
func (r *run) captureOf(a catalog.Asset) string {
	if s := captureText(r.metas[a.SHA256]); s != "" {
		return s
	}
	if a.CaptureTime.IsZero() {
		return ""
	}
	return a.CaptureTime.Format(catalog.CaptureLayout)
}

// distance is how many bits the two pictures' dHash differ by.
func (r *run) distance(a, b catalog.Asset) (int, error) {
	ha, err := r.dhash(a)
	if err != nil {
		return 0, err
	}
	hb, err := r.dhash(b)
	if err != nil {
		return 0, err
	}
	return bits.OnesCount64(ha ^ hb), nil
}

// dhash returns a's picture hash, from asset_meta or computed from its
// thumbnail (and stored).
func (r *run) dhash(a catalog.Asset) (uint64, error) {
	if m, ok := r.metas[a.SHA256]; ok && m.DHash != "" {
		return strconv.ParseUint(m.DHash, 16, 64)
	}
	if r.s.thumbs == nil {
		return 0, fmt.Errorf("no thumbnail renderer")
	}
	ctx, cancel := context.WithTimeout(r.ctx, 2*time.Minute)
	defer cancel()
	p, err := r.s.thumbs.Thumb(ctx, a.SHA256, r.s.abs(a.RelPath), a.Kind)
	if err != nil {
		return 0, err
	}
	h, err := dhashFile(p)
	if err != nil {
		return 0, err
	}
	hex := fmt.Sprintf("%016x", h)
	if err := r.s.db.SetAssetDHash(r.dbctx, a.SHA256, hex); err != nil {
		return 0, err
	}
	if m, ok := r.metas[a.SHA256]; ok {
		m.DHash = hex
		r.metas[a.SHA256] = m
	}
	return h, nil
}

func dhashFile(p string) (uint64, error) {
	f, err := os.Open(p)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		return 0, fmt.Errorf("decode thumbnail: %w", err)
	}
	return dhash(img), nil
}

// dhash is the 64-bit difference hash of img: shrunk to 9×8 grey cells by
// averaging, each bit says whether a cell is brighter than its right-hand
// neighbour. A re-encode or a resize keeps it; a different picture doesn't.
func dhash(img image.Image) uint64 {
	const w, h = 9, 8
	b := img.Bounds()
	var cells [h][w]float64
	var counts [h][w]int
	for y := b.Min.Y; y < b.Max.Y; y++ {
		cy := (y - b.Min.Y) * h / b.Dy()
		for x := b.Min.X; x < b.Max.X; x++ {
			cx := (x - b.Min.X) * w / b.Dx()
			r, g, bl, _ := img.At(x, y).RGBA()
			cells[cy][cx] += 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(bl)
			counts[cy][cx]++
		}
	}
	var out uint64
	for y := range h {
		for x := range w - 1 {
			out <<= 1
			if counts[y][x] > 0 && counts[y][x+1] > 0 && cells[y][x]/float64(counts[y][x]) > cells[y][x+1]/float64(counts[y][x+1]) {
				out |= 1
			}
		}
	}
	return out
}
