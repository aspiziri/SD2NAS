package checks

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// duplicatesCheck: the same content at more than one archive path (the
// indexer's archive_copies). The asset's own path is the suggested keep;
// nothing is preselected (the owner picks which folder keeps its copies).
func duplicatesCheck() *check {
	return &check{id: CheckDuplicates, title: "Exact duplicates", act: actDuplicate, run: runDuplicates}
}

func runDuplicates(r *run) ([]Finding, error) {
	db := r.s.db
	counts, err := db.ArchiveCounts(r.dbctx)
	if err != nil {
		return nil, err
	}
	copies, err := db.ArchiveCopies(r.dbctx)
	if err != nil {
		return nil, err
	}
	bySHA := map[string][]catalog.ArchiveCopy{}
	for _, c := range copies {
		if c.AssetState == catalog.StateArchived {
			bySHA[c.SHA256] = append(bySHA[c.SHA256], c)
		}
	}
	shas := slices.Sorted(func(yield func(string) bool) {
		for sha := range bySHA {
			if !yield(sha) {
				return
			}
		}
	})
	assets, err := db.AssetsByHash(r.dbctx, shas)
	if err != nil {
		return nil, err
	}
	r.res.Checked = counts.Files
	r.phase(PhaseChecking, len(shas))
	sessions := sessionCache{s: r.s, known: map[string]bool{}}
	var out []Finding
	for _, sha := range shas {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		a, ok := assets[sha]
		if !ok || a.State != catalog.StateArchived || !strings.HasPrefix(a.RelPath, catalog.ArchiveRoot) {
			continue
		}
		r.step(a.RelPath)
		f := Finding{Key: sha, Reason: "copies"}
		f.Members = append(f.Members, Member{SHA256: sha, RelPath: a.RelPath, Size: a.Size, Kind: a.Kind, Keep: true})
		for _, c := range bySHA[sha] {
			f.Members = append(f.Members, Member{SHA256: sha, RelPath: c.RelPath, Size: c.Size, Kind: a.Kind})
			f.Bytes += c.Size
		}
		var folders []string
		for _, m := range f.Members {
			folders = append(folders, sessionFolder(m.RelPath))
			if sessions.captureOne(m.RelPath) {
				f.CaptureOne = true
			}
		}
		slices.Sort(folders)
		f.Folder = strings.Join(slices.Compact(folders), "\n")
		out = append(out, f)
	}
	return out, nil
}

// sessionCache remembers which folders hold a Capture One session.
type sessionCache struct {
	s     *Service
	known map[string]bool
}

// captureOne reports whether rel's session folder (or a folder between it
// and rel) holds a .cosessiondb: Capture One shows a removed file as offline.
func (c sessionCache) captureOne(rel string) bool {
	for dir := path.Dir(rel); dir != ArchiveDir && dir != "." && dir != "/"; dir = path.Dir(dir) {
		has, ok := c.known[dir]
		if !ok {
			entries, err := os.ReadDir(c.s.abs(dir))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				c.s.log.Warn("look for a Capture One session", "dir", dir, "err", err)
			}
			for _, e := range entries {
				if strings.EqualFold(filepath.Ext(e.Name()), ".cosessiondb") {
					has = true
					break
				}
			}
			c.known[dir] = has
		}
		if has {
			return true
		}
	}
	return false
}

// brokenCheck: files whose header pass found them empty, cut short or
// unreadable. Nothing is preselected: removing one doesn't bring the
// photo back.
func brokenCheck() *check {
	return &check{id: CheckBroken, title: "Broken files", headers: true, act: actCull, run: runBroken}
}

func runBroken(r *run) ([]Finding, error) {
	assets, err := r.s.db.ArchivedAssets(r.dbctx)
	if err != nil {
		return nil, err
	}
	r.res.Checked = len(assets)
	r.phase(PhaseChecking, 0)
	ingests := map[int64]*IngestRef{}
	var out []Finding
	for _, a := range assets {
		m, ok := r.metas[a.SHA256]
		if !ok || m.Problem == catalog.ProblemNone {
			continue
		}
		f := Finding{Key: a.SHA256, Folder: sessionFolder(a.RelPath), Reason: m.Problem, Detail: m.Detail,
			ExpectedSize: m.ExpectedSize, Bytes: a.Size,
			Members: []Member{{SHA256: a.SHA256, RelPath: a.RelPath, Size: a.Size, Kind: a.Kind}}}
		if a.FirstIngest != 0 {
			ref, ok := ingests[a.FirstIngest]
			if !ok {
				in, err := r.s.db.Ingest(r.dbctx, a.FirstIngest)
				switch {
				case errors.Is(err, catalog.ErrNotFound):
				case err != nil:
					return nil, err
				default:
					card := in.CardLabel
					if card == "" {
						card = path.Base(filepath.ToSlash(in.CardPath))
					}
					ref = &IngestRef{ID: in.ID, Card: card, At: in.StartedAt, Gone: !in.ForgottenAt.IsZero()}
				}
				ingests[a.FirstIngest] = ref
			}
			f.Ingest = ref
		}
		out = append(out, f)
	}
	return out, nil
}
