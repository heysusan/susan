package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// ItemRepository implements application.ItemRepository.
type ItemRepository struct{ db *sql.DB }

const itemColumns = "id, type, title, description, priority, parent, change, creator_kind, creator_name, external_ref, project, closed_at, close_reason, milestone"

func (r *ItemRepository) Save(ctx context.Context, item *domain.Item) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return &StorageError{Op: "save an item", Err: err}
	}
	defer tx.Rollback() //nolint:errcheck // a rollback after commit reports nothing useful
	c := item.Creator()
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO items (`+itemColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		item.ID(), item.Type(), item.Title(), item.Description(), item.Priority(), item.Parent(), item.Change(),
		c.Kind, c.Name, item.ExternalRef(), item.Project(), closedAt(item), item.CloseReason(), item.Milestone()); err != nil {
		return &StorageError{Op: "save an item", Err: err}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_blockers WHERE item_id = ?`, item.ID()); err != nil {
		return &StorageError{Op: "save an item", Err: err}
	}
	for i, b := range item.BlockedBy() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO item_blockers (item_id, position, blocker_id) VALUES (?,?,?)`, item.ID(), i, b); err != nil {
			return &StorageError{Op: "save an item", Err: err}
		}
	}
	if err := tx.Commit(); err != nil {
		return &StorageError{Op: "save an item", Err: err}
	}
	return nil
}

func (r *ItemRepository) Find(ctx context.Context, id domain.ItemID) (*domain.Item, bool, error) {
	items, err := r.query(ctx, `SELECT `+itemColumns+` FROM items WHERE id = ?`, id)
	if err != nil || len(items) == 0 {
		return nil, false, err
	}
	return items[0], true, nil
}

func (r *ItemRepository) All(ctx context.Context) ([]*domain.Item, error) {
	return r.query(ctx, `SELECT `+itemColumns+` FROM items ORDER BY id`)
}

func (r *ItemRepository) ByParent(ctx context.Context, parent domain.ItemID) ([]*domain.Item, error) {
	return r.query(ctx, `SELECT `+itemColumns+` FROM items WHERE parent = ? ORDER BY id`, parent)
}

func (r *ItemRepository) query(ctx context.Context, q string, args ...any) ([]*domain.Item, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, &StorageError{Op: "read items", Err: err}
	}
	defer rows.Close()
	var specs []domain.ItemSpec
	for rows.Next() {
		var (
			s      domain.ItemSpec
			closed string
		)
		if err := rows.Scan(&s.ID, &s.Type, &s.Title, &s.Description, &s.Priority, &s.Parent, &s.Change,
			&s.Creator.Kind, &s.Creator.Name, &s.ExternalRef, &s.Project, &closed, &s.CloseReason, &s.Milestone); err != nil {
			return nil, &StorageError{Op: "read items", Err: err}
		}
		if closed != "" {
			at, err := time.Parse(time.RFC3339Nano, closed)
			if err != nil {
				return nil, &CorruptRecordError{Table: "items", ID: string(s.ID), Err: err}
			}
			s.ClosedAt = at
		}
		specs = append(specs, s)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "read items", Err: err}
	}
	rows.Close()
	items := make([]*domain.Item, 0, len(specs))
	for _, s := range specs {
		blockers, err := r.blockers(ctx, s.ID)
		if err != nil {
			return nil, err
		}
		s.BlockedBy = blockers
		item, err := domain.NewItem(s)
		if err != nil {
			return nil, &CorruptRecordError{Table: "items", ID: string(s.ID), Err: err}
		}
		items = append(items, item)
	}
	return items, nil
}

func (r *ItemRepository) blockers(ctx context.Context, id domain.ItemID) ([]domain.ItemID, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT blocker_id FROM item_blockers WHERE item_id = ? ORDER BY position`, id)
	if err != nil {
		return nil, &StorageError{Op: "read blockers", Err: err}
	}
	defer rows.Close()
	var out []domain.ItemID
	for rows.Next() {
		var b domain.ItemID
		if err := rows.Scan(&b); err != nil {
			return nil, &StorageError{Op: "read blockers", Err: err}
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "read blockers", Err: err}
	}
	return out, nil
}

// closedAt is the closure time as stored: RFC 3339 in UTC, or "" while the item is open.
func closedAt(item *domain.Item) string {
	if !item.Closed() {
		return ""
	}
	return item.ClosedAt().UTC().Format(time.RFC3339Nano)
}
