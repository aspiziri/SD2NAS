package checks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

type env struct {
	t      *testing.T
	s      *Service
	db     *catalog.DB
	photos string
	busy   atomic.Bool
	held   atomic.Value // string: a path prefix reported as held
	gone   []string     // shas passed to Removed
	now    time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, photos: t.TempDir(), now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)}
	e.held.Store("")
	db, err := catalog.Open(filepath.Join(t.TempDir(), "sd2nas.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	e.db = db
	if err := os.MkdirAll(filepath.Join(e.photos, "Archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.s = e.service()
	return e
}

func (e *env) service() *Service {
	e.t.Helper()
	s, err := New(Config{DB: e.db, PhotosRoot: e.photos,
		Busy: e.busy.Load,
		Held: func(rel string) bool {
			h := e.held.Load().(string)
			return h != "" && strings.HasPrefix(rel, h)
		},
		Removed: func(shas []string) { e.gone = append(e.gone, shas...) },
		Now:     func() time.Time { return e.now }, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		e.t.Fatal(err)
	}
	s.idleEvery = 5 * time.Millisecond
	e.t.Cleanup(s.Close)
	return s
}

func shaOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// write puts content at photos/rel with a whole-second mtime and returns the path.
func (e *env) write(rel string, content []byte) string {
	e.t.Helper()
	p := filepath.Join(e.photos, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, content, 0o644); err != nil {
		e.t.Fatal(err)
	}
	mt := time.Unix(e.now.Add(-time.Hour).Unix(), 0)
	if err := os.Chtimes(p, mt, mt); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) mtime(rel string) int64 {
	e.t.Helper()
	fi, err := os.Lstat(filepath.Join(e.photos, filepath.FromSlash(rel)))
	if err != nil {
		e.t.Fatal(err)
	}
	return fi.ModTime().UnixNano()
}

// archive writes content at rel and indexes it as an archived asset (firstIngest 0 = none).
func (e *env) archive(rel string, content []byte, firstIngest int64) string {
	e.t.Helper()
	e.write(rel, content)
	sha := shaOf(content)
	kind, ok := media.DefaultRules().KindOf(rel)
	if !ok {
		e.t.Fatalf("%s is not a media file", rel)
	}
	a := catalog.Asset{SHA256: sha, Size: int64(len(content)), Kind: kind, State: catalog.StateArchived, RelPath: rel,
		Mtime: e.mtime(rel), FirstIngest: firstIngest, UpdatedAt: e.now}
	if err := e.db.IndexAsset(e.t.Context(), a, "", e.now); err != nil {
		e.t.Fatal(err)
	}
	return sha
}

// copyOf writes content at rel and records it as an archive copy of sha.
func (e *env) copyOf(sha, rel string, content []byte) {
	e.t.Helper()
	e.write(rel, content)
	c := catalog.ArchiveCopy{RelPath: rel, SHA256: sha, Size: int64(len(content)), Mtime: e.mtime(rel), CheckedAt: e.now}
	if err := e.db.PutArchiveCopy(e.t.Context(), c); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) exists(rel string) bool {
	_, err := os.Lstat(filepath.Join(e.photos, filepath.FromSlash(rel)))
	return err == nil
}

// run runs check id now and waits for it.
func (e *env) run(id string) Summary {
	e.t.Helper()
	if ok, err := e.s.Run(id); err != nil || !ok {
		e.t.Fatalf("run %s = %v, %v", id, ok, err)
	}
	ctx, cancel := context.WithTimeout(e.t.Context(), 10*time.Second)
	defer cancel()
	if err := e.s.Wait(ctx); err != nil {
		e.t.Fatal(err)
	}
	sum, err := e.s.Summary(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return sum
}

func (e *env) findings(id, state string) []Finding {
	e.t.Helper()
	ff, _, err := e.s.Findings(e.t.Context(), id, state)
	if err != nil {
		e.t.Fatal(err)
	}
	return ff
}

func (e *env) asset(sha string) catalog.Asset {
	e.t.Helper()
	a, err := e.db.AssetBySHA(e.t.Context(), sha)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

// purge purges quarantined files ids and returns the result.
func (e *env) purge(ids []int64) PurgeResult {
	e.t.Helper()
	if err := e.s.Purge(e.t.Context(), ids); err != nil {
		e.t.Fatal(err)
	}
	return e.purgeResult()
}

// purgeResult waits for the purge and returns its result.
func (e *env) purgeResult() PurgeResult {
	e.t.Helper()
	if err := e.s.Wait(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
	l, err := e.s.Quarantined(e.t.Context())
	if err != nil || l.LastPurge == nil {
		e.t.Fatalf("last purge = %+v, %v", l.LastPurge, err)
	}
	return *l.LastPurge
}
