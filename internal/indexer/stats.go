package indexer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// Stats is the archive index page: the Status and the numbers behind it.
type Stats struct {
	Status
	Files          int                    `json:"files"`
	Bytes          int64                  `json:"bytes"`
	Copies         int                    `json:"copies"`
	Imported       int                    `json:"imported"`
	MissingFiles   []catalog.MissingFile  `json:"missing_files"` // <= 50, never null
	Ignored        int                    `json:"ignored"`       // missing files the owner ignored
	IgnoredFiles   []catalog.MissingFile  `json:"ignored_files"` // <= 50, never null
	Recent         []catalog.RecentFolder `json:"recent"`        // <= 5, never null
	RescanAt       string                 `json:"rescan_at"`     // "03:00"
	BackupDir      string                 `json:"backup_dir"`    // effective
	SkipRules      []string               `json:"skip_rules"`    // effective archive_skip entries, never null
	ArchivePath    string                 `json:"archive_path"`  // OS path of Archive/
	ArchivePresent bool                   `json:"archive_present"`
}

// ChangeList is the "changed since indexed" list.
type ChangeList struct {
	Version  uint64                  `json:"version"`
	Changes  []catalog.ArchiveChange `json:"changes"` // <= 500, never null
	Total    int                     `json:"total"`
	LatestID int64                   `json:"latest_id"`
}

const (
	maxMissingShown = 50
	maxRecentShown  = 5
	maxChangesShown = 500
)

// Stats returns the numbers for the archive index page. It works after Close.
func (s *Service) Stats(ctx context.Context) (Stats, error) {
	st := Stats{Status: s.Status()} // first: its version is the one the page is told
	c, err := s.db.ArchiveCounts(ctx)
	if err != nil {
		return Stats{}, err
	}
	st.Files, st.Bytes, st.Copies, st.Imported = c.Files, c.Bytes, c.Copies, c.Imported
	st.Changed, st.Missing, st.Ignored = c.Changed, c.Missing, c.Ignored
	if st.MissingFiles, err = s.db.MissingFiles(ctx, maxMissingShown); err != nil {
		return Stats{}, err
	}
	if st.IgnoredFiles, err = s.db.IgnoredFiles(ctx, maxMissingShown); err != nil {
		return Stats{}, err
	}
	if st.Recent, err = s.db.RecentArchiveFolders(ctx, maxRecentShown); err != nil {
		return Stats{}, err
	}
	if st.MissingFiles == nil {
		st.MissingFiles = []catalog.MissingFile{}
	}
	if st.IgnoredFiles == nil {
		st.IgnoredFiles = []catalog.MissingFile{}
	}
	if st.Recent == nil {
		st.Recent = []catalog.RecentFolder{}
	}
	set, err := s.db.Settings(ctx)
	if err != nil {
		return Stats{}, err
	}
	st.RescanAt = set.Strings()[catalog.KeyArchiveRescanAt]
	if st.SkipRules, err = catalog.ParseArchiveSkip(set.ArchiveSkip); err != nil {
		return Stats{}, err
	}
	if st.SkipRules == nil {
		st.SkipRules = []string{}
	}
	st.BackupDir = s.BackupDir(set)
	st.ArchivePath = filepath.Join(s.photosRoot, ArchiveDir)
	_, statErr := os.Stat(st.ArchivePath)
	st.ArchivePresent = statErr == nil
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		s.log.Warn("archive folder unreadable", "path", st.ArchivePath, "err", statErr)
	}
	return st, nil
}

// Changes returns the "changed since indexed" list (at most 500, oldest
// first). It works after Close.
func (s *Service) Changes(ctx context.Context) (ChangeList, error) {
	l := ChangeList{Version: s.Status().Version} // first, as in Stats
	var err error
	if l.Changes, l.Total, l.LatestID, err = s.db.ArchiveChanges(ctx, maxChangesShown); err != nil {
		return ChangeList{}, err
	}
	if l.Changes == nil {
		l.Changes = []catalog.ArchiveChange{}
	}
	return l, nil
}

// Folders lists the archive folders depth levels below Archive/ with their
// indexed files (catalog.ArchiveFolders). It works after Close.
func (s *Service) Folders(ctx context.Context, depth int) ([]catalog.ArchiveFolder, error) {
	return s.db.ArchiveFolders(ctx, depth)
}

// Accept clears the changes with id <= upTo and returns how many. It is
// ErrClosed after Close.
func (s *Service) Accept(ctx context.Context, upTo int64) (int, error) {
	var n int
	err := s.change(ctx, "count archive changes after accept", func() (err error) {
		if upTo < 1 {
			return fmt.Errorf("indexer: accept up to %d: want a positive id", upTo)
		}
		n, err = s.db.AcceptArchiveChanges(ctx, upTo)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// Ignore records that missing file sha was deleted on purpose
// (catalog.IgnoreMissing). It is ErrClosed after Close.
func (s *Service) Ignore(ctx context.Context, sha string) error {
	return s.change(ctx, "count missing files after ignore", func() error { return s.db.IgnoreMissing(ctx, sha) })
}

// Unignore makes ignored file sha missing again (catalog.UnignoreMissing).
// It is ErrClosed after Close.
func (s *Service) Unignore(ctx context.Context, sha string) error {
	return s.change(ctx, "count missing files after un-ignore", func() error { return s.db.UnignoreMissing(ctx, sha) })
}

// change runs write, an owner's change to the catalog, then reloads the
// counts and tells the pages (a new Version). It is ErrClosed after Close.
func (s *Service) change(ctx context.Context, what string, write func() error) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.wg.Add(1) // Close waits, so the catalog is not closed under the write
	s.mu.Unlock()
	defer s.wg.Done()

	if err := write(); err != nil {
		return err
	}
	// The write has committed: a failed count refresh is logged, not
	// answered, and the next pass or change counts again.
	if err := s.refreshCounts(context.WithoutCancel(ctx)); err != nil {
		s.log.Error(what, "err", err)
	}
	s.mu.Lock()
	s.status.Version++
	s.reportLocked(true)
	s.mu.Unlock()
	return nil
}
