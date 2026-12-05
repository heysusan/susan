package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// TestItemProjectMigration opens a database left at the fourth migration, as a control plane older than the project
// field wrote it, and checks the fifth migration and the project column of the items.
func TestItemProjectMigration(t *testing.T) {
	ctx := context.Background()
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
	if _, err := old.Exec(`INSERT INTO items (` +
		`id, type, title, description, priority, parent, change, creator_kind, creator_name, external_ref) ` +
		`VALUES ('old', 'Task', 'Ancienne idée', 'd', 'P1', '', 'add-auth', 'human', 'gregory', '')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	t.Run("Item created before the field", func(t *testing.T) {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		item, found, err := db.Items().Find(ctx, "old")
		if err != nil || !found {
			t.Fatalf("item old: found=%v err=%v", found, err)
		}
		if got := item.Project(); got != "" {
			t.Errorf("project of an item stored before the field: got %q, want empty", got)
		}
	})

	t.Run("Item created with a project", func(t *testing.T) {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		item, err := domain.NewItem(domain.ItemSpec{
			ID: "new", Type: domain.Task, Title: "Nouvelle idée", Description: "d", Priority: domain.P1,
			Creator: domain.Creator{Kind: domain.Human, Name: "gregory"}, Project: "susan",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Items().Save(ctx, item); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		db, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		got, found, err := db.Items().Find(ctx, "new")
		if err != nil || !found {
			t.Fatalf("item new: found=%v err=%v", found, err)
		}
		if got.Project() != "susan" {
			t.Errorf("project after a restart: got %q, want %q", got.Project(), "susan")
		}
	})
}
