package checks

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
	"github.com/aspiziri/SD2NAS/internal/thumbs"
)

// CheckDamagedPictures lists photos whose file looks whole but whose
// picture can't be read all the way through (MYPR-652): damage from before
// SD2NAS hashed the file, which Silent damage can't notice.
const CheckDamagedPictures = "damaged_pictures"

// pictureDecoder is the version of how pictures are checked; results from
// an older one are redone.
const pictureDecoder = 1

// PictureDecoder reads a photo's picture all the way through. Each method
// returns nil when it could, or an error wrapping one of the errors thumbs
// says decoding returns; any other fails the run (a missing tool).
type PictureDecoder interface {
	DecodeStrict(ctx context.Context, path string) error   // ffmpeg: JPEG, TIFF, GIF
	DecodeGo(ctx context.Context, path string) error       // JPEG, PNG, TIFF, GIF
	DecodeHEIF(ctx context.Context, path string) error     // HEIC
	DecodePreviews(ctx context.Context, path string) error // the JPEGs inside a RAW file
}

// Why a picture is listed or couldn't be checked (PictureCheck.Detail,
// joined with commas).
const (
	whyDecode      = "decode"      // it can't be decoded all the way through
	whyGap         = "gap"         // its data has a blank gap, or bytes that can't be there
	whyPreview     = "preview"     // the preview inside a RAW file can't be decoded
	whyTooLarge    = "too_large"   // unchecked: more pixels than SD2NAS decodes
	whyUnsupported = "unsupported" // unchecked: a form of picture SD2NAS can't decode
	whyTimeout     = "timeout"     // unchecked: the decoder took too long
)

// damagedPicturesCheck decodes every photo once per content hash. That
// takes hours the first time, so each result is stored as it comes: a
// paused, stopped or timed-out run goes on where it was, and what it found
// is listed while it runs. It changes no file.
func damagedPicturesCheck() *check {
	return &check{id: CheckDamagedPictures, title: "Damaged pictures", headers: true, decodes: true,
		options: []option{{key: "minutes", def: 120, min: 10, max: 1440}},
		run:     runDamagedPictures, stored: pictureFindings,
		coverage: func(ctx context.Context, db *catalog.DB) (c Coverage, err error) {
			c.Files, c.Checked, c.Unchecked, err = db.PictureCoverage(ctx, pictureDecoder)
			return c, err
		}}
}

func runDamagedPictures(r *run) ([]Finding, error) {
	if r.s.decoder == nil {
		return nil, errors.New("SD2NAS can't decode pictures: its thumbnail cache isn't available")
	}
	todo, err := r.s.db.PicturesToCheck(r.dbctx, pictureDecoder)
	if err != nil {
		return nil, err
	}
	total, checked, _, err := r.s.db.PictureCoverage(r.dbctx, pictureDecoder)
	if err != nil {
		return nil, err
	}
	r.phaseFrom(PhaseDecoding, checked, total)
	l := &lister{r: r, dirty: true} // what an interrupted run stored but didn't list
	r.paused = l.list
	err = r.checkPictures(todo, l)
	r.paused = nil
	if err != nil {
		if r.ctx.Err() == nil { // a stopped run lists what it found by itself
			err = errors.Join(err, l.list())
		}
		return nil, err
	}
	r.phase(PhaseChecking, 0)
	if err := r.s.listDamage(r.dbctx); err != nil {
		return nil, err
	}
	return pictureFindings(r)
}

// checkPictures checks the photos of todo until the run's time is up. Time
// spent paused, or waiting for an import or promote, doesn't count.
func (r *run) checkPictures(todo []catalog.Picture, l *lister) error {
	end := r.s.now().Add(time.Duration(r.intOpt("minutes")) * time.Minute)
	for _, p := range todo {
		held := r.s.now()
		if err := r.wait(); err != nil {
			return err
		}
		end = end.Add(r.s.now().Sub(held))
		if !r.s.now().Before(end) {
			r.res.TimeUp = true
			return nil
		}
		if l.due() {
			if err := l.list(); err != nil {
				return err
			}
		}
		if err := r.checkPicture(p, l); err != nil {
			return err
		}
	}
	return nil
}

// checkPicture checks photo p on the first of its files that holds the
// content it should, and stores the result. That result is about the
// content, so a file is read in full first: one that doesn't match its hash
// is recorded as silent damage and says nothing about the photo.
func (r *run) checkPicture(p catalog.Picture, l *lister) error {
	files, err := r.s.db.ArchiveFilesOf(r.dbctx, p.SHA256)
	if err != nil {
		return err
	}
	slices.SortStableFunc(files, func(a, b catalog.ArchiveFile) int { // the asset's own path first
		switch {
		case a.Primary == b.Primary:
			return 0
		case a.Primary:
			return -1
		}
		return 1
	})
	for _, f := range files {
		if f.Damaged {
			continue
		}
		r.at(f.RelPath)
		st, err := r.verify(f)
		if err != nil {
			return err
		}
		if st == readDamaged {
			l.dirty = true
		}
		if st != readSame {
			continue
		}
		verdict, why, err := r.s.judgePicture(r.ctx, r.s.abs(f.RelPath), f.Kind)
		if errors.Is(err, fs.ErrNotExist) || !r.s.present(onDisk{rel: f.RelPath, size: f.Size, mtime: f.Mtime}, true) {
			continue // it went away or was changed meanwhile: the indexer's
		}
		if err != nil && !diskError(err) {
			return err
		}
		if err != nil || verdict == catalog.PictureDamaged || verdict == catalog.PicturePossible {
			// Was that the photo, or the disk giving out since it was read?
			st, err := r.s.verify(r.ctx, f)
			if err != nil && !errors.Is(err, errUnreadable) {
				return err
			}
			if err != nil || st != readSame {
				l.dirty = l.dirty || st == readDamaged
				continue
			}
			l.dirty = true
			r.s.log.Warn("picture damaged", "path", f.RelPath, "verdict", verdict, "why", why)
		}
		if err := r.s.db.PutPictureCheck(r.dbctx, catalog.PictureCheck{SHA256: p.SHA256, Decoder: pictureDecoder,
			CheckedAt: r.s.now(), Verdict: verdict, Detail: why}); err != nil {
			return err
		}
		r.step(f.RelPath)
		return nil
	}
	return nil // none can be read now: the next run tries again
}

// judgePicture reads the photo at path all the way through and returns a
// verdict (catalog.Picture…) with the reasons for it. An error isn't about
// the picture.
func (s *Service) judgePicture(ctx context.Context, path string, kind media.Kind) (verdict, why string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", "", err
	}
	size := fi.Size()
	format, err := formatOf(f, size)
	if err != nil {
		return "", "", err
	}
	switch {
	case kind == media.KindRaw && (format == picTIFF || format == picBMFF):
		return s.judgeRAW(ctx, f, size, path, format)
	case kind == media.KindRaw || format == picOther:
		return catalog.PictureUnchecked, whyUnsupported, nil
	case format == picBMFF:
		return s.judgeHEIC(ctx, f, size, path)
	case format == picPNG:
		return s.judgePNG(ctx, f, size, path)
	}
	return s.judgeImage(ctx, f, size, path, format)
}

// judgeImage judges a JPEG, TIFF or GIF. Go decodes it only when something
// is wrong, or first for TIFF and GIF, which ffmpeg knows less well.
func (s *Service) judgeImage(ctx context.Context, f *os.File, size int64, path string, format picFormat) (string, string, error) {
	var (
		gap           bool
		err           error
		first, second = s.decoder.DecodeStrict, s.decoder.DecodeGo
	)
	switch format {
	case picJPEG:
		gap, err = jpegGap(f, size)
	case picTIFF:
		gap, err = tiffGap(f, size)
		first, second = second, first
	case picGIF:
		first, second = second, first
	}
	if err != nil {
		return "", "", err
	}
	a, err := decoded(first(ctx, path))
	if err != nil {
		return "", "", err
	}
	if a.why == whyTooLarge || a.ok && !gap {
		return a.verdict()
	}
	b, err := decoded(second(ctx, path))
	if err != nil {
		return "", "", err
	}
	switch {
	case a.bad && (b.bad || gap) || b.bad && gap:
		return catalog.PictureDamaged, whys(whyDecode, a.bad || b.bad, whyGap, gap), nil
	case gap:
		return catalog.PicturePossible, whyGap, nil
	case format != picJPEG && b.ok: // Go's TIFF and GIF decoders know fewer forms
		return catalog.PictureOK, "", nil
	case a.bad && b.ok:
		return catalog.PicturePossible, whyDecode, nil
	case a.bad: // the second can't tell: it may well be a form neither knows
		return b.verdict()
	case b.bad && (a.why != whyUnsupported || format == picJPEG):
		return catalog.PicturePossible, whyDecode, nil
	}
	return a.verdict()
}

// judgePNG judges a PNG: its own checksums tell damage from a form that Go
// objects to.
func (s *Service) judgePNG(ctx context.Context, f *os.File, size int64, path string) (string, string, error) {
	bad, err := pngBadCRC(f, size)
	if err != nil {
		return "", "", err
	}
	if bad {
		return catalog.PictureDamaged, whyDecode, nil
	}
	d, err := decoded(s.decoder.DecodeGo(ctx, path))
	if err != nil {
		return "", "", err
	}
	return d.verdict()
}

// judgeHEIC judges an HEIC photo. The rules were only tried on photos
// damaged on purpose, so nothing here is more than possible damage.
func (s *Service) judgeHEIC(ctx context.Context, f *os.File, size int64, path string) (string, string, error) {
	bad, err := heicBad(f, size)
	if err != nil {
		return "", "", err
	}
	d, err := decoded(s.decoder.DecodeHEIF(ctx, path))
	if err != nil {
		return "", "", err
	}
	if bad {
		return catalog.PicturePossible, whys(whyDecode, d.bad, whyGap, true), nil
	}
	return d.verdict()
}

// judgeRAW judges a RAW file by the gaps in its data and its previews. The
// RAW picture itself isn't decoded, so nothing here is more than possible
// damage, and "ok" doesn't mean the RAW data is.
func (s *Service) judgeRAW(ctx context.Context, f *os.File, size int64, path string, format picFormat) (string, string, error) {
	gap, looked, err := rawGap(f, size, format)
	if err != nil {
		return "", "", err
	}
	err = s.decoder.DecodePreviews(ctx, path)
	noPreview := errors.Is(err, thumbs.ErrNoImage)
	if noPreview {
		err = nil
	}
	d, err := decoded(err)
	switch {
	case err != nil:
		return "", "", err
	case gap || d.bad:
		return catalog.PicturePossible, whys(whyPreview, d.bad, whyGap, gap), nil
	case noPreview && !looked:
		return catalog.PictureUnchecked, whyUnsupported, nil
	case noPreview || d.ok:
		return catalog.PictureOK, "", nil
	}
	return d.verdict()
}

// decoding is what one decoder said: ok, bad, or why it can't tell.
type decoding struct {
	ok, bad bool
	why     string
}

func decoded(err error) (decoding, error) {
	switch {
	case err == nil:
		return decoding{ok: true}, nil
	case errors.Is(err, context.Canceled):
	case errors.Is(err, thumbs.ErrUndecodable):
		return decoding{bad: true}, nil
	case errors.Is(err, thumbs.ErrTooLarge):
		return decoding{why: whyTooLarge}, nil
	case errors.Is(err, thumbs.ErrUnsupported):
		return decoding{why: whyUnsupported}, nil
	case errors.Is(err, thumbs.ErrCutShort):
		return decoding{why: whyTimeout}, nil
	}
	return decoding{}, err
}

// verdict is what one decoder's word alone is worth.
func (d decoding) verdict() (string, string, error) {
	switch {
	case d.ok:
		return catalog.PictureOK, "", nil
	case d.bad:
		return catalog.PicturePossible, whyDecode, nil
	}
	return catalog.PictureUnchecked, d.why, nil
}

// whys joins the reasons that apply.
func whys(a string, hasA bool, b string, hasB bool) string {
	switch {
	case hasA && hasB:
		return a + "," + b
	case hasA:
		return a
	}
	return b
}

// listEvery is how often a running check lists what it found since.
const listEvery = 5 * time.Second

// lister lists what a check found while it still runs.
type lister struct {
	r     *run
	dirty bool // something was found since
	last  time.Time
}

func (l *lister) due() bool { return l.dirty && time.Since(l.last) >= l.r.s.listEvery }

func (l *lister) list() error {
	if !l.dirty {
		return nil
	}
	s, r := l.r.s, l.r
	if err := s.listDamage(r.dbctx); err != nil {
		return err
	}
	found, err := r.c.stored(r)
	if err != nil {
		return err
	}
	if err := s.store(r.dbctx, r.c, found, &RunResult{StartedAt: r.res.StartedAt, FinishedAt: s.now()}); err != nil {
		return err
	}
	l.dirty, l.last = false, time.Now()
	return s.refresh(r.dbctx)
}

// pictureFindings lists the photos with a bad result, one finding per
// content, its copies in the archive included.
func pictureFindings(r *run) ([]Finding, error) {
	bad, err := r.s.db.PictureProblems(r.dbctx)
	if err != nil {
		return nil, err
	}
	if r.metas == nil && len(bad) > 0 {
		if r.metas, err = r.s.db.AssetMetas(r.dbctx); err != nil {
			return nil, err
		}
	}
	ingests := map[int64]*IngestRef{}
	var out []Finding
	for _, p := range bad {
		f := Finding{Key: p.SHA256, Folder: sessionFolder(p.RelPath), Possible: p.Check.Verdict == catalog.PicturePossible,
			Reason: p.Check.Detail, Detail: pictureDetail(p)}
		capture := r.captureOf(p.Asset)
		files, err := r.s.db.ArchiveFilesOf(r.dbctx, p.SHA256)
		if err != nil {
			return nil, err
		}
		for _, a := range files {
			m := Member{SHA256: p.SHA256, RelPath: a.RelPath, Size: a.Size, Kind: p.Kind, Capture: capture}
			if a.Primary {
				f.Members = slices.Insert(f.Members, 0, m)
			} else {
				f.Members = append(f.Members, m)
			}
		}
		if f.Ingest, err = r.ingestRef(p.FirstIngest, ingests); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// pictureDetail says what is wrong with photo p.
func pictureDetail(p catalog.Picture) string {
	why := strings.Split(p.Check.Detail, ",")
	gap := slices.Contains(why, whyGap)
	switch {
	case p.Check.Verdict == catalog.PictureDamaged:
		return "The picture can't be read all the way through."
	case p.Kind == media.KindRaw && gap && slices.Contains(why, whyPreview):
		return "Part of this RAW file is blank, and the preview inside it is damaged. The RAW picture itself wasn't opened."
	case p.Kind == media.KindRaw && gap:
		return "Part of this RAW file is blank, so part of the picture may be missing. The RAW picture itself wasn't opened."
	case p.Kind == media.KindRaw:
		return "The preview inside this RAW file is damaged. No blank gaps were found, but the RAW picture itself wasn't opened."
	case media.IsHEIF(p.RelPath) && slices.Contains(why, whyDecode):
		return "SD2NAS can't read this HEIC picture all the way through. Another app may still open it."
	}
	return "It opens, but part of the picture may be wrong."
}
