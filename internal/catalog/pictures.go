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

// PictureCheck is the result for one content hash.
type PictureCheck struct {
	SHA256    string
	Decoder   int // the version of the check that wrote it
	CheckedAt time.Time
	Verdict   string
	Detail    string // codes owned by internal/checks
}

// Picture is a photo the check covers, with its result; a zero Check: none yet.
type Picture struct {
	Asset
	Check PictureCheck
}

// pictures is every photo the damaged pictures check covers: an archived
// image or RAW file that Broken files doesn't list, with at least one file
// in the archive that isn't known to be damaged (Silent damage lists those).
var pictures = `assets a LEFT JOIN picture_checks p ON p.sha256 = a.sha256
	WHERE a.state = 'archived' AND a.kind IN ('image','raw') AND a.rel_path >= 'Archive/' AND a.rel_path < 'Archive0'
	AND NOT EXISTS (SELECT 1 FROM asset_meta m WHERE m.sha256 = a.sha256 AND m.problem != '')
	AND (NOT ` + damagedAt("a") + ` OR EXISTS (SELECT 1 FROM archive_copies c WHERE c.sha256 = a.sha256
		AND c.rel_path >= 'Archive/' AND c.rel_path < 'Archive0' AND NOT ` + damagedAt("c") + `))`

// PutPictureCheck stores c, replacing an earlier result for the same content.
func (d *DB) PutPictureCheck(ctx context.Context, c PictureCheck) error {
	sha, err := hexToBlob(c.SHA256)
	if err != nil {
		return err
	}
	if _, err := d.db.ExecContext(ctx, `INSERT INTO picture_checks (sha256, decoder, checked_at, verdict, detail) VALUES (?,?,?,?,?)
		ON CONFLICT(sha256) DO UPDATE SET decoder = excluded.decoder, checked_at = excluded.checked_at,
		verdict = excluded.verdict, detail = excluded.detail`,
		sha, c.Decoder, formatTime(c.CheckedAt), c.Verdict, c.Detail); err != nil {
		return fmt.Errorf("put picture check %s: %w", c.SHA256, err)
	}
	return nil
}

// PicturesToCheck returns the photos without a result from decoder or a
// newer version, by path.
func (d *DB) PicturesToCheck(ctx context.Context, decoder int) ([]Picture, error) {
	return d.pictures(ctx, "pictures to check", "AND (p.sha256 IS NULL OR p.decoder < ?)", decoder)
}

// PictureProblems returns the photos whose picture is damaged or possibly
// damaged, by path; a result from an older version counts until it is replaced.
func (d *DB) PictureProblems(ctx context.Context) ([]Picture, error) {
	return d.pictures(ctx, "picture problems", "AND p.verdict IN ('damaged','possible')")
}

func (d *DB) pictures(ctx context.Context, what, where string, args ...any) ([]Picture, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT a.sha256, a.size, a.kind, a.capture_time, a.tz_offset, a.state,
		a.rel_path, a.mtime, a.first_ingest, a.updated_at, p.decoder, p.checked_at, p.verdict, p.detail
		FROM `+pictures+" "+where+" ORDER BY a.rel_path", args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	var out []Picture
	for rows.Next() {
		var (
			x                        Picture
			decoder                  sql.NullInt64
			checked, verdict, detail sql.NullString
		)
		x.Asset, err = scanAsset(scanMore{rows, []any{&decoder, &checked, &verdict, &detail}})
		if err == nil && decoder.Valid {
			x.Check = PictureCheck{SHA256: x.SHA256, Decoder: int(decoder.Int64), Verdict: verdict.String, Detail: detail.String}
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

// PictureCoverage returns how many photos the damaged pictures check covers,
// how many of them have a result from decoder or newer, and for how many
// that result is that SD2NAS can't tell.
func (d *DB) PictureCoverage(ctx context.Context, decoder int) (photos, checked, unchecked int, err error) {
	if err := d.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(CASE WHEN p.decoder >= ? THEN 1 END),
		COUNT(CASE WHEN p.decoder >= ? AND p.verdict = 'unchecked' THEN 1 END) FROM `+pictures, decoder, decoder).
		Scan(&photos, &checked, &unchecked); err != nil {
		return 0, 0, 0, fmt.Errorf("picture coverage: %w", err)
	}
	return photos, checked, unchecked, nil
}
