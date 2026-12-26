package api

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
	"github.com/aspiziri/SD2NAS/internal/indexer"
	"github.com/aspiziri/SD2NAS/internal/ingest"
	"github.com/aspiziri/SD2NAS/internal/media/mediatest"
	"github.com/aspiziri/SD2NAS/internal/staging"
	"github.com/aspiziri/SD2NAS/internal/thumbs"
)

// fullServer serves ingest and staging (and, from Task 7, thumbnails) over
// a fresh catalog, with the committed SONY_A7IV card under a temp cards root.
type fullServer struct {
	s                    *Server
	card, photos, config string
	db                   *catalog.DB
	cache                *thumbs.Cache
	locks                *staging.Locks
	svc                  *staging.Service
	mgr                  *ingest.Manager
	idx                  *indexer.Service
	chk                  *checks.Service
	ops                  *archiveops.Engine
	busy                 *atomic.Bool // makes the indexer wait, as a running import or promote does
}

func newFullServer(t *testing.T) fullServer {
	t.Helper()
	cards, photos, config := t.TempDir(), t.TempDir(), t.TempDir()
	card, err := mediatest.CopyCard(filepath.Join("..", "..", "testdata"), "SONY_A7IV", cards)
	if err != nil {
		t.Fatal(err)
	}
	db, err := catalog.Open(filepath.Join(config, "sd2nas.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close catalog: %v", err)
		}
	})
	discard := slog.New(slog.DiscardHandler)
	locks := staging.NewLocks()
	var idx *indexer.Service // built below, before any import
	runner := ingest.NewRunner(ingest.Config{Catalog: db, PhotosRoot: photos, FreeSpace: plenty, Log: discard, Locks: locks,
		OutOfSight: func(ctx context.Context, a catalog.Asset) (bool, error) { return idx.OutOfSight(ctx, a) }})
	m := ingest.NewManager(runner, cards)
	m.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := m.Close(ctx); err != nil {
			t.Errorf("close manager: %v", err)
		}
	})
	s := New("test", nil)
	s.SetLogger(slog.New(slog.DiscardHandler))
	s.MountIngest(m, db, time.Minute)
	cache, err := thumbs.New(thumbs.Config{Dir: filepath.Join(config, "thumbs"), Log: discard})
	if err != nil {
		t.Fatal(err)
	}
	svc := staging.NewService(staging.Config{DB: db, PhotosRoot: photos, Locks: locks, Log: discard,
		Removed: func(shas []string) {
			for _, sha := range shas {
				if err := cache.Remove(sha); err != nil {
					t.Errorf("remove thumbnails of %s: %v", sha, err)
				}
			}
		}})
	s.MountStaging(svc) // s.Close closes svc
	s.MountForget(m, db, svc)
	s.MountThumbs(db, cache, photos)
	busy := new(atomic.Bool)
	f := fullServer{s: s, card: card, photos: photos, config: config, db: db, cache: cache, locks: locks, svc: svc, mgr: m, busy: busy}
	idx, err = indexer.New(indexer.Config{DB: db, PhotosRoot: photos, Locks: locks, Log: discard, Busy: busy.Load})
	if err != nil {
		t.Fatal(err)
	}
	f.idx = idx
	s.MountArchive(idx) // s.Close closes idx
	s.MountSettings(db, idx, photos)
	chk, err := checks.New(checks.Config{DB: db, PhotosRoot: photos, Log: discard, Busy: busy.Load, Held: locks.NameHeld,
		Lock: func(names []string) (func(), error) {
			return locks.TryLockSet(staging.HolderChecks, staging.LockSet{Names: names})
		}})
	if err != nil {
		t.Fatal(err)
	}
	f.chk = chk
	s.MountChecks(chk) // s.Close closes chk
	ops, err := archiveops.New(archiveops.Config{DB: db, PhotosRoot: photos, Log: discard, Held: locks.NameHeld,
		Lock: func(names []string) (func(), error) {
			return locks.TryLockSet(staging.HolderChanges, staging.LockSet{Names: names})
		},
		Scanning: func() bool { return idx.Status().Running != nil },
		Rewrite:  checks.RewriteFinding,
		Changed: func() {
			if err := chk.Refresh(context.Background()); err != nil {
				t.Errorf("refresh the checks: %v", err)
			}
		}}, checks.Actions(db, photos, nil)...)
	if err != nil {
		t.Fatal(err)
	}
	f.ops = ops
	s.MountChanges(ops)
	t.Cleanup(s.Close)
	return f
}
