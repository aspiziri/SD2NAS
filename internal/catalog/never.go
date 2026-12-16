package catalog

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// SetRenameNever records (never true) or forgets the owner's "never rename
// files in this folder" for folder, a session folder's rel_path (MYPR-587).
// It is kept outside the findings, and follows the folder when a change
// renames it (movePaths).
func (d *DB) SetRenameNever(ctx context.Context, folder string, never bool, at time.Time) error {
	if folder == "" {
		return errors.New("catalog: rename never: no folder")
	}
	var err error
	if never {
		_, err = d.db.ExecContext(ctx, "INSERT INTO rename_never (folder, set_at) VALUES (?,?) ON CONFLICT(folder) DO NOTHING",
			folder, formatTime(at))
	} else {
		_, err = d.db.ExecContext(ctx, "DELETE FROM rename_never WHERE folder = ?", folder)
	}
	if err != nil {
		return fmt.Errorf("rename never %s: %w", folder, err)
	}
	return nil
}

// RenameNever returns the folders whose files the owner said never to rename.
func (d *DB) RenameNever(ctx context.Context) (map[string]bool, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT folder FROM rename_never")
	if err != nil {
		return nil, fmt.Errorf("rename never: %w", err)
	}
	out := map[string]bool{}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, errors.Join(fmt.Errorf("rename never: %w", err), rows.Close())
		}
		out[f] = true
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("rename never: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("rename never: %w", err)
	}
	return out, nil
}
