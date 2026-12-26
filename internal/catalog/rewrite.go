package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Rewrites (MYPR-588): a rewrite step changes an archive file's content
// in place (Shift times on an archive folder). The engine journals each
// stage in the step: where the original goes in quarantine (qpath), then
// the new copy's hash and size, then, after the moves, RecordRewrite
// records it all in one transaction. A revert does the same backwards
// (RecordUnrewrite).

// SetRewriteJournal moves rewrite step seq of changeset id from state from
// to state to, and records its journal: where the original goes in
// quarantine, the new copy's hash and size, where the edited copy goes on
// revert. ErrWrongState when the step is in another state.
func (d *DB) SetRewriteJournal(ctx context.Context, id int64, seq int, from, to string, qpath, newSHA string, newSize int64, backQPath string) error {
	res, err := d.db.ExecContext(ctx, `UPDATE changeset_steps SET state = ?, qpath = ?, new_sha256 = ?, new_size = ?, back_qpath = ?
		WHERE changeset_id = ? AND seq = ? AND state = ? AND op = ?`, to, qpath, newSHA, newSize, backQPath, id, seq, from, OpRewrite)
	if err != nil {
		return fmt.Errorf("changeset %d step %d journal: %w", id, seq, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, fmt.Errorf("changeset %d step %d is not a %s rewrite: %w", id, seq, from, ErrWrongState))
	}
	return nil
}

// Rewritten is one rewrite as the catalog records it: the file at From
// with content SHA256 (Size bytes) became content NewSHA256 (NewSize) at
// To, its modified time Mtime kept; the original is at QPath in
// quarantine. Capture is the asset's new capture_time; Meta what the
// header pass would read from the new content.
type Rewritten struct {
	Changeset int64
	Seq       int
	Label     string // the quarantine batch's check_id: the action's, e.g. "shift_times"
	From, To  string
	SHA256    string
	Size      int64
	NewSHA256 string
	NewSize   int64
	Mtime     int64
	QPath     string
	Capture   time.Time
	Meta      AssetMeta
	At        time.Time
}

// RecordRewrite records rewrite step r (pending, with its journal) as
// done, in one transaction: the file's catalog paths move from From to To
// (rewrite moves stored findings' names, except finding except's), the new
// content becomes the asset there in place of the old (changeContent: the
// old fingerprints, aliases and ingest history follow it, so the original
// still counts as imported), its header data is stored, the original is
// listed in quarantine (tied to the changeset, kept in favour of the new
// content) and the step keeps the asset's capture_time before the change.
// The old content must still be the archived asset at From.
func (d *DB) RecordRewrite(ctx context.Context, r Rewritten, rewrite FindingRewrite, except int64) error {
	oldB, err := hexToBlob(r.SHA256)
	if err != nil {
		return err
	}
	newB, err := hexToBlob(r.NewSHA256)
	if err != nil {
		return err
	}
	if r.SHA256 == r.NewSHA256 {
		return fmt.Errorf("record rewrite of %s: the content did not change", r.From)
	}
	ts := formatTime(r.At)
	err = d.tx(ctx, func(tx *sql.Tx) error {
		var (
			state  string
			rel    sql.NullString
			before sql.NullString
		)
		err := tx.QueryRowContext(ctx, "SELECT state, rel_path, capture_time FROM assets WHERE sha256 = ?", oldB).Scan(&state, &rel, &before)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%s: %w", r.From, ErrNotFound)
		}
		if err != nil {
			return err
		}
		if state != string(StateArchived) || rel.String != r.From {
			return &WrongStateError{Verb: "rewrite", SHA256: r.SHA256, State: AssetState(state)}
		}
		if r.To != r.From {
			if err := movePaths(ctx, tx, r.From, r.To, false, rewrite, except); err != nil {
				return err
			}
		}
		var capture *string
		if !r.Capture.IsZero() {
			c := r.Capture.Format(CaptureLayout)
			capture = &c
		}
		if err := changeContent(ctx, tx, r.To, r.SHA256, oldB, newB, nil, r.NewSize, r.Mtime, ts, capture); err != nil {
			return err
		}
		if r.Meta.SHA256 != "" {
			m := r.Meta
			m.SHA256 = r.NewSHA256
			if err := putMeta(ctx, tx, m); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO quarantine (check_id, day, sha256, rel_path, qpath, size, mtime,
			kept_sha256, kept_rel_path, asset_culled, quarantined_at, changeset_id) VALUES (?,?,?,?,?,?,?,?,?,0,?,?)`,
			r.Label, r.At.Local().Format("2006-01-02"), oldB, r.From, r.QPath, r.Size, r.Mtime, newB, r.To, ts, r.Changeset); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE changeset_steps SET state = 'done', capture_before = ?
			WHERE changeset_id = ? AND seq = ? AND state = 'pending' AND op = ? AND qpath = ? AND new_sha256 = ?`,
			before.String, r.Changeset, r.Seq, OpRewrite, r.QPath, r.NewSHA256)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, fmt.Errorf("changeset %d step %d is not a journalled pending rewrite: %w", r.Changeset, r.Seq, ErrWrongState))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record rewrite of %s: %w", r.From, err)
	}
	return nil
}

// Unrewritten is one rewrite undone: the original (SHA256, Size, modified
// time Mtime) is back at From from QPath, and the edited copy (NewSHA256,
// NewSize, NewMtime) went from To to BackQPath in quarantine.
type Unrewritten struct {
	Changeset int64
	Seq       int
	Label     string
	From, To  string
	SHA256    string
	Size      int64
	Mtime     int64
	NewSHA256 string
	NewSize   int64
	NewMtime  int64
	QPath     string
	BackQPath string
	At        time.Time
}

// RecordUnrewrite records reverting rewrite step u (undoing, with its
// journal) as undone, in one transaction: the original content becomes
// the asset again at To with its capture_time from before the change, its
// catalog paths move back to From, its quarantine row goes, and the edited
// copy is listed in quarantine in its place (tied to the changeset). The
// edited content must still be the archived asset at To.
func (d *DB) RecordUnrewrite(ctx context.Context, u Unrewritten, rewrite FindingRewrite, except int64) error {
	oldB, err := hexToBlob(u.SHA256)
	if err != nil {
		return err
	}
	newB, err := hexToBlob(u.NewSHA256)
	if err != nil {
		return err
	}
	ts := formatTime(u.At)
	err = d.tx(ctx, func(tx *sql.Tx) error {
		var (
			state  string
			rel    sql.NullString
			before string
		)
		err := tx.QueryRowContext(ctx, "SELECT state, rel_path FROM assets WHERE sha256 = ?", newB).Scan(&state, &rel)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%s: %w", u.To, ErrNotFound)
		}
		if err != nil {
			return err
		}
		if state != string(StateArchived) || rel.String != u.To {
			return &WrongStateError{Verb: "revert a rewrite", SHA256: u.NewSHA256, State: AssetState(state)}
		}
		if err := tx.QueryRowContext(ctx, `SELECT capture_before FROM changeset_steps WHERE changeset_id = ? AND seq = ?`,
			u.Changeset, u.Seq).Scan(&before); err != nil {
			return err
		}
		var capture *string
		if before != "" {
			capture = &before
		}
		if err := changeContent(ctx, tx, u.To, u.NewSHA256, newB, oldB, nil, u.Size, u.Mtime, ts, capture); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM quarantine WHERE qpath = ? AND changeset_id = ?", u.QPath, u.Changeset); err != nil {
			return err
		}
		if u.To != u.From {
			if err := movePaths(ctx, tx, u.To, u.From, false, rewrite, except); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO quarantine (check_id, day, sha256, rel_path, qpath, size, mtime,
			kept_sha256, kept_rel_path, asset_culled, quarantined_at, changeset_id) VALUES (?,?,?,?,?,?,?,?,?,0,?,?)`,
			u.Label, u.At.Local().Format("2006-01-02"), newB, u.To, u.BackQPath, u.NewSize, u.NewMtime, oldB, u.From, ts, u.Changeset); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE changeset_steps SET state = 'undone'
			WHERE changeset_id = ? AND seq = ? AND state = 'undoing' AND op = ? AND back_qpath = ?`, u.Changeset, u.Seq, OpRewrite, u.BackQPath)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, fmt.Errorf("changeset %d step %d is not a journalled undoing rewrite: %w", u.Changeset, u.Seq, ErrWrongState))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record the revert of rewrite %s: %w", u.To, err)
	}
	return nil
}

// PastStep is a step of a change that has run: what its action was given
// (Changeset.Input), and for a rewrite the contents it went from and to.
type PastStep struct {
	Changeset int64
	Action    string
	Input     string
	Op        string
	Dir       bool
	From, To  string
	SHA256    string
	NewSHA256 string
	Done      bool // false: it was skipped or undone, so From still had SHA256
}

// PastSteps returns every rename that is done, and every rewrite that is
// done, was skipped or was undone, the oldest change first: with them a file
// can be followed by its content, and by its path where that was edited.
func (d *DB) PastSteps(ctx context.Context) ([]PastStep, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT c.id, c.action, c.input, s.op, s.dir, s.from_path, s.to_path, s.sha256, s.new_sha256, s.state = 'done'
		FROM changeset_steps s JOIN changesets c ON c.id = s.changeset_id
		WHERE s.state = 'done' OR s.op = ? AND s.state IN ('skipped', 'undone') ORDER BY c.id, s.seq`, OpRewrite)
	if err != nil {
		return nil, fmt.Errorf("past steps: %w", err)
	}
	var out []PastStep
	for rows.Next() {
		var p PastStep
		if err := rows.Scan(&p.Changeset, &p.Action, &p.Input, &p.Op, &p.Dir, &p.From, &p.To, &p.SHA256, &p.NewSHA256, &p.Done); err != nil {
			return nil, fmt.Errorf("past steps: %w", errors.Join(err, rows.Close()))
		}
		out = append(out, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("past steps: %w", err)
	}
	return out, nil
}

// QuarantinedBy reports whether quarantine row qpath belongs to changeset
// id and is there (confirmed): a rewrite's original that Revert can bring back.
func (d *DB) QuarantinedBy(ctx context.Context, id int64, qpath string) (bool, error) {
	var n int
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM quarantine WHERE qpath = ? AND changeset_id = ? AND pending = 0", qpath, id).Scan(&n); err != nil {
		return false, fmt.Errorf("quarantine row %s: %w", qpath, err)
	}
	return n > 0, nil
}
