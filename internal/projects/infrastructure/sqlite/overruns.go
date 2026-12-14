package sqlite

import (
	"context"
	"database/sql"
	"errors"
)

// NotifiedOverruns implements application.NotifiedOverruns over the table notified_overruns.
type NotifiedOverruns struct{ db *sql.DB }

// NotifiedOverruns returns the store of the last cap states the budget watch read.
func (d *DB) NotifiedOverruns() *NotifiedOverruns { return &NotifiedOverruns{d.sql} }

// Last gives the state last recorded for the project, month and cap kind, and whether one was recorded.
func (n *NotifiedOverruns) Last(ctx context.Context, project, month, kind string) (exhausted, found bool, err error) {
	err = n.db.QueryRowContext(ctx, `SELECT exhausted FROM notified_overruns WHERE project = ? AND month = ? AND kind = ?`,
		project, month, kind).Scan(&exhausted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, &StorageError{Op: "read a notified overrun", Err: err}
	}
	return exhausted, true, nil
}

// Record stores the state read for the project, month and cap kind, replacing the previous one.
func (n *NotifiedOverruns) Record(ctx context.Context, project, month, kind string, exhausted bool) error {
	if _, err := n.db.ExecContext(ctx, `INSERT INTO notified_overruns (project, month, kind, exhausted) VALUES (?,?,?,?)
		ON CONFLICT (project, month, kind) DO UPDATE SET exhausted = excluded.exhausted`,
		project, month, kind, exhausted); err != nil {
		return &StorageError{Op: "record a notified overrun", Err: err}
	}
	return nil
}
