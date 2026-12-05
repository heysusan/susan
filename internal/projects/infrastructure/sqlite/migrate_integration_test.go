package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// TestAnItemStoredBeforeTheProjectColumnIsReadWithoutProjectAfterOpen covers the scenario "Item existant sans projet":
// a database at schema version 4, holding an item of change susan-cli, is migrated by Open.
func TestAnItemStoredBeforeTheProjectColumnIsReadWithoutProjectAfterOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "projects.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:4] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO items (id, type, title, description, priority, parent, change, creator_kind,
		creator_name, external_ref) VALUES ('a', 'Task', 'Titre a', 'd', 'P1', '', 'susan-cli', 'human', 'gregory', 'X-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO item_blockers (item_id, position, blocker_id) VALUES ('a', 0, 'b')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open on a version 4 database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	item, found, err := db.Items().Find(context.Background(), "a")
	if err != nil || !found {
		t.Fatalf("Find(a) = %v, %v; want the item", found, err)
	}
	if item.Project() != "" {
		t.Errorf("Project() = %q, want empty", item.Project())
	}
	if item.Type() != domain.Task || item.Title() != "Titre a" || item.Description() != "d" || item.Priority() != domain.P1 ||
		item.Parent() != "" || item.Change() != "susan-cli" || item.ExternalRef() != "X-1" ||
		item.Creator() != (domain.Creator{Kind: domain.Human, Name: "gregory"}) ||
		!slices.Equal(item.BlockedBy(), []domain.ItemID{"b"}) {
		t.Errorf("item fields changed by the migration: %+v", item)
	}

	var version int
	if err := db.sql.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != len(migrations) {
		t.Errorf("PRAGMA user_version = %d, want %d", version, len(migrations))
	}
}
