package ingest

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// Levels of the card script's notification.
const (
	LevelNormal  = "normal"
	LevelWarning = "warning"
	LevelAlert   = "alert"
)

func formatGB(b uint64) string {
	return fmt.Sprintf("%.1f GB", float64(b)/1e9)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// oneLine replaces control characters with spaces and trims the result.
func oneLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}

// CardName is the card's display name: the label (with control characters
// replaced by spaces and trimmed), else the last element of CardPath, else "card".
func CardName(in catalog.Ingest) string {
	if name := oneLine(in.CardLabel); name != "" {
		return name
	}
	if in.CardPath != "" {
		if name := oneLine(filepath.Base(in.CardPath)); name != "" && name != "." && name != string(filepath.Separator) {
			return name
		}
	}
	return "card"
}

// Describe returns the two lines the card script turns into an Unraid
// notification: a level and a one-line message (no control characters).
func Describe(in catalog.Ingest) (level, message string) {
	level, body := describeBody(in)
	return level, oneLine(CardName(in) + ": " + body)
}

func describeBody(in catalog.Ingest) (level, body string) {
	c := in.Counts
	switch in.Status {
	case catalog.StatusQueued:
		return LevelNormal, "waiting for another import to finish."
	case catalog.StatusRunning:
		return LevelNormal, "importing."
	case catalog.StatusRefused:
		return LevelAlert, "not imported, " + in.Error + ". Card left mounted."
	case catalog.StatusFailed:
		body = "import failed: " + in.Error + "."
		if c.New > 0 {
			body += fmt.Sprintf(" %d new copied before it stopped.", c.New)
		}
		return LevelAlert, body + " Card left mounted."
	case catalog.StatusCancelled:
		body = "import cancelled because SD2NAS stopped."
		if c.New > 0 {
			body += fmt.Sprintf(" %d new copied.", c.New)
		}
		return LevelAlert, body + " Card left mounted."
	case catalog.StatusDone:
		return describeDone(in)
	}
	return LevelAlert, fmt.Sprintf("unexpected import status %q.", in.Status)
}

func describeDone(in catalog.Ingest) (level, body string) {
	c := in.Counts
	if !in.ForgottenAt.IsZero() {
		// Forgetting drops the files from the catalog, so "safe to format" would be false.
		return LevelWarning, "forgotten on " + in.ForgottenAt.Format("2006-01-02") +
			": the files it brought in are no longer tracked, so inserting the card imports them again. Do not format the card."
	}
	if c.Seen == 0 && c.Unsupported == 0 {
		return LevelWarning, "no photos or videos found. Do not format the card."
	}
	known := c.InArchive + c.InStaging + c.SeenBefore
	body = fmt.Sprintf("%d new, %d already known", c.New, known)
	if c.Failed > 0 {
		body += fmt.Sprintf(", %d failed", c.Failed)
	}
	if c.Missing > 0 {
		body += ", " + missingCopies(c.Missing)
	}
	if c.Unsupported > 0 {
		body += fmt.Sprintf(", %d %s not imported", c.Unsupported, plural(c.Unsupported, "file", "files"))
		body += describeExts(in.UnsupportedExts)
	}
	body += "."
	if !in.SafeToFormat {
		return LevelWarning, body + " Do not format the card." + missingAdvice(c.Missing) + goneCopies(in.Gone) + damagedCopies(in.Damaged, in.DamagedMissing)
	}
	body += " Card safe to format."
	if in.ClockWarnings > 0 {
		return LevelWarning, body + fmt.Sprintf(" Check the camera clock: %d %s suspicious capture times.",
			in.ClockWarnings, plural(in.ClockWarnings, "file has", "files have"))
	}
	return LevelNormal, body
}

// missingCopies says how many card files match an asset whose archive copy is gone.
func missingCopies(n int) string {
	if n == 1 {
		return "1 file's archive copy is missing"
	}
	return fmt.Sprintf("%d files' archive copies are missing", n)
}

// missingAdvice says what to do about n card files whose archive copy this
// import didn't find: only a scan can tell a moved file from one that is gone.
func missingAdvice(n int) string {
	switch {
	case n == 0:
		return ""
	case n == 1:
		return " The missing copy may have been moved: run an archive scan, then import the card again."
	}
	return " The missing copies may have been moved: run an archive scan, then import the card again."
}

// goneCopies says how many of the card's files went missing from the archive
// after its import, and what lifts the block.
func goneCopies(n int) string {
	switch {
	case n == 0:
		return ""
	case n == 1:
		return " 1 of its files has gone missing from the archive since. Put it back, or ignore it on the Archive index page if you deleted it on purpose."
	}
	return fmt.Sprintf(" %d of its files have gone missing from the archive since. Put them back, or ignore them on the Archive index page if you deleted them on purpose.", n)
}

// damagedCopies names the archive files that are damaged while this card may
// hold their only good copy, and what lifts the block. missing of them have
// gone from the archive since, so their change can't be accepted any more.
func damagedCopies(rels []string, missing int) string {
	is, are := " is damaged", " are damaged"
	if missing > 0 {
		is, are = " was damaged and is now missing from the archive", " are damaged or missing"
	}
	fix := " Restore a healthy copy, or accept the change: see Silent damage under Archive, Checks."
	if missing == len(rels) {
		fix = " Restore a healthy copy: see Silent damage under Archive, Checks."
	}
	switch n := len(rels) - 1; {
	case n < 0:
		return ""
	case n == 0:
		return " " + rels[0] + is + ", and this card may hold the only good copy." + fix
	default:
		return fmt.Sprintf(" %s and %d more archive %s%s, and this card may hold the only good copies.", rels[0], n, plural(n, "file", "files"), are) + fix
	}
}

// maxExts is how many unsupported extensions the message names.
const maxExts = 5

// describeExts names the unsupported extensions, e.g. " (.360, .mkv)", so
// the owner can decide whether formatting would lose anything.
func describeExts(exts []string) string {
	if len(exts) == 0 {
		return ""
	}
	names := make([]string, 0, maxExts)
	for i, e := range exts {
		if i == maxExts {
			break
		}
		if e == "" {
			e = "no extension"
		}
		names = append(names, e)
	}
	s := strings.Join(names, ", ")
	if len(exts) > maxExts {
		s += fmt.Sprintf(" and %d more", len(exts)-maxExts)
	}
	return " (" + s + ")"
}
