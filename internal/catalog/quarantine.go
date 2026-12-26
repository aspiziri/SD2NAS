package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/media"
)

// QuarantineRoot is the rel_path prefix of the quarantine folder (M8):
// outside Archive/, so neither the indexer nor Capture One sees it.
const QuarantineRoot = "Management/SD2NAS/Quarantine/"

// QuarantineFile is a file a check moved out of Archive/.
type QuarantineFile struct {
	ID          int64      `json:"id"`
	CheckID     string     `json:"check_id"`
	Day         string     `json:"day"` // YYYY-MM-DD: the folder under Quarantine/
	SHA256      string     `json:"sha256"`
	RelPath     string     `json:"rel_path"` // where it was
	QPath       string     `json:"qpath"`    // where it is, relative to the photos root
	Size        int64      `json:"size"`
	Mtime       int64      `json:"-"`
	KeptSHA256  string     `json:"kept_sha256,omitempty"` // the copy it was removed in favour of; "" = none
	KeptRelPath string     `json:"kept_rel_path,omitempty"`
	AssetCulled bool       `json:"asset_culled"` // the move culled its asset
	At          time.Time  `json:"quarantined_at"`
	Kind        media.Kind `json:"kind"` // the asset's kind; "" when the asset is gone
	// ChangesetID is the archive change that moved it here (a rewrite's
	// original, or its edited copy after a revert); 0 = a check's move.
	// Only that change's Revert brings a rewrite's original back.
	ChangesetID int64 `json:"changeset_id,omitempty"`
	// CheckedAt is when the file was last read in full since it was moved
	// here, VerifiedAt when it last matched SHA256; zero: never.
	CheckedAt  time.Time `json:"-"`
	VerifiedAt time.Time `json:"-"`
}

// QuarantineMove is one move into quarantine as the catalog records it.
// NewPrimary is set when the file was its asset's own path and the asset
// stays archived at that copy; nil with Cull for content leaving the
// archive; nil without Cull when the file was an archive copy.
type QuarantineMove struct {
	File       QuarantineFile
	NewPrimary *ArchiveCopy
	Cull       bool
}

// AddQuarantineIntent records, before f's file is moved, that it is about to
// be: a pending row, which no listing shows, and which RecordQuarantine
// (File.ID set) confirms. The qpath is reserved by it (unique).
func (d *DB) AddQuarantineIntent(ctx context.Context, f QuarantineFile) (int64, error) {
	sha, err := hexToBlob(f.SHA256)
	if err != nil {
		return 0, err
	}
	res, err := d.db.ExecContext(ctx, `INSERT INTO quarantine (check_id, day, sha256, rel_path, qpath, size, mtime,
		quarantined_at, pending) VALUES (?,?,?,?,?,?,?,?,1)`,
		f.CheckID, f.Day, sha, f.RelPath, f.QPath, f.Size, f.Mtime, formatTime(f.At))
	if err != nil {
		return 0, fmt.Errorf("quarantine intent for %s: %w", f.RelPath, err)
	}
	return res.LastInsertId()
}

// PendingQuarantine returns the quarantine rows whose move was never
// confirmed (a stop between the move and its record).
func (d *DB) PendingQuarantine(ctx context.Context) ([]QuarantineFile, error) {
	return d.quarantineFiles(ctx, "WHERE q.pending = 1")
}

// RecordQuarantine records a file already moved into quarantine, in one
// transaction with what it does to its asset. The asset must still be what
// the move assumed: archived with File.RelPath as its path (NewPrimary or
// Cull) or as one of its copies; otherwise it is a *WrongStateError or
// ErrNotFound, and nothing is recorded. With File.ID set it confirms that
// pending row (AddQuarantineIntent) instead of inserting one.
func (d *DB) RecordQuarantine(ctx context.Context, m QuarantineMove) error {
	f := m.File
	sha, err := hexToBlob(f.SHA256)
	if err != nil {
		return err
	}
	var kept any
	if f.KeptSHA256 != "" {
		if kept, err = hexToBlob(f.KeptSHA256); err != nil {
			return err
		}
	}
	var keptPath any
	if f.KeptRelPath != "" {
		keptPath = f.KeptRelPath
	}
	now := formatTime(f.At)
	err = d.tx(ctx, func(tx *sql.Tx) error {
		var (
			state string
			rel   sql.NullString
		)
		err := tx.QueryRowContext(ctx, "SELECT state, rel_path FROM assets WHERE sha256 = ?", sha).Scan(&state, &rel)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if state != string(StateArchived) {
			return &WrongStateError{Verb: "quarantine", SHA256: f.SHA256, State: AssetState(state)}
		}
		switch {
		case rel.String == f.RelPath && m.NewPrimary != nil:
			// The asset takes when the copy was last read and verified: the file it was at is leaving.
			if _, err := tx.ExecContext(ctx, `UPDATE assets SET rel_path = ?, mtime = ?, updated_at = ?,
				(checked_at, verified_at) = (SELECT checked_at, verified_at FROM archive_copies WHERE rel_path = ? AND sha256 = ?)
				WHERE sha256 = ?`, m.NewPrimary.RelPath, m.NewPrimary.Mtime, now, m.NewPrimary.RelPath, sha, sha); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, "DELETE FROM archive_copies WHERE rel_path = ? AND sha256 = ?", m.NewPrimary.RelPath, sha)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return errors.Join(err, fmt.Errorf("%s is no longer a copy of %s: %w", m.NewPrimary.RelPath, f.SHA256, ErrNotFound))
			}
		case rel.String == f.RelPath && m.Cull:
			// PLAN §6: a cull clears rel_path (a culled row with a path is an ignored missing file).
			if _, err := tx.ExecContext(ctx, "UPDATE assets SET state = 'culled', rel_path = NULL, updated_at = ? WHERE sha256 = ?", now, sha); err != nil {
				return err
			}
		case rel.String != f.RelPath && m.NewPrimary == nil && !m.Cull:
			res, err := tx.ExecContext(ctx, "DELETE FROM archive_copies WHERE rel_path = ? AND sha256 = ?", f.RelPath, sha)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return errors.Join(err, fmt.Errorf("%s is no longer a copy of %s: %w", f.RelPath, f.SHA256, ErrNotFound))
			}
		default:
			return fmt.Errorf("%s is no longer where the check found it: %w", f.RelPath, ErrNotFound)
		}
		if f.ID == 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO quarantine (check_id, day, sha256, rel_path, qpath, size, mtime,
				kept_sha256, kept_rel_path, asset_culled, quarantined_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
				f.CheckID, f.Day, sha, f.RelPath, f.QPath, f.Size, f.Mtime, kept, keptPath, m.Cull, now)
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE quarantine SET pending = 0, kept_sha256 = ?, kept_rel_path = ?, asset_culled = ?,
			quarantined_at = ? WHERE id = ? AND pending = 1 AND sha256 = ? AND rel_path = ? AND qpath = ?`,
			kept, keptPath, m.Cull, now, f.ID, sha, f.RelPath, f.QPath)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, fmt.Errorf("pending quarantine row %d: %w", f.ID, ErrNotFound))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record quarantine of %s: %w", f.RelPath, err)
	}
	return nil
}

// doubtfulRestore is SQL that holds when quarantined file q may not be
// healthy: it was read there and didn't match, or its content is damaged in
// the archive, or was before it went missing. A copy in the archive that was
// read since, and matched, settles it.
var doubtfulRestore = `(EXISTS (SELECT 1 FROM archive_damage d WHERE d.sha256 = q.sha256 AND (` + liveDamage + ` OR ` + goneDamage + `)
		AND NOT ` + healthyInArchive + `)
	OR q.checked_at IS NOT NULL AND q.verified_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM assets ha WHERE ha.sha256 = q.sha256 AND ha.state = 'archived'
			AND ha.verified_at >= q.checked_at AND NOT ` + damagedAt("ha") + `)
		AND NOT EXISTS (SELECT 1 FROM archive_copies hc WHERE hc.sha256 = q.sha256
			AND hc.verified_at >= q.checked_at AND NOT ` + damagedAt("hc") + `))`

// RecordRestore records that quarantined file id is back at its rel_path
// with modified time mtime, and drops its row: a culled asset is archived
// there again, one archived elsewhere (or staged) gets the path as an
// archive copy, a missing one moves there. When the asset no longer exists
// (forgotten), only the row goes: the next archive scan indexes the file.
//
// Content known to be damaged with no healthy copy in the archive stays in
// doubt: the restored file is recorded as one that couldn't be read (the
// same transaction, so a stop can't come between), until it is read and
// matches (MarkVerified). A card that holds the content stays blocked.
func (d *DB) RecordRestore(ctx context.Context, id, mtime int64, at time.Time) error {
	now := formatTime(at)
	err := d.tx(ctx, func(tx *sql.Tx) error {
		var (
			sha  []byte
			rel  string
			size int64
		)
		doubt := false
		err := tx.QueryRowContext(ctx, "SELECT sha256, rel_path, size, "+doubtfulRestore+" FROM quarantine q WHERE id = ? AND pending = 0", id).Scan(&sha, &rel, &size, &doubt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var (
			state   string
			current sql.NullString
		)
		err = tx.QueryRowContext(ctx, "SELECT state, rel_path FROM assets WHERE sha256 = ?", sha).Scan(&state, &current)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case state == string(StateArchived) && current.String == rel:
		case state == string(StateArchived), state == string(StateStaged):
			if _, err := tx.ExecContext(ctx, `INSERT INTO archive_copies (rel_path, sha256, size, mtime, checked_at) VALUES (?,?,?,?,?)
				ON CONFLICT(rel_path) DO UPDATE SET sha256 = excluded.sha256, size = excluded.size, mtime = excluded.mtime,
				checked_at = excluded.checked_at, verified_at = NULL`, rel, sha, size, mtime, now); err != nil {
				return err
			}
		default: // culled (by the move, or since) or missing: the content is back here
			if _, err := tx.ExecContext(ctx, `UPDATE assets SET state = 'archived', rel_path = ?, mtime = ?, updated_at = ?,
				checked_at = ? WHERE sha256 = ?`, rel, mtime, now, now, sha); err != nil {
				return err
			}
		}
		if doubt {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO archive_damage (rel_path, sha256, found_sha256, size, mtime, found_at, checked_at)
				VALUES (?,?,NULL,?,?,?,?)`, rel, sha, size, mtime, now, now); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM quarantine WHERE id = ?", id)
		return err
	})
	if err != nil {
		return fmt.Errorf("record restore of quarantined file %d: %w", id, err)
	}
	return nil
}

// DropQuarantine deletes quarantine row id (its file was purged, or is
// gone), and damage recorded for that file unless it is still in the archive.
func (d *DB) DropQuarantine(ctx context.Context, id int64) error {
	err := d.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM archive_damage AS d WHERE NOT `+liveDamage+` AND NOT `+goneDamage+`
			AND EXISTS (SELECT 1 FROM quarantine q WHERE q.id = ? AND q.rel_path = d.rel_path AND q.sha256 = d.sha256)`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM quarantine WHERE id = ?", id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, ErrNotFound)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("drop quarantined file %d: %w", id, err)
	}
	return nil
}

// QuarantinedCopiesOf returns the quarantined files moved there with content sha.
func (d *DB) QuarantinedCopiesOf(ctx context.Context, sha string) ([]QuarantineFile, error) {
	b, err := hexToBlob(sha)
	if err != nil {
		return nil, err
	}
	return d.quarantineFiles(ctx, "WHERE q.pending = 0 AND q.sha256 = ?", b)
}

// MarkQuarantineRead records that quarantined file id was read in full at
// at, and whether it still matched its hash.
func (d *DB) MarkQuarantineRead(ctx context.Context, id int64, matched bool, at time.Time) error {
	var verified any
	if matched {
		verified = formatTime(at)
	}
	return d.exactlyOne(ctx, fmt.Sprintf("mark quarantined file %d read", id),
		"UPDATE quarantine SET checked_at = ?, verified_at = ? WHERE id = ?", formatTime(at), verified, id)
}

const quarantineCols = `q.id, q.check_id, q.day, q.sha256, q.rel_path, q.qpath, q.size, q.mtime, q.kept_sha256,
	q.kept_rel_path, q.asset_culled, q.quarantined_at, COALESCE(a.kind, ''), COALESCE(q.changeset_id, 0),
	q.checked_at, q.verified_at`

func (d *DB) quarantineFiles(ctx context.Context, where string, args ...any) ([]QuarantineFile, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT "+quarantineCols+
		" FROM quarantine q LEFT JOIN assets a ON a.sha256 = q.sha256 "+where+" ORDER BY q.day DESC, q.check_id, COALESCE(q.changeset_id, 0), q.rel_path, q.id", args...)
	if err != nil {
		return nil, fmt.Errorf("quarantined files: %w", err)
	}
	var out []QuarantineFile
	for rows.Next() {
		var (
			f         QuarantineFile
			sha, kept []byte
			keptPath  sql.NullString
			kind, at  string

			checked, verified sql.NullString
		)
		if err := rows.Scan(&f.ID, &f.CheckID, &f.Day, &sha, &f.RelPath, &f.QPath, &f.Size, &f.Mtime, &kept,
			&keptPath, &f.AssetCulled, &at, &kind, &f.ChangesetID, &checked, &verified); err != nil {
			return nil, errors.Join(fmt.Errorf("quarantined files: %w", err), rows.Close())
		}
		f.SHA256 = blobToHex(sha)
		if kept != nil {
			f.KeptSHA256 = blobToHex(kept)
		}
		f.KeptRelPath = keptPath.String
		f.Kind = media.Kind(kind)
		if f.At, err = parseTime(at); err != nil {
			return nil, errors.Join(fmt.Errorf("quarantined file %d: parse quarantined_at: %w", f.ID, err), rows.Close())
		}
		if f.CheckedAt, err = optTime(checked); err != nil {
			return nil, errors.Join(fmt.Errorf("quarantined file %d: parse checked_at: %w", f.ID, err), rows.Close())
		}
		if f.VerifiedAt, err = optTime(verified); err != nil {
			return nil, errors.Join(fmt.Errorf("quarantined file %d: parse verified_at: %w", f.ID, err), rows.Close())
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("quarantined files: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("quarantined files: %w", err)
	}
	return out, nil
}

// QuarantineFiles returns every quarantined file, newest day first, then by check and path.
func (d *DB) QuarantineFiles(ctx context.Context) ([]QuarantineFile, error) {
	return d.quarantineFiles(ctx, "WHERE q.pending = 0")
}

// QuarantineFilesByID returns the quarantined files with these ids; unknown ids are absent.
func (d *DB) QuarantineFilesByID(ctx context.Context, ids []int64) ([]QuarantineFile, error) {
	var out []QuarantineFile
	for start := 0; start < len(ids); start += hashChunk {
		chunk := ids[start:min(start+hashChunk, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		ff, err := d.quarantineFiles(ctx, "WHERE q.pending = 0 AND q.id IN (?"+strings.Repeat(",?", len(chunk)-1)+")", args...)
		if err != nil {
			return nil, err
		}
		out = append(out, ff...)
	}
	return out, nil
}

// QuarantineTotals returns how many files are in quarantine and their size.
func (d *DB) QuarantineTotals(ctx context.Context) (files int, bytes int64, err error) {
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM(size), 0) FROM quarantine WHERE pending = 0").Scan(&files, &bytes); err != nil {
		return 0, 0, fmt.Errorf("quarantine totals: %w", err)
	}
	return files, bytes, nil
}

// QuarantinePathOf returns where content sha sits in quarantine (the newest
// row), or ErrNotFound. Thumbnails of a quarantined file come from there.
func (d *DB) QuarantinePathOf(ctx context.Context, sha string) (string, error) {
	b, err := hexToBlob(sha)
	if err != nil {
		return "", err
	}
	var p string
	err = d.db.QueryRowContext(ctx, "SELECT qpath FROM quarantine WHERE sha256 = ? AND pending = 0 ORDER BY id DESC LIMIT 1", b).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("quarantine path of %s: %w", sha, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("quarantine path of %s: %w", sha, err)
	}
	return p, nil
}

// ArchiveCopiesOf returns the archive copies of content sha, by rel_path.
func (d *DB) ArchiveCopiesOf(ctx context.Context, sha string) ([]ArchiveCopy, error) {
	b, err := hexToBlob(sha)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, "SELECT rel_path, size, mtime, checked_at FROM archive_copies WHERE sha256 = ? ORDER BY rel_path", b)
	if err != nil {
		return nil, fmt.Errorf("archive copies of %s: %w", sha, err)
	}
	var out []ArchiveCopy
	for rows.Next() {
		c := ArchiveCopy{SHA256: sha}
		var checked string
		if err := rows.Scan(&c.RelPath, &c.Size, &c.Mtime, &checked); err != nil {
			return nil, errors.Join(fmt.Errorf("archive copies of %s: %w", sha, err), rows.Close())
		}
		if c.CheckedAt, err = parseTime(checked); err != nil {
			return nil, errors.Join(fmt.Errorf("archive copy %s: parse checked_at: %w", c.RelPath, err), rows.Close())
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("archive copies of %s: %w", sha, err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("archive copies of %s: %w", sha, err)
	}
	return out, nil
}
