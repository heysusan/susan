package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// Confirmations implements application.Confirmations.
type Confirmations struct{ db *sql.DB }

func (c *Confirmations) Confirmed(ctx context.Context, id domain.ItemID) (bool, error) {
	var n int
	if err := c.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM confirmations WHERE item_id = ?`, id).Scan(&n); err != nil {
		return false, &StorageError{Op: "read a confirmation", Err: err}
	}
	return n > 0, nil
}

// Record keeps the first confirmation of an item; a second one changes nothing.
func (c *Confirmations) Record(ctx context.Context, id domain.ItemID, by domain.Creator, at time.Time) error {
	if _, err := c.db.ExecContext(ctx, `INSERT OR IGNORE INTO confirmations (item_id, by_kind, by_name, at) VALUES (?,?,?,?)`,
		id, by.Kind, by.Name, at.UTC().Format(time.RFC3339Nano)); err != nil {
		return &StorageError{Op: "record a confirmation", Err: err}
	}
	return nil
}
