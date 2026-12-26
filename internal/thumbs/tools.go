package thumbs

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/disintegration/imaging"
)

// maxToolOutput caps what is read from exiftool, ffmpeg or
// heif-thumbnailer: a full-size JpgFromRaw of a 61 MP body is ~20 MB and
// ~27 MB as base64. It is a var so a test can lower it.
var maxToolOutput = 128 << 20

// errTooLarge is wrapped by runTool when the output passes maxToolOutput.
var errTooLarge = errors.New("output is larger than the cap")

// capBuffer keeps up to max bytes and drops the rest, so a chatty tool is
// never blocked on a full pipe.
type capBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (b *capBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room < len(p) {
		b.overflow = true
		if room > 0 {
			b.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

// runTool runs name with args (never through a shell) and returns stdout.
// The context's deadline kills it. Its stderr goes into the error, or is
// logged when it exits 0.
func (c *Cache) runTool(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, msg, err := c.execTool(ctx, name, args...)
	if err == nil && msg != "" {
		c.cfg.Log.Warn("tool wrote to stderr", "tool", filepath.Base(name), "args", args, "stderr", msg)
	}
	return out, err
}

// execTool is runTool, but returns the stderr of a tool that exits 0.
func (c *Cache) execTool(ctx context.Context, name string, args ...string) (out []byte, msg string, err error) {
	tool := filepath.Base(name)
	cmd := exec.CommandContext(ctx, name, args...)
	stdout := &capBuffer{max: maxToolOutput}
	stderr := &capBuffer{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = 5 * time.Second // don't hang on pipes held open by a killed tool's children
	err = cmd.Run()
	msg = strings.TrimSpace(stderr.buf.String())
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, "", fmt.Errorf("%s: %w", tool, ctxErr)
	}
	if err != nil {
		// A tool that ran and exited non-zero rejected the file. A missing
		// binary or a failure to start is not the file's fault.
		switch {
		case errors.As(err, new(*exec.ExitError)):
			err = fmt.Errorf("%w: %w", ErrUndecodable, err)
		case cmd.Process == nil:
			err = fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if msg != "" {
			return nil, "", fmt.Errorf("%s: %w: %s", tool, err, msg)
		}
		return nil, "", fmt.Errorf("%s: %w", tool, err)
	}
	if stdout.overflow {
		return nil, "", fmt.Errorf("%s: %w (%d bytes)", tool, errTooLarge, maxToolOutput)
	}
	return stdout.buf.Bytes(), msg, nil
}

// decodeUntrusted decodes image bytes a tool produced, refusing images over
// maxPixels from the header before decoding. It does not auto-orient.
func decodeUntrusted(data []byte) (image.Image, error) {
	r := bytes.NewReader(data)
	if err := checkPixels(r); err != nil {
		return nil, undecodable(err)
	}
	img, err := imaging.Decode(r)
	if err != nil {
		return nil, undecodable(err)
	}
	return img, nil
}

// rawPreview returns the RAW file's embedded preview (falling back to
// JpgFromRaw), turned upright with the RAW's own Orientation tag.
func (c *Cache) rawPreview(ctx context.Context, path string) (image.Image, error) {
	for _, tag := range []string{"PreviewImage", "JpgFromRaw"} {
		out, err := c.exiftool(ctx, path, "-json", "-b", "-n", "-Orientation", "-"+tag)
		if err != nil {
			return nil, err
		}
		var res []map[string]any
		if err := json.Unmarshal(out, &res); err != nil {
			return nil, fmt.Errorf("%w: exiftool output: %w", ErrUndecodable, err)
		}
		if len(res) != 1 {
			return nil, fmt.Errorf("%w: exiftool output: %d results, want 1", ErrUndecodable, len(res))
		}
		if msg, _ := res[0]["Error"].(string); msg != "" {
			return nil, fmt.Errorf("exiftool: %w: %s", ErrUndecodable, msg)
		}
		enc, _ := res[0][tag].(string) // absent when the file has no such image
		if enc == "" {
			continue
		}
		b64, ok := strings.CutPrefix(enc, "base64:")
		if !ok {
			return nil, fmt.Errorf("%w: exiftool output: %s is not base64 binary", ErrUndecodable, tag)
		}
		data, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, fmt.Errorf("%w: exiftool output: %s: %w", ErrUndecodable, tag, err)
		}
		img, err := decodeUntrusted(data) // no auto-orientation: the RAW's tag rules
		if err != nil {
			return nil, fmt.Errorf("decode embedded %s: %w", tag, err)
		}
		o, _ := res[0]["Orientation"].(float64) // -n makes it a number; absent means upright
		return orient(img, int(o)), nil
	}
	return nil, ErrNoImage
}

// exiftool runs exiftool with opts for path and returns its stdout. It goes
// through the long-lived -stay_open process, except for a path the argfile
// can't carry: one with a line break, or a relative one, which without
// "--" could read as an option (exiftool ignores -execute after "--", so a
// request can't use it). Those get a process of their own, as before.
func (c *Cache) exiftool(ctx context.Context, path string, opts ...string) ([]byte, error) {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n") {
		return c.runTool(ctx, c.cfg.Exiftool, append(opts, "--", path)...)
	}
	args := append(append([]string{"-charset", "filename=utf8"}, opts...), path)
	out, msg, err := c.exif.run(ctx, args)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("exiftool: %w", err)
		}
		return nil, err
	}
	if msg != "" {
		// exiftool -stay_open keeps going after a file it can't read, so
		// its "Error:" line (or stderr without any answer) stands in for a
		// one-shot run's failing exit status.
		if strings.Contains(msg, "Error: File not found") {
			// Moved or deleted since generate looked: not the file's fault,
			// so not to be remembered.
			return nil, fmt.Errorf("exiftool: %w: %s", fs.ErrNotExist, msg)
		}
		if strings.Contains(msg, "Error: Error opening file") {
			// Unreadable (permissions, I/O): a fault the owner can fix, as
			// os.Open's EACCES is for a JPEG, so not to be remembered.
			return nil, fmt.Errorf("exiftool: %w: %s", fs.ErrPermission, msg)
		}
		if len(bytes.TrimSpace(out)) == 0 || hasErrorLine(msg) {
			return nil, fmt.Errorf("exiftool: %w: %s", ErrUndecodable, msg)
		}
		c.cfg.Log.Warn("tool wrote to stderr", "tool", filepath.Base(c.cfg.Exiftool), "args", args, "stderr", msg)
	}
	return out, nil
}

// hasErrorLine reports whether exiftool's stderr reports an error (rather
// than only warnings) for the file.
func hasErrorLine(msg string) bool {
	for _, l := range strings.Split(msg, "\n") {
		if strings.HasPrefix(l, "Error: ") {
			return true
		}
	}
	return false
}

// videoFrame returns the frame at 1 s, or at 0 s for a clip shorter than
// that. Past the end of a short clip, ffmpeg 6.x exits 0 and writes
// nothing, while ffmpeg 7+ exits non-zero ("Nothing was written into
// output file"), so either result at 1 s means: try 0 s. ffmpeg applies
// rotation metadata itself. The "file:" prefix stops a path from being
// read as a protocol.
func (c *Cache) videoFrame(ctx context.Context, path string) (image.Image, error) {
	var first error // the failure at 1 s, reported with the one at 0 s
	for _, at := range []string{"1", "0"} {
		out, err := c.runTool(ctx, c.cfg.FFmpeg, "-nostdin", "-hide_banner", "-loglevel", "error",
			"-ss", at, "-i", "file:"+path, "-frames:v", "1", "-an", "-sn", "-dn",
			"-f", "image2pipe", "-c:v", "mjpeg", "-q:v", "2", "pipe:1")
		if err != nil {
			// A cancelled or timed-out render, runaway output or a missing
			// ffmpeg is not a short clip: don't run ffmpeg again.
			if at == "1" && ctx.Err() == nil && !errors.Is(err, errTooLarge) && !errors.Is(err, exec.ErrNotFound) {
				first = err
				continue
			}
			if first != nil {
				return nil, errors.Join(first, err)
			}
			return nil, err
		}
		if len(out) == 0 {
			continue
		}
		img, err := decodeUntrusted(out)
		if err != nil {
			return nil, fmt.Errorf("decode video frame: %w", err)
		}
		return img, nil
	}
	if first != nil {
		return nil, errors.Join(ErrNoImage, first) // still errors.Is ErrNoImage
	}
	return nil, ErrNoImage
}

// heifImage decodes an HEIC/HEIF photo with heif-thumbnailer (libheif):
// the full primary image (-p: never the small thumbnail a file may embed),
// fitted in PreviewSize and turned upright by the file's irot/imir
// transforms, as a PNG. Go has no HEVC decoder, and an iPhone HEIC is a
// grid of HEVC tiles with no JPEG preview to extract. The EXIF Orientation
// is not applied on top: in HEIF the transforms rotate the image. The tool
// only writes to a file, so the PNG goes to a temporary file in the cache
// directory, which New clears of any a crash leaves behind.
func (c *Cache) heifImage(ctx context.Context, path string) (image.Image, error) {
	f, remove, err := c.tempFile("heif-*.png.tmp")
	if err != nil {
		return nil, err
	}
	defer remove()
	tmp := f.Name()
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("thumbnail cache: %w", err)
	}
	// "--" ends the options, so a path that starts with "-" stays a path.
	if _, err := c.runTool(ctx, c.cfg.HEIF, "-s", strconv.Itoa(PreviewSize), "-p", "--", path, tmp); err != nil {
		return nil, err
	}
	tool := filepath.Base(c.cfg.HEIF)
	if fi, err := os.Stat(tmp); err != nil {
		return nil, fmt.Errorf("%s output: %w", tool, err)
	} else if fi.Size() > int64(maxToolOutput) {
		return nil, fmt.Errorf("%s: %w (%d bytes)", tool, errTooLarge, maxToolOutput)
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		return nil, fmt.Errorf("%s output: %w", tool, err)
	}
	img, err := decodeUntrusted(data) // libheif has already turned it upright
	if err != nil {
		return nil, fmt.Errorf("decode %s output: %w", tool, err)
	}
	return img, nil
}

// orient turns img upright for EXIF orientation o (1-8; anything else is
// returned as is), the same way imaging.AutoOrientation does.
func orient(img image.Image, o int) image.Image {
	switch o {
	case 2:
		return imaging.FlipH(img)
	case 3:
		return imaging.Rotate180(img)
	case 4:
		return imaging.FlipV(img)
	case 5:
		return imaging.Transpose(img)
	case 6:
		return imaging.Rotate270(img)
	case 7:
		return imaging.Transverse(img)
	case 8:
		return imaging.Rotate90(img)
	}
	return img
}

// MissingTools describes each external tool that can't be found.
func (c *Cache) MissingTools() []string {
	var out []string
	for _, t := range []struct{ cmd, what string }{
		{c.cfg.Exiftool, "RAW thumbnails"},
		{c.cfg.FFmpeg, "video thumbnails"},
		{c.cfg.HEIF, "HEIC thumbnails"},
	} {
		if _, err := exec.LookPath(t.cmd); err != nil {
			out = append(out, fmt.Sprintf("%s not found: %s are unavailable", filepath.Base(t.cmd), t.what))
		}
	}
	return out
}
