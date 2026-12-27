package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ChangesRoot is the rel_path prefix of the archive changes' undo logs
// (MYPR-586): outside Archive/, next to the quarantine folder.
const ChangesRoot = "Management/SD2NAS/Changes/"

// Changeset states (changesets.state).
const (
	ChangePlanned   = "planned"   // previewed, not applied
	ChangeApplying  = "applying"  // its steps are running (or a stop interrupted them)
	ChangeApplied   = "applied"   // at least one step is done
	ChangeReverting = "reverting" // its done steps are being undone
	ChangeReverted  = "reverted"  // every done step is undone
	ChangeSkipped   = "skipped"   // applied, but every step was skipped: nothing changed
)

// Step states (changeset_steps.state).
const (
	StepPlanned = "planned"
	StepPending = "pending" // journalled before its move; a stop leaves it here
	StepDone    = "done"
	StepSkipped = "skipped" // it no longer held when it was to run; Reason says why
	StepUndoing = "undoing" // journalled before the move back
	StepUndone  = "undone"
	StepRedoing = "redoing" // journalled before a step that went back follows its group forward again
)

// Step operations.
const (
	OpRename  = "rename"
	OpRewrite = "rewrite" // a file's content is rewritten in place (MYPR-588); its original goes to quarantine
)

// ChangeStep is one step of a changeset. SHA256, Size and Files are what
// the step expects to find at From (and, once done, at To): a file's
// content hash and size, or for a folder a digest of what the catalog lists
// under it, their bytes and their count. Steps of one Group (a RAW and its
// JPG) are applied and reverted together or not at all.
//
// A rewrite step (OpRewrite) also journals where its original went in
// quarantine (QPath), the content that replaced it (NewSHA256, NewSize:
// once done, what the catalog lists at To), and on revert where the
// edited copy went (BackQPath). To may equal From.
//
// FindingID is the finding the step fixes when a change fixes several
// (MYPR-608: Set date, one photo's finding a step); 0 is the changeset's.
type ChangeStep struct {
	Seq    int    `json:"seq"`
	Op     string `json:"op"`
	Dir    bool   `json:"dir"`
	From   string `json:"from"`
	To     string `json:"to"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Files  int    `json:"files"`
	Group  int    `json:"group,omitempty"` // steps with the same non-zero group run together or not at all
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	Note   string `json:"note,omitempty"` // the planner's line for the preview

	FindingID int64 `json:"finding_id,omitempty"` // the finding it fixes; 0: the changeset's

	QPath         string `json:"qpath,omitempty"`
	NewSHA256     string `json:"new_sha256,omitempty"`
	NewSize       int64  `json:"new_size,omitempty"`
	BackQPath     string `json:"back_qpath,omitempty"`
	CaptureBefore string `json:"-"` // assets.capture_time before a rewrite (RecordRewrite keeps it for the revert)
}

// LeftOut is a file a plan leaves alone, and why: shown with the preview.
type LeftOut struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Changeset is one action on the archive, started from a finding.
type Changeset struct {
	ID         int64        `json:"id"`
	Action     string       `json:"action"`
	CheckID    string       `json:"check_id"`
	FindingID  int64        `json:"finding_id,omitempty"` // 0: none
	FindingKey string       `json:"finding_key,omitempty"`
	Title      string       `json:"title"`
	Input      string       `json:"-"` // JSON owned by the action
	State      string       `json:"state"`
	CreatedAt  time.Time    `json:"created_at"`
	AppliedAt  time.Time    `json:"applied_at,omitzero"`
	RevertedAt time.Time    `json:"reverted_at,omitzero"`
	Log        string       `json:"log,omitempty"` // the undo log, below the photos root
	Steps      []ChangeStep `json:"steps"`
	Left       []LeftOut    `json:"left,omitempty"` // files the plan leaves alone

	// Findings is set where a change that fixed several findings (its steps
	// name them, MYPR-608) is listed with one of them: how many its done
	// steps fixed. Steps are then that finding's own, never stored.
	Findings int `json:"findings,omitempty"`
}

// ArchivePath is one path the catalog lists under an archive folder: an
// asset's own path (any state but staged) or an archive copy.
type ArchivePath struct {
	RelPath string
	SHA256  string
	Size    int64
	Mtime   int64
	State   AssetState // the asset's state; "" for an archive copy
}

// FindingRewrite moves the paths a stored finding names from from (a file,
// or with dir a folder and everything below it) to to, in its data, folder
// and key. changed is false when the finding names none of them. The
// finding's JSON is owned by internal/checks, which supplies it.
type FindingRewrite func(f Finding, from, to string, dir bool) (out Finding, changed bool, err error)

// AddChangeset stores c (planned, with its steps) and returns its id. An
// earlier planned changeset of the same action and finding is dropped: the
// newer preview replaces it.
func (d *DB) AddChangeset(ctx context.Context, c Changeset) (int64, error) {
	var id int64
	err := d.tx(ctx, func(tx *sql.Tx) error {
		if c.FindingID != 0 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM changesets WHERE state = 'planned' AND action = ? AND finding_id = ?",
				c.Action, c.FindingID); err != nil {
				return err
			}
		}
		notes := ""
		if len(c.Left) > 0 {
			b, err := json.Marshal(c.Left)
			if err != nil {
				return err
			}
			notes = string(b)
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO changesets (action, check_id, finding_id, finding_key, title, input, state, created_at, notes)
			VALUES (?,?,?,?,?,?,'planned',?,?)`, c.Action, c.CheckID, nullID(c.FindingID), c.FindingKey, c.Title, c.Input, formatTime(c.CreatedAt), notes)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		for i, s := range c.Steps {
			if _, err := tx.ExecContext(ctx, `INSERT INTO changeset_steps (changeset_id, seq, op, dir, from_path, to_path, sha256, size, files, grp, state, note, finding_id)
				VALUES (?,?,?,?,?,?,?,?,?,?,'planned',?,?)`, id, i+1, s.Op, s.Dir, s.From, s.To, s.SHA256, s.Size, s.Files, s.Group, s.Note, nullID(s.FindingID)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("add changeset %s: %w", c.Action, err)
	}
	return id, nil
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

const changesetCols = "id, action, check_id, finding_id, finding_key, title, input, state, created_at, applied_at, reverted_at, log, notes"

func scanChangeset(s scanner) (Changeset, error) {
	var (
		c                 Changeset
		finding           sql.NullInt64
		created           string
		applied, reverted sql.NullString
		notes             string
	)
	if err := s.Scan(&c.ID, &c.Action, &c.CheckID, &finding, &c.FindingKey, &c.Title, &c.Input, &c.State, &created,
		&applied, &reverted, &c.Log, &notes); err != nil {
		return Changeset{}, err
	}
	if notes != "" {
		if err := json.Unmarshal([]byte(notes), &c.Left); err != nil {
			return Changeset{}, fmt.Errorf("changeset %d: notes: %w", c.ID, err)
		}
	}
	c.FindingID = finding.Int64
	var err error
	if c.CreatedAt, err = parseTime(created); err != nil {
		return Changeset{}, fmt.Errorf("changeset %d: parse created_at: %w", c.ID, err)
	}
	if c.AppliedAt, err = optTime(applied); err != nil {
		return Changeset{}, fmt.Errorf("changeset %d: parse applied_at: %w", c.ID, err)
	}
	if c.RevertedAt, err = optTime(reverted); err != nil {
		return Changeset{}, fmt.Errorf("changeset %d: parse reverted_at: %w", c.ID, err)
	}
	c.Steps = []ChangeStep{}
	return c, nil
}

// changesets reads the changesets q selects, with their steps.
func (d *DB) changesets(ctx context.Context, q string, args ...any) ([]Changeset, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT "+changesetCols+" FROM changesets "+q, args...)
	if err != nil {
		return nil, fmt.Errorf("changesets: %w", err)
	}
	var out []Changeset
	at := map[int64]int{}
	for rows.Next() {
		c, err := scanChangeset(rows)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("changesets: %w", err), rows.Close())
		}
		at[c.ID] = len(out)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("changesets: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("changesets: %w", err)
	}
	for start := 0; start < len(out); start += hashChunk {
		chunk := out[start:min(start+hashChunk, len(out))]
		args := make([]any, len(chunk))
		for i, c := range chunk {
			args[i] = c.ID
		}
		srows, err := d.db.QueryContext(ctx, `SELECT changeset_id, seq, op, dir, from_path, to_path, sha256, size, files, grp, state, reason,
			note, qpath, new_sha256, new_size, back_qpath, capture_before, finding_id FROM changeset_steps WHERE changeset_id IN (?`+strings.Repeat(",?", len(chunk)-1)+") ORDER BY changeset_id, seq", args...)
		if err != nil {
			return nil, fmt.Errorf("changeset steps: %w", err)
		}
		for srows.Next() {
			var (
				id      int64
				s       ChangeStep
				finding sql.NullInt64
			)
			if err := srows.Scan(&id, &s.Seq, &s.Op, &s.Dir, &s.From, &s.To, &s.SHA256, &s.Size, &s.Files, &s.Group, &s.State, &s.Reason,
				&s.Note, &s.QPath, &s.NewSHA256, &s.NewSize, &s.BackQPath, &s.CaptureBefore, &finding); err != nil {
				return nil, errors.Join(fmt.Errorf("changeset steps: %w", err), srows.Close())
			}
			s.FindingID = finding.Int64
			c := &out[at[id]]
			c.Steps = append(c.Steps, s)
		}
		if err := srows.Err(); err != nil {
			return nil, errors.Join(fmt.Errorf("changeset steps: %w", err), srows.Close())
		}
		if err := srows.Close(); err != nil {
			return nil, fmt.Errorf("changeset steps: %w", err)
		}
	}
	return out, nil
}

// Changeset returns changeset id with its steps, or ErrNotFound.
func (d *DB) Changeset(ctx context.Context, id int64) (Changeset, error) {
	cs, err := d.changesets(ctx, "WHERE id = ?", id)
	if err != nil {
		return Changeset{}, err
	}
	if len(cs) == 0 {
		return Changeset{}, fmt.Errorf("changeset %d: %w", id, ErrNotFound)
	}
	return cs[0], nil
}

// ChangesetsInState returns the changesets in any of states, oldest first.
func (d *DB) ChangesetsInState(ctx context.Context, states ...string) ([]Changeset, error) {
	if len(states) == 0 {
		return nil, nil
	}
	args := make([]any, len(states))
	for i, s := range states {
		args[i] = s
	}
	return d.changesets(ctx, "WHERE state IN (?"+strings.Repeat(",?", len(states)-1)+") ORDER BY id", args...)
}

// AppliedWithoutLog returns the applied changesets whose undo log was
// never written (a stop between applying and writing it), oldest first.
func (d *DB) AppliedWithoutLog(ctx context.Context) ([]Changeset, error) {
	return d.changesets(ctx, "WHERE state = 'applied' AND log = '' ORDER BY id")
}

// ChangesetsOfFindings returns, for each of the finding ids that has one,
// the newest changeset that left its planned state (the one the Fixed tab
// shows): its own finding, or one a step of it fixes (MYPR-608).
func (d *DB) ChangesetsOfFindings(ctx context.Context, ids []int64) (map[int64]Changeset, error) {
	out := map[int64]Changeset{}
	for start := 0; start < len(ids); start += hashChunk {
		chunk := ids[start:min(start+hashChunk, len(ids))]
		args := make([]any, 0, 2*len(chunk))
		for _, id := range chunk {
			args = append(args, id)
		}
		args = append(args, args...)
		in := "(?" + strings.Repeat(",?", len(chunk)-1) + ")"
		rows, err := d.db.QueryContext(ctx, `SELECT f, MAX(c) FROM (
			SELECT finding_id AS f, id AS c FROM changesets WHERE state != 'planned' AND finding_id IN `+in+`
			UNION ALL
			SELECT s.finding_id, s.changeset_id FROM changeset_steps s JOIN changesets cs ON cs.id = s.changeset_id
				WHERE cs.state != 'planned' AND s.finding_id IN `+in+`) GROUP BY f`, args...)
		if err != nil {
			return nil, fmt.Errorf("changesets of findings: %w", err)
		}
		newest := map[int64]int64{} // finding -> changeset
		for rows.Next() {
			var f, c int64
			if err := rows.Scan(&f, &c); err != nil {
				return nil, errors.Join(fmt.Errorf("changesets of findings: %w", err), rows.Close())
			}
			newest[f] = c
		}
		if err := rows.Err(); err != nil {
			return nil, errors.Join(fmt.Errorf("changesets of findings: %w", err), rows.Close())
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("changesets of findings: %w", err)
		}
		if len(newest) == 0 {
			continue
		}
		var cids []any
		seen := map[int64]bool{}
		for _, c := range newest {
			if !seen[c] {
				seen[c] = true
				cids = append(cids, c)
			}
		}
		cs, err := d.changesets(ctx, "WHERE id IN (?"+strings.Repeat(",?", len(cids)-1)+")", cids...)
		if err != nil {
			return nil, err
		}
		byID := map[int64]Changeset{}
		for _, c := range cs {
			byID[c.ID] = c
		}
		for f, c := range newest {
			if cs, ok := byID[c]; ok {
				out[f] = cs
			}
		}
	}
	return out, nil
}

// DropPlanned deletes changeset id if it is still planned (a preview the
// owner closed); ErrNotFound otherwise.
func (d *DB) DropPlanned(ctx context.Context, id int64) error {
	return d.exactlyOne(ctx, fmt.Sprintf("drop planned changeset %d", id), "DELETE FROM changesets WHERE id = ? AND state = 'planned'", id)
}

// DropPlannedBefore deletes the planned changesets created before at, and
// returns how many.
func (d *DB) DropPlannedBefore(ctx context.Context, at time.Time) (int, error) {
	res, err := d.db.ExecContext(ctx, "DELETE FROM changesets WHERE state = 'planned' AND created_at < ?", formatTime(at))
	if err != nil {
		return 0, fmt.Errorf("drop old previews: %w", err)
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// SetChangesetState moves changeset id from state from to state to; it is
// ErrWrongState when the changeset is in another state.
func (d *DB) SetChangesetState(ctx context.Context, id int64, from, to string) error {
	res, err := d.db.ExecContext(ctx, "UPDATE changesets SET state = ? WHERE id = ? AND state = ?", to, id, from)
	if err != nil {
		return fmt.Errorf("changeset %d %s -> %s: %w", id, from, to, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, fmt.Errorf("changeset %d is not %s: %w", id, from, ErrWrongState))
	}
	return nil
}

// SetStepState moves step seq of changeset id from state from to state to,
// with reason (kept when ""); ErrWrongState when it is in another state.
func (d *DB) SetStepState(ctx context.Context, id int64, seq int, from, to, reason string) error {
	return d.tx(ctx, func(tx *sql.Tx) error { return setStep(ctx, tx, id, seq, from, to, reason) })
}

func setStep(ctx context.Context, tx *sql.Tx, id int64, seq int, from, to, reason string) error {
	res, err := tx.ExecContext(ctx, `UPDATE changeset_steps SET state = ?, reason = CASE WHEN ? = '' THEN reason ELSE ? END
		WHERE changeset_id = ? AND seq = ? AND state = ?`, to, reason, reason, id, seq, from)
	if err != nil {
		return fmt.Errorf("changeset %d step %d %s -> %s: %w", id, seq, from, to, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, fmt.Errorf("changeset %d step %d is not %s: %w", id, seq, from, ErrWrongState))
	}
	return nil
}

// FixedKey is the key a fixed finding is kept under: off its live key, so
// a later run that finds the same problem again opens a new finding
// instead of meeting the fixed one (the live key is in
// changesets.finding_key).
func FixedKey(key string, changeset int64) string {
	return fmt.Sprintf("%s\x00fixed:%d", key, changeset)
}

// LiveKey is the live key a finding fixed by changeset is kept under
// FixedKey from ("" when key isn't that changeset's FixedKey).
func LiveKey(key string, changeset int64) string {
	live, ok := strings.CutSuffix(key, fmt.Sprintf("\x00fixed:%d", changeset))
	if !ok {
		return ""
	}
	return live
}

// FinishChangeset moves changeset id from state from to state to at at,
// in one transaction with its finding: applied marks the finding fixed
// (from open) and moves it to FixedKey; reverted opens it again (from
// fixed) under its live key, with its id and history.
//
// Another finding of the check may hold that key by then, and which one
// stays depends on whether the change moved a folder:
//   - It renamed a folder (a step with Dir): the revert moved the folder
//     back to a free name, so the other finding is about the changed
//     folder (the revert's path rewrite moved it here from the new name,
//     with any dismissal the owner made about that name) or stale. It is
//     dropped, and the reverted finding opens again.
//   - It renamed files only (MYPR-587): the folder, and so the key, never
//     moved, and the other finding is a later run's view of the same
//     folder, with the owner's decision on it (an open finding, or a
//     dismissal). It stays, with its id and state, and takes the reverted
//     finding's data, which describes the files the revert put back; the
//     reverted finding goes.
//
// A change that fixes several findings (its steps name them, MYPR-608)
// does this for each: applied fixes every finding whose step is done
// (the rest stay open), reverted opens again every one it fixed.
//
// The next run settles the data either way. applied sets applied_at,
// reverted reverted_at. A finding that is gone, or in another state, is
// left alone.
func (d *DB) FinishChangeset(ctx context.Context, id int64, from, to string, at time.Time) error {
	now := formatTime(at)
	err := d.tx(ctx, func(tx *sql.Tx) error {
		var (
			finding    sql.NullInt64
			check, key string
		)
		err := tx.QueryRowContext(ctx, "SELECT finding_id, check_id, finding_key FROM changesets WHERE id = ? AND state = ?", id, from).
			Scan(&finding, &check, &key)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("changeset %d is not %s: %w", id, from, ErrWrongState)
		}
		if err != nil {
			return err
		}
		q, args := "UPDATE changesets SET state = ? WHERE id = ?", []any{to, id}
		switch to {
		case ChangeApplied:
			q, args = "UPDATE changesets SET state = ?, applied_at = ? WHERE id = ?", []any{to, now, id}
		case ChangeReverted:
			q, args = "UPDATE changesets SET state = ?, reverted_at = ? WHERE id = ?", []any{to, now, id}
		}
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}
		if to != ChangeApplied && to != ChangeReverted {
			return nil
		}
		var perStep int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM changeset_steps WHERE changeset_id = ? AND finding_id IS NOT NULL", id).
			Scan(&perStep); err != nil {
			return err
		}
		if perStep > 0 {
			return finishStepFindings(ctx, tx, id, check, to, now)
		}
		if !finding.Valid {
			return nil
		}
		if to == ChangeApplied {
			_, err = tx.ExecContext(ctx, "UPDATE check_findings SET state = 'fixed', key = ?, updated_at = ? WHERE id = ? AND check_id = ? AND state = 'open'",
				FixedKey(key, id), now, finding.Int64, check)
			return err
		}
		return reopenFinding(ctx, tx, id, finding.Int64, check, key, now)
	})
	if err != nil {
		return fmt.Errorf("finish changeset %d as %s: %w", id, to, err)
	}
	return nil
}

// RevertedPart moves changeset id from reverting back to applied (a revert
// that left some steps done), in one transaction with its findings: each
// finding a step of it fixed (MYPR-608) whose step is undone opens again,
// since its file is back; the rest stay fixed until Revert brings theirs
// back too. A change whose finding is its own keeps it fixed: that finding
// stands for the whole change.
func (d *DB) RevertedPart(ctx context.Context, id int64, at time.Time) error {
	now := formatTime(at)
	err := d.tx(ctx, func(tx *sql.Tx) error {
		var check string
		err := tx.QueryRowContext(ctx, "SELECT check_id FROM changesets WHERE id = ? AND state = ?", id, ChangeReverting).Scan(&check)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("changeset %d is not %s: %w", id, ChangeReverting, ErrWrongState)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE changesets SET state = ? WHERE id = ?", ChangeApplied, id); err != nil {
			return err
		}
		return reopenStepFindings(ctx, tx, id, check, now, true)
	})
	if err != nil {
		return fmt.Errorf("finish changeset %d's partial revert: %w", id, err)
	}
	return nil
}

// finishStepFindings is FinishChangeset for a change whose steps name the
// findings they fix: applied fixes each open one whose step is done, under
// FixedKey of its own key; reverted opens again each one this change fixed
// (its key is this change's FixedKey: a finding a later change fixed, its
// step here skipped, is left alone).
func finishStepFindings(ctx context.Context, tx *sql.Tx, id int64, check, to, now string) error {
	if to == ChangeApplied {
		_, err := tx.ExecContext(ctx, `UPDATE check_findings SET state = 'fixed', key = key || ?, updated_at = ?
			WHERE check_id = ? AND state = 'open' AND id IN (SELECT finding_id FROM changeset_steps WHERE changeset_id = ? AND state = 'done')`,
			FixedKey("", id), now, check, id)
		return err
	}
	return reopenStepFindings(ctx, tx, id, check, now, false)
}

// reopenStepFindings opens again each finding a step of changeset id fixed
// (its key is this change's FixedKey): of every step, or with undone only
// of the steps a revert moved back.
func reopenStepFindings(ctx context.Context, tx *sql.Tx, id int64, check, now string, undone bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT f.id, f.key FROM check_findings f
		WHERE f.check_id = ? AND f.state = 'fixed' AND f.id IN
			(SELECT finding_id FROM changeset_steps WHERE changeset_id = ? AND (? = 0 OR state = ?)) ORDER BY f.id`, check, id, undone, StepUndone)
	if err != nil {
		return err
	}
	type fixed struct {
		id  int64
		key string
	}
	var ff []fixed
	for rows.Next() {
		var f fixed
		if err := rows.Scan(&f.id, &f.key); err != nil {
			return errors.Join(err, rows.Close())
		}
		if live := LiveKey(f.key, id); live != "" {
			ff = append(ff, fixed{f.id, live})
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, f := range ff {
		if err := reopenFinding(ctx, tx, id, f.id, check, f.key, now); err != nil {
			return err
		}
	}
	return nil
}

// reopenFinding opens fixed finding finding of check again under its live
// key, as FinishChangeset's revert says: another finding holding the key
// keeps it, or is dropped, by whether changeset id moved a folder.
func reopenFinding(ctx context.Context, tx *sql.Tx, id, finding int64, check, key, now string) error {
	var fixed int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM check_findings WHERE id = ? AND check_id = ? AND state = 'fixed'",
		finding, check).Scan(&fixed); err != nil || fixed == 0 {
		return err // gone, or not fixed: left alone
	}
	var dirs int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM changeset_steps WHERE changeset_id = ? AND dir != 0", id).Scan(&dirs); err != nil {
		return err
	}
	if dirs == 0 {
		var newer int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM check_findings WHERE check_id = ? AND key = ? AND id != ?",
			check, key, finding).Scan(&newer)
		switch {
		case errors.Is(err, sql.ErrNoRows): // nobody holds the key: the reverted finding opens again, below
		case err != nil:
			return err
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE check_findings SET (possible, folder, data) =
				(SELECT possible, folder, data FROM check_findings WHERE id = ?), updated_at = ? WHERE id = ?`,
				finding, now, newer); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, "DELETE FROM check_findings WHERE id = ?", finding)
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM check_findings WHERE check_id = ? AND key = ? AND id != ?",
		check, key, finding); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE check_findings SET state = 'open', key = ?, updated_at = ? WHERE id = ? AND check_id = ? AND state = 'fixed'",
		key, now, finding, check)
	return err
}

// SetChangesetLog records where changeset id's undo log was written.
func (d *DB) SetChangesetLog(ctx context.Context, id int64, log string) error {
	return d.exactlyOne(ctx, fmt.Sprintf("set changeset %d log", id), "UPDATE changesets SET log = ? WHERE id = ?", log, id)
}

// ArchivePathsUnder returns what the catalog lists at or under folder dir
// (no trailing slash): every asset whose rel_path is below it, whatever its
// state (staged assets never are), and every archive copy, by rel_path.
func (d *DB) ArchivePathsUnder(ctx context.Context, dir string) ([]ArchivePath, error) {
	lo, hi, err := prefixRange(dir + "/")
	if err != nil {
		return nil, fmt.Errorf("archive paths under %s: %w", dir, err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT rel_path, sha256, size, COALESCE(mtime, 0), state FROM assets WHERE rel_path >= ? AND rel_path < ?
		UNION ALL SELECT rel_path, sha256, size, mtime, '' FROM archive_copies WHERE rel_path >= ? AND rel_path < ?
		ORDER BY 1`, lo, hi, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("archive paths under %s: %w", dir, err)
	}
	var out []ArchivePath
	for rows.Next() {
		var (
			p     ArchivePath
			sha   []byte
			state string
		)
		if err := rows.Scan(&p.RelPath, &sha, &p.Size, &p.Mtime, &state); err != nil {
			return nil, errors.Join(fmt.Errorf("archive paths under %s: %w", dir, err), rows.Close())
		}
		p.SHA256, p.State = blobToHex(sha), AssetState(state)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("archive paths under %s: %w", dir, err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("archive paths under %s: %w", dir, err)
	}
	return out, nil
}

// ArchivedUnder counts the files the catalog expects on disk below folder
// dir: archived assets and copies of them. The one at except doesn't count.
func (d *DB) ArchivedUnder(ctx context.Context, dir, except string) (int, error) {
	lo, hi, err := prefixRange(dir + "/")
	if err != nil {
		return 0, fmt.Errorf("archived files under %s: %w", dir, err)
	}
	var n int
	err = d.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM assets WHERE rel_path >= ? AND rel_path < ? AND rel_path <> ? AND state = 'archived')
		+ (SELECT COUNT(*) FROM archive_copies c JOIN assets a ON a.sha256 = c.sha256
			WHERE c.rel_path >= ? AND c.rel_path < ? AND c.rel_path <> ? AND a.state = 'archived')`, lo, hi, except, lo, hi, except).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("archived files under %s: %w", dir, err)
	}
	return n, nil
}

// ArchivePathAt returns what the catalog lists at file rel: the asset whose
// path it is, else the archive copy there; ErrNotFound when neither.
func (d *DB) ArchivePathAt(ctx context.Context, rel string) (ArchivePath, error) {
	var (
		p     ArchivePath
		sha   []byte
		state string
	)
	err := d.db.QueryRowContext(ctx, `SELECT rel_path, sha256, size, COALESCE(mtime, 0), state FROM assets WHERE rel_path = ?
		UNION ALL SELECT rel_path, sha256, size, mtime, '' FROM archive_copies WHERE rel_path = ? LIMIT 1`, rel, rel).
		Scan(&p.RelPath, &sha, &p.Size, &p.Mtime, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return ArchivePath{}, fmt.Errorf("archive path %s: %w", rel, ErrNotFound)
	}
	if err != nil {
		return ArchivePath{}, fmt.Errorf("archive path %s: %w", rel, err)
	}
	p.SHA256, p.State = blobToHex(sha), AssetState(state)
	return p, nil
}

// MoveStepPaths records a step's move on disk: in one transaction, every
// catalog path at from (a file) or below it (dir: a folder) moves to the same
// place at to: asset paths (any state), archive copies, "changed since
// indexed" entries, damage found, quarantine records (where a file was and
// the copy kept) and the stored findings rewrite names, except fixed ones (history) and
// finding except (the one the changeset fixes: it keeps naming what it
// found). Then step seq of changeset id moves from stepFrom to stepTo.
// Nothing is recorded if the catalog already lists something at to
// (ErrPathTaken).
func (d *DB) MoveStepPaths(ctx context.Context, id int64, seq int, from, to string, dir bool, stepFrom, stepTo string,
	rewrite FindingRewrite, except int64) error {
	err := d.tx(ctx, func(tx *sql.Tx) error {
		if err := movePaths(ctx, tx, from, to, dir, rewrite, except); err != nil {
			return err
		}
		return setStep(ctx, tx, id, seq, stepFrom, stepTo, "")
	})
	if err != nil {
		return fmt.Errorf("record the move %s -> %s: %w", from, to, err)
	}
	return nil
}

// ErrPathTaken: the catalog already lists something at a move's destination.
var ErrPathTaken = errors.New("catalog: the destination is already in the catalog")

// pathMatch is the WHERE clause and the SET expression that move column col
// from from to to: the path itself, or with dir every path below it.
func pathMatch(col, from, to string, dir bool) (where string, set string, whereArgs, setArgs []any, err error) {
	if !dir {
		return col + " = ?", "?", []any{from}, []any{to}, nil
	}
	lo, hi, err := prefixRange(from + "/")
	if err != nil {
		return "", "", nil, nil, err
	}
	// substr and length count characters, not bytes: the prefix is measured in SQL (rewritePrefix).
	return col + " >= ? AND " + col + " < ?", "? || substr(" + col + ", length(?) + 1)", []any{lo, hi}, []any{to + "/", from + "/"}, nil
}

func movePaths(ctx context.Context, tx *sql.Tx, from, to string, dir bool, rewrite FindingRewrite, except int64) error {
	if from == to || from == "" || to == "" {
		return fmt.Errorf("catalog: a move from %q to %q", from, to)
	}
	// Never merge into what the catalog already has at to.
	for _, table := range []string{"assets", "archive_copies", "archive_changes"} {
		where, _, wargs, _, err := pathMatch("rel_path", to, from, dir)
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE "+where, wargs...).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%s lists %d entries at %s: %w", table, n, to, ErrPathTaken)
		}
	}
	// updated_at and checked_at stay: a move is not a change to the file,
	// and the indexer must not read it again.
	for _, col := range []struct{ table, col string }{
		{"assets", "rel_path"}, {"archive_copies", "rel_path"}, {"archive_changes", "rel_path"},
		{"quarantine", "rel_path"}, {"quarantine", "kept_rel_path"},
	} {
		where, set, wargs, sargs, err := pathMatch(col.col, from, to, dir)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+col.table+" SET "+col.col+" = "+set+" WHERE "+where, append(sargs, wargs...)...); err != nil {
			return fmt.Errorf("move %s.%s: %w", col.table, col.col, err)
		}
	}
	// Damage follows its file. A row at to is stale: the catalog lists nothing there.
	where, set, wargs, sargs, err := pathMatch("rel_path", from, to, dir)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE OR REPLACE archive_damage SET rel_path = "+set+" WHERE "+where, append(sargs, wargs...)...); err != nil {
		return fmt.Errorf("move archive_damage: %w", err)
	}
	if dir {
		// The owner's "never rename files here" follows its folder (and the folders below it).
		where, set, wargs, sargs, err := pathMatch("folder", from, to, true)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE OR REPLACE rename_never SET folder = "+set+" WHERE "+where, append(sargs, wargs...)...); err != nil {
			return fmt.Errorf("move rename_never: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE OR REPLACE rename_never SET folder = ? WHERE folder = ?", to, from); err != nil {
			return fmt.Errorf("move rename_never: %w", err)
		}
	}
	return rewriteFindings(ctx, tx, from, to, dir, rewrite, except)
}

// rewriteFindings rewrites the stored findings that name from. The JSON
// text of from narrows them down in SQL; rewrite decides. updated_at stays:
// a run compares it with its start (ReplaceFindings).
func rewriteFindings(ctx context.Context, tx *sql.Tx, from, to string, dir bool, rewrite FindingRewrite, except int64) error {
	if rewrite == nil {
		return nil
	}
	enc, err := json.Marshal(from)
	if err != nil {
		return err
	}
	needle := string(enc[1 : len(enc)-1])
	rows, err := tx.QueryContext(ctx, "SELECT "+findingCols+" FROM check_findings WHERE state != 'fixed' AND id != ? AND (instr(data, ?) > 0 OR instr(folder, ?) > 0 OR instr(key, ?) > 0)",
		except, needle, from, from)
	if err != nil {
		return fmt.Errorf("findings naming %s: %w", from, err)
	}
	var found []Finding
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			return errors.Join(fmt.Errorf("findings naming %s: %w", from, err), rows.Close())
		}
		found = append(found, f)
	}
	if err := rows.Err(); err != nil {
		return errors.Join(fmt.Errorf("findings naming %s: %w", from, err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("findings naming %s: %w", from, err)
	}
	for _, f := range found {
		out, changed, err := rewrite(f, from, to, dir)
		if err != nil {
			return fmt.Errorf("finding %d of %s: %w", f.ID, f.CheckID, err)
		}
		if !changed {
			continue
		}
		key := out.Key
		if key != f.Key {
			// A key another finding of the check has stays as it was; the next run settles it.
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM check_findings WHERE check_id = ? AND key = ? AND id != ?",
				f.CheckID, key, f.ID).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				key = f.Key
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE check_findings SET key = ?, folder = ?, data = ? WHERE id = ?",
			key, out.Folder, out.Data, f.ID); err != nil {
			return fmt.Errorf("rewrite finding %d: %w", f.ID, err)
		}
	}
	return nil
}
