package archiveops_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// mutators are the os and syscall functions that change the filesystem.
var mutators = map[string]bool{
	"os.Rename": true, "os.Link": true, "os.Symlink": true, "os.Remove": true, "os.RemoveAll": true,
	"os.WriteFile": true, "os.Create": true, "os.CreateTemp": true, "os.OpenFile": true, "os.Chtimes": true,
	"os.Chmod": true, "os.Chown": true, "os.Lchown": true, "os.Truncate": true, "os.Mkdir": true, "os.MkdirAll": true,
	"syscall.Rename": true, "syscall.Renameat": true, "syscall.Syscall6": true, "syscall.Unlink": true,
	// A command can write anywhere it is pointed (exiftool -o, ffmpeg).
	"os/exec.Command": true, "os/exec.CommandContext": true,
}

// writers is every package that changes the filesystem, with what it may
// use and why (parent MYPR-585, safety rule 9: one code path writes to
// Archive/). Making folders and moving files in the photos share is
// internal/archivefs's alone: it refuses to write into an archive folder
// whose share doesn't seem to be mounted. The changeset engine and
// quarantine move files that are in Archive/ with it, staging promotes new
// folders into it, and every other writer works outside it. A new writer, or
// a writer reaching for something new, must be added here on purpose.
var writers = map[string][]string{
	// The checked moves and folders (renameat2 for folders).
	"internal/archivefs": {"os.Link", "os.MkdirAll", "os.Remove", "os.Rename", "syscall.Syscall6"},
	// The changeset engine: its undo logs (created, never overwritten).
	// Rewrites (MYPR-588): exiftool writes a new copy next to the original (one os/exec process per apply,
	// kept open), which gets the original's modified time; the original moves into quarantine and the copy
	// takes its place.
	"internal/archiveops": {"os.Chtimes", "os.OpenFile", "os.Remove", "os/exec.Command"},
	// Quarantine: purges in Management/SD2NAS/Quarantine/.
	"internal/checks": {"os.Remove"},
	// Staging operations and promote: files that were moved.
	"internal/staging": {"os.Remove"},
	// Copies cards into Staging/.
	"internal/media": {"os.Chtimes", "os.MkdirAll", "os.OpenFile", "os.Remove", "os.Rename"},
	// Staging/ folders for a card, and leftover partial copies there.
	"internal/ingest": {"os.Mkdir", "os.Remove"},
	// Catalog backups in the backup folder.
	"internal/indexer": {"os.CreateTemp", "os.MkdirAll", "os.OpenFile", "os.Remove", "os.Rename"},
	// The thumbnail cache in the config folder.
	// exiftool and ffmpeg render previews into it (they only read the archive).
	"internal/thumbs": {"os.CreateTemp", "os.MkdirAll", "os.Remove", "os.Rename", "os.RemoveAll", "os/exec.Command", "os/exec.CommandContext"},
	// The startup write probe.
	"internal/api": {"os.CreateTemp", "os.Remove"},
	// The config folder's lock file.
	"internal/lockfile": {"os.OpenFile"},
	// Test fixtures (a test helper package).
	"internal/media/mediatest": {"os.Chtimes", "os.MkdirAll", "os.OpenFile", "os.WriteFile"},
}

// noReplace are archivefs's never-overwrite moves; only the engine and quarantine use them.
var noReplace = map[string]bool{"Move": true, "MoveInto": true, "MoveDir": true}

// copiers use media's copy, which makes files wherever it is pointed: an
// import, into Staging/, and a promote across disks, whose folder
// archivefs made.
var copiers = []string{"internal/ingest/run.go", "internal/staging/fsops.go"}

func TestOneWritePathIntoArchive(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	got := map[string]map[string]bool{}
	var noReplaceUsers []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// tmp/ is local dev data (.gitignore), never built into SD2NAS.
			if n := d.Name(); n == "node_modules" || n == "web" || n == "testdata" || n == "tmp" && filepath.Dir(p) == root ||
				strings.HasPrefix(n, ".") && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		pkg := filepath.ToSlash(filepath.Dir(rel))
		imports := map[string]string{} // local name -> import path
		for _, im := range file.Imports {
			ip, _ := strconv.Unquote(im.Path.Value)
			name := ip[strings.LastIndex(ip, "/")+1:]
			if im.Name != nil {
				name = im.Name.Name
			}
			imports[name] = ip
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				id, ok := x.X.(*ast.Ident)
				if !ok {
					return true
				}
				ip := imports[id.Name]
				if name := ip + "." + x.Sel.Name; mutators[name] {
					if got[pkg] == nil {
						got[pkg] = map[string]bool{}
					}
					got[pkg][name] = true
				}
				if strings.HasSuffix(ip, "/internal/media") && strings.HasPrefix(x.Sel.Name, "Copy") && !strings.HasPrefix(x.Sel.Name, "CopyFail") &&
					!slices.Contains(copiers, filepath.ToSlash(rel)) {
					t.Errorf("%s copies files with media.%s: route the write through internal/archivefs, or add it to copiers on purpose", rel, x.Sel.Name)
				}
			case *ast.CallExpr:
				// e.fs.Move(…), s.fs.MoveInto(…)
				if m, ok := x.Fun.(*ast.SelectorExpr); ok && noReplace[m.Sel.Name] {
					if on, ok := m.X.(*ast.SelectorExpr); ok && on.Sel.Name == "fs" {
						noReplaceUsers = append(noReplaceUsers, filepath.ToSlash(rel))
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range slices.Sorted(maps.Keys(got)) {
		allowed, ok := writers[pkg]
		if !ok {
			t.Errorf("%s changes the filesystem (%v) but isn't a known writer: only internal/archivefs may write into Archive/ (rule 9)",
				pkg, slices.Sorted(maps.Keys(got[pkg])))
			continue
		}
		for _, fn := range slices.Sorted(maps.Keys(got[pkg])) {
			if !slices.Contains(allowed, fn) {
				t.Errorf("%s now uses %s: add it to writers on purpose, or route the write through internal/archivefs (rule 9)", pkg, fn)
			}
		}
	}
	slices.Sort(noReplaceUsers)
	for _, f := range slices.Compact(noReplaceUsers) {
		if !strings.HasPrefix(f, "internal/archiveops/") && f != "internal/checks/quarantine.go" {
			t.Errorf("%s moves archive files with a never-overwrite move: only the changeset engine and quarantine may (rule 9)", f)
		}
	}
	if len(noReplaceUsers) == 0 {
		t.Error("found no never-overwrite moves at all: the scan is broken")
	}
}

// The engine knows no check: it imports the catalog, archivefs, staging's
// folder-name rules and the standard library only.
func TestEngineImports(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkgs {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range file.Imports {
			ip, _ := strconv.Unquote(im.Path.Value)
			if strings.Contains(ip, ".") && ip != "github.com/aspiziri/SD2NAS/internal/catalog" &&
				ip != "github.com/aspiziri/SD2NAS/internal/archivefs" && ip != "github.com/aspiziri/SD2NAS/internal/staging" {
				t.Errorf("%s imports %s", p, ip)
			}
		}
	}
}
