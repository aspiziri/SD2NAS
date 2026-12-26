package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Finding states (check_findings.state).
const (
	FindingOpen      = "open"
	FindingDismissed = "dismissed"
	FindingResolved  = "resolved" // acted on (quarantined); dropped by the next run
	FindingFixed     = "fixed"    // a changeset fixed it (MYPR-586); kept, with its changeset, until reverted
)

// CheckConfig is one check's stored settings.
type CheckConfig struct {
	CheckID string
	Nightly bool
	Options string // JSON owned by internal/checks; "" = the check's defaults
}

// CheckRun is one run of a check as recorded in check_runs.
type CheckRun struct {
	ID         int64
	CheckID    string
	Trigger    string // manual | nightly
	StartedAt  time.Time
	FinishedAt time.Time // zero: unfinished
	Result     string    // JSON owned by internal/checks
}

// Finding is one thing a check found. Data is JSON owned by internal/checks.
type Finding struct {
	ID        int64
	CheckID   string
	Key       string
	State     string
	Possible  bool
	Folder    string
	Data      string
	FoundAt   time.Time
	UpdatedAt time.Time
}

// FindingInput is a finding as a run produces it.
type FindingInput struct {
	Key      string
	Possible bool
	Folder   string
	Data     string
}

// FindingCount is how many findings of a check are in each state.
type FindingCount struct {
	Open, Possible, Dismissed, Resolved, Fixed int // Possible: open ones flagged possible (counted in Open too)
}

// runKeep is how many finished runs of each check are kept.
const runKeep = 20

// CheckConfigs returns every stored check config by check id.
func (d *DB) CheckConfigs(ctx context.Context) (map[string]CheckConfig, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT check_id, nightly, options FROM check_config")
	if err != nil {
		return nil, fmt.Errorf("check configs: %w", err)
	}
	out := map[string]CheckConfig{}
	for rows.Next() {
		var c CheckConfig
		if err := rows.Scan(&c.CheckID, &c.Nightly, &c.Options); err != nil {
			return nil, errors.Join(fmt.Errorf("check configs: %w", err), rows.Close())
		}
		out[c.CheckID] = c
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("check configs: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("check configs: %w", err)
	}
	return out, nil
}

// SetCheckConfig stores c, replacing any earlier config of c.CheckID.
func (d *DB) SetCheckConfig(ctx context.Context, c CheckConfig) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO check_config (check_id, nightly, options) VALUES (?,?,?)
		ON CONFLICT(check_id) DO UPDATE SET nightly = excluded.nightly, options = excluded.options`,
		c.CheckID, c.Nightly, c.Options)
	if err != nil {
		return fmt.Errorf("set check config %s: %w", c.CheckID, err)
	}
	return nil
}

// StartCheckRun records a run of checkID that started at at and returns its id.
func (d *DB) StartCheckRun(ctx context.Context, checkID, trigger string, at time.Time) (int64, error) {
	res, err := d.db.ExecContext(ctx, "INSERT INTO check_runs (check_id, trigger, started_at) VALUES (?,?,?)",
		checkID, trigger, formatTime(at))
	if err != nil {
		return 0, fmt.Errorf("start check run %s: %w", checkID, err)
	}
	return res.LastInsertId()
}

// NoteCheckRun stores what unfinished run id is doing in its result, for
// whoever finds the run after a stop.
func (d *DB) NoteCheckRun(ctx context.Context, id int64, note string) error {
	return d.exactlyOne(ctx, fmt.Sprintf("note check run %d", id),
		"UPDATE check_runs SET result = ? WHERE id = ? AND finished_at IS NULL", note, id)
}

// FinishCheckRun records the end of run id and keeps the newest runKeep
// finished runs of its check.
func (d *DB) FinishCheckRun(ctx context.Context, id int64, at time.Time, result string) error {
	return d.tx(ctx, func(tx *sql.Tx) error {
		var checkID string
		if err := tx.QueryRowContext(ctx, "SELECT check_id FROM check_runs WHERE id = ?", id).Scan(&checkID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("finish check run %d: %w", id, ErrNotFound)
			}
			return fmt.Errorf("finish check run %d: %w", id, err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE check_runs SET finished_at = ?, result = ? WHERE id = ?",
			formatTime(at), result, id); err != nil {
			return fmt.Errorf("finish check run %d: %w", id, err)
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM check_runs WHERE check_id = ? AND finished_at IS NOT NULL AND id NOT IN
			(SELECT id FROM check_runs WHERE check_id = ? AND finished_at IS NOT NULL ORDER BY id DESC LIMIT ?)`,
			checkID, checkID, runKeep)
		if err != nil {
			return fmt.Errorf("prune check runs %s: %w", checkID, err)
		}
		return nil
	})
}

func scanCheckRun(s scanner) (CheckRun, error) {
	var (
		r                 CheckRun
		started, finished sql.NullString
	)
	if err := s.Scan(&r.ID, &r.CheckID, &r.Trigger, &started, &finished, &r.Result); err != nil {
		return CheckRun{}, err
	}
	var err error
	if r.StartedAt, err = optTime(started); err != nil {
		return CheckRun{}, fmt.Errorf("check run %d: parse started_at: %w", r.ID, err)
	}
	if r.FinishedAt, err = optTime(finished); err != nil {
		return CheckRun{}, fmt.Errorf("check run %d: parse finished_at: %w", r.ID, err)
	}
	return r, nil
}

func (d *DB) checkRuns(ctx context.Context, what, q string) ([]CheckRun, error) {
	rows, err := d.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	var out []CheckRun
	for rows.Next() {
		r, err := scanCheckRun(rows)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("%s: %w", what, err), rows.Close())
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", what, err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

const checkRunCols = "id, check_id, trigger, started_at, finished_at, result"

// LastCheckRuns returns the newest finished run of every check that has one.
func (d *DB) LastCheckRuns(ctx context.Context) (map[string]CheckRun, error) {
	runs, err := d.checkRuns(ctx, "last check runs", "SELECT "+checkRunCols+
		" FROM check_runs WHERE id IN (SELECT MAX(id) FROM check_runs WHERE finished_at IS NOT NULL GROUP BY check_id)")
	if err != nil {
		return nil, err
	}
	out := make(map[string]CheckRun, len(runs))
	for _, r := range runs {
		out[r.CheckID] = r
	}
	return out, nil
}

// UnfinishedCheckRuns returns the runs with no finished_at (a stop or crash), oldest first.
func (d *DB) UnfinishedCheckRuns(ctx context.Context) ([]CheckRun, error) {
	return d.checkRuns(ctx, "unfinished check runs", "SELECT "+checkRunCols+
		" FROM check_runs WHERE finished_at IS NULL ORDER BY id")
}

// ReplaceFindings stores what a run of checkID that started at started
// found: a key found before keeps its id and state (a dismissal stays) and
// gets the new data; a resolved one found again is open again, unless it
// was resolved after the run started (the run read the files before they
// moved); a new key is open; every earlier finding not found again is
// deleted. A fixed finding is history, linked to the changeset that fixed
// it, and is never deleted; it sits off its live key (FixedKey), so a run
// that finds the same problem again opens a new finding beside it.
func (d *DB) ReplaceFindings(ctx context.Context, checkID string, found []FindingInput, started, at time.Time) error {
	now := formatTime(at)
	since := formatTime(started)
	return d.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "CREATE TEMP TABLE IF NOT EXISTS found_keys (key TEXT PRIMARY KEY)"); err != nil {
			return fmt.Errorf("replace findings %s: %w", checkID, err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM found_keys"); err != nil {
			return fmt.Errorf("replace findings %s: %w", checkID, err)
		}
		for _, f := range found {
			if f.Key == "" {
				return fmt.Errorf("replace findings %s: a finding has no key", checkID)
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO found_keys (key) VALUES (?)", f.Key); err != nil {
				return fmt.Errorf("replace findings %s: key %q: %w", checkID, f.Key, err)
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO check_findings (check_id, key, state, possible, folder, data, found_at, updated_at)
				VALUES (?,?,'open',?,?,?,?,?)
				ON CONFLICT(check_id, key) DO UPDATE SET possible = excluded.possible, folder = excluded.folder,
				data = excluded.data, updated_at = excluded.updated_at,
				state = CASE WHEN check_findings.state = 'resolved' AND check_findings.updated_at <= ? THEN 'open' ELSE check_findings.state END`,
				checkID, f.Key, f.Possible, f.Folder, f.Data, now, now, since)
			if err != nil {
				return fmt.Errorf("replace findings %s: %w", checkID, err)
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM check_findings WHERE check_id = ? AND state != 'fixed' AND key NOT IN (SELECT key FROM found_keys)", checkID); err != nil {
			return fmt.Errorf("replace findings %s: %w", checkID, err)
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM found_keys")
		return err
	})
}

// DropFindings deletes check checkID's findings ids, whatever their state.
func (d *DB) DropFindings(ctx context.Context, checkID string, ids []int64) error {
	return d.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, "DELETE FROM check_findings WHERE check_id = ? AND id = ?", checkID, id); err != nil {
				return fmt.Errorf("drop finding %d of %s: %w", id, checkID, err)
			}
		}
		return nil
	})
}

const findingCols = "id, check_id, key, state, possible, folder, data, found_at, updated_at"

func scanFinding(s scanner) (Finding, error) {
	var (
		f              Finding
		found, updated string
	)
	if err := s.Scan(&f.ID, &f.CheckID, &f.Key, &f.State, &f.Possible, &f.Folder, &f.Data, &found, &updated); err != nil {
		return Finding{}, err
	}
	var err error
	if f.FoundAt, err = parseTime(found); err != nil {
		return Finding{}, fmt.Errorf("finding %d: parse found_at: %w", f.ID, err)
	}
	if f.UpdatedAt, err = parseTime(updated); err != nil {
		return Finding{}, fmt.Errorf("finding %d: parse updated_at: %w", f.ID, err)
	}
	return f, nil
}

func (d *DB) findings(ctx context.Context, what, q string, args ...any) ([]Finding, error) {
	rows, err := d.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	var out []Finding
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("%s: %w", what, err), rows.Close())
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

// Findings returns up to limit findings of checkID in state, ordered by
// folder then id, and how many there are in all.
func (d *DB) Findings(ctx context.Context, checkID, state string, limit int) ([]Finding, int, error) {
	var total int
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM check_findings WHERE check_id = ? AND state = ?",
		checkID, state).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("findings %s: %w", checkID, err)
	}
	ff, err := d.findings(ctx, "findings "+checkID, "SELECT "+findingCols+
		" FROM check_findings WHERE check_id = ? AND state = ? ORDER BY folder, id LIMIT ?", checkID, state, limit)
	return ff, total, err
}

// FindingsByID returns the findings of checkID with these ids, keyed by id.
// Unknown ids (or ids of another check) are absent.
func (d *DB) FindingsByID(ctx context.Context, checkID string, ids []int64) (map[int64]Finding, error) {
	out := map[int64]Finding{}
	for start := 0; start < len(ids); start += hashChunk {
		chunk := ids[start:min(start+hashChunk, len(ids))]
		args := []any{checkID}
		for _, id := range chunk {
			args = append(args, id)
		}
		ff, err := d.findings(ctx, "findings by id", "SELECT "+findingCols+
			" FROM check_findings WHERE check_id = ? AND id IN (?"+strings.Repeat(",?", len(chunk)-1)+")", args...)
		if err != nil {
			return nil, err
		}
		for _, f := range ff {
			out[f.ID] = f
		}
	}
	return out, nil
}

// SetFindingState moves the findings of checkID with these ids from any of
// states from to state to, and returns how many changed.
func (d *DB) SetFindingState(ctx context.Context, checkID string, ids []int64, from []string, to string, at time.Time) (int, error) {
	in := make([]string, 0, len(from))
	for _, s := range from {
		switch s {
		case FindingOpen, FindingDismissed, FindingResolved, FindingFixed:
			in = append(in, "'"+s+"'")
		default:
			return 0, fmt.Errorf("set finding state: unknown state %q", s)
		}
	}
	n := 0
	err := d.tx(ctx, func(tx *sql.Tx) error {
		for start := 0; start < len(ids); start += hashChunk {
			chunk := ids[start:min(start+hashChunk, len(ids))]
			args := []any{to, formatTime(at), checkID}
			for _, id := range chunk {
				args = append(args, id)
			}
			res, err := tx.ExecContext(ctx, "UPDATE check_findings SET state = ?, updated_at = ? WHERE check_id = ? AND id IN (?"+
				strings.Repeat(",?", len(chunk)-1)+") AND state IN ("+strings.Join(in, ",")+")", args...)
			if err != nil {
				return err
			}
			k, err := res.RowsAffected()
			if err != nil {
				return err
			}
			n += int(k)
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("set finding state %s: %w", checkID, err)
	}
	return n, nil
}

// FindingCounts returns the finding counts of every check that has findings.
func (d *DB) FindingCounts(ctx context.Context) (map[string]FindingCount, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT check_id, state, possible, COUNT(*) FROM check_findings GROUP BY check_id, state, possible")
	if err != nil {
		return nil, fmt.Errorf("finding counts: %w", err)
	}
	out := map[string]FindingCount{}
	for rows.Next() {
		var (
			id, state string
			possible  bool
			n         int
		)
		if err := rows.Scan(&id, &state, &possible, &n); err != nil {
			return nil, errors.Join(fmt.Errorf("finding counts: %w", err), rows.Close())
		}
		c := out[id]
		switch state {
		case FindingOpen:
			c.Open += n
			if possible {
				c.Possible += n
			}
		case FindingDismissed:
			c.Dismissed += n
		case FindingResolved:
			c.Resolved += n
		case FindingFixed:
			c.Fixed += n
		}
		out[id] = c
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("finding counts: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("finding counts: %w", err)
	}
	return out, nil
}

// OpenFindingGroups counts checkID's open findings by the "group" of their
// data; findings without one aren't counted.
func (d *DB) OpenFindingGroups(ctx context.Context, checkID string) (map[string]int, error) {
	const group = `json_extract(CASE WHEN json_valid(data) THEN data END, '$.group')` // NULL, not an error, for data that isn't JSON
	rows, err := d.db.QueryContext(ctx, "SELECT "+group+", COUNT(*) FROM check_findings WHERE check_id = ? AND state = ? AND "+
		group+" != '' GROUP BY 1", checkID, FindingOpen)
	if err != nil {
		return nil, fmt.Errorf("finding groups %s: %w", checkID, err)
	}
	out := map[string]int{}
	for rows.Next() {
		var (
			g string
			n int
		)
		if err := rows.Scan(&g, &n); err != nil {
			return nil, errors.Join(fmt.Errorf("finding groups %s: %w", checkID, err), rows.Close())
		}
		out[g] = n
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("finding groups %s: %w", checkID, err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("finding groups %s: %w", checkID, err)
	}
	return out, nil
}

// ArchivedAssets returns every archived asset under Archive/, by rel_path.
func (d *DB) ArchivedAssets(ctx context.Context) ([]Asset, error) {
	return d.AssetsUnder(ctx, ArchiveRoot, StateArchived)
}
