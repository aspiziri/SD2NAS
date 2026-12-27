package archivefs

import (
	"io/fs"
	"path"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// Dir is the archive's folder below the photos root.
const Dir = "Archive"

// builtin are the skip rules no setting changes.
var builtin catalog.ArchiveSkipRules

// State is what Look found in a folder.
type State int

const (
	Gone   State = iota // it doesn't exist
	Bare                // nothing in it, or only folders with nothing in them
	InUse               // something in it
	Unread              // it can't be read, nor can it be told from what is in it
)

// Look says what is in folders of Archive/ (slash paths from the photos
// root), reading each once. A share that isn't mounted is a folder with
// nothing in it. Names no setting can make the archive scan look at don't
// count: a NAS writes its own into a mount point too.
type Look struct {
	// Read lists a folder. It may stop at an entry that settles it (Settles).
	Read func(dir string) ([]fs.DirEntry, error)
	// Known reports a folder that counts as in use whatever is in it. nil: none.
	Known func(dir string) bool

	found  map[string]State
	unread map[string]error // why a folder is Unread: its own error or a subfolder's
}

// Settles reports whether entry e by itself means that its folder is in use.
func Settles(e fs.DirEntry) bool { return !e.IsDir() && !builtin.File(e.Name()) }

// In says what is in folder dir.
func (l *Look) In(dir string) State {
	st, ok := l.found[dir]
	if !ok {
		if l.found == nil {
			l.found, l.unread = map[string]State{}, map[string]error{}
		}
		st = l.read(dir)
		l.found[dir] = st
	}
	return st
}

func (l *Look) read(dir string) State {
	if l.Known != nil && l.Known(dir) {
		return InUse
	}
	entries, err := l.Read(dir)
	if IsGone(err) {
		return Gone
	}
	if err != nil {
		l.unread[dir] = err
		return Unread
	}
	for _, e := range entries {
		if Settles(e) {
			return InUse
		}
	}
	// One subfolder that can't be read doesn't matter when another is in use,
	// whichever comes first.
	st := Bare
	for _, e := range entries {
		if !e.IsDir() || builtin.File(e.Name()) {
			continue
		}
		switch sub := dir + "/" + e.Name(); l.In(sub) {
		case InUse:
			return InUse
		case Unread:
			if st != Unread {
				st, l.unread[dir] = Unread, l.unread[sub]
			}
		}
	}
	return st
}

// EmptyAt returns the empty folder that the place of file rel is in, the
// topmost one when its parents hold nothing else either; "" when rel's
// nearest folder still on disk holds something. The error says why it can't
// tell.
func (l *Look) EmptyAt(rel string) (folder string, err error) {
	for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
		switch l.In(dir) {
		case Unread:
			return "", l.unread[dir]
		case InUse:
			return folder, nil
		case Bare:
			folder = dir
		}
		if dir == Dir {
			break
		}
	}
	return folder, nil
}
