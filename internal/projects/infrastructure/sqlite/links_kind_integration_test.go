package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// TestRunKindMigration covers the requirement "Kind of a run link" on the SQLite adapter: a database at schema version 5,
// before the kind column, holds one link; Open migrates it, the old link reads with an empty kind, and a new link keeps its
// kind across a close and a new Open.
func TestRunKindMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "projects.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:5] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO run_links (run, item, root) VALUES ('run-old', 'item-1', 'run-old')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open on a version 5 database: %v", err)
	}

	t.Run("a link stored before the kind reads with an empty kind", func(t *testing.T) {
		links, err := db.Links().LinksOf(ctx, "item-1")
		if err != nil {
			t.Fatal(err)
		}
		if want := []application.RunLink{{Run: "run-old"}}; !slices.Equal(links, want) {
			t.Errorf("LinksOf(item-1) = %v, want %v", links, want)
		}
	})

	if err := db.Links().Link(ctx, "run-new", "item-1", "run-new", domain.DraftingRun); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	t.Run("a drafting link keeps its kind after the database is opened again", func(t *testing.T) {
		links, err := db.Links().LinksOf(ctx, "item-1")
		if err != nil {
			t.Fatal(err)
		}
		if want := []application.RunLink{{Run: "run-old"}, {Run: "run-new", Kind: domain.DraftingRun}}; !slices.Equal(links, want) {
			t.Errorf("LinksOf(item-1) = %v, want %v", links, want)
		}
	})

	t.Run("an item without link has an empty list of links", func(t *testing.T) {
		links, err := db.Links().LinksOf(ctx, "item-without-link")
		if err != nil {
			t.Fatal(err)
		}
		if links == nil || len(links) != 0 {
			t.Errorf("LinksOf(item-without-link) = %#v, want an empty non-nil slice", links)
		}
	})
}
