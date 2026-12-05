package sqlite

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// TestClassifyRunLink covers the requirement "Kind of a link stored before the migration" on the SQLite adapter: Classify
// writes the kind of a link stored without one, the kind survives a close and a new Open, and a second Classify leaves it.
func TestClassifyRunLink(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "projects.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`INSERT INTO run_links (run, item, root, kind) VALUES ('run-old', 'item-1', 'run-old', '')`); err != nil {
		t.Fatal(err)
	}

	readLinks := func(t *testing.T) []application.RunLink {
		t.Helper()
		links, err := db.Links().LinksOf(ctx, "item-1")
		if err != nil {
			t.Fatal(err)
		}
		return links
	}
	drafting := []application.RunLink{{Run: "run-old", Kind: domain.DraftingRun}}

	t.Run("a link stored before the kind gets the kind it is classified with", func(t *testing.T) {
		if err := db.Links().Classify(ctx, "run-old", domain.DraftingRun); err != nil {
			t.Fatalf("Classify(run-old, drafting): %v", err)
		}
		if got := readLinks(t); !slices.Equal(got, drafting) {
			t.Errorf("LinksOf(item-1) = %v, want %v", got, drafting)
		}
	})

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	t.Run("a classified link keeps its kind after the database is opened again", func(t *testing.T) {
		if got := readLinks(t); !slices.Equal(got, drafting) {
			t.Errorf("LinksOf(item-1) = %v, want %v", got, drafting)
		}
	})

	t.Run("classifying a link that holds a kind changes nothing", func(t *testing.T) {
		if err := db.Links().Classify(ctx, "run-old", domain.WorkRun); err != nil {
			t.Fatalf("Classify(run-old, work): %v", err)
		}
		if got := readLinks(t); !slices.Equal(got, drafting) {
			t.Errorf("LinksOf(item-1) = %v, want %v", got, drafting)
		}
	})

	t.Run("classifying a run nobody linked returns nil", func(t *testing.T) {
		if err := db.Links().Classify(ctx, "run-unknown", domain.DraftingRun); err != nil {
			t.Errorf("Classify(run-unknown) = %v, want nil", err)
		}
	})
}
