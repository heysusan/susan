package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestItemMilestoneMigration opens a database left at the seventh migration, as a control plane older than the milestone of
// an item wrote it, and checks that an item stored then reads back without milestone.
func TestItemMilestoneMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "projects.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:7] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`PRAGMA user_version = 7`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO items (` + `id, type, title, description, priority, parent, change, creator_kind, creator_name, external_ref) ` +
		`VALUES ('old', 'Task', 'Old idea', '', 'P1', '', '', 'human', 'gregory', '')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	item, found, err := db.Items().Find(ctx, "old")
	if err != nil || !found {
		t.Fatalf("item old: found=%v err=%v", found, err)
	}
	if item.Milestone() != 0 {
		t.Errorf("milestone of an item stored before the field: %d, want none", item.Milestone())
	}
	if got, err := db.Favorites().All(ctx); err != nil || len(got) != 0 {
		t.Errorf("favorites after the migration: %v, %v", got, err)
	}
}
