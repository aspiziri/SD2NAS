package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Damaged pictures (MYPR-652): what reading a photo's picture all the way
// through told, once per content hash. A row is only ever written from a
// file that was read in full and matched its hash, so it holds for every
// copy of the content.

// Verdicts of a picture check (picture_checks.verdict).
const (
	PictureOK        = "ok"        // no damage found
	PictureDamaged   = "damaged"   // it can't be read all the way through
	PicturePossible  = "possible"  // something is off, but it may be fine
	PictureUnchecked = "unchecked" // SD2NAS can't tell: format not supported, too large, took too long
)

// PictureCheck is the result for one content hash. Stopped: a decoder was
// stopped before it finished, so the photo is tried again.
type PictureCheck struct {
	SHA256    string
	Decoder   int // the version of the check that wrote it
	CheckedAt time.Time
	Verdict   string
	Detail    string // codes owned by internal/checks
	Stopped   bool
}

// Picture is a photo the check covers, with its result; a zero Check: none yet.
type Picture struct {
	Asset
	Check PictureCheck
}

// pictures is every photo the damaged pictures check covers: an archived
// image or RAW file that Broken files doesn't list, with at least one file
// in the archive that isn't known to be damaged (Silent damage lists those).
var pictures = allPictures + ` AND ` + goodFile

const allPictures = `assets a LEFT JOIN picture_checks p ON p.sha256 = a.sha256
	WHERE a.state = 'archived' AND a.kind IN ('image','raw') AND a.rel_path >= 'Archive/' AND a.rel_path < 'Archive0'
	AND NOT EXISTS (SELECT 1 FROM asset_meta m WHERE m.sha256 = a.sha256 AND m.problem != '')`

var goodFile = `(NOT ` + damagedAt("a") + ` OR EXISTS (SELECT 1 FROM archive_copies c WHERE c.sha256 = a.sha256
	AND c.rel_path >= 'Archive/' AND c.rel_path < 'Archive0' AND NOT ` + damagedAt("c") + `))`

// diskFile holds for a photo with a file the disk couldn't read.
var diskFile = `(` + diskErrorAt("a") + ` OR EXISTS (SELECT 1 FROM archive_copies c WHERE c.sha256 = a.sha256
	AND c.rel_path >= 'Archive/' AND c.rel_path < 'Archive0' AND ` + diskErrorAt("c") + `))`

// PutPictureCheck stores c, replacing an earlier result for the same content.
func (d *DB) PutPictureCheck(ctx context.Context, c PictureCheck) error {
	sha, err := hexToBlob(c.SHA256)
	if err != nil {
		return err
	}
	again := ""
	if c.Stopped {
		again = "stopped"
	}
	if _, err := d.db.ExecContext(ctx, `INSERT INTO picture_checks (sha256, decoder, checked_at, verdict, detail, again) VALUES (?,?,?,?,?,?)
		ON CONFLICT(sha256) DO UPDATE SET decoder = excluded.decoder, checked_at = excluded.checked_at,
		verdict = excluded.verdict, detail = excluded.detail, again = excluded.again`,
		sha, c.Decoder, formatTime(c.CheckedAt), c.Verdict, c.Detail, again); err != nil {
		return fmt.Errorf("put picture check %s: %w", c.SHA256, err)
	}
	return nil
}

// SkipPicture records that an error kept the photo with content sha from
// being checked at now: later runs come to it after those they never tried.
// It is no result: what an earlier one found stays listed.
func (d *DB) SkipPicture(ctx context.Context, sha string, now time.Time) error {
	b, err := hexToBlob(sha)
	if err != nil {
		return err
	}
	if _, err := d.db.ExecContext(ctx, `INSERT INTO picture_checks (sha256, decoder, checked_at, verdict, again) VALUES (?,0,?,'unchecked','error')
		ON CONFLICT(sha256) DO UPDATE SET decoder = 0, checked_at = excluded.checked_at, again = 'error'`, b, formatTime(now)); err != nil {
		return fmt.Errorf("skip picture %s: %w", sha, err)
	}
	return nil
}

// KeepPictureChecks makes results of version from count as results of
// version to, but for the photos listed because of why (a code in detail):
// those are to be checked again.
func (d *DB) KeepPictureChecks(ctx context.Context, from, to int, why string) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE picture_checks SET decoder = ? WHERE decoder = ?
		AND NOT (verdict IN ('damaged','possible') AND instr(',' || detail || ',', ?) > 0)`, to, from, ","+why+","); err != nil {
		return fmt.Errorf("keep picture checks: %w", err)
	}
	return nil
}

// PicturesToCheck returns the photos without a result from decoder or a
// newer version, by path, those first that an older one lists; then those to
// try again, tried longest ago first.
func (d *DB) PicturesToCheck(ctx context.Context, decoder int) ([]Picture, error) {
	// Those never tried have no time here, and NULL sorts first.
	return d.pictures(ctx, "pictures to check", `AND (p.sha256 IS NULL OR p.decoder < ? OR p.again != '')
		ORDER BY CASE WHEN p.again != '' THEN p.checked_at END,
			CASE WHEN p.again = '' AND p.verdict IN ('damaged','possible') THEN 0 ELSE 1 END, a.rel_path`, decoder)
}

// PictureProblems returns the photos whose picture is damaged or possibly
// damaged, by path; a result from an older version counts until it is replaced.
func (d *DB) PictureProblems(ctx context.Context) ([]Picture, error) {
	return d.pictures(ctx, "picture problems", "AND p.verdict IN ('damaged','possible') ORDER BY a.rel_path")
}

func (d *DB) pictures(ctx context.Context, what, where string, args ...any) ([]Picture, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT a.sha256, a.size, a.kind, a.capture_time, a.tz_offset, a.state,
		a.rel_path, a.mtime, a.first_ingest, a.updated_at, p.decoder, p.checked_at, p.verdict, p.detail, p.again
		FROM `+pictures+" "+where, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	var out []Picture
	for rows.Next() {
		var (
			x                               Picture
			decoder                         sql.NullInt64
			checked, verdict, detail, again sql.NullString
		)
		x.Asset, err = scanAsset(scanMore{rows, []any{&decoder, &checked, &verdict, &detail, &again}})
		if err == nil && decoder.Valid {
			x.Check = PictureCheck{SHA256: x.SHA256, Decoder: int(decoder.Int64), Verdict: verdict.String, Detail: detail.String,
				Stopped: again.String == "stopped"}
			x.Check.CheckedAt, err = parseTime(checked.String)
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("%s: %w", what, err), rows.Close())
		}
		out = append(out, x)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// scanMore scans a row's last columns into more, after those its caller asks for.
type scanMore struct {
	s    scanner
	more []any
}

func (m scanMore) Scan(dst ...any) error { return m.s.Scan(append(dst, m.more...)...) }

// PictureCount is how far the damaged pictures check is. A photo is Checked,
// Skipped, or still to be read.
type PictureCount struct {
	Photos    int // the photos it covers, those of Disk included
	Checked   int // of those, with a result
	Unchecked int // of those with a result, that it can't tell
	Skipped   int // photos without one because of an error, those of Disk included
	// Disk is how many of Skipped wait for Silent damage to read them again:
	// the disk couldn't read their only good file. One whose contents
	// changed isn't counted at all, since no run can check it.
	Disk int
}

// PictureCoverage counts the photos; only results from decoder or newer count.
func (d *DB) PictureCoverage(ctx context.Context, decoder int) (n PictureCount, err error) {
	if err := d.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(CASE WHEN done THEN 1 END),
		COUNT(CASE WHEN done AND verdict = 'unchecked' THEN 1 END),
		COUNT(CASE WHEN NOT done AND (NOT good OR again = 'error') THEN 1 END), COUNT(CASE WHEN NOT done AND NOT good THEN 1 END)
		FROM (SELECT COALESCE(p.decoder >= ?, 0) AS done, p.verdict, p.again, `+goodFile+` AS good, `+diskFile+` AS disk FROM `+allPictures+`)
		WHERE good OR disk`, decoder).
		Scan(&n.Photos, &n.Checked, &n.Unchecked, &n.Skipped, &n.Disk); err != nil {
		return PictureCount{}, fmt.Errorf("picture coverage: %w", err)
	}
	return n, nil
}
