package checks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// Unsupported formats (MYPR-652): photos and videos under Archive/ in
// formats SD2NAS doesn't index, which no other check covers. They aren't in
// the catalog, so this lists the folders itself, by the archive scan's
// rules for what to skip. It opens no file and offers Dismiss only.
const CheckUnsupported = "unsupported_formats"

const unsupportedReason = "unsupported"

func unsupportedCheck() *check {
	return &check{id: CheckUnsupported, title: "Unsupported formats", lists: true, grouped: true, run: runUnsupported}
}

// unsupportedSamples is how many of a folder's files a finding names;
// maxUnreadAt how many unread folders a run does.
const (
	unsupportedSamples = 3
	maxUnreadAt        = 5
)

// formatWalk is one run's walk.
type formatWalk struct {
	r     *run
	skip  catalog.ArchiveSkipRules
	found map[string]*Finding // by key
	media bool                // it saw a photo or video, in any format
	// unread are the folders that couldn't be listed, or not in full.
	unread []string
}

// runUnsupported lists a finding per folder and extension. A folder that
// can't be read doesn't fail the run: it is named in the result, and what
// was found in it before stays listed.
func runUnsupported(r *run) ([]Finding, error) {
	set, err := r.s.db.Settings(r.dbctx)
	if err != nil {
		return nil, err
	}
	entries, err := catalog.ParseArchiveSkip(set.ArchiveSkip)
	if err != nil {
		return nil, err
	}
	w := &formatWalk{r: r, skip: catalog.NewArchiveSkipRules(entries), found: map[string]*Finding{}}
	r.phase(PhaseFolders, 0)
	if err := w.dir(ArchiveDir, 0); err != nil {
		return nil, err
	}
	if err := r.s.archiveThere(); err != nil { // it went away meanwhile
		return nil, err
	}
	r.phase(PhaseChecking, 0)
	r.res.UnreadFolders, r.res.UnreadAt = len(w.unread), w.unread[:min(len(w.unread), maxUnreadAt)]
	old, err := r.s.unsupportedFindings(r.dbctx)
	if err != nil {
		return nil, err
	}
	if !w.media {
		if err := r.s.neverHadMedia(r.dbctx, old); err != nil {
			return nil, err
		}
	}
	w.keepUnread(old)
	var out []Finding
	for _, key := range slices.Sorted(maps.Keys(w.found)) {
		out = append(out, *w.found[key])
	}
	return out, nil
}

// dir lists folder rel, depth levels below Archive/ (0 = Archive/ itself).
// As in the archive scan, symbolic links aren't followed.
func (w *formatWalk) dir(rel string, depth int) error {
	if err := w.r.wait(); err != nil {
		return err
	}
	s := w.r.s
	entries, err := s.readDir(s.abs(rel))
	switch {
	case err != nil && depth == 0:
		return fmt.Errorf("Archive/ can't be read: %w", err)
	case err != nil:
		w.cantRead(rel, err)
		return nil
	}
	w.r.step(rel)
	for _, e := range entries {
		name := e.Name()
		switch {
		case e.IsDir():
			if w.skip.Dir(name, depth+1) {
				continue
			}
			if err := w.dir(rel+"/"+name, depth+1); err != nil {
				return err
			}
		case e.Type().IsRegular() && !w.skip.File(name):
			w.r.res.Checked++
			if _, ok := s.rules.KindOf(name); ok {
				w.media = true
			} else if f, ok := s.rules.Unsupported(name); ok {
				w.media = true
				w.file(rel, e, f)
			}
		}
	}
	return nil
}

// file adds e, a file of folder dir in format fm, to its finding.
func (w *formatWalk) file(dir string, e os.DirEntry, fm media.Format) {
	var size int64
	info, err := e.Info()
	switch {
	case errors.Is(err, fs.ErrNotExist): // gone since it was listed
		return
	case err != nil: // it is there, its size isn't known
		if !slices.Contains(w.unread, dir) {
			w.cantRead(dir, err)
		}
	default:
		size = info.Size()
	}
	key := dir + "\n" + fm.Ext
	f := w.found[key]
	if f == nil {
		f = &Finding{Key: key, Folder: dir, Group: fm.Ext, Reason: unsupportedReason, Detail: w.r.s.formatNote(fm), Members: []Member{}}
		w.found[key] = f
	}
	f.Total++
	f.Bytes += size
	if len(f.Samples) < unsupportedSamples {
		f.Samples = append(f.Samples, Member{RelPath: dir + "/" + e.Name(), Size: size, Kind: fm.Kind})
	}
}

func (w *formatWalk) cantRead(rel string, err error) {
	w.unread = append(w.unread, rel)
	w.r.s.log.Warn("unsupported formats: a folder can't be read", "path", rel, "err", err)
}

// neverHadMedia is an error when Archive/ had photos or videos before, by
// the index or by old, the findings of an earlier run. A walk that sees none
// then has probably seen the empty mount point of a share that isn't
// mounted, and must not clear the list. Missing files count: the archive
// scan, which runs first at night, has marked them all by now.
func (s *Service) neverHadMedia(ctx context.Context, old []Finding) error {
	c, err := s.db.ArchiveCounts(ctx)
	if err != nil {
		return err
	}
	if len(old) > 0 || c.Files+c.Missing+c.Ignored > 0 {
		return errors.New("SD2NAS found no photos or videos in Archive/, but there were some before. Is the photos share mounted?")
	}
	return nil
}

// keepUnread keeps old, the findings of an earlier run, for the folders this
// one couldn't read and those inside them.
func (w *formatWalk) keepUnread(old []Finding) {
	for _, f := range old {
		if w.found[f.Key] == nil && slices.ContainsFunc(w.unread, func(dir string) bool {
			return f.Folder == dir || strings.HasPrefix(f.Folder, dir+"/")
		}) {
			w.found[f.Key] = &f
		}
	}
}

// unsupportedFindings are the stored findings, open and dismissed.
func (s *Service) unsupportedFindings(ctx context.Context) ([]Finding, error) {
	var out []Finding
	for _, state := range []string{catalog.FindingOpen, catalog.FindingDismissed} {
		rows, _, err := s.db.Findings(ctx, CheckUnsupported, state, -1) // -1: all
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			f, err := decodeFinding(row)
			if err != nil {
				return nil, err
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// dropSupported drops the findings of formats SD2NAS indexes by now: an
// update added them, and the list shouldn't say otherwise until the next run.
func (s *Service) dropSupported(ctx context.Context) error {
	ff, err := s.unsupportedFindings(ctx)
	if err != nil {
		return err
	}
	var ids []int64
	for _, f := range ff {
		if _, ok := s.rules.KindOf("x." + f.Group); ok {
			ids = append(ids, f.ID)
		}
	}
	return s.db.DropFindings(ctx, CheckUnsupported, ids)
}

// formatNote says what a format is: "Panasonic RAW", or "TIFF photo. SD2NAS
// indexes .tif, but not this spelling."
func (s *Service) formatNote(f media.Format) string {
	if _, ok := s.rules.KindOf("x." + f.Same); f.Same == "" || !ok {
		return f.Name
	}
	return fmt.Sprintf("%s. SD2NAS indexes .%s, but not this spelling.", f.Name, f.Same)
}
