package checks

import (
	"context"
	"errors"
	"fmt"
	"io"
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
// an older one are redone. 2: a TIFF with its colour planes apart isn't
// damaged because the decoders object to it. The other results of 1 stand
// (keepPictures).
const pictureDecoder = 2

// keepPictures takes the results of version 1 over that version 2 would
// repeat, so that an update doesn't read every photo again: all but those
// that list a photo because a decoder objects to it.
func (s *Service) keepPictures(ctx context.Context) error {
	return s.db.KeepPictureChecks(ctx, 1, pictureDecoder, whyDecode)
}

// PictureDecoder reads a photo's picture all the way through. Each method
// returns nil when it could, or an error wrapping one of the errors thumbs
// says decoding returns. ErrUnavailable fails the run; for any other error the
// photo is skipped.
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
	whyTimeout     = "timeout"     // a decoder took too long or died: the next run tries again
)

// damagedPicturesCheck decodes every photo once per content hash. That
// takes hours the first time, so each result is stored as it comes: a
// paused, stopped or timed-out run goes on where it was, and what it found
// is listed while it runs. It changes no file.
func damagedPicturesCheck() *check {
	return &check{id: CheckDamagedPictures, title: "Damaged pictures", headers: true, decodes: true,
		options: []option{{key: "minutes", def: 120, min: 10, max: 1440}},
		run:     runDamagedPictures, stored: pictureFindings,
		coverage: func(ctx context.Context, db *catalog.DB) (Coverage, error) {
			n, err := db.PictureCoverage(ctx, pictureDecoder)
			return Coverage{Files: n.Photos, Checked: n.Checked, Unchecked: n.Unchecked, Skipped: n.Skipped, Disk: n.Disk}, err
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
	n, err := r.s.db.PictureCoverage(r.dbctx, pictureDecoder)
	if err != nil {
		return nil, err
	}
	r.phaseFrom(PhaseDecoding, n.Checked, n.Photos)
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

// maxFailed photos skipped in a row end a run: the disk is probably gone, and
// each try can take it a minute.
const maxFailed = 10

// checkPictures checks the photos of todo until the run's time is up. Time
// spent paused, or waiting for an import or promote, doesn't count. A photo
// an error keeps from being checked is skipped: the next run comes to it
// after those never tried, so it holds up no other.
func (r *run) checkPictures(todo []catalog.Picture, l *lister) error {
	end := r.s.now().Add(time.Duration(r.intOpt("minutes")) * time.Minute)
	failed := 0 // in a row
	for i, p := range todo {
		held := r.s.now()
		if err := r.wait(); err != nil {
			return err
		}
		end = end.Add(r.s.now().Sub(held))
		if !r.s.now().Before(end) {
			// With only stopped decoders left to try again, all is read.
			r.res.TimeUp = slices.ContainsFunc(todo[i:], func(p catalog.Picture) bool { return p.Check.Decoder < pictureDecoder })
			return nil
		}
		if l.due() {
			if err := l.list(); err != nil {
				return err
			}
		}
		read, skip, err := r.checkPicture(p, l)
		if err != nil {
			return err
		}
		if skip != nil {
			r.s.log.Warn("damaged pictures: photo skipped", "path", p.RelPath, "err", skip)
			if err := r.s.db.SkipPicture(r.dbctx, p.SHA256, r.s.now()); err != nil {
				return err
			}
		}
		switch {
		case skip == nil && read:
			failed = 0
		case skip == nil || errors.Is(skip, fs.ErrPermission): // no sign of trouble with the disk
		default:
			if failed++; failed == maxFailed {
				return fmt.Errorf("%d photos in a row couldn't be read or decoded, so the run ended. Check that the disk is available. The last one was %s: %w",
					failed, p.RelPath, skip)
			}
		}
	}
	return nil
}

// checkPicture checks photo p on the first of its files that holds the
// content it should, and stores the result. That result is about the
// content, so a file is read in full first: one that doesn't match its hash
// is recorded as silent damage and says nothing about the photo. read says
// that a file was read; skip is the error that kept p from being checked,
// nil also when its files are gone, being changed or damaged.
func (r *run) checkPicture(p catalog.Picture, l *lister) (read bool, skip, err error) {
	files, err := r.s.db.ArchiveFilesOf(r.dbctx, p.SHA256)
	if err != nil {
		return false, nil, err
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
		if f.Damaged || r.s.held != nil && r.s.held(f.RelPath) {
			continue
		}
		r.at(f.RelPath)
		st, fault, err := r.readPicture(f, l)
		if err != nil {
			return false, nil, err
		}
		if st != readNot {
			r.res.Checked++
		}
		read = read || fault == nil && st != readNot
		verdict, why := "", ""
		if fault == nil && st == readSame {
			if verdict, why, fault, err = r.judgeFile(f, l); err != nil {
				return false, nil, err
			}
		}
		if verdict == "" {
			if skip == nil {
				skip = fault
			}
			continue
		}
		if err := r.s.db.PutPictureCheck(r.dbctx, catalog.PictureCheck{SHA256: p.SHA256, Decoder: pictureDecoder,
			CheckedAt: r.s.now(), Verdict: verdict, Detail: why, Stopped: slices.Contains(strings.Split(why, ","), whyTimeout)}); err != nil {
			return false, nil, err
		}
		if p.Check.Decoder < pictureDecoder { // else it counted as done before
			r.step(f.RelPath)
		}
		return true, nil, nil
	}
	return read, skip, nil // none can be read now: the next run tries again
}

// readPicture reads f in full. fault is an error that kept it from being
// read; err ends the run.
func (r *run) readPicture(f catalog.ArchiveFile, l *lister) (st readState, fault, err error) {
	st, found, err := r.s.readFile(r.ctx, f)
	switch {
	case errors.Is(err, errUnreadable):
		return readNot, err, nil
	case err != nil:
		return readNot, nil, err
	case st == readDamaged:
		l.dirty = true
		if found == "" {
			fault = errors.New("a disk error")
		}
	case st == readNot:
		fault, err = r.missing(f)
	}
	return st, fault, err
}

// missing says why f isn't there as catalogued: nil when it went away or was
// changed, which is the indexer's; fault when that can't be told; err when
// all of Archive/ is gone.
func (r *run) missing(f catalog.ArchiveFile) (fault, err error) {
	switch r.s.look(onDisk{rel: f.RelPath, size: f.Size, mtime: f.Mtime}, true) {
	case unfitGone:
		return nil, r.s.archiveThere()
	case unfitUnread:
		_, fault = os.Lstat(r.s.abs(f.RelPath))
	}
	return fault, nil
}

// judgeFile judges the photo in f, which was just read and holds the content
// it should. No verdict: f says nothing now, because of fault or because it
// was changed or damaged meanwhile.
func (r *run) judgeFile(f catalog.ArchiveFile, l *lister) (verdict, why string, fault, err error) {
	verdict, why, fault = r.s.judgePicture(r.ctx, r.s.abs(f.RelPath), f.Kind)
	switch {
	case r.ctx.Err() != nil:
		return "", "", nil, r.ctx.Err()
	case errors.Is(fault, thumbs.ErrUnavailable):
		return "", "", nil, fault
	case !r.s.present(onDisk{rel: f.RelPath, size: f.Size, mtime: f.Mtime}, true):
		fault, err = r.missing(f)
		return "", "", fault, err
	case fault == nil && verdict != catalog.PictureDamaged && verdict != catalog.PicturePossible,
		fault != nil && !diskError(fault):
		return verdict, why, fault, nil
	}
	// Was that the photo, or the disk giving out since it was read?
	st, again, err := r.readPicture(f, l)
	if err != nil || again != nil || st != readSame {
		return "", "", again, err
	}
	if fault != nil { // the disk, but it passed
		return "", "", fault, nil
	}
	l.dirty = true
	r.s.log.Warn("picture damaged", "path", f.RelPath, "verdict", verdict, "why", why)
	return verdict, why, nil, nil
}

// judgePicture reads the photo at path all the way through and returns a
// verdict (catalog.Picture…) with the reasons for it. An error isn't about
// the picture.
func (s *Service) judgePicture(ctx context.Context, path string, kind media.Kind) (verdict, why string, err error) {
	file, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil {
		return "", "", err
	}
	size := fi.Size()
	f := stoppable{ctx, file}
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

// stoppable is a reader that a stop of the run ends, so that no scan of a
// large file holds it up.
type stoppable struct {
	ctx context.Context
	r   io.ReaderAt
}

func (s stoppable) ReadAt(b []byte, off int64) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.r.ReadAt(b, off)
}

// judgeImage judges a JPEG, TIFF or GIF. Go decodes it only when something
// is wrong, or first for TIFF and GIF, which ffmpeg knows less well.
func (s *Service) judgeImage(ctx context.Context, f io.ReaderAt, size int64, path string, format picFormat) (string, string, error) {
	var (
		gap, odd      bool
		err           error
		first, second = s.decoder.DecodeStrict, s.decoder.DecodeGo
	)
	switch format {
	case picJPEG:
		gap, err = jpegGap(f, size)
	case picTIFF:
		gap, odd, err = tiffGap(f, size)
		first, second = second, first
	case picGIF:
		first, second = second, first
	}
	if err != nil {
		return "", "", err
	}
	decode := func(by func(context.Context, string) error) (decoding, error) {
		d, err := decoded(by(ctx, path))
		if d.bad && odd { // it may well be a form the decoder doesn't know
			d = decoding{why: whyUnsupported}
		}
		return d, err
	}
	a, err := decode(first)
	if err != nil {
		return "", "", err
	}
	if a.why == whyTooLarge || a.ok && !gap {
		return a.verdict()
	}
	b, err := decode(second)
	if err != nil {
		return "", "", err
	}
	// A listed photo is tried again when one of the two never had its say.
	stopped := a.why == whyTimeout || b.why == whyTimeout
	switch {
	case a.bad && (b.bad || gap) || b.bad && gap:
		return catalog.PictureDamaged, whys(whyDecode, a.bad || b.bad, whyGap, gap), nil
	case gap:
		return catalog.PicturePossible, whys(whyGap, true, whyTimeout, stopped), nil
	case format != picJPEG && b.ok: // Go's TIFF and GIF decoders know fewer forms
		return catalog.PictureOK, "", nil
	case a.bad && b.ok:
		return catalog.PicturePossible, whyDecode, nil
	case a.bad: // the second can't tell: it may well be a form neither knows
		return b.verdict()
	case b.bad && (a.why != whyUnsupported || format == picJPEG):
		return catalog.PicturePossible, whys(whyDecode, true, whyTimeout, stopped), nil
	}
	return a.verdict()
}

// judgePNG judges a PNG: its own checksums tell damage from a form that Go
// objects to.
func (s *Service) judgePNG(ctx context.Context, f io.ReaderAt, size int64, path string) (string, string, error) {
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
func (s *Service) judgeHEIC(ctx context.Context, f io.ReaderAt, size int64, path string) (string, string, error) {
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
func (s *Service) judgeRAW(ctx context.Context, f io.ReaderAt, size int64, path string, format picFormat) (string, string, error) {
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
