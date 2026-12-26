// Package thumbs renders and caches the JPEG thumbnails (ThumbSize) and
// previews (PreviewSize) the web UI shows for staged files. JPEG, PNG, GIF
// and TIFF are decoded and resized in Go; HEIC/HEIF photos are decoded by
// libheif's heif-thumbnailer, RAW files give up their embedded preview
// through exiftool, and videos a frame at 1 s through ffmpeg.
// Results are cached under Config.Dir by content hash and size.
package thumbs

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/disintegration/imaging"

	"github.com/aspiziri/SD2NAS/internal/media"
)

// Longest edge, in pixels, of the two sizes the UI asks for.
const (
	ThumbSize   = 400
	PreviewSize = 1600
)

var (
	ErrBadSHA  = errors.New("thumbs: hash must be 64 lowercase hex digits")
	ErrBadSize = errors.New("thumbs: size must be ThumbSize or PreviewSize")
	ErrNoImage = errors.New("thumbs: the file has no embedded preview or video frame")
	ErrClosed  = errors.New("thumbs: cache closed")
	// ErrTooLarge means the image declares more than maxPixels pixels; it is
	// refused before decoding so that it cannot exhaust memory.
	ErrTooLarge = errors.New("thumbs: image has too many pixels to decode")
	// ErrUndecodable means the file's bytes (or a tool's output for it) are
	// corrupt, truncated or in an unsupported form. It is a property of the
	// file, not a fault of the server.
	ErrUndecodable = errors.New("thumbs: the file could not be decoded")
	// ErrRemembered wraps the error of an earlier render of the same file
	// (ErrUndecodable, ErrTooLarge or ErrNoImage), returned without trying
	// again until Remove forgets it.
	ErrRemembered = errors.New("thumbs: an earlier render of this file failed")
)

// maxFailures caps the remembered failures; the map is cleared when full.
// It is a var so a test can lower it.
var maxFailures = 10000

// maxPixels caps the pixels of any image decoded in Go (120 megapixels).
const maxPixels = 120_000_000

// Source is a file to render.
type Source struct {
	SHA256 string     // content hash: the cache key
	Path   string     // OS path of the file
	Kind   media.Kind // image, raw or video
}

// Config configures a Cache; zero values get the defaults.
type Config struct {
	Dir      string        // cache root, e.g. /config/thumbs (created if missing)
	Exiftool string        // command for RAW previews; default "exiftool"
	FFmpeg   string        // command for video frames; default "ffmpeg"
	HEIF     string        // command for HEIC/HEIF photos; default "heif-thumbnailer"
	Workers  int           // renders at once; default max(1, min(NumCPU, 4))
	Timeout  time.Duration // per render, from when it gets a worker slot; default 60 s
	Log      *slog.Logger  // default slog.Default()
}

// call is one render that any number of Get calls wait for.
type call struct {
	done    chan struct{} // closed when the render has finished
	err     error         // set before done is closed
	waiters int           // Get calls still waiting; guarded by Cache.mu
	cancel  context.CancelFunc
}

// Cache renders thumbnails on demand and keeps them on disk.
type Cache struct {
	cfg    Config
	sem    chan struct{} // one slot per running render
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup // running renders
	mu     sync.Mutex
	calls  map[string]*call // by destination path
	failed map[string]error // by sha: renders that failed for a reason of the file
	closed bool
	render func(ctx context.Context, src Source) (image.Image, error) // renderSource; tests replace it
	exif   *exifServer                                                // RAW previews; its process starts on first use
}

// New creates the cache directory and removes unfinished files a crash
// left behind.
func New(cfg Config) (*Cache, error) {
	if cfg.Dir == "" {
		return nil, errors.New("thumbs: Config.Dir is empty")
	}
	if cfg.Exiftool == "" {
		cfg.Exiftool = "exiftool"
	}
	if cfg.FFmpeg == "" {
		cfg.FFmpeg = "ffmpeg"
	}
	if cfg.HEIF == "" {
		cfg.HEIF = "heif-thumbnailer"
	}
	if cfg.Workers <= 0 {
		cfg.Workers = max(1, min(runtime.NumCPU(), 4))
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if err := os.MkdirAll(cfg.Dir, 0o777); err != nil {
		return nil, fmt.Errorf("thumbnail cache: %w", err)
	}
	removed, err := removeTemps(cfg.Dir)
	if removed > 0 {
		cfg.Log.Info("removed unfinished thumbnails", "count", removed)
	}
	if err != nil {
		return nil, fmt.Errorf("thumbnail cache: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Cache{cfg: cfg, sem: make(chan struct{}, cfg.Workers), ctx: ctx, cancel: cancel, calls: map[string]*call{}, failed: map[string]error{}}
	c.render = c.renderSource
	c.exif = newExifServer(cfg.Exiftool, cfg.Log)
	return c, nil
}

// removeTemps deletes *.tmp files below dir.
func removeTemps(dir string) (int, error) {
	n := 0
	var errs []error
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".tmp") {
			if err := os.Remove(p); err != nil {
				errs = append(errs, err)
			} else {
				n++
			}
		}
		return nil
	})
	return n, errors.Join(append(errs, err)...)
}

// ValidSHA reports whether s is 64 lowercase hex digits, the only form
// that is ever turned into a cache path.
func ValidSHA(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

func (c *Cache) path(sha string, size int) string {
	return filepath.Join(c.cfg.Dir, sha[:2], fmt.Sprintf("%s-%d.jpg", sha, size))
}

// Remove deletes sha's cached thumbnail and preview (a culled or forgotten
// file, Decision 12) and forgets a failed render of it. A render still
// running for sha may write its file afterwards; that one stays until the
// cache is cleared.
func (c *Cache) Remove(sha string) error {
	if !ValidSHA(sha) {
		return ErrBadSHA
	}
	c.mu.Lock()
	delete(c.failed, sha)
	c.mu.Unlock()
	var errs []error
	for _, size := range []int{ThumbSize, PreviewSize} {
		if err := os.Remove(c.path(sha, size)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Get returns the path of src's cached JPEG at size, rendering it first
// when needed. Concurrent calls for the same file and size share one
// render, which is cancelled only once every caller has gone. At most
// Workers renders run at once. A render that failed for a reason of the
// file is remembered by sha, for both sizes: later calls return its error
// wrapped in ErrRemembered until Remove(sha). A render that failed because
// the file moved away meanwhile is answered as fs.ErrNotExist instead, and
// not remembered.
func (c *Cache) Get(ctx context.Context, src Source, size int) (string, error) {
	if !ValidSHA(src.SHA256) {
		return "", fmt.Errorf("%w: %q", ErrBadSHA, src.SHA256)
	}
	if size != ThumbSize && size != PreviewSize {
		return "", fmt.Errorf("%w: %d", ErrBadSize, size)
	}
	dst := c.path(src.SHA256, size)
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("thumbnail cache: %w", err)
	}

	cl, err := c.join(src, size, dst)
	if err != nil {
		return "", err
	}
	if cl == nil {
		return dst, nil
	}
	select {
	case <-cl.done:
		if cl.err != nil {
			return "", cl.err
		}
		return dst, nil
	case <-ctx.Done():
		c.mu.Lock()
		cl.waiters--
		if cl.waiters == 0 {
			// Nobody wants it any more: stop the render, and let the next
			// Get start afresh instead of joining a cancelled one.
			cl.cancel()
			if c.calls[dst] == cl {
				delete(c.calls, dst)
			}
		}
		c.mu.Unlock()
		return "", ctx.Err()
	}
}

// join returns the running render of dst, started if there is none, with
// the caller among its waiters. It is nil when dst was rendered since the
// caller looked: run writes the file before it drops the call.
func (c *Cache) join(src Source, size int, dst string) (*call, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if err := c.failed[src.SHA256]; err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRemembered, err)
	}
	cl := c.calls[dst]
	if cl == nil {
		if _, err := os.Stat(dst); err == nil {
			return nil, nil
		}
		// The timeout starts in generate, once the render has a worker
		// slot: time spent queued behind other renders doesn't count.
		rctx, cancel := context.WithCancel(c.ctx)
		cl = &call{done: make(chan struct{}), cancel: cancel}
		c.calls[dst] = cl
		c.wg.Add(1)
		go c.run(rctx, cl, src, size, dst)
	}
	cl.waiters++
	return cl, nil
}

func (c *Cache) run(ctx context.Context, cl *call, src Source, size int, dst string) {
	defer c.wg.Done()
	err := c.generateRecovered(ctx, src, size, dst)
	cl.cancel()
	c.mu.Lock()
	if c.calls[dst] == cl {
		delete(c.calls, dst)
	}
	if fileFault(err) {
		if len(c.failed) >= maxFailures {
			clear(c.failed)
		}
		c.failed[src.SHA256] = err
	}
	c.mu.Unlock()
	cl.err = err
	close(cl.done)
}

// fileFault reports whether err is a property of the file, which another
// render would only repeat: ErrUndecodable, ErrTooLarge or ErrNoImage, and
// not cut short by a timeout or a cancel.
func fileFault(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return errors.Is(err, ErrUndecodable) || errors.Is(err, ErrTooLarge) || errors.Is(err, ErrNoImage)
}

// generateRecovered runs generate and turns a panic into an error, so that a
// malformed file cannot take the process down. Decoding runs on this
// goroutine; the parallel resize goroutines inside imaging are not covered.
// generate's deferred release of the worker slot runs while unwinding.
func (c *Cache) generateRecovered(ctx context.Context, src Source, size int, dst string) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%s: render panicked: %v", src.Path, p)
			c.cfg.Log.Error("thumbnail render panicked", "path", src.Path, "panic", p, "stack", string(debug.Stack()))
		}
	}()
	return c.generate(ctx, src, size, dst)
}

func (c *Cache) generate(ctx context.Context, src Source, size int, dst string) error {
	before, err := os.Stat(src.Path)
	if err != nil {
		return err // fs.ErrNotExist reaches the caller as is
	}
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.sem }()
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout) // the per-render timeout
	defer cancel()
	img, err := c.render(ctx, src)
	if err != nil {
		err = fmt.Errorf("%s: %w", src.Path, err)
		if fileFault(err) {
			// Shift, Move or Promote may have renamed the file while the
			// render waited for a slot, so that the tool failed on a path
			// that is gone. That is no fault of the file: answer as a
			// missing file, which run doesn't remember.
			if moveErr := moved(src.Path, before); moveErr != nil {
				return moveErr
			}
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return err // cancelled or timed out while decoding in Go
	}
	return writeJPEG(dst, imaging.Fit(img, size, size, imaging.Lanczos), quality(size))
}

// moved returns nil while path still names the file that was there
// (before). Otherwise it returns an error that wraps fs.ErrNotExist when
// the file is gone or another file has taken its place, or the error of
// a stat that failed for another reason.
func moved(path string, before fs.FileInfo) error {
	now, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(before, now) || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("%s: %w (another file took its place while its thumbnail was rendering)", path, fs.ErrNotExist)
	}
	return nil
}

func quality(size int) int {
	if size == ThumbSize {
		return 80
	}
	return 85
}

// writeJPEG encodes img to a temporary file next to dst and renames it
// into place, so a reader never sees a half-written thumbnail.
func writeJPEG(dst string, img image.Image, quality int) (err error) {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(dst)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if rmErr := os.Remove(f.Name()); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
				err = errors.Join(err, rmErr)
			}
		}
	}()
	if err = jpeg.Encode(f, img, &jpeg.Options{Quality: quality}); err != nil {
		return errors.Join(err, f.Close())
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}

// renderSource decodes src into an upright image of any size.
func (c *Cache) renderSource(ctx context.Context, src Source) (image.Image, error) {
	switch src.Kind {
	case media.KindImage:
		if media.IsHEIF(src.Path) {
			return c.heifImage(ctx, src.Path)
		}
		return decodeImage(src.Path)
	case media.KindRaw:
		return c.rawPreview(ctx, src.Path)
	case media.KindVideo:
		return c.videoFrame(ctx, src.Path)
	}
	return nil, fmt.Errorf("no renderer for kind %q", src.Kind)
}

// decodeImage opens path, rejects images over maxPixels from their header
// alone, and then decodes it upright.
func decodeImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := checkPixels(f); err != nil {
		return nil, undecodable(err)
	}
	img, err := imaging.Decode(f, imaging.AutoOrientation(true))
	if err != nil {
		return nil, undecodable(err)
	}
	return img, nil
}

// undecodable marks a decoder error as ErrUndecodable. ErrTooLarge keeps
// its own meaning.
func undecodable(err error) error {
	if errors.Is(err, ErrTooLarge) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUndecodable, err)
}

// checkPixels reads r's image header, returns ErrTooLarge when it declares
// more than maxPixels pixels, and seeks r back to the start. Every decode of
// an untrusted image in this package goes through it first.
func checkPixels(r io.ReadSeeker) error {
	cfg, _, err := image.DecodeConfig(r)
	if err != nil {
		return err
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return fmt.Errorf("%w: %dx%d", ErrTooLarge, cfg.Width, cfg.Height)
	}
	_, err = r.Seek(0, io.SeekStart)
	return err
}

// Close cancels running renders, waits for them, stops exiftool (at most
// 1 s, then it is killed), and makes later Gets fail with ErrClosed.
func (c *Cache) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	c.wg.Wait()
	c.exif.close()
}
