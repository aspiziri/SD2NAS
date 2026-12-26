package indexer

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archivefs"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// skipRules are what the listing leaves out, and the formats it indexes.
type skipRules struct {
	catalog.ArchiveSkipRules
	media media.Rules
}

func newSkipRules(rules media.Rules, entries []string) skipRules {
	return skipRules{ArchiveSkipRules: catalog.NewArchiveSkipRules(entries), media: rules}
}

// file reports whether a regular file named name is indexed, and its kind.
func (k skipRules) file(name string) (media.Kind, bool) {
	if k.File(name) {
		return "", false
	}
	return k.media.KindOf(name)
}

// reaches reports whether the listing could reach rel_path rel ("Archive/S/Output/x.JPG")
// under these rules; a catalog row it can't reach is left alone (never missing).
func (k skipRules) reaches(rel string) bool {
	parts := strings.Split(strings.TrimPrefix(rel, ArchiveDir+"/"), "/")
	for i, p := range parts {
		if i == len(parts)-1 {
			_, ok := k.file(p)
			return ok
		}
		if k.Dir(p, i+1) {
			return false
		}
	}
	return false
}

// file is the per-path value the pass carries.
type file struct {
	rel         string
	size, mtime int64
	kind        media.Kind
	sha, fp     string                // known content (a copy whose size and time match, or a move by fingerprint) / after reading
	editedFrom  *catalog.ArchiveEntry // the archived content this path held (its size or time changed, or a re-index)
	full        bool                  // sha was read from the whole file, not taken from the catalog
}

// sizeTime is a file's size and modified time (UnixNano); a move keeps both.
type sizeTime struct{ size, mtime int64 }

// scan is one pass's working state.
type scan struct {
	s       *Service
	ctx     context.Context
	r       *ScanResult
	skip    skipRules
	skipped map[string]bool // rels the listing didn't read: held, unreadable

	rereadBefore time.Time // zero: a normal pass; else files read before it are read again (a re-index)
	fresh        []file

	dbctx      context.Context                 // context.WithoutCancel(ctx): what was read is recorded
	byPath     map[string]catalog.ArchiveEntry // archived rows
	bySHA      map[string]catalog.ArchiveEntry // the same rows by hash
	copies     map[string]catalog.ArchiveCopy  // by rel_path
	keepCopy   map[string]bool                 // copy rows confirmed or written this pass
	seenCopies map[string]catalog.ArchiveCopy  // by sha: a copy of archived content seen this pass
	seen       map[string]bool                 // sha of archived rows accounted for this pass
	readOther  map[string]bool                 // rel_paths of archived rows read this pass with other content
	unread     map[sizeTime]bool               // size and listed time of files left unresolved though still there (held, unreadable, changing)
	unreadAt   map[string]bool                 // their rel_paths
	changed    []file
	damage     map[string]catalog.ArchiveDamage // by rel_path: known silent damage, live or not

	confirmed string          // the empty folder whose files the owner says are gone; "" = none
	look      archivefs.Look  // what is in the archive's folders now
	heldAt    map[string]bool // rel_paths of rows and copies left alone because their folder is empty
	heldSHA   map[string]bool // their content
}

// newScan builds the pass state; settings are read once, at the start of a pass.
func (s *Service) newScan(ctx context.Context, set catalog.Settings, r *ScanResult) (*scan, error) {
	entries, err := catalog.ParseArchiveSkip(set.ArchiveSkip)
	if err != nil {
		return nil, err
	}
	if r.Errors == nil {
		r.Errors = []string{}
	}
	r.log = s.log
	return &scan{s: s, ctx: ctx, r: r, skip: newSkipRules(s.rules, entries), skipped: map[string]bool{},
		dbctx:  context.WithoutCancel(ctx),
		byPath: map[string]catalog.ArchiveEntry{}, bySHA: map[string]catalog.ArchiveEntry{},
		copies: map[string]catalog.ArchiveCopy{}, keepCopy: map[string]bool{}, seenCopies: map[string]catalog.ArchiveCopy{},
		seen: map[string]bool{}, readOther: map[string]bool{}, unread: map[sizeTime]bool{}, unreadAt: map[string]bool{},
		damage: map[string]catalog.ArchiveDamage{},
		look:   s.look(r), heldAt: map[string]bool{}, heldSHA: map[string]bool{}}, nil
}

// held reports whether a promote is writing into directory rel.
func (s *Service) held(rel string) bool { return s.locks != nil && s.locks.NameHeld(rel) }

// walk lists dir (rel is its slash path, depth its depth below Archive/,
// 0 = Archive/ itself), handing each indexed file to found. Symlinks are
// never followed.
func (sc *scan) walk(dir, rel string, depth int) error {
	if depth > 0 {
		if err := sc.ctx.Err(); err != nil {
			return err
		}
		if depth == 1 {
			if err := sc.wait(); err != nil { // pause between session folders
				return err
			}
		}
		if sc.s.held(rel) {
			sc.skipped[rel] = true
			sc.r.BusyFolders++
			return nil
		}
		if depth == 1 {
			sc.s.progress(false, func(p *Progress) { p.Folder = rel })
		}
	}
	entries, err := sc.s.readDir(dir)
	if err != nil {
		if depth == 0 {
			return err
		}
		sc.r.errorf("%s: %v", rel, err)
		sc.skipped[rel] = true
		return nil
	}
	for _, e := range entries { // os.ReadDir sorts by name; a replacement must too
		name := e.Name()
		child := rel + "/" + name
		switch {
		case e.IsDir():
			if sc.skip.Dir(name, depth+1) {
				continue
			}
			if err := sc.walk(filepath.Join(dir, name), child, depth+1); err != nil {
				return err
			}
		case e.Type().IsRegular():
			kind, ok := sc.skip.file(name)
			if !ok {
				continue
			}
			info, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				sc.r.errorf("%s: %v", child, err)
				sc.skipped[child] = true
				continue
			}
			sc.found(file{rel: child, size: info.Size(), mtime: info.ModTime().UnixNano(), kind: kind})
		}
	}
	return nil
}
