package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// StateStore implements application.StateStore over the states table that Deposit fills.
type StateStore struct{ db *sql.DB }

func (s *StateStore) State(ctx context.Context, run domain.RunID) ([]byte, bool, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT data FROM states WHERE run = ?`, run).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, &StorageError{Op: "read a state file", Err: err}
	}
	return data, true, nil
}

func (s *StateStore) Put(ctx context.Context, run domain.RunID, data []byte) error {
	if data == nil {
		data = []byte{} // a nil slice binds as NULL, which the column refuses
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO states (run, data, expires_at) VALUES (?,?,NULL)`, run, data); err != nil {
		return &StorageError{Op: "store a state file", Err: err}
	}
	return nil
}

func (s *StateStore) Expire(ctx context.Context, run domain.RunID, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE states SET expires_at = ? WHERE run = ?`, at.UTC().Format(time.RFC3339Nano), run); err != nil {
		return &StorageError{Op: "schedule the removal of a state file", Err: err}
	}
	return nil
}

// Purge removes the state files whose removal time has passed. It returns how many it removed.
func (s *StateStore) Purge(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM states WHERE expires_at IS NOT NULL AND expires_at <= ?`, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, &StorageError{Op: "purge the state files", Err: err}
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, &StorageError{Op: "purge the state files", Err: err}
	}
	return n, nil
}
