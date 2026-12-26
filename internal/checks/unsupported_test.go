package checks

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// unsupported runs the check and returns its findings in state: "folder|ext" -> files.
func (e *env) unsupported(state string) map[string]int {
	e.t.Helper()
	out := map[string]int{}
	for _, f := range e.findings(CheckUnsupported, state) {
		if f.Key != f.Folder+"\n"+f.Group {
			e.t.Errorf("key %q, folder %q, group %q", f.Key, f.Folder, f.Group)
		}
		out[f.Folder+"|"+f.Group] = f.Total
	}
	return out
}

func (e *env) wantUnsupported(when string, want map[string]int) {
	e.t.Helper()
	if got := e.unsupported(catalog.FindingOpen); fmt.Sprint(got) != fmt.Sprint(want) {
		e.t.Errorf("%s: %v; want %v", when, got, want)
	}
}

// unreadable makes listing the folders at rels fail.
func (e *env) unreadable(rels ...string) {
	e.s.readDir = func(p string) ([]os.DirEntry, error) {
		for _, rel := range rels {
			if p == filepath.Join(e.photos, filepath.FromSlash(rel)) {
				return nil, &os.PathError{Op: "open", Path: p, Err: os.ErrPermission}
			}
		}
		return os.ReadDir(p)
	}
}

// ofRules are the import rules without exts, whatever they list by now.
func ofRules(r media.Rules, without ...string) media.Rules {
	drop := func(in []string) []string {
		return slices.DeleteFunc(slices.Clone(in), func(x string) bool { return slices.Contains(without, x) })
	}
	r.ImageFormats, r.RawFormats, r.VideoFormats = drop(r.ImageFormats), drop(r.RawFormats), drop(r.VideoFormats)
	return r
}

// The gap: .tiff, .rw2 and .m4v files were skipped without a word.
func TestUnsupportedFormats(t *testing.T) {
	e := newEnv(t)
	e.s.rules = ofRules(e.s.rules, "tiff", "m4v")
	const alps = "Archive/2014/2014-06-14 - Alps"
	for i := range 5 {
		e.write(fmt.Sprintf("%s/Capture/P10%d.RW2", alps, i), []byte("raw"))
	}
	for rel, content := range map[string]string{
		alps + "/Capture/P106.rw2":     "raw",
		alps + "/clip.m4v":             "video",
		"Archive/Scans/a.tiff":         "scan",
		"Archive/Scans/b.TIFF":         "scan2",
		"Archive/2020-01-01/loose.mts": "x",
		"Archive/top.orf":              "x",
		// not listed: indexed formats, other files, and what the scan skips
		alps + "/a.jpg":                    "x",
		alps + "/b.tif":                    "x",
		alps + "/notes.txt":                "x",
		alps + "/a.xmp":                    "x",
		alps + "/GOPR1.LRV":                "x",
		alps + "/GOPR1.THM":                "x",
		alps + "/edit.psd":                 "x",
		alps + "/tiff":                     "x",
		alps + "/Output/x.tiff":            "x",
		alps + "/Capture/CaptureOne/c.rw2": "x",
		alps + "/@eaDir/P100.RW2":          "x",
		alps + "/._P100.RW2":               "x",
		"Archive/#recycle/d.rw2":           "x",
	} {
		e.write(rel, []byte(content))
	}
	if err := os.Symlink(filepath.Join(e.photos, alps), filepath.Join(e.photos, "Archive/link")); err != nil {
		t.Fatal(err)
	}
	sum := e.run(CheckUnsupported)
	e.wantUnsupported("first run", map[string]int{alps + "/Capture|rw2": 6, alps + "|m4v": 1, "Archive/Scans|tiff": 2,
		"Archive/2020-01-01|mts": 1, "Archive|orf": 1})
	if sum.Last.Error != "" || sum.Last.Checked != 19 || sum.Groups["rw2"] != 1 || sum.Last.UnreadFolders != 0 {
		t.Errorf("summary = %+v, %+v", sum, sum.Last)
	}
	for _, f := range e.findings(CheckUnsupported, catalog.FindingOpen) {
		switch f.Group {
		case "rw2":
			var names []string
			for _, m := range f.Samples {
				names = append(names, filepath.Base(m.RelPath))
			}
			if f.Bytes != 18 || f.Detail != "Panasonic RAW" || strings.Join(names, " ") != "P100.RW2 P101.RW2 P102.RW2" || f.Samples[0].Kind != media.KindRaw || len(f.Members) != 0 {
				t.Errorf("rw2 = %+v", f)
			}
		case "tiff":
			if f.Detail != "TIFF photo. SD2NAS indexes .tif, but not this spelling." || f.Bytes != 9 {
				t.Errorf("tiff = %+v", f)
			}
		}
	}

	// archive_skip is the owner's, as for the scan.
	if err := e.db.SetSettings(t.Context(), map[string]string{catalog.KeyArchiveSkip: "Capture/, *.mts"}); err != nil {
		t.Fatal(err)
	}
	e.run(CheckUnsupported)
	e.wantUnsupported("with archive_skip", map[string]int{alps + "|m4v": 1, alps + "/Output|tiff": 1, "Archive/Scans|tiff": 2, "Archive|orf": 1})
}

// A dismissed folder stays dismissed when more files of that format arrive,
// and when it is renamed; another format there is listed.
func TestUnsupportedFormatsDismissed(t *testing.T) {
	e := newEnv(t)
	const dir = "Archive/2014-06-14 - Alps"
	e.write(dir+"/a.rw2", []byte("x"))
	e.run(CheckUnsupported)
	ff := e.findings(CheckUnsupported, catalog.FindingOpen)
	if len(ff) != 1 {
		t.Fatalf("findings = %+v", ff)
	}
	if _, err := e.s.Dismiss(t.Context(), CheckUnsupported, []int64{ff[0].ID}); err != nil {
		t.Fatal(err)
	}
	e.write(dir+"/b.rw2", []byte("x"))
	e.write(dir+"/c.orf", []byte("x"))
	sum := e.run(CheckUnsupported)
	e.wantUnsupported("more files", map[string]int{dir + "|orf": 1})
	if got := e.unsupported(catalog.FindingDismissed); got[dir+"|rw2"] != 2 || sum.Dismissed != 1 {
		t.Errorf("dismissed = %v", got)
	}
	row, err := e.db.FindingsByID(t.Context(), CheckUnsupported, []int64{ff[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	moved, ok, err := RewriteFinding(row[ff[0].ID], dir, dir+" 2", true)
	if err != nil || !ok || moved.Key != dir+" 2\nrw2" || moved.Folder != dir+" 2" || !strings.Contains(moved.Data, dir+" 2/a.rw2") {
		t.Errorf("renamed: %+v, %v, %v", moved, ok, err)
	}
	// Gone files clear their finding, dismissed or not.
	e.write("Archive/other.jpg", []byte("x"))
	for _, n := range []string{"/a.rw2", "/b.rw2", "/c.orf"} {
		if err := os.Remove(filepath.Join(e.photos, dir+n)); err != nil {
			t.Fatal(err)
		}
	}
	if sum := e.run(CheckUnsupported); sum.Open != 0 || sum.Dismissed != 0 {
		t.Errorf("with the files gone: %+v", sum)
	}
}

// A folder that can't be read is named, and what was found in it, and
// deeper, stays: open and dismissed.
func TestUnsupportedFormatsUnreadFolder(t *testing.T) {
	e := newEnv(t)
	for _, rel := range []string{"A/a.rw2", "A/Sub/b.rw2", "A/Sub/c.orf", "AB/d.rw2", "C/e.rw2"} {
		e.write("Archive/"+rel, []byte("xx"))
	}
	all := map[string]int{"Archive/A|rw2": 1, "Archive/A/Sub|rw2": 1, "Archive/A/Sub|orf": 1, "Archive/AB|rw2": 1, "Archive/C|rw2": 1}
	e.run(CheckUnsupported)
	e.wantUnsupported("first run", all)
	for _, f := range e.findings(CheckUnsupported, catalog.FindingOpen) {
		if f.Group == "orf" {
			if _, err := e.s.Dismiss(t.Context(), CheckUnsupported, []int64{f.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}
	delete(all, "Archive/A/Sub|orf")
	e.unreadable("Archive/A")
	if err := os.RemoveAll(filepath.Join(e.photos, "Archive/AB")); err != nil { // readable, and gone
		t.Fatal(err)
	}
	delete(all, "Archive/AB|rw2")
	sum := e.run(CheckUnsupported)
	e.wantUnsupported("A unread", all)
	if sum.Last.Error != "" || sum.Last.UnreadFolders != 1 || !slices.Equal(sum.Last.UnreadAt, []string{"Archive/A"}) || sum.Dismissed != 1 {
		t.Errorf("last = %+v, dismissed %d", sum.Last, sum.Dismissed)
	}
	e.unreadable("Archive/A/Sub")
	if sum = e.run(CheckUnsupported); sum.Last.UnreadAt[0] != "Archive/A/Sub" || sum.Dismissed != 1 {
		t.Errorf("last = %+v, dismissed %d", sum.Last, sum.Dismissed)
	}
	e.wantUnsupported("A/Sub unread", all)
	e.unreadable()
	if sum = e.run(CheckUnsupported); sum.Last.UnreadFolders != 0 || sum.Dismissed != 1 {
		t.Errorf("readable again: %+v, dismissed %d", sum.Last, sum.Dismissed)
	}

	// Many: only the first few are named.
	var rels []string
	for i := range maxUnreadAt + 2 {
		rel := fmt.Sprintf("Archive/U%d", i)
		e.write(rel+"/x.jpg", []byte("x"))
		rels = append(rels, rel)
	}
	e.unreadable(rels...)
	if sum = e.run(CheckUnsupported); sum.Last.UnreadFolders != maxUnreadAt+2 || !slices.Equal(sum.Last.UnreadAt, rels[:maxUnreadAt]) {
		t.Errorf("many: %+v", sum.Last)
	}
}

// A run that can't read Archive/ fails, and the list stays as it was.
func TestUnsupportedFormatsNoArchive(t *testing.T) {
	const rel = "Archive/A/a.rw2"
	want := map[string]int{"Archive/A|rw2": 1}
	for name, c := range map[string]struct {
		do   func(e *env)
		says string
	}{
		"unreadable": {func(e *env) { e.unreadable("Archive") }, "Archive/ can't be read"},
		"missing":    {func(e *env) { mustRemove(e, "Archive") }, "Archive/ isn't there"},
		"empty":      {unmount, "Is the photos share mounted?"},
		"empty, and scanned": {func(e *env) { // what the archive scan leaves behind
			unmount(e)
			if err := e.db.MarkMissing(e.t.Context(), shaOf([]byte("jpg")), e.now); err != nil {
				e.t.Fatal(err)
			}
		}, "Is the photos share mounted?"},
		"only what the walk skips": {func(e *env) {
			unmount(e)
			e.write("Archive/@eaDir/a.jpg", []byte("thumbnail"))
			e.write("Archive/@eaDir/b.rw2", []byte("x"))
		}, "Is the photos share mounted?"},
		"only other files": {func(e *env) {
			unmount(e)
			e.write("Archive/notes.txt", []byte("x"))
		}, "Is the photos share mounted?"},
		"one folder left, and it can't be read": {func(e *env) {
			unmount(e)
			e.write("Archive/lost+found/x", []byte("x"))
			e.unreadable("Archive/lost+found")
		}, "Is the photos share mounted?"},
		"gone meanwhile": {func(e *env) {
			e.s.readDir = func(p string) ([]os.DirEntry, error) {
				got, err := os.ReadDir(p)
				if filepath.Base(p) == "Archive" {
					mustRemove(e, "Archive")
				}
				return got, err
			}
		}, "Archive/ isn't there"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.write(rel, []byte("x"))
			e.archive("Archive/A/b.jpg", []byte("jpg"), 0)
			e.run(CheckUnsupported)
			c.do(e)
			sum := e.run(CheckUnsupported)
			if !strings.Contains(sum.Last.Error, c.says) || sum.Last.Stopped {
				t.Errorf("last = %+v", sum.Last)
			}
			e.wantUnsupported(name, want)
		})
	}
	e := newEnv(t) // new, no photos in it: that is a clean result
	e.write("Archive/notes.txt", []byte("x"))
	if sum := e.run(CheckUnsupported); sum.Last.Error != "" || sum.Open != 0 {
		t.Errorf("an archive without photos: %+v", sum.Last)
	}
}

// An archive that only ever held unsupported files has nothing in the
// index to tell that they should be there. The findings do, dismissed too.
func TestUnsupportedFormatsOnlyThose(t *testing.T) {
	for _, dismiss := range []bool{false, true} {
		e := newEnv(t)
		e.write("Archive/A/a.rw2", []byte("x"))
		e.run(CheckUnsupported)
		state := catalog.FindingOpen
		if dismiss {
			state = catalog.FindingDismissed
			if _, err := e.s.Dismiss(t.Context(), CheckUnsupported, []int64{e.findings(CheckUnsupported, catalog.FindingOpen)[0].ID}); err != nil {
				t.Fatal(err)
			}
		}
		unmount(e)
		if sum := e.run(CheckUnsupported); !strings.Contains(sum.Last.Error, "Is the photos share mounted?") {
			t.Errorf("dismissed %v: last = %+v", dismiss, sum.Last)
		}
		if got := e.unsupported(state); got["Archive/A|rw2"] != 1 {
			t.Errorf("dismissed %v: %v", dismiss, got)
		}
	}
	// Nothing found yet, and the scan has marked every photo as missing.
	e := newEnv(t)
	sha := e.archive("Archive/A/b.jpg", []byte("jpg"), 0)
	unmount(e)
	if err := e.db.MarkMissing(t.Context(), sha, e.now); err != nil {
		t.Fatal(err)
	}
	if sum := e.run(CheckUnsupported); !strings.Contains(sum.Last.Error, "Is the photos share mounted?") {
		t.Errorf("no findings yet: last = %+v", sum.Last)
	}
}

// unmount leaves an empty Archive/, as the mount point of a share does.
func unmount(e *env) {
	mustRemove(e, "Archive")
	if err := os.Mkdir(filepath.Join(e.photos, "Archive"), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func mustRemove(e *env, rel string) {
	if err := os.RemoveAll(filepath.Join(e.photos, rel)); err != nil {
		e.t.Fatal(err)
	}
}

// A file whose size can't be read is still listed, and the folder named.
func TestUnsupportedFormatsNoSize(t *testing.T) {
	e := newEnv(t)
	e.write("Archive/A/a.rw2", []byte("x"))
	e.write("Archive/A/b.rw2", []byte("x"))
	e.write("Archive/A/gone.rw2", []byte("x"))
	e.s.readDir = func(p string) ([]os.DirEntry, error) {
		got, err := os.ReadDir(p)
		for i, d := range got {
			switch d.Name() {
			case "a.rw2", "b.rw2":
				got[i] = noInfo{d, errors.New("input/output error")}
			case "gone.rw2":
				got[i] = noInfo{d, os.ErrNotExist}
			}
		}
		return got, err
	}
	sum := e.run(CheckUnsupported)
	e.wantUnsupported("no size", map[string]int{"Archive/A|rw2": 2})
	if !slices.Equal(sum.Last.UnreadAt, []string{"Archive/A"}) {
		t.Errorf("last = %+v", sum.Last)
	}
}

type noInfo struct {
	os.DirEntry
	err error
}

func (n noInfo) Info() (os.FileInfo, error) { return nil, n.err }

// Once SD2NAS indexes a format its findings go, before the next run too.
func TestUnsupportedFormatsDropsSupported(t *testing.T) {
	e := newEnv(t)
	e.s.rules = ofRules(e.s.rules, "jpg", "gif")
	for _, rel := range []string{"A/a.rw2", "B/b.rw2", "C/c.jpe"} {
		e.write("Archive/"+rel, []byte("x"))
	}
	// As a version that didn't index .jpg would have stored it.
	at := time.Now()
	if err := e.db.ReplaceFindings(t.Context(), CheckUnsupported, []catalog.FindingInput{
		{Key: "Archive/A\nrw2", Folder: "Archive/A", Data: `{"group":"rw2"}`},
		{Key: "Archive/A\njpg", Folder: "Archive/A", Data: `{"group":"jpg"}`},
		{Key: "Archive/B\njpg", Folder: "Archive/B", Data: `{"group":"jpg"}`},
	}, at, at); err != nil {
		t.Fatal(err)
	}
	for _, f := range e.findings(CheckUnsupported, catalog.FindingOpen) {
		if f.Key == "Archive/B\njpg" {
			if _, err := e.s.Dismiss(t.Context(), CheckUnsupported, []int64{f.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.s = e.service() // the update
	sum, err := e.s.Summary(CheckUnsupported)
	if err != nil || sum.Open != 1 || sum.Dismissed != 0 || sum.Groups["rw2"] != 1 {
		t.Errorf("after the update: %+v, %v", sum, err)
	}
	e.run(CheckUnsupported)
	e.wantUnsupported("a run", map[string]int{"Archive/A|rw2": 1, "Archive/B|rw2": 1, "Archive/C|jpe": 1})
}

// The run waits for an import between folders, and can be stopped.
func TestUnsupportedFormatsStopped(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		e.write(fmt.Sprintf("Archive/%d/a.rw2", i), []byte("x"))
	}
	n := 0
	e.s.busy = func() bool {
		if n++; n == 4 {
			_ = e.s.Cancel(CheckUnsupported)
		}
		return false
	}
	if sum := e.run(CheckUnsupported); !sum.Last.Stopped || sum.Open != 0 {
		t.Errorf("stopped: %+v", sum.Last)
	}
}

// With today's rules .tiff and .m4v are indexed, and .rw2 is what's left.
func TestUnsupportedFormatsToday(t *testing.T) {
	e := newEnv(t)
	for _, rel := range []string{"A/a.tiff", "A/b.M4V", "A/c.RW2"} {
		e.write("Archive/"+rel, []byte("x"))
	}
	e.run(CheckUnsupported)
	e.wantUnsupported("with today's rules", map[string]int{"Archive/A|rw2": 1})
}
