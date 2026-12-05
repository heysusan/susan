package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// Stacks keeps the stack of a run, apart from its inputs, until the run is over.
type Stacks struct{ db *DB }

func (d *DB) Stacks() *Stacks { return &Stacks{db: d} }

var _ application.StackVault = (*Stacks)(nil)

func (s *Stacks) Put(ctx context.Context, project domain.ProjectID, id domain.RunID, record application.StackRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return &StorageError{Op: "encode the stack of a run", Err: err}
	}
	_, err = s.db.sql.ExecContext(ctx, `INSERT INTO stacks (run, project, record) VALUES (?, ?, ?)
		ON CONFLICT (run) DO UPDATE SET project = excluded.project, record = excluded.record`, string(id), string(project), string(raw))
	if err != nil {
		return &StorageError{Op: "keep the stack of a run", Err: err}
	}
	return nil
}

func (s *Stacks) Get(ctx context.Context, _ domain.ProjectID, id domain.RunID) (application.StackRecord, error) {
	var raw string
	err := s.db.sql.QueryRowContext(ctx, `SELECT record FROM stacks WHERE run = ?`, string(id)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return application.StackRecord{}, &application.StackNotFoundError{Run: id, Err: err}
	}
	if err != nil {
		return application.StackRecord{}, &StorageError{Op: "read the stack of a run", Err: err}
	}
	var record application.StackRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return application.StackRecord{}, &CorruptRowError{Run: string(id), Err: err}
	}
	return record, nil
}

func (s *Stacks) Delete(ctx context.Context, _ domain.ProjectID, id domain.RunID) error {
	if _, err := s.db.sql.ExecContext(ctx, `DELETE FROM stacks WHERE run = ?`, string(id)); err != nil {
		return &StorageError{Op: "delete the stack of a run", Err: err}
	}
	return nil
}
