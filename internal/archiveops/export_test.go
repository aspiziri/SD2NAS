package archiveops

import "github.com/aspiziri/SD2NAS/internal/catalog"

// SetCrash makes e stop (as a stop of SD2NAS would) where stop says so.
func SetCrash(e *Engine, stop func(point string, step catalog.ChangeStep) bool) { e.crash = stop }

// ErrCrashed is what an apply or revert stopped by SetCrash returns.
var ErrCrashed = errCrashed

// SetAfterCopy makes e run f on each rewritten copy before it is checked.
func SetAfterCopy(e *Engine, f func(path string)) { e.afterCopy = f }
