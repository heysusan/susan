package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// WaiverRepository stores the waivers granted on the dashboard.
type WaiverRepository struct{ db *sql.DB }

// Waivers returns the waiver repository over the database.
func (d *DB) Waivers() *WaiverRepository { return &WaiverRepository{d.sql} }

// Add records a waiver. Granted and Expires are days at 00:00 UTC, stored as dates.
func (r *WaiverRepository) Add(ctx context.Context, w domain.Waiver) error {
	if _, err := r.db.ExecContext(ctx,
		`INSERT INTO waivers (item, project, change, gate, reason, author, granted, expires) VALUES (?,?,?,?,?,?,?,?)`,
		w.Item, w.Project, w.Change, w.Gate, w.Reason, w.Author,
		w.Granted.UTC().Format(time.DateOnly), w.Expires.UTC().Format(time.DateOnly)); err != nil {
		return &StorageError{Op: "record a waiver", Err: err}
	}
	return nil
}

// OfChange returns the waivers of a change of a project, newest first; two waivers of the same day read in reverse
// order of recording.
func (r *WaiverRepository) OfChange(ctx context.Context, project, change string) ([]domain.Waiver, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT item, project, change, gate, reason, author, granted, expires FROM waivers
		WHERE project = ? AND change = ? ORDER BY granted DESC, seq DESC`, project, change)
	if err != nil {
		return nil, &StorageError{Op: "read the waivers", Err: err}
	}
	defer rows.Close()
	var out []domain.Waiver
	for rows.Next() {
		var w domain.Waiver
		var granted, expires string
		if err := rows.Scan(&w.Item, &w.Project, &w.Change, &w.Gate, &w.Reason, &w.Author, &granted, &expires); err != nil {
			return nil, &StorageError{Op: "read a waiver", Err: err}
		}
		if w.Granted, err = time.Parse(time.DateOnly, granted); err != nil {
			return nil, &StorageError{Op: "read the grant day of a waiver", Err: err}
		}
		if w.Expires, err = time.Parse(time.DateOnly, expires); err != nil {
			return nil, &StorageError{Op: "read the expiry day of a waiver", Err: err}
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "read the waivers", Err: err}
	}
	return out, nil
}
