package sqlite

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// TestWaiverStore covers the requirement « Listing the waivers of an item » on the store side: the waivers of a
// change read newest first, with every field kept, and only those of that project and change.
func TestWaiverStore(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "projects.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := db.Waivers()

	granted := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	waiver := func(project, change, gate string) domain.Waiver {
		return domain.Waiver{
			Item: "item-1", Project: project, Change: change, Gate: gate,
			Reason: `Fichier "généré" hors du change \ test`, Author: "Grégory",
			Granted: granted, Expires: expires,
		}
	}
	first := waiver("proj-a", "export-csv", "scope")
	second := waiver("proj-a", "export-csv", "dod")
	for _, w := range []domain.Waiver{
		first,
		waiver("proj-a", "other-change", "scope"),
		waiver("proj-b", "export-csv", "scope"),
		second,
	} {
		if err := store.Add(ctx, w); err != nil {
			t.Fatalf("Add %s/%s %s: %v", w.Project, w.Change, w.Gate, err)
		}
	}

	got, err := store.OfChange(ctx, "proj-a", "export-csv")
	if err != nil {
		t.Fatalf("OfChange: %v", err)
	}

	t.Run("two waivers of one change granted the same day read newest first", func(t *testing.T) {
		if len(got) != 2 {
			t.Fatalf("OfChange gave %d waivers, want 2: %+v", len(got), got)
		}
		for i, want := range []domain.Waiver{second, first} {
			if !reflect.DeepEqual(got[i], want) {
				t.Errorf("waiver %d = %+v, want %+v", i, got[i], want)
			}
		}
	})

	t.Run("a waiver of another change or project is not listed", func(t *testing.T) {
		for _, w := range got {
			if w.Project != "proj-a" || w.Change != "export-csv" {
				t.Errorf("OfChange listed %s/%s", w.Project, w.Change)
			}
		}
		none, err := store.OfChange(ctx, "proj-c", "export-csv")
		if err != nil {
			t.Fatalf("OfChange of a project without waiver: %v", err)
		}
		if len(none) != 0 {
			t.Errorf("OfChange of a project without waiver gave %+v, want none", none)
		}
	})
}
