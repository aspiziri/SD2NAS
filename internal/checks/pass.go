package checks

import (
	"context"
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
// reader read keeps that row, in use, until it is read again: one that can't
// be read now, or reads worse than before, is tried again by the next run.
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
	unread := 0
	for _, a := range todo {
		if err := r.wait(); err != nil {
			return errors.Join(err, flush())
		}
		m, ok, err := r.s.readAsset(r.dbctx, a)
		if err != nil {
			return errors.Join(err, flush())
		}
		r.step(a.RelPath)
		if !ok {
			unread++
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
	if err := flush(); err != nil {
		return err
	}
	if unread > 0 {
		r.s.log.Warn("files whose headers the next run tries again", "check", r.c.id, "files", unread)
	}
	r.metas, err = r.s.db.AssetMetas(r.dbctx)
	return err
}

// readAsset reads the file of archived asset a. ok is false when the file
// is gone or no longer matches the catalog, or can't be read now but was
// read before.
func (s *Service) readAsset(ctx context.Context, a catalog.Asset) (catalog.AssetMeta, bool, error) {
	p := s.abs(a.RelPath)
	before, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return catalog.AssetMeta{}, false, nil
	}
	if err == nil && (!before.Mode().IsRegular() || before.Size() != a.Size || before.ModTime().UnixNano() != a.Mtime) {
		return catalog.AssetMeta{}, false, nil
	}
	m := catalog.AssetMeta{SHA256: a.SHA256, Reader: headerReader}
	var h header
	if err != nil {
		h = failed("It can't be read: %v", err)
	} else if h, err = readHeader(p); errors.Is(err, errGone) {
		return catalog.AssetMeta{}, false, nil
	} else if err != nil {
		return catalog.AssetMeta{}, false, err
	}
	m.Problem, m.Detail, m.ExpectedSize = h.Problem, h.Detail, h.Expected
	if m.Problem == catalog.ProblemNone {
		readMeta(p, a.Kind, &m)
	}
	old, err := s.db.AssetMetaOf(ctx, a.SHA256)
	if errors.Is(err, catalog.ErrNotFound) {
		return m, true, nil
	}
	if err != nil {
		return catalog.AssetMeta{}, false, err
	}
	// The same content can't break or lose its date: the disk failed just
	// there. (A reader that learns to see a new problem has to tell the two
	// apart here.)
	broke := old.Problem == catalog.ProblemNone && m.Problem != catalog.ProblemNone
	if h.Failed || broke || m.Problem == catalog.ProblemNone && hasCapture(old) && !hasCapture(m) {
		s.log.Warn("a file's header can't be read again; keeping what is known", "path", a.RelPath, "err", h.Detail)
		return catalog.AssetMeta{}, false, nil
	}
	return m, true, nil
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
