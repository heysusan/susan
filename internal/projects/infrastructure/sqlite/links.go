package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// RunLinks implements application.RunLinks over the run_links table.
type RunLinks struct{ db *sql.DB }

func (l *RunLinks) Link(ctx context.Context, run domain.RunID, item domain.ItemID, root domain.RunID, kind domain.RunKind) error {
	if _, err := l.db.ExecContext(ctx, `INSERT INTO run_links (run, item, root, kind) VALUES (?,?,?,?) ON CONFLICT(run) DO NOTHING`, run, item, root, kind); err != nil {
		return &StorageError{Op: "link a run", Err: err}
	}
	return nil
}

func (l *RunLinks) ItemOf(ctx context.Context, run domain.RunID) (domain.ItemID, bool, error) {
	var item domain.ItemID
	err := l.db.QueryRowContext(ctx, `SELECT item FROM run_links WHERE run = ?`, run).Scan(&item)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, &StorageError{Op: "read the item of a run", Err: err}
	}
	return item, true, nil
}

func (l *RunLinks) Root(ctx context.Context, run domain.RunID) (domain.RunID, bool, error) {
	var root domain.RunID
	err := l.db.QueryRowContext(ctx, `SELECT root FROM run_links WHERE run = ?`, run).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, &StorageError{Op: "read the root of a run", Err: err}
	}
	return root, true, nil
}

func (l *RunLinks) Latest(ctx context.Context, root domain.RunID) (domain.RunID, bool, error) {
	var run domain.RunID
	err := l.db.QueryRowContext(ctx, `SELECT run FROM run_links WHERE root = ? ORDER BY seq DESC LIMIT 1`, root).Scan(&run)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, &StorageError{Op: "read the last run of a chain", Err: err}
	}
	return run, true, nil
}

// Classify writes kind on the link of run when that link has an empty kind.
func (l *RunLinks) Classify(ctx context.Context, run domain.RunID, kind domain.RunKind) error {
	if _, err := l.db.ExecContext(ctx, `UPDATE run_links SET kind = ? WHERE run = ? AND kind = ''`, kind, run); err != nil {
		return &StorageError{Op: "classify a run link", Err: err}
	}
	return nil
}

// LinksOf lists the links of an item in link order.
func (l *RunLinks) LinksOf(ctx context.Context, item domain.ItemID) ([]application.RunLink, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT run, kind FROM run_links WHERE item = ? ORDER BY seq`, item)
	if err != nil {
		return nil, &StorageError{Op: "list the links of an item", Err: err}
	}
	defer rows.Close()
	out := []application.RunLink{}
	for rows.Next() {
		var link application.RunLink
		if err := rows.Scan(&link.Run, &link.Kind); err != nil {
			return nil, &StorageError{Op: "list the links of an item", Err: err}
		}
		out = append(out, link)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "list the links of an item", Err: err}
	}
	return out, nil
}
