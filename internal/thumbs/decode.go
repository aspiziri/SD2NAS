package thumbs

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/disintegration/imaging"
)

// Reading a photo all the way through, for the damaged pictures check
// (MYPR-652). Nothing is rendered or cached, and these don't take one of
// the thumbnails' worker slots: the check reads one file at a time, and
// must not hold up the pictures somebody is looking at.
//
// Each returns nil when it read the whole picture, else an error wrapping
//   - ErrUndecodable: the decoder objects to the data;
//   - ErrUnsupported, ErrTooLarge or ErrCutShort: it can't tell;
//   - ErrNoImage: the RAW file has no preview;
//   - ErrUnavailable: SD2NAS can't decode now, whatever the file.
//
// Any other error is one that reading or decoding this file met, and says
// nothing about the picture.

var (
	// ErrUnsupported means the decoder doesn't know this form of picture.
	ErrUnsupported = errors.New("thumbs: the picture's format is not supported")
	// ErrCutShort means a decoder took longer than Config.Timeout, or was
	// killed or died.
	ErrCutShort = errors.New("thumbs: the decoder was stopped before it finished")
	// ErrUnavailable means a tool can't be started or the cache folder can't
	// be written: no file can be decoded until that is fixed.
	ErrUnavailable = errors.New("SD2NAS's picture decoders can't run")
)

// ffmpegPixels is the limit ffmpeg gets. It rounds the sides up to whole
// blocks before it compares, so it must be above maxPixels; checkPixels
// enforces that one.
const ffmpegPixels = maxPixels / 10 * 11

// DecodeStrict decodes the picture in the file at path (JPEG, TIFF or GIF:
// its first frame) with ffmpeg, which reports every error in the data
// instead of hiding it. Only its exit status counts: it prints warnings
// about good files too.
func (c *Cache) DecodeStrict(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	head := make([]byte, 4)
	_, err = io.ReadFull(f, head)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	jpg := err == nil && head[0] == 0xFF && head[1] == 0xD8
	switch {
	case err == io.EOF || err == io.ErrUnexpectedEOF:
		err = fmt.Errorf("%w: too short to be a picture", ErrUndecodable)
	case err == nil && jpg && otherCoding(f):
		err = errOtherCoding
	case err == nil:
		err = onlyTooLarge(checkPixels(f))
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	// The format is named rather than guessed from the file's name, and a %
	// in the name isn't a sequence number.
	var input []string
	switch {
	case jpg:
		input = []string{"-f", "image2", "-pattern_type", "none", "-c:v", "mjpeg"}
	case string(head) == "GIF8":
		input = []string{"-f", "gif"}
	case string(head) == "II*\x00" || string(head) == "MM\x00*":
		input = []string{"-f", "image2", "-pattern_type", "none", "-c:v", "tiff"}
	default:
		return fmt.Errorf("%w: not a JPEG, TIFF or GIF", ErrUnsupported)
	}
	args := append([]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-xerror", "-threads", "1",
		"-err_detect", "explode", "-max_pixels", strconv.Itoa(ffmpegPixels)}, input...)
	out, err := c.runDecoder(ctx, c.cfg.FFmpeg, append(args, "-i", "file:"+path,
		"-frames:v", "1", "-an", "-sn", "-dn", "-progress", "pipe:1", "-f", "null", "-")...)
	switch {
	case err != nil && errors.Is(err, ErrUndecodable) && strings.Contains(err.Error(), "Not yet implemented in FFmpeg"):
		return fmt.Errorf("%w: %s", ErrUnsupported, err)
	case err != nil:
		return err
	case !bytes.Contains(out, []byte("frame=1\n")):
		return fmt.Errorf("ffmpeg: %w: no picture came out", ErrUndecodable)
	}
	return nil
}

var errOtherCoding = fmt.Errorf("%w: an arithmetic-coded or hierarchical JPEG", ErrUnsupported)

// otherCoding reports whether the JPEG f is coded in a way neither ffmpeg nor
// Go knows (arithmetic, hierarchical): they object to it as they do to wrong
// data. Cameras don't write these. It leaves f at its start.
func otherCoding(f io.ReadSeeker) bool {
	defer f.Seek(0, io.SeekStart) // a failure shows when the decoder reads
	if _, err := f.Seek(2, io.SeekStart); err != nil {
		return false
	}
	for range 1000 {
		var b [4]byte
		if _, err := io.ReadFull(f, b[:]); err != nil || b[0] != 0xFF {
			return false
		}
		switch m := b[1]; {
		case m == 0xFF: // a fill byte
			if _, err := f.Seek(-3, io.SeekCurrent); err != nil {
				return false
			}
			continue
		case m >= 0xC5 && m <= 0xCF && m != 0xC8 && m != 0xCC:
			return true
		case m >= 0xC0 && m <= 0xC3 || m >= 0xD0 && m <= 0xDA:
			return false // a frame header they know, or no header at all before the data
		}
		if _, err := f.Seek(int64(b[2])<<8+int64(b[3])-2, io.SeekCurrent); err != nil {
			return false
		}
	}
	return false
}

// onlyTooLarge is err when it wraps ErrTooLarge, else nil: a header Go
// can't read is for the decoder to judge.
func onlyTooLarge(err error) error {
	if errors.Is(err, ErrTooLarge) {
		return err
	}
	return nil
}

// DecodeGo decodes the picture in the file at path (JPEG, PNG, TIFF or GIF:
// its first frame) with Go's decoders. A decoder that panics objects.
func (c *Cache) DecodeGo(_ context.Context, path string) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: the decoder panicked: %v", ErrUndecodable, p)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 2)
	if _, err := io.ReadFull(f, head); err == nil && head[0] == 0xFF && head[1] == 0xD8 && otherCoding(f) {
		return errOtherCoding
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = checkPixels(f); err == nil {
		_, err = imaging.Decode(f)
	}
	var pathErr *fs.PathError
	switch {
	case err == nil || errors.Is(err, ErrTooLarge) || errors.As(err, &pathErr): // pathErr: the disk, not the decoder
		return err
	case unsupported(err):
		return fmt.Errorf("%w: %w", ErrUnsupported, err)
	}
	return fmt.Errorf("%w: %w", ErrUndecodable, err)
}

// unsupported reports whether a Go decoder's error says it doesn't know the
// form of picture, rather than that the data is wrong. Two of the JPEG
// decoder's are what it meets once it has lost its place in wrong data.
func unsupported(err error) bool {
	var (
		j jpeg.UnsupportedError
		p png.UnsupportedError
	)
	switch {
	case errors.As(err, &j):
		return j != "unknown marker" && j != "excessive DC component"
	case errors.As(err, &p), errors.Is(err, image.ErrFormat):
		return true
	}
	return strings.HasPrefix(err.Error(), "tiff: unsupported feature: ") // golang.org/x/image is no direct dependency
}

// DecodeHEIF decodes the full picture in the HEIC file at path with
// heif-thumbnailer.
func (c *Cache) DecodeHEIF(ctx context.Context, path string) error {
	tmp, remove, err := c.tempFile("decode-*.png.tmp")
	if err != nil {
		return err
	}
	defer remove()
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("%w: thumbnail cache: %w", ErrUnavailable, err)
	}
	// It decodes the full picture (-p) whatever size it writes.
	if _, err := c.runDecoder(ctx, c.cfg.HEIF, "-s", strconv.Itoa(ThumbSize), "-p", "--", path, tmp.Name()); err != nil {
		msg := err.Error()
		switch {
		case !errors.Is(err, ErrUndecodable):
		case strings.Contains(msg, "could not write image"):
			return nil // it was decoded; only the PNG wasn't written (say, for its color profile)
		case strings.Contains(msg, "Security limit exceeded"):
			return fmt.Errorf("%w: %s", ErrTooLarge, msg)
		case strings.Contains(msg, "Unsupported "):
			return fmt.Errorf("%w: %s", ErrUnsupported, msg)
		}
		return err
	}
	fi, err := os.Stat(tmp.Name())
	if err != nil {
		return fmt.Errorf("%s output: %w", filepath.Base(c.cfg.HEIF), err)
	}
	if fi.Size() == 0 {
		return fmt.Errorf("%s: %w: no picture came out", filepath.Base(c.cfg.HEIF), ErrUndecodable)
	}
	return nil
}

// DecodePreviews decodes the JPEG previews inside the RAW file at path (the
// one the UI shows and the full-size one, where it has them), as
// DecodeStrict does.
func (c *Cache) DecodePreviews(ctx context.Context, path string) error {
	tctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	out, err := c.exiftool(tctx, path, "-json", "-b", "-PreviewImage", "-JpgFromRaw")
	if err != nil {
		if cutShort(ctx, tctx, err) {
			return fmt.Errorf("%w: %s", ErrCutShort, err)
		}
		if errors.Is(err, ErrClosed) {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if errors.Is(err, errTooLarge) {
			return fmt.Errorf("%w: %w", ErrTooLarge, err)
		}
		return err
	}
	var res []map[string]any
	if err := json.Unmarshal(out, &res); err != nil {
		return fmt.Errorf("%w: exiftool output: %w", ErrUndecodable, err)
	}
	if len(res) != 1 {
		return fmt.Errorf("%w: exiftool output: %d results, want 1", ErrUndecodable, len(res))
	}
	if msg, _ := res[0]["Error"].(string); msg != "" {
		return fmt.Errorf("exiftool: %w: %s", ErrUndecodable, msg)
	}
	found := false
	for _, tag := range []string{"PreviewImage", "JpgFromRaw"} {
		enc, _ := res[0][tag].(string)
		b64, ok := strings.CutPrefix(enc, "base64:")
		if !ok {
			continue // the file has no such preview
		}
		data, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return fmt.Errorf("%w: exiftool output: %s: %w", ErrUndecodable, tag, err)
		}
		found = true
		if err := c.decodePreview(ctx, data); err != nil {
			return fmt.Errorf("embedded %s: %w", tag, err)
		}
	}
	if !found {
		return ErrNoImage
	}
	return nil
}

// decodePreview decodes a JPEG held in memory. ffmpeg reads it from a file:
// from a pipe it would have to guess where the picture ends.
func (c *Cache) decodePreview(ctx context.Context, data []byte) error {
	tmp, remove, err := c.tempFile("decode-*.jpg.tmp")
	if err != nil {
		return err
	}
	defer remove()
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("%w: thumbnail cache: %w", ErrUnavailable, err)
	}
	return c.DecodeStrict(ctx, tmp.Name())
}

// tempFile creates a file in the cache directory, which New clears of any a
// crash leaves behind; remove deletes it.
func (c *Cache) tempFile(pattern string) (f *os.File, remove func(), err error) {
	if f, err = os.CreateTemp(c.cfg.Dir, pattern); err != nil {
		return nil, nil, fmt.Errorf("%w: thumbnail cache: %w", ErrUnavailable, err)
	}
	return f, func() {
		if err := os.Remove(f.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			c.cfg.Log.Warn("removing a temporary file", "path", f.Name(), "err", err)
		}
	}, nil
}

// runDecoder runs a tool for at most Config.Timeout. Too long, or killed
// (out of memory), is ErrCutShort.
func (c *Cache) runDecoder(ctx context.Context, name string, args ...string) ([]byte, error) {
	tctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	out, _, err := c.execTool(tctx, name, args...)
	if err != nil && cutShort(ctx, tctx, err) {
		return nil, fmt.Errorf("%w: %s", ErrCutShort, err)
	}
	if errors.Is(err, errTooLarge) {
		return nil, fmt.Errorf("%w: %w", ErrTooLarge, err)
	}
	return out, err
}

// cutShort reports whether a tool run under tctx, ctx with a time limit,
// failed with err because it took too long, was killed or died.
func cutShort(ctx, tctx context.Context, err error) bool {
	var exit *exec.ExitError
	return ctx.Err() == nil && (tctx.Err() != nil || errors.Is(err, errStopped) || errors.As(err, &exit) && !exit.Exited())
}
