package catalog

import (
	"path"
	"strings"
)

// metadataNames are NAS and OS housekeeping names that never hold the
// owner's photos: the same list as staging's skipName (internal/staging/
// reconcile.go); keep them in sync. Dot-names are skipped as well.
var metadataNames = []string{"@eaDir", "@Recycle", "@Recently-Snapshot", "#recycle", "#snapshot",
	"$RECYCLE.BIN", "System Volume Information"}

// builtinSkip: names no setting can make SD2NAS look at in Archive/.
func builtinSkip(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	for _, m := range metadataNames {
		if strings.EqualFold(name, m) {
			return true
		}
	}
	return false
}

// ArchiveSkipRules are what a walk of Archive/ leaves out: the built-in
// rules plus archive_skip, fixed for one pass (Decision 6). The archive
// scan and the Unsupported formats check share them.
type ArchiveSkipRules struct {
	dirs  []string // lower-cased directory-name patterns ("output"), from entries ending in "/"
	files []string // lower-cased file-name patterns ("*.cosessiondb")
}

// NewArchiveSkipRules splits the entries from ParseArchiveSkip into
// directory-name and file-name patterns.
func NewArchiveSkipRules(entries []string) ArchiveSkipRules {
	var k ArchiveSkipRules
	for _, e := range entries {
		if p, ok := strings.CutSuffix(e, "/"); ok {
			k.dirs = append(k.dirs, strings.ToLower(p))
		} else {
			k.files = append(k.files, strings.ToLower(e))
		}
	}
	return k
}

// Dir reports a directory a walk never goes into; depth is its depth
// below Archive/ (1 = a session folder: only built-in rules apply).
func (k ArchiveSkipRules) Dir(name string, depth int) bool {
	return builtinSkip(name) || depth >= 2 && matches(k.dirs, name)
}

// File reports a file a walk leaves out by its name.
func (k ArchiveSkipRules) File(name string) bool {
	return builtinSkip(name) || matches(k.files, name)
}

func matches(patterns []string, name string) bool {
	n := strings.ToLower(name)
	for _, p := range patterns {
		if ok, _ := path.Match(p, n); ok { // ParseArchiveSkip validated the patterns
			return true
		}
	}
	return false
}
