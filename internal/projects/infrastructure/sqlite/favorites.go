package sqlite

import (
	"context"
	"database/sql"
	"time"
)

// FavoriteClients implements application.FavoriteClients over the table favorite_clients, whose owner compares without
// case: the first spelling added stays.
type FavoriteClients struct{ db *sql.DB }

func (f *FavoriteClients) Add(ctx context.Context, owner string, at time.Time) error {
	if _, err := f.db.ExecContext(ctx, `INSERT OR IGNORE INTO favorite_clients (owner, at) VALUES (?, ?)`,
		owner, at.UTC().Format(time.RFC3339Nano)); err != nil {
		return &StorageError{Op: "add a favorite client", Err: err}
	}
	return nil
}

func (f *FavoriteClients) Remove(ctx context.Context, owner string) error {
	if _, err := f.db.ExecContext(ctx, `DELETE FROM favorite_clients WHERE owner = ?`, owner); err != nil {
		return &StorageError{Op: "remove a favorite client", Err: err}
	}
	return nil
}

func (f *FavoriteClients) All(ctx context.Context) ([]string, error) {
	rows, err := f.db.QueryContext(ctx, `SELECT owner FROM favorite_clients ORDER BY owner COLLATE NOCASE, owner`)
	if err != nil {
		return nil, &StorageError{Op: "list the favorite clients", Err: err}
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			return nil, &StorageError{Op: "list the favorite clients", Err: err}
		}
		out = append(out, owner)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "list the favorite clients", Err: err}
	}
	return out, nil
}
