package checks

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// abs is rel (slash-separated, below the photos root) as a filesystem path.
func (s *Service) abs(rel string) string {
	return filepath.Join(s.photos, filepath.FromSlash(rel))
}

// readHeaders is the header pass: every archived asset without an
// asset_meta row from the current reader is read once. A file that is gone,
// or whose size or modified time is no longer what the catalog holds, is
// left for the indexer (its content may have changed): it isn't read, so it
// is never reported for content it no longer has. r.metas holds every row
// afterwards.
func (r *run) readHeaders() error {
	assets, err := r.s.db.ArchivedAssets(r.dbctx)
	if err != nil {
		return err
	}
	metas, err := r.s.db.AssetMetas(r.dbctx)
	if err != nil {
		return err
	}
	var todo []catalog.Asset
	for _, a := range assets {
		if m, ok := metas[a.SHA256]; !ok || m.Reader < headerReader {
			todo = append(todo, a)
		}
	}
	r.phase(PhaseHeaders, len(todo))
	for _, a := range todo {
		if err := r.wait(); err != nil {
			return err
		}
		m, ok, err := r.s.readAsset(a)
		if err != nil {
			return err
		}
		r.step(a.RelPath)
		if !ok {
			continue
		}
		m.ReadAt = r.s.now()
		if err := r.s.db.PutAssetMeta(r.dbctx, m); err != nil {
			return err
		}
		metas[a.SHA256] = m
		r.res.Read++
	}
	r.metas = metas
	return nil
}

// readAsset reads the file of archived asset a. ok is false when the file
// is gone or no longer matches the catalog.
func (s *Service) readAsset(a catalog.Asset) (catalog.AssetMeta, bool, error) {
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
		h = unreadable("It can't be read: %v", err)
	} else if h, err = readHeader(p); errors.Is(err, errGone) {
		return catalog.AssetMeta{}, false, nil
	} else if err != nil {
		return catalog.AssetMeta{}, false, err
	}
	m.Problem, m.Detail, m.ExpectedSize = h.Problem, h.Detail, h.Expected
	return m, true, nil
}
