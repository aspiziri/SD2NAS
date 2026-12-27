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

// Silent damage (MYPR-652): archive files whose contents changed although
// their size and modified time didn't. The catalog keeps the hash the file
// should have; an archive_damage row says it no longer does. A row counts
// (is live) only while its path is catalogued with the same content, size
// and time: a file that was replaced, edited, moved away or accepted as
// changed settles its row by itself. One that went missing doesn't: its
// good contents are still not in the archive (Missing).

// ArchiveDamage is an archive file known to be damaged.
type ArchiveDamage struct {
	RelPath     string
	SHA256      string // the content it should have
	FoundSHA256 string // what it reads as; "" = it can't be read
	Size        int64
	Mtime       int64
	FoundAt     time.Time // when the damage was first found
	CheckedAt   time.Time // when it was last read
	Live        bool      // the catalog still lists the file as it was then
	Missing     bool      // the file has gone from the archive since, and its content with it

	Kind        media.Kind // of the content's asset
	FirstIngest int64      // the import that brought the content in; 0 = none
}

// ArchiveFile is one catalogued file under Archive/: an archived asset's own
// path (Primary) or a copy.
type ArchiveFile struct {
	RelPath    string
	SHA256     string
	Size       int64
	Mtime      int64
	Kind       media.Kind
	Primary    bool
	Damaged    bool      // a live damage row says so
	CheckedAt  time.Time // last read, indexed or moved; zero: never
	VerifiedAt time.Time // last read in full and matching SHA256; zero: not since it was indexed
}

// damagedAt is SQL that holds when the file of row t (assets or
// archive_copies, by alias) is known to be damaged.
func damagedAt(t string) string { return damageAt(t, "") }

// diskErrorAt is damagedAt for a file the disk couldn't read: it may be fine.
func diskErrorAt(t string) string { return damageAt(t, " AND dd.found_sha256 IS NULL") }

func damageAt(t, and string) string {
	return `EXISTS (SELECT 1 FROM archive_damage dd WHERE dd.rel_path = ` + t + `.rel_path AND dd.sha256 = ` + t + `.sha256
		AND dd.size = ` + t + `.size AND dd.mtime = COALESCE(` + t + `.mtime, 0)` + and + `)`
}

// liveDamage is SQL that holds when archive_damage row d counts: its path is
// an archived asset's, or a copy of an archived or staged asset's content,
// with the same content, size and time.
const liveDamage = `(EXISTS (SELECT 1 FROM assets la WHERE la.sha256 = d.sha256 AND la.state = 'archived'
		AND la.rel_path = d.rel_path AND la.size = d.size AND COALESCE(la.mtime, 0) = d.mtime)
	OR EXISTS (SELECT 1 FROM archive_copies lc JOIN assets la ON la.sha256 = lc.sha256 WHERE lc.rel_path = d.rel_path
		AND lc.sha256 = d.sha256 AND lc.size = d.size AND lc.mtime = d.mtime AND la.state IN ('archived','staged')))`

// goneDamage is SQL that holds when archive_damage row d is of content that
// went missing from the archive with the damaged file.
const goneDamage = `EXISTS (SELECT 1 FROM assets ga WHERE ga.sha256 = d.sha256 AND ga.state = 'missing'
	AND ga.rel_path = d.rel_path AND ga.size = d.size AND COALESCE(ga.mtime, 0) = d.mtime)`

// healthyInArchive is SQL that holds when another archive path of damaged
// row d's content was read in full after the damage was found, matched, and
// isn't known to be damaged. A copy nobody has read since doesn't count, nor
// does one in quarantine: it can still be purged.
var healthyInArchive = `(EXISTS (SELECT 1 FROM assets ha WHERE ha.sha256 = d.sha256 AND ha.state = 'archived'
		AND ha.verified_at >= d.found_at AND NOT ` + damagedAt("ha") + `)
	OR EXISTS (SELECT 1 FROM archive_copies hc WHERE hc.sha256 = d.sha256
		AND hc.verified_at >= d.found_at AND NOT ` + damagedAt("hc") + `))`

// archiveFiles is every file a silent damage check covers.
var archiveFiles = `(SELECT a.rel_path, a.sha256, a.size, COALESCE(a.mtime, 0) AS mtime, a.kind, 1 AS main, ` + damagedAt("a") + ` AS damaged,
		a.checked_at, a.verified_at
		FROM assets a WHERE a.state = 'archived' AND a.rel_path >= 'Archive/' AND a.rel_path < 'Archive0'
	UNION ALL SELECT c.rel_path, c.sha256, c.size, c.mtime, a.kind, 0, ` + damagedAt("c") + `, c.checked_at, c.verified_at
		FROM archive_copies c JOIN assets a ON a.sha256 = c.sha256
		WHERE a.state IN ('archived','staged') AND c.rel_path >= 'Archive/' AND c.rel_path < 'Archive0')`

// ArchiveFiles returns every catalogued file under Archive/, the one read
// longest ago first (never read before all others), then by path.
func (d *DB) ArchiveFiles(ctx context.Context) ([]ArchiveFile, error) {
	return d.archiveFiles(ctx, "archive files", "")
}

// ArchiveFilesOf returns the files under Archive/ catalogued with content sha.
func (d *DB) ArchiveFilesOf(ctx context.Context, sha string) ([]ArchiveFile, error) {
	b, err := hexToBlob(sha)
	if err != nil {
		return nil, err
	}
	return d.archiveFiles(ctx, "archive files of "+sha, "WHERE sha256 = ?", b)
}

// Renamed reports whether the archive file at rel, catalogued with content
// want, size and mtime, reads as found because files were renamed among
// themselves rather than because it was damaged. found must be the content
// of another catalogued file that is no longer at any path listed for it
// (it is here now), and want must turn up at another path; a rename keeps
// the size and modified time, so only files with these are looked at. A
// damaged file somebody copied fails the first test: the copy holds the
// damaged contents too (MYPR-652). hash reads a file under the photos
// share; one it can't read is no sign of a rename.
func (d *DB) Renamed(ctx context.Context, rel, want, found string, size, mtime int64, hash func(rel string) (string, error)) (bool, error) {
	known, err := d.AssetsByHash(ctx, []string{found})
	if err != nil || len(known) == 0 {
		return false, err
	}
	read := map[string]string{}
	holds := func(fs []ArchiveFile, sha string) (bool, error) {
		for _, f := range fs {
			if f.RelPath == rel {
				continue
			}
			got, ok := read[f.RelPath]
			if !ok {
				if got, err = hash(f.RelPath); err != nil {
					if ctx.Err() != nil {
						return false, ctx.Err()
					}
					got = ""
				}
				read[f.RelPath] = got
			}
			if got == sha {
				return true, nil
			}
		}
		return false, nil
	}
	own, err := d.ArchiveFilesOf(ctx, found)
	if err != nil {
		return false, err
	}
	if still, err := holds(own, found); err != nil || still {
		return false, err
	}
	like, err := d.archiveFiles(ctx, "archive files like "+rel, "WHERE size = ? AND mtime = ?", size, mtime)
	if err != nil {
		return false, err
	}
	return holds(like, want)
}

func (d *DB) archiveFiles(ctx context.Context, what, where string, args ...any) ([]ArchiveFile, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT rel_path, sha256, size, mtime, kind, main, damaged, checked_at, verified_at FROM "+
		archiveFiles+" "+where+" ORDER BY checked_at, rel_path", args...) // NULLs sort first
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	var out []ArchiveFile
	for rows.Next() {
		var (
			f                 ArchiveFile
			sha               []byte
			kind              string
			checked, verified sql.NullString
		)
		if err := rows.Scan(&f.RelPath, &sha, &f.Size, &f.Mtime, &kind, &f.Primary, &f.Damaged, &checked, &verified); err != nil {
			return nil, errors.Join(fmt.Errorf("%s: %w", what, err), rows.Close())
		}
		f.SHA256, f.Kind = blobToHex(sha), media.Kind(kind)
		if f.CheckedAt, err = optTime(checked); err != nil {
			return nil, errors.Join(fmt.Errorf("%s: parse checked_at: %w", f.RelPath, err), rows.Close())
		}
		if f.VerifiedAt, err = optTime(verified); err != nil {
			return nil, errors.Join(fmt.Errorf("%s: parse verified_at: %w", f.RelPath, err), rows.Close())
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", what, err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// ArchiveCoverage returns how many files are catalogued under Archive/, and
// how many of them were read in full again since they were indexed.
func (d *DB) ArchiveCoverage(ctx context.Context) (files, checked int, err error) {
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*), COUNT(CASE WHEN verified_at IS NOT NULL OR damaged THEN 1 END) FROM "+
		archiveFiles).Scan(&files, &checked); err != nil {
		return 0, 0, fmt.Errorf("archive coverage: %w", err)
	}
	return files, checked, nil
}

// ArchiveDamages returns every damage row, live or not, by rel_path.
func (d *DB) ArchiveDamages(ctx context.Context) ([]ArchiveDamage, error) {
	return d.archiveDamages(ctx, "")
}

// ArchiveDamagesOf returns the damage rows of content sha that count (live
// or missing), by rel_path.
func (d *DB) ArchiveDamagesOf(ctx context.Context, sha string) ([]ArchiveDamage, error) {
	b, err := hexToBlob(sha)
	if err != nil {
		return nil, err
	}
	return d.archiveDamages(ctx, "WHERE d.sha256 = ? AND ("+liveDamage+" OR "+goneDamage+")", b)
}

func (d *DB) archiveDamages(ctx context.Context, where string, args ...any) ([]ArchiveDamage, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT d.rel_path, d.sha256, d.found_sha256, d.size, d.mtime, d.found_at, d.checked_at,
		`+liveDamage+`, `+goneDamage+`, COALESCE(a.kind, ''), COALESCE(a.first_ingest, 0)
		FROM archive_damage d LEFT JOIN assets a ON a.sha256 = d.sha256 `+where+` ORDER BY d.rel_path`, args...)
	if err != nil {
		return nil, fmt.Errorf("archive damage: %w", err)
	}
	var out []ArchiveDamage
	for rows.Next() {
		var (
			x                  ArchiveDamage
			sha, found         []byte
			foundAt, checkedAt string
			kind               string
		)
		if err := rows.Scan(&x.RelPath, &sha, &found, &x.Size, &x.Mtime, &foundAt, &checkedAt, &x.Live, &x.Missing, &kind, &x.FirstIngest); err != nil {
			return nil, errors.Join(fmt.Errorf("archive damage: %w", err), rows.Close())
		}
		x.SHA256, x.Kind = blobToHex(sha), media.Kind(kind)
		if found != nil {
			x.FoundSHA256 = blobToHex(found)
		}
		if x.FoundAt, err = parseTime(foundAt); err != nil {
			return nil, errors.Join(fmt.Errorf("damage of %s: parse found_at: %w", x.RelPath, err), rows.Close())
		}
		if x.CheckedAt, err = parseTime(checkedAt); err != nil {
			return nil, errors.Join(fmt.Errorf("damage of %s: parse checked_at: %w", x.RelPath, err), rows.Close())
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("archive damage: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("archive damage: %w", err)
	}
	return out, nil
}

// RecordDamage records that the file at x.RelPath, catalogued with content
// x.SHA256, x.Size and x.Mtime, was read at at and didn't match: it reads as
// x.FoundSHA256, or can't be read (""). The asset stays as it is. Damage
// known before keeps its found_at. ErrNotFound when the catalog no longer
// lists the file like that.
func (d *DB) RecordDamage(ctx context.Context, x ArchiveDamage, at time.Time) error {
	sha, err := hexToBlob(x.SHA256)
	if err != nil {
		return err
	}
	found, err := hexOrNil(x.FoundSHA256)
	if err != nil {
		return err
	}
	if x.SHA256 == x.FoundSHA256 {
		return fmt.Errorf("record damage of %s: the content did not change", x.RelPath)
	}
	now := formatTime(at)
	err = d.tx(ctx, func(tx *sql.Tx) error {
		n, err := markRead(ctx, tx, "checked_at = ?", []any{now}, x.RelPath, sha, x.Size, x.Mtime)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO archive_damage (rel_path, sha256, found_sha256, size, mtime, found_at, checked_at)
			VALUES (?,?,?,?,?,?,?) ON CONFLICT(rel_path) DO UPDATE SET
			found_at = CASE WHEN sha256 = excluded.sha256 AND size = excluded.size AND mtime = excluded.mtime THEN found_at ELSE excluded.found_at END,
			sha256 = excluded.sha256, found_sha256 = excluded.found_sha256, size = excluded.size, mtime = excluded.mtime,
			checked_at = excluded.checked_at`, x.RelPath, sha, found, x.Size, x.Mtime, now, now)
		return err
	})
	if err != nil {
		return fmt.Errorf("record damage of %s: %w", x.RelPath, err)
	}
	return nil
}

// MarkVerified records that the file at rel, catalogued with content sha,
// size and mtime, was read in full at at and matches: damage recorded there
// is settled, unless it is of other content that went missing from that
// path. A path the catalog no longer lists like that is left alone.
func (d *DB) MarkVerified(ctx context.Context, rel, sha string, size, mtime int64, at time.Time) error {
	b, err := hexToBlob(sha)
	if err != nil {
		return err
	}
	now := formatTime(at)
	err = d.tx(ctx, func(tx *sql.Tx) error {
		n, err := markRead(ctx, tx, "checked_at = ?, verified_at = ?", []any{now, now}, rel, b, size, mtime)
		if err != nil || n == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM archive_damage AS d WHERE d.rel_path = ? AND NOT "+goneDamage, rel)
		return err
	})
	if err != nil {
		return fmt.Errorf("mark %s verified: %w", rel, err)
	}
	return nil
}

// MarkChecked records that the file at rel, catalogued with content sha,
// size and mtime, was read at at, without saying that it matched.
func (d *DB) MarkChecked(ctx context.Context, rel, sha string, size, mtime int64, at time.Time) error {
	b, err := hexToBlob(sha)
	if err != nil {
		return err
	}
	if err := d.tx(ctx, func(tx *sql.Tx) error {
		_, err := markRead(ctx, tx, "checked_at = ?", []any{formatTime(at)}, rel, b, size, mtime)
		return err
	}); err != nil {
		return fmt.Errorf("mark %s checked: %w", rel, err)
	}
	return nil
}

// markRead sets set on the asset or copy catalogued at rel with content sha,
// size and mtime, and returns how many rows that was.
func markRead(ctx context.Context, tx *sql.Tx, set string, args []any, rel string, sha []byte, size, mtime int64) (int64, error) {
	args = append(args, rel, sha, size, mtime)
	var n int64
	for _, q := range []string{
		"UPDATE assets SET " + set + " WHERE rel_path = ? AND sha256 = ? AND size = ? AND COALESCE(mtime, 0) = ? AND state = 'archived'",
		"UPDATE archive_copies SET " + set + " WHERE rel_path = ? AND sha256 = ? AND size = ? AND mtime = ?",
	} {
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return 0, err
		}
		k, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		n += k
	}
	return n, nil
}

// ClearDamage drops the damage recorded at rel: the indexer read other
// content there and recorded it.
func (d *DB) ClearDamage(ctx context.Context, rel string) error {
	if _, err := d.db.ExecContext(ctx, "DELETE FROM archive_damage WHERE rel_path = ?", rel); err != nil {
		return fmt.Errorf("clear damage of %s: %w", rel, err)
	}
	return nil
}

// MoveDamage carries the damage recorded at from to to: the indexer found
// the damaged file moved there.
func (d *DB) MoveDamage(ctx context.Context, from, to string) error {
	if _, err := d.db.ExecContext(ctx, "UPDATE OR REPLACE archive_damage SET rel_path = ? WHERE rel_path = ?", to, from); err != nil {
		return fmt.Errorf("move damage of %s: %w", from, err)
	}
	return nil
}

// addBlocks takes SafeToFormat back from each finished import of ins whose
// card may hold the last good copy of a file: its archive file is damaged
// (addDamaged) or went missing (addGone) since. It is worked out when an
// import is read, so it covers every past import, and goes once the content
// is back.
func (d *DB) addBlocks(ctx context.Context, ins []Ingest) error {
	at := map[int64]int{}
	var ids []any
	for i, in := range ins {
		if in.Status == StatusDone {
			at[in.ID] = i
			ids = append(ids, in.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if err := d.addDamaged(ctx, ins, at, ids); err != nil {
		return err
	}
	return d.addGone(ctx, ins, at, ids)
}

// addGone sets Gone on the imports with ids (ins[at[id]]) that hold a file
// missing from the archive now, though it wasn't when they ran: the ones
// that were are in Counts.Missing. A file the owner ignored was deleted on
// purpose and isn't missing, nor is one in a folder that is only empty right
// now (the indexer leaves those archived). A damaged file is in Damaged.
func (d *DB) addGone(ctx context.Context, ins []Ingest, at map[int64]int, ids []any) error {
	rows, err := d.db.QueryContext(ctx, `SELECT f.ingest_id, COUNT(DISTINCT a.sha256)
		FROM assets a CROSS JOIN ingest_files f ON f.sha256 = a.sha256
		WHERE a.state = 'missing' AND f.outcome IN ('new','in_archive','in_staging','seen_before')
		AND NOT EXISTS (SELECT 1 FROM archive_damage d WHERE d.sha256 = a.sha256 AND `+goneDamage+`)
		AND f.ingest_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) GROUP BY 1`, ids...)
	if err != nil {
		return fmt.Errorf("missing files of imports: %w", err)
	}
	for rows.Next() {
		var (
			id int64
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return errors.Join(fmt.Errorf("missing files of imports: %w", err), rows.Close())
		}
		in := &ins[at[id]]
		in.Gone, in.SafeToFormat = n, false
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("missing files of imports: %w", err)
	}
	return nil
}

// addDamaged sets Damaged on the imports with ids (ins[at[id]]) that hold the
// original of a damaged archive file with no healthy copy in the archive. A
// damaged file that went missing since counts too (DamagedMissing); an
// accepted change doesn't.
func (d *DB) addDamaged(ctx context.Context, ins []Ingest, at map[int64]int, ids []any) error {
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT f.ingest_id, d.rel_path, `+goneDamage+`
		FROM archive_damage d JOIN ingest_files f ON f.sha256 = d.sha256
		WHERE (`+liveDamage+` AND EXISTS (SELECT 1 FROM assets a WHERE a.sha256 = d.sha256 AND a.state = 'archived') OR `+goneDamage+`)
		AND NOT `+healthyInArchive+` AND f.ingest_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) ORDER BY 1, 2`, ids...)
	if err != nil {
		return fmt.Errorf("damaged files of imports: %w", err)
	}
	for rows.Next() {
		var (
			id   int64
			rel  string
			gone bool
		)
		if err := rows.Scan(&id, &rel, &gone); err != nil {
			return errors.Join(fmt.Errorf("damaged files of imports: %w", err), rows.Close())
		}
		in := &ins[at[id]]
		in.Damaged = append(in.Damaged, rel)
		if gone {
			in.DamagedMissing++
		}
		in.SafeToFormat = false
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("damaged files of imports: %w", err)
	}
	return nil
}
