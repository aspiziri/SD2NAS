package archiveops

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archivefs"
	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// writeLog writes changeset cs to the undo log outside the catalog, so it
// can be undone even if the catalog is lost (safety rule 7):
// Management/SD2NAS/Changes/<date>-<id>.tsv lists every step, and
// <date>-<id>-undo.sh next to it moves each done step back, newest first,
// never over anything. A revert writes <date>-<id>-revert.tsv instead. A
// log is never overwritten: when the name is taken (a rebuilt catalog
// starts its ids at 1 again, a second partial revert on the same day) it
// gets -2, -3 …. It returns the TSV's path below the photos root.
func (e *Engine) writeLog(cs catalog.Changeset, revert bool) (string, error) {
	at := cs.AppliedAt
	if revert {
		at = cs.RevertedAt
	}
	if at.IsZero() {
		at = e.now()
	}
	stem := fmt.Sprintf("%s-%d", at.Local().Format("2006-01-02"), cs.ID)
	if revert {
		stem += "-revert"
	}
	// The photos share may have dropped since: no log in its mount point.
	var empty *archivefs.EmptyError
	if err := e.fs.CanWrite(e.abs(archivefs.Dir + "/x")); errors.As(err, &empty) && empty.Gone {
		return "", err
	}
	dir := e.abs(catalog.ChangesRoot)
	if err := e.fs.MkdirAll(dir); err != nil {
		return "", err
	}
	for n := 1; n < 1000; n++ {
		base := stem
		if n > 1 {
			base = fmt.Sprintf("%s-%d", stem, n)
		}
		tsvPath := filepath.Join(dir, base+".tsv")
		if err := createNew(tsvPath, logTSV(cs, base, at, revert), 0o666); errors.Is(err, fs.ErrExist) {
			continue
		} else if err != nil {
			return "", err
		}
		if !revert {
			if err := createNew(filepath.Join(dir, base+"-undo.sh"), undoScript(cs), 0o777); err != nil {
				rerr := os.Remove(tsvPath) // keep the pair together under one name
				if errors.Is(err, fs.ErrExist) && rerr == nil {
					continue
				}
				return "", errors.Join(err, rerr)
			}
		}
		return catalog.ChangesRoot + base + ".tsv", nil
	}
	return "", fmt.Errorf("no free name for %s in %s", stem, catalog.ChangesRoot)
}

// createNew writes a file that must not exist yet (fs.ErrExist when it does).
func createNew(p, content string, mode os.FileMode) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	return errors.Join(err, f.Close())
}

// logTSV is the undo log of cs written under base.
func logTSV(cs catalog.Changeset, base string, at time.Time, revert bool) string {
	var b strings.Builder
	verb := "applied"
	if revert {
		verb = "reverted"
	}
	fmt.Fprintf(&b, "# SD2NAS changeset %d: %s\n", cs.ID, oneLine(cs.Title))
	fmt.Fprintf(&b, "# check %s, finding %s, %s %s\n", cs.CheckID, oneLine(cs.FindingKey), verb, at.UTC().Format(time.RFC3339))
	if !revert {
		fmt.Fprintf(&b, "# To undo it without SD2NAS, run %s-undo.sh (it never overwrites), then run the archive scan.\n", base)
	}
	b.WriteString("state\top\tfrom\tto\tsha256\tsize\tfiles\treason\toriginal_in_quarantine\tnew_sha256\tnew_size\n")
	for _, s := range cs.Steps {
		kind := s.Op
		if s.Dir {
			kind += " folder"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%d\n", s.State, kind, tsv(s.From), tsv(s.To), s.SHA256, s.Size, s.Files,
			tsv(s.Reason), tsv(s.QPath), s.NewSHA256, s.NewSize)
	}
	return b.String()
}

// undoScript is a shell script that moves cs's done steps back, newest
// first, from the photos root, never over anything, and a group's steps
// together or not at all.
func undoScript(cs catalog.Changeset) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	fmt.Fprintf(&b, "# Undoes SD2NAS changeset %d: %s\n", cs.ID, oneLine(cs.Title))
	b.WriteString("# Moves each changed path back, newest first. Nothing is overwritten: a path that is taken is skipped.\n")
	b.WriteString("# Paths that go together (a RAW and its JPG) move back together or not at all.\n")
	b.WriteString("# A rewritten file (Shift times) gets its original back from quarantine; the edited file goes next to it there.\n")
	b.WriteString("# Afterwards run the archive scan in SD2NAS, so its index follows.\n")
	b.WriteString("cd \"$(dirname \"$0\")/../../..\" || exit 1\n")
	b.WriteString("status=0\n")
	b.WriteString("undo() {\n")
	b.WriteString("  if [ ! -e \"$1\" ]; then echo \"skipped: $1 is not there\" >&2; status=1; return; fi\n")
	b.WriteString("  if [ -e \"$2\" ]; then echo \"skipped: $2 is taken\" >&2; status=1; return; fi\n")
	b.WriteString("  mv -- \"$1\" \"$2\" && echo \"moved back: $2\" || status=1\n")
	b.WriteString("}\n")
	b.WriteString(undoGroupFunc)
	b.WriteString(undoRewriteFunc)
	for i := len(cs.Steps) - 1; i >= 0; {
		// A group's done steps (they follow each other) go back together.
		j := i
		for j > 0 && cs.Steps[i].Group != 0 && cs.Steps[j-1].Group == cs.Steps[i].Group {
			j--
		}
		var done []catalog.ChangeStep
		for _, s := range cs.Steps[j : i+1] {
			if s.State == catalog.StepDone {
				done = append(done, s)
			}
		}
		switch {
		case len(done) == 1 && done[0].Op == catalog.OpRewrite:
			fmt.Fprintf(&b, "undo_rewrite %s %s %s\n", shQuote(done[0].To), shQuote(done[0].QPath), shQuote(done[0].From))
		case len(done) == 0:
		case len(done) == 1:
			fmt.Fprintf(&b, "undo %s %s\n", shQuote(done[0].To), shQuote(done[0].From))
		default:
			b.WriteString("undo_group")
			for _, s := range done {
				fmt.Fprintf(&b, " %s %s", shQuote(s.To), shQuote(s.From))
			}
			b.WriteString("\n")
		}
		i = j - 1
	}
	b.WriteString("exit $status\n")
	return b.String()
}

// undoGroupFunc moves a group's paths back together (arguments: from to
// from to …) or not at all: every source must be there and every target
// free before anything moves, and a move that fails puts back the ones
// before it.
const undoGroupFunc = `undo_group() {
  x=""
  for p in "$@"; do
    if [ -z "$x" ]; then x=$p; continue; fi
    if [ ! -e "$x" ]; then echo "skipped with the rest of its group: $x is not there" >&2; status=1; return; fi
    if [ -e "$p" ]; then echo "skipped with the rest of its group: $p is taken" >&2; status=1; return; fi
    x=""
  done
  m=0; x=""; failed=0
  for p in "$@"; do
    if [ -z "$x" ]; then x=$p; continue; fi
    if mv -- "$x" "$p"; then m=$((m+1)); else failed=1; break; fi
    x=""
  done
  k=0; x=""
  for p in "$@"; do
    if [ -z "$x" ]; then x=$p; continue; fi
    if [ "$failed" = 0 ]; then echo "moved back: $p"
    elif [ "$k" -lt "$m" ]; then mv -- "$p" "$x" && echo "put forward again with its group: $x" >&2 || echo "could not put forward again: $x" >&2
    fi
    k=$((k+1)); x=""
  done
  [ "$failed" = 0 ] || status=1
}
`

// undoRewriteFunc undoes a rewrite (arguments: the edited file, its
// original in quarantine, where the original goes back): the edited file
// moves next to the original in quarantine (its name + ".edited"), then
// the original moves back; nothing is overwritten, and if the original
// can't move the edited file is put back.
const undoRewriteFunc = `undo_rewrite() {
  aside="$2.edited"
  if [ ! -e "$1" ]; then echo "skipped: $1 is not there" >&2; status=1; return; fi
  if [ ! -e "$2" ]; then echo "skipped: its original $2 is not in quarantine (purged?)" >&2; status=1; return; fi
  if [ -e "$aside" ]; then echo "skipped: $aside is taken" >&2; status=1; return; fi
  if [ "$1" != "$3" ] && [ -e "$3" ]; then echo "skipped: $3 is taken" >&2; status=1; return; fi
  mv -- "$1" "$aside" || { status=1; return; }
  if mv -- "$2" "$3"; then echo "put the original back: $3 (the edited file is $aside)"
  else mv -- "$aside" "$1"; echo "could not put the original back: $3" >&2; status=1; fi
}
`

// shQuote quotes s for sh: inside single quotes nothing is special but the quote itself.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// tsv escapes a field: backslash, tab and line breaks.
func tsv(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`).Replace(s)
}

// oneLine keeps a comment on one line.
func oneLine(s string) string { return strings.NewReplacer("\n", " ", "\r", " ").Replace(s) }
