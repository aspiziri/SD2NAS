package archiveops

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	dir := e.abs(catalog.ChangesRoot)
	if err := os.MkdirAll(dir, 0o777); err != nil {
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
	b.WriteString("state\top\tfrom\tto\tsha256\tsize\tfiles\treason\n")
	for _, s := range cs.Steps {
		kind := s.Op
		if s.Dir {
			kind += " folder"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%s\n", s.State, kind, tsv(s.From), tsv(s.To), s.SHA256, s.Size, s.Files, tsv(s.Reason))
	}
	return b.String()
}

// undoScript is a shell script that moves cs's done steps back, newest
// first, from the photos root, never over anything.
func undoScript(cs catalog.Changeset) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	fmt.Fprintf(&b, "# Undoes SD2NAS changeset %d: %s\n", cs.ID, oneLine(cs.Title))
	b.WriteString("# Moves each changed path back, newest first. Nothing is overwritten: a path that is taken is skipped.\n")
	b.WriteString("# Afterwards run the archive scan in SD2NAS, so its index follows.\n")
	b.WriteString("cd \"$(dirname \"$0\")/../../..\" || exit 1\n")
	b.WriteString("status=0\n")
	b.WriteString("undo() {\n")
	b.WriteString("  if [ ! -e \"$1\" ]; then echo \"skipped: $1 is not there\" >&2; status=1; return; fi\n")
	b.WriteString("  if [ -e \"$2\" ]; then echo \"skipped: $2 is taken\" >&2; status=1; return; fi\n")
	b.WriteString("  mv -- \"$1\" \"$2\" && echo \"moved back: $2\" || status=1\n")
	b.WriteString("}\n")
	for i := len(cs.Steps) - 1; i >= 0; i-- {
		if s := cs.Steps[i]; s.State == catalog.StepDone {
			fmt.Fprintf(&b, "undo %s %s\n", shQuote(s.To), shQuote(s.From))
		}
	}
	b.WriteString("exit $status\n")
	return b.String()
}

// shQuote quotes s for sh: inside single quotes nothing is special but the quote itself.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// tsv escapes a field: backslash, tab and line breaks.
func tsv(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`).Replace(s)
}

// oneLine keeps a comment on one line.
func oneLine(s string) string { return strings.NewReplacer("\n", " ", "\r", " ").Replace(s) }
