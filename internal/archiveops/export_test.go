package archiveops

import (
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// SetCrash makes e stop (as a stop of SD2NAS would) where stop says so.
func SetCrash(e *Engine, stop func(point string, step catalog.ChangeStep) bool) { e.crash = stop }

// SetAtMove makes e run f at each stage of a file's move (archivefs.FS.AtMove).
func SetAtMove(e *Engine, f func(stage, src, dst string)) { e.fs.AtMove = f }

// ErrCrashed is what an apply or revert stopped by SetCrash returns.
var ErrCrashed = errCrashed

// SetAfterCopy makes e run f on each rewritten copy before it is checked.
func SetAfterCopy(e *Engine, f func(path string)) { e.afterCopy = f }

// SetExifTimeout makes every exiftool command time out after d.
func SetExifTimeout(d time.Duration) (restore func()) {
	old := exifTimeout
	exifTimeout = func(int64) time.Duration { return d }
	return func() { exifTimeout = old }
}

// SetExiftool makes e's next exiftool process the command cmd, ending the one running now.
func SetExiftool(e *Engine, cmd string) {
	e.exiftool = cmd
	if e.exif != nil {
		e.exif.kill()
		e.exif.cmd = cmd
	}
}

// SetWatchEvery makes a slow file say so after d.
func SetWatchEvery(d time.Duration) (restore func()) {
	old := watchEvery
	watchEvery = d
	return func() { watchEvery = old }
}
