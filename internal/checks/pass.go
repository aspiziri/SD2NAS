package checks

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// abs is rel (slash-separated, below the photos root) as a filesystem path.
func (s *Service) abs(rel string) string {
	return filepath.Join(s.photos, filepath.FromSlash(rel))
}

// metaBatch is how many asset_meta rows the header pass writes per transaction.
const metaBatch = 500

// readHeaders is the header pass: every archived asset without an
// asset_meta row from the current reader is read once. A file that is gone,
// or whose size or modified time is no longer what the catalog holds, is
// left for the indexer (its content may have changed): it isn't read, so it
// is never reported for content it no longer has. What was read is stored
// metaBatch rows at a time, and also when the run stops. A file an older
// reader read keeps that row, in use, until it is read again (readAsset).
// r.metas holds every row afterwards.
func (r *run) readHeaders() error {
	todo, err := r.s.db.MetaToRead(r.dbctx, headerReader)
	if err != nil {
		return err
	}
	r.phase(PhaseHeaders, len(todo))
	var batch []catalog.AssetMeta
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := r.s.db.PutAssetMetas(r.dbctx, batch)
		batch = batch[:0]
		return err
	}
	// Damage it met is listed by itself, also when the run stops.
	done := func(err error) error { return errors.Join(err, flush(), r.s.listDamage(r.dbctx)) }
	kept := 0
	for _, a := range todo {
		if err := r.wait(); err != nil {
			return done(err)
		}
		m, st, err := r.readAsset(a)
		if err != nil {
			return done(err)
		}
		r.step(a.RelPath)
		if st == headerKept {
			kept++
		}
		if st != headerRead {
			continue
		}
		m.ReadAt = r.s.now()
		batch = append(batch, m)
		r.res.Read++
		if len(batch) >= metaBatch {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := done(nil); err != nil {
		return err
	}
	if kept > 0 {
		r.s.log.Warn("files whose headers the next run tries again", "check", r.c.id, "files", kept)
	}
	r.metas, err = r.s.db.AssetMetas(r.dbctx)
	return err
}

// headerState is what reading a file's header came to.
type headerState int

const (
	headerRead    headerState = iota
	headerGone                // gone, or no longer what the catalog lists: the indexer's
	headerKept                // it can't be read now, but was before: the next run tries again
	headerDamaged             // it was read before and is damaged now: recorded as Silent damage
)

// readAsset reads the header of archived asset a. A file read before can't
// suddenly be broken or lose its date while it holds the same content, so
// one that seems so is read in full, as Silent damage does it. If it is
// damaged the owner sees that at once, and if not, what the header says
// now counts. An error of the disk is looked into the same way, but not
// after maxFailed in a row: then the disk is probably gone, not the file.
func (r *run) readAsset(a catalog.Asset) (catalog.AssetMeta, headerState, error) {
	m, h, st := r.s.readHeaderOf(a)
	if st != headerRead {
		return m, st, nil
	}
	disk := h.Failed != nil && diskError(h.Failed)
	if disk {
		r.diskErrs++
	} else {
		r.diskErrs = 0
	}
	old, err := r.s.db.AssetMetaOf(r.dbctx, a.SHA256)
	if errors.Is(err, catalog.ErrNotFound) {
		return m, headerRead, nil
	}
	if err != nil {
		return m, headerKept, err
	}
	worse := old.Problem == catalog.ProblemNone && (m.Problem != catalog.ProblemNone || hasCapture(old) && !hasCapture(m))
	if h.Failed == nil && !worse {
		return m, headerRead, nil
	}
	full := readNot
	if h.Failed == nil || disk && r.diskErrs <= maxFailed {
		if r.s.held == nil || !r.s.held(a.RelPath) {
			full, err = r.s.verify(r.ctx, catalog.ArchiveFile{RelPath: a.RelPath, SHA256: a.SHA256, Size: a.Size, Mtime: a.Mtime})
			if err != nil && !errors.Is(err, errUnreadable) {
				return m, headerKept, err
			}
		}
	}
	switch full {
	case readDamaged:
		return m, headerDamaged, nil
	case readSame:
		if m, h, st = r.s.readHeaderOf(a); st != headerRead || h.Failed == nil {
			return m, st, nil
		}
	}
	r.s.log.Warn("a file's header can't be read again; keeping what is known", "path", a.RelPath, "err", h.Detail)
	return m, headerKept, nil
}

// readHeaderOf reads a's header as it is now: headerRead, also when it
// failed or the file is broken, or headerGone.
func (s *Service) readHeaderOf(a catalog.Asset) (catalog.AssetMeta, header, headerState) {
	p := s.abs(a.RelPath)
	m := catalog.AssetMeta{SHA256: a.SHA256, Reader: headerReader}
	var h header
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return m, h, headerGone
	case err != nil:
		h = failed("It can't be read: %v", err)
	case !fi.Mode().IsRegular() || fi.Size() != a.Size || fi.ModTime().UnixNano() != a.Mtime:
		return m, h, headerGone
	default:
		if h, err = s.header(p); err != nil { // errGone
			return m, h, headerGone
		}
	}
	m.Problem, m.Detail, m.ExpectedSize = h.Problem, h.Detail, h.Expected
	if m.Problem == catalog.ProblemNone {
		readMeta(p, a.Kind, &m)
	}
	return m, h, headerRead
}

// readMeta reads what the metadata checks need from a file that isn't
// broken: an image's EXIF (capture time and its zone, camera, size,
// Software, GPS time), a video's container header (capture time, size,
// duration). A file whose metadata can't be read keeps empty fields: it has
// no date, which is what the bad-dates check looks for.
func readMeta(p string, kind media.Kind, m *catalog.AssetMeta) {
	if kind == media.KindVideo {
		v, err := media.ReadVideoMeta(p)
		if err != nil {
			return
		}
		m.Width, m.Height, m.Duration = v.Width, v.Height, v.Duration
		m.Camera = strings.TrimSpace(v.Make + " " + v.Model)
		if !v.CreationTime.IsZero() {
			m.CaptureTime, m.CaptureSource = wallClock(v.CreationTime.In(time.Local)), string(media.SourceMvhd)
		}
		return
	}
	if !exifFormat(p) {
		return
	}
	x, err := media.ReadExif(p)
	if err != nil {
		return
	}
	m.Camera, m.Software, m.Width, m.Height = x.Camera, x.Software, x.Width, x.Height
	if !x.DateTime.IsZero() {
		m.CaptureTime, m.CaptureSource = wallClock(x.DateTime), string(media.SourceExif)
		if _, ok := media.OffsetZone(x.OffsetTime); ok {
			m.TZOffset = x.OffsetTime
		}
	}
	m.GPSTime = wallClock(x.GPSTime)
}

// exifFormat reports whether SD2NAS can read EXIF from the file: not PNG or
// GIF (they carry none) and not CR3 (goexif can't reach it).
func exifFormat(p string) bool {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(p), ".")) {
	case "png", "gif", "cr3":
		return false
	}
	return true
}

// wallClock drops sub-second precision (capture_time is stored to the second).
func wallClock(t time.Time) time.Time { return t.Truncate(time.Second) }
