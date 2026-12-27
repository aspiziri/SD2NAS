package archivefs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

type env struct {
	t    *testing.T
	fs   *FS
	db   *catalog.DB
	root string
	n    int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := catalog.Open(filepath.Join(t.TempDir(), "sd2nas.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	e := &env{t: t, db: db, root: t.TempDir()}
	e.fs = New(db, e.root)
	return e
}

func (e *env) abs(rel string) string { return filepath.Join(e.root, filepath.FromSlash(rel)) }

func (e *env) must(errs ...error) {
	e.t.Helper()
	if err := errors.Join(errs...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) write(rel string) {
	e.t.Helper()
	e.must(os.MkdirAll(filepath.Dir(e.abs(rel)), 0o755), os.WriteFile(e.abs(rel), []byte(rel), 0o644))
}

// index records an asset in state at rel; nothing is written to disk.
func (e *env) index(rel string, state catalog.AssetState) (sha string) {
	e.t.Helper()
	e.n++
	sha = strings.Repeat("0", 60) + string(rune('a'+e.n/26)) + string(rune('a'+e.n%26)) + "00"
	e.must(e.db.InsertAsset(e.t.Context(), catalog.Asset{SHA256: sha, Size: 1, Kind: media.KindImage, State: state,
		RelPath: rel, UpdatedAt: time.Unix(1_700_000_000, 0)}, ""))
	return sha
}

func (e *env) exists(rel string) bool {
	_, err := os.Lstat(e.abs(rel))
	return err == nil
}

// unmount leaves folder rel empty, as the mount point of a share that isn't
// mounted: another folder than the one that was there.
func (e *env) unmount(rel string) {
	e.t.Helper()
	e.must(os.Rename(e.abs(rel), filepath.Join(e.t.TempDir(), "away")), os.Mkdir(e.abs(rel), 0o755))
}

// Every write into Archive/ asks this first.
func TestCanWrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		indexed []string // archived files
		disk    []string // files on disk; a name ending in / is a folder
		dst     string
		folder  string // refused because of this folder; "": allowed
		files   int
		gone    bool
	}{
		{"Archive's share isn't mounted", []string{"Archive/2019/a.JPG", "Archive/2020/b.JPG"}, []string{"Archive/"}, "Archive/2021/c.JPG", "Archive", 2, false},
		{"a share inside Archive isn't mounted", []string{"Archive/2019/a.JPG", "Archive/2020/b.JPG"}, []string{"Archive/2019/", "Archive/2020/b.JPG"},
			"Archive/2019/Trip/c.JPG", "Archive/2019", 1, false},
		{"another share isn't mounted", []string{"Archive/2019/a.JPG", "Archive/2020/b.JPG"}, []string{"Archive/2019/", "Archive/2020/b.JPG"},
			"Archive/2020/c.JPG", "", 0, false},
		{"Archive isn't there", []string{"Archive/2019/a.JPG"}, nil, "Archive/2019/c.JPG", "Archive", 1, true},
		{"only the NAS's own files", []string{"Archive/2019/a.JPG"}, []string{"Archive/@eaDir/x.JPG", "Archive/.DS_Store"}, "Archive/2021/c.JPG", "Archive", 1, false},
		{"only empty folders", []string{"Archive/2019/a.JPG"}, []string{"Archive/2019/Capture/"}, "Archive/2021/c.JPG", "Archive", 1, false},
		{"any other file is a sign of the share", []string{"Archive/2019/a.JPG"}, []string{"Archive/notes.txt"}, "Archive/2021/c.JPG", "", 0, false},
		{"a brand-new archive", nil, []string{"Archive/"}, "Archive/2021/c.JPG", "", 0, false},
		{"a brand-new archive without its folder", nil, nil, "Archive/2021/c.JPG", "", 0, false},
		{"a new folder", []string{"Archive/2019/a.JPG"}, []string{"Archive/2019/a.JPG"}, "Archive/2021/05/c.JPG", "", 0, false},
		{"an empty folder the index knows nothing of", []string{"Archive/2019/a.JPG"}, []string{"Archive/2019/a.JPG", "Archive/2021/"}, "Archive/2021/c.JPG", "", 0, false},
		{"an indexed folder that was deleted", []string{"Archive/2019/a.JPG", "Archive/2020/b.JPG"}, []string{"Archive/2019/a.JPG"}, "Archive/2020/c.JPG", "", 0, false},
		{"a name that only starts the same", []string{"Archive/2019 B/a.JPG"}, []string{"Archive/2019/", "Archive/2019 B/a.JPG"}, "Archive/2019/c.JPG", "", 0, false},
		{"outside Archive", []string{"Archive/2019/a.JPG"}, []string{"Archive/"}, "Staging/2021/c.JPG", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			for _, rel := range tc.indexed {
				e.index(rel, catalog.StateArchived)
			}
			for _, rel := range tc.disk {
				if dir, ok := strings.CutSuffix(rel, "/"); ok {
					e.must(os.MkdirAll(e.abs(dir), 0o755))
				} else {
					e.write(rel)
				}
			}
			err := e.fs.CanWrite(e.abs(tc.dst))
			if tc.folder == "" {
				if err != nil {
					t.Fatalf("CanWrite = %v, want nil", err)
				}
				return
			}
			var empty *EmptyError
			if !errors.As(err, &empty) || *empty != (EmptyError{Folder: tc.folder, Files: tc.files, Gone: tc.gone}) {
				t.Fatalf("CanWrite = %#v, want folder %s, %d files, gone %v", err, tc.folder, tc.files, tc.gone)
			}
			if s := err.Error(); !strings.Contains(s, tc.folder) || !strings.Contains(s, "Is its share mounted?") {
				t.Errorf("the reason %q doesn't name the folder and ask about its share", s)
			}
		})
	}
}

// Files already settled as missing or ignored, or still in Staging, don't
// make a folder one that should hold something; an archived file's copy does.
func TestCanWriteCountsWhatShouldBeThere(t *testing.T) {
	e := newEnv(t)
	e.must(os.MkdirAll(e.abs("Archive/2019"), 0o755))
	e.write("Archive/2020/b.JPG")
	e.index("Archive/2019/a.JPG", catalog.StateMissing)
	e.index("Archive/2019/c.JPG", catalog.StateCulled)
	dst := e.abs("Archive/2019/new.JPG")
	if err := e.fs.CanWrite(dst); err != nil {
		t.Fatalf("a folder whose files are settled: %v", err)
	}
	sha := e.index("Archive/2020/b.JPG", catalog.StateArchived)
	e.must(e.db.PutArchiveCopy(t.Context(), catalog.ArchiveCopy{RelPath: "Archive/2019/b.JPG", SHA256: sha, Size: 1, CheckedAt: time.Unix(1_700_000_000, 0)}))
	var empty *EmptyError
	if err := e.fs.CanWrite(dst); !errors.As(err, &empty) || empty.Files != 1 {
		t.Fatalf("a folder that held a copy: %v, want it refused for 1 file", err)
	}
}

// When it can't be told what is in a folder, nothing is written there,
// unless nothing is indexed: a new archive on a disk of its own.
func TestCanWriteUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	e := newEnv(t)
	e.write("Archive/2019/a.JPG")
	e.must(os.Chmod(e.abs("Archive/2019"), 0o300))
	t.Cleanup(func() { e.must(os.Chmod(e.abs("Archive/2019"), 0o755)) })
	if err := e.fs.CanWrite(e.abs("Archive/2020/b.JPG")); err != nil {
		t.Fatalf("a new archive: %v", err)
	}
	e.index("Archive/2019/a.JPG", catalog.StateMissing)
	if err := e.fs.CanWrite(e.abs("Archive/2020/b.JPG")); err != nil {
		t.Fatalf("only a file settled as missing is indexed: %v", err)
	}
	e.index("Archive/2018/c.JPG", catalog.StateArchived)
	err := e.fs.CanWrite(e.abs("Archive/2020/b.JPG"))
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("CanWrite = %v, want the permission error", err)
	}
}

// A folder that can't be read, first or last in the listing, doesn't matter
// when another one holds something; alone it leaves the question open.
func TestLookPastAnUnreadableFolder(t *testing.T) {
	bad := &fs.PathError{Op: "open", Path: "lost+found", Err: fs.ErrPermission}
	list := func(names ...string) (out []fs.DirEntry) {
		dir := t.TempDir()
		for _, n := range names {
			if err := os.Mkdir(filepath.Join(dir, n), 0o755); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(filepath.Join(dir, n))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, fs.FileInfoToDirEntry(info))
		}
		return out
	}
	file := func() []fs.DirEntry {
		p := filepath.Join(t.TempDir(), "a.JPG")
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return []fs.DirEntry{fs.FileInfoToDirEntry(info)}
	}()
	for _, tc := range []struct {
		name  string
		order []string
		want  error
	}{
		{"first", []string{"lost+found", "empty", "2020"}, nil},
		{"last", []string{"2020", "empty", "lost+found"}, nil},
		{"in the middle", []string{"empty", "lost+found", "2020"}, nil},
		{"first, the rest empty", []string{"lost+found", "empty"}, bad},
		{"last, the rest empty", []string{"empty", "lost+found"}, bad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			look := Look{Read: func(dir string) ([]fs.DirEntry, error) {
				switch dir {
				case "Archive":
					return list(tc.order...), nil
				case "Archive/lost+found":
					return nil, bad
				case "Archive/2020":
					return file, nil
				case "Archive/empty":
					return nil, nil
				}
				return nil, fs.ErrNotExist
			}}
			for range 2 { // the second answer comes from memory
				if folder, err := look.EmptyAt("Archive/2021/c.JPG"); folder != "" || err != tc.want {
					t.Fatalf("EmptyAt = %q, %v; want no empty folder and %v", folder, err, tc.want)
				}
			}
		})
	}
}

// Each way to write refuses, and leaves the disk as it was.
func TestEveryWriteIsChecked(t *testing.T) {
	for name, write := range map[string]func(f *FS, src, dst string) error{
		"MkdirAll": func(f *FS, _, dst string) error { return f.MkdirAll(filepath.Dir(dst)) },
		"Rename":   (*FS).Rename,
		"Move":     (*FS).Move,
		"MoveInto": (*FS).MoveInto,
		"MoveDir":  func(f *FS, src, dst string) error { return f.MoveDir(filepath.Dir(src), filepath.Dir(dst)) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.index("Archive/2019/a.JPG", catalog.StateArchived)
			e.write("Archive/2019/a.JPG")
			e.write("Staging/S/b.JPG")
			e.unmount("Archive")
			src, dst := e.abs("Staging/S/b.JPG"), e.abs("Archive/S/b.JPG")
			var empty *EmptyError
			if err := write(e.fs, src, dst); !errors.As(err, &empty) {
				t.Fatalf("into an unmounted archive: %v, want EmptyError", err)
			}
			if !e.exists("Staging/S/b.JPG") || e.exists("Archive/S") {
				t.Error("something was written or moved")
			}
			// Mounted again, the same write goes through.
			e.write("Archive/2019/a.JPG")
			if name == "Move" || name == "Rename" {
				e.must(os.Mkdir(filepath.Dir(dst), 0o755))
			}
			if err := write(e.fs, src, dst); err != nil {
				t.Fatalf("once mounted: %v", err)
			}
		})
	}
}

// A folder's only file taken out and put back, before the catalog heard of
// it: the folder is empty, but not because a share is gone.
func TestPutBack(t *testing.T) {
	const a, b, q = "Archive/2019/a.JPG", "Archive/2019/b.JPG", "Quarantine/a.JPG"
	t.Run("the only file", func(t *testing.T) {
		e := newEnv(t)
		e.index(a, catalog.StateArchived)
		e.write(a)
		e.must(e.fs.MoveInto(e.abs(a), e.abs(q)))
		e.must(e.fs.Move(e.abs(q), e.abs(a)))
	})
	t.Run("after a restart, its folder removed", func(t *testing.T) {
		e := newEnv(t)
		e.index(a, catalog.StateArchived)
		e.write(q)
		e.must(os.Mkdir(e.abs("Archive"), 0o755))
		e.must(e.fs.MoveInto(e.abs(q), e.abs(a)))
	})
	t.Run("another indexed file there was deleted by hand", func(t *testing.T) {
		e := newEnv(t)
		e.index(a, catalog.StateArchived)
		e.index(b, catalog.StateArchived)
		e.write(a)
		e.must(e.fs.MoveInto(e.abs(a), e.abs(q)))
		e.must(e.fs.Move(e.abs(q), e.abs(a)))
	})
	t.Run("the share went away in between", func(t *testing.T) {
		e := newEnv(t)
		e.index(a, catalog.StateArchived)
		e.index(b, catalog.StateArchived)
		e.write(a)
		e.write(b)
		e.must(e.fs.MoveInto(e.abs(a), e.abs(q)))
		e.unmount("Archive/2019")
		var empty *EmptyError
		if err := e.fs.Move(e.abs(q), e.abs(a)); !errors.As(err, &empty) || empty.Files != 1 {
			t.Fatalf("Move = %v, want it refused for the 1 other file", err)
		}
		if !e.exists(q) {
			t.Error("the file left quarantine")
		}
	})
	t.Run("a while later", func(t *testing.T) {
		e := newEnv(t)
		e.index(a, catalog.StateArchived)
		e.index(b, catalog.StateArchived)
		e.write(a)
		e.must(e.fs.MoveInto(e.abs(a), e.abs(q)))
		k := e.fs.known["Archive/2019"]
		k.at = k.at.Add(-2 * knownFor)
		e.fs.known["Archive/2019"] = k
		if err := e.fs.Move(e.abs(q), e.abs(a)); err == nil {
			t.Fatal("a folder left empty is still written to")
		}
	})
}

// Folders it made itself aren't an unmounted share, though the index has
// files from the deleted folder of that name; a mount point in them is.
func TestFoldersItMade(t *testing.T) {
	e := newEnv(t)
	e.index("Archive/2020/a.JPG", catalog.StateArchived)
	e.write("Archive/2020/a.JPG")
	e.index("Archive/2019/S/b.JPG", catalog.StateArchived) // its folder is gone
	e.write("Staging/c.JPG")
	e.must(e.fs.MkdirAll(e.abs("Archive/2019")))
	e.must(e.fs.MkdirAll(e.abs("Archive/2019/S/Capture")))
	e.must(os.Remove(e.abs("Archive/2019/S/Capture"))) // the photo meant for it failed
	e.must(e.fs.Rename(e.abs("Staging/c.JPG"), e.abs("Archive/2019/S/c.JPG")))

	e.must(e.fs.MoveInto(e.abs("Archive/2019/S/c.JPG"), e.abs("Quarantine/c.JPG")), os.Mkdir(e.abs("Archive/2019/share"), 0o755))
	e.index("Archive/2019/share/d.JPG", catalog.StateArchived)
	var empty *EmptyError
	if err := e.fs.CanWrite(e.abs("Archive/2019/share/x.JPG")); !errors.As(err, &empty) || empty.Folder != "Archive/2019/share" {
		t.Fatalf("CanWrite = %v, want it refused because of the share", err)
	}
}

// A folder with many entries is read until one settles it.
func TestLookReadsPastTheNASsOwnFiles(t *testing.T) {
	e := newEnv(t)
	e.index("Archive/2019/a.JPG", catalog.StateArchived)
	e.must(os.MkdirAll(e.abs("Archive/2019"), 0o755))
	for i := range 600 {
		e.must(os.WriteFile(e.abs("Archive/2019/._"+strings.Repeat("x", i%200+1)+string(rune('a'+i/200))), nil, 0o644))
	}
	if err := e.fs.CanWrite(e.abs("Archive/2019/b.JPG")); err == nil {
		t.Fatal("a folder with only the Mac's own files counts as in use")
	}
	e.write("Archive/2019/z.JPG")
	if err := e.fs.CanWrite(e.abs("Archive/2019/b.JPG")); err != nil {
		t.Fatal(err)
	}
}
