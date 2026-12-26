package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Problems the header pass can find (asset_meta.problem).
const (
	ProblemNone       = ""
	ProblemEmpty      = "empty"      // 0 bytes
	ProblemTruncated  = "truncated"  // the file ends before its own layout does
	ProblemUnreadable = "unreadable" // not the format its name says, or a read error
)

// AssetMeta is what the checks' header pass read from one content hash.
type AssetMeta struct {
	SHA256       string
	Reader       int // the reader version that wrote it
	ReadAt       time.Time
	Problem      string
	Detail       string
	ExpectedSize int64 // truncated: the size the file's layout asks for; 0 = unknown

	CaptureTime   time.Time // EXIF DateTimeOriginal or video mvhd, as a wall clock in time.Local; zero = none
	CaptureSource string    // "exif" | "mvhd" | ""
	Camera        string
	Width, Height int     // 0 = unknown
	Software      string  // the EXIF Software tag
	Duration      float64 // seconds (video)
	DHash         string  // the picture's 64-bit difference hash, 16 hex digits; "" = not computed

	GPSTime  time.Time // a photo's EXIF GPS date and time, UTC; zero = none
	TZOffset string    // the zone CaptureTime is in, as EXIF gives it ("+02:00"); "" = it doesn't
}

const metaCols = "sha256, reader, read_at, problem, detail, expected_size, capture_time, capture_source, camera, width, height, software, duration, dhash, gps_time, tz_offset"

func scanMeta(s scanner) (AssetMeta, error) {
	var (
		m       AssetMeta
		sha     []byte
		read    string
		capture sql.NullString
		gps     sql.NullString
	)
	if err := s.Scan(&sha, &m.Reader, &read, &m.Problem, &m.Detail, &m.ExpectedSize, &capture, &m.CaptureSource,
		&m.Camera, &m.Width, &m.Height, &m.Software, &m.Duration, &m.DHash, &gps, &m.TZOffset); err != nil {
		return AssetMeta{}, err
	}
	m.SHA256 = blobToHex(sha)
	t, err := parseTime(read)
	if err != nil {
		return AssetMeta{}, fmt.Errorf("asset meta %s: parse read_at: %w", m.SHA256, err)
	}
	m.ReadAt = t
	if capture.Valid {
		if m.CaptureTime, err = time.ParseInLocation(CaptureLayout, capture.String, time.Local); err != nil {
			return AssetMeta{}, fmt.Errorf("asset meta %s: parse capture_time: %w", m.SHA256, err)
		}
	}
	if gps.Valid {
		if m.GPSTime, err = time.Parse(CaptureLayout, gps.String); err != nil {
			return AssetMeta{}, fmt.Errorf("asset meta %s: parse gps_time: %w", m.SHA256, err)
		}
	}
	return m, nil
}

// PutAssetMeta stores m, replacing an earlier read of the same content.
// A picture hash stored before is kept when m has none: it is the
// content's, so a newer reader doesn't make it stale.
func (d *DB) PutAssetMeta(ctx context.Context, m AssetMeta) error {
	return d.PutAssetMetas(ctx, []AssetMeta{m})
}

// PutAssetMetas stores every row of ms in one transaction (the header pass
// writes them in batches: one commit, one fsync, per batch).
func (d *DB) PutAssetMetas(ctx context.Context, ms []AssetMeta) error {
	return d.tx(ctx, func(tx *sql.Tx) error {
		for _, m := range ms {
			if err := putMeta(ctx, tx, m); err != nil {
				return err
			}
		}
		return nil
	})
}

// putMeta stores m in tx (PutAssetMetas).
func putMeta(ctx context.Context, tx *sql.Tx, m AssetMeta) error {
	sha, err := hexToBlob(m.SHA256)
	if err != nil {
		return err
	}
	var capture, gps any
	if !m.CaptureTime.IsZero() {
		capture = m.CaptureTime.Format(CaptureLayout)
	}
	if !m.GPSTime.IsZero() {
		gps = m.GPSTime.UTC().Format(CaptureLayout)
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO asset_meta ("+metaCols+") VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"+
		` ON CONFLICT (sha256) DO UPDATE SET reader = excluded.reader, read_at = excluded.read_at,
		problem = excluded.problem, detail = excluded.detail, expected_size = excluded.expected_size,
		capture_time = excluded.capture_time, capture_source = excluded.capture_source, camera = excluded.camera,
		width = excluded.width, height = excluded.height, software = excluded.software, duration = excluded.duration,
		gps_time = excluded.gps_time, tz_offset = excluded.tz_offset,
		dhash = COALESCE(NULLIF(excluded.dhash, ''), asset_meta.dhash)`,
		sha, m.Reader, formatTime(m.ReadAt), m.Problem, m.Detail, m.ExpectedSize, capture, m.CaptureSource,
		m.Camera, m.Width, m.Height, m.Software, m.Duration, m.DHash, gps, m.TZOffset)
	if err != nil {
		return fmt.Errorf("put asset meta %s: %w", m.SHA256, err)
	}
	return nil
}

// MetaToRead returns the archived assets under Archive/ that the header
// pass still has to read: no asset_meta row, or one from a reader older
// than reader. A file known to be damaged keeps the row it has: that was
// read while the file was whole. Ordered by rel_path.
func (d *DB) MetaToRead(ctx context.Context, reader int) ([]Asset, error) {
	lo, hi, err := prefixRange(ArchiveRoot)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT a.sha256, a.size, a.kind, a.capture_time, a.tz_offset, a.state,
		a.rel_path, a.mtime, a.first_ingest, a.updated_at
		FROM assets a LEFT JOIN asset_meta m ON m.sha256 = a.sha256
		WHERE a.state = 'archived' AND a.rel_path >= ? AND a.rel_path < ? AND (m.sha256 IS NULL OR m.reader < ? AND NOT `+damagedAt("a")+`)
		ORDER BY a.rel_path`, lo, hi, reader)
	if err != nil {
		return nil, fmt.Errorf("assets to read: %w", err)
	}
	var out []Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("assets to read: %w", err), rows.Close())
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("assets to read: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("assets to read: %w", err)
	}
	return out, nil
}

// PhotosRead counts the archived photos under Archive/ (each content once)
// and those read by reader or newer. A damaged one MetaToRead leaves alone
// isn't counted.
func (d *DB) PhotosRead(ctx context.Context, reader int) (photos, read int, err error) {
	if err := d.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(CASE WHEN m.reader >= ?1 THEN 1 END)
		FROM assets a LEFT JOIN asset_meta m ON m.sha256 = a.sha256
		WHERE a.state = 'archived' AND a.kind IN ('image','raw') AND a.rel_path >= 'Archive/' AND a.rel_path < 'Archive0'
		AND (m.sha256 IS NULL OR m.reader >= ?1 OR NOT `+damagedAt("a")+`)`, reader).Scan(&photos, &read); err != nil {
		return 0, 0, fmt.Errorf("photos read: %w", err)
	}
	return photos, read, nil
}

// AssetMetas returns every asset_meta row of an archived asset under
// Archive/, keyed by hash.
func (d *DB) AssetMetas(ctx context.Context) (map[string]AssetMeta, error) {
	lo, hi, err := prefixRange(ArchiveRoot)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT m.sha256, m.reader, m.read_at, m.problem, m.detail, m.expected_size,
		m.capture_time, m.capture_source, m.camera, m.width, m.height, m.software, m.duration, m.dhash,
		m.gps_time, m.tz_offset
		FROM asset_meta m JOIN assets a ON a.sha256 = m.sha256
		WHERE a.state = 'archived' AND a.rel_path >= ? AND a.rel_path < ?`, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("asset metas: %w", err)
	}
	out := map[string]AssetMeta{}
	for rows.Next() {
		m, err := scanMeta(rows)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("asset metas: %w", err), rows.Close())
		}
		out[m.SHA256] = m
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("asset metas: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("asset metas: %w", err)
	}
	return out, nil
}

// AssetMetaOf returns the asset_meta row of sha; ErrNotFound when it was never read.
func (d *DB) AssetMetaOf(ctx context.Context, sha string) (AssetMeta, error) {
	b, err := hexToBlob(sha)
	if err != nil {
		return AssetMeta{}, err
	}
	m, err := scanMeta(d.db.QueryRowContext(ctx, "SELECT "+metaCols+" FROM asset_meta WHERE sha256 = ?", b))
	if errors.Is(err, sql.ErrNoRows) {
		return AssetMeta{}, fmt.Errorf("asset meta %s: %w", sha, ErrNotFound)
	}
	if err != nil {
		return AssetMeta{}, fmt.Errorf("asset meta %s: %w", sha, err)
	}
	return m, nil
}

// SetAssetDHash stores the picture hash of content sha (read before).
func (d *DB) SetAssetDHash(ctx context.Context, sha, dhash string) error {
	b, err := hexToBlob(sha)
	if err != nil {
		return err
	}
	return d.exactlyOne(ctx, "set dhash of "+sha, "UPDATE asset_meta SET dhash = ? WHERE sha256 = ?", dhash, b)
}
