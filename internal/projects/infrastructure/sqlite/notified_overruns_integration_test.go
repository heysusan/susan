package sqlite

import (
	"context"
	"path/filepath"
	"testing"
)

// TestNotifiedOverrunsSurviveAReopen covers the scenario « No second notification after a restart »: the state
// recorded before the dashboard closes its database is read after it opens the file again, so the watch sees the cap
// as already notified.
func TestNotifiedOverrunsSurviveAReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "projects.db")

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := db.NotifiedOverruns()
	if err := store.Record(ctx, "proj-a", "2026-11", "tokens", true); err != nil {
		t.Fatal(err)
	}
	if err := store.Record(ctx, "proj-a", "2026-11", "eur", false); err != nil {
		t.Fatal(err)
	}
	// Record is an upsert: the second write replaces the first.
	if err := store.Record(ctx, "proj-a", "2026-11", "eur", true); err != nil {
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
	store = db.NotifiedOverruns()

	for _, kind := range []string{"tokens", "eur"} {
		exhausted, found, err := store.Last(ctx, "proj-a", "2026-11", kind)
		if err != nil {
			t.Fatalf("Last %s after a reopen: %v", kind, err)
		}
		if !found || !exhausted {
			t.Errorf("Last %s after a reopen: exhausted=%v found=%v, want exhausted=true found=true", kind, exhausted, found)
		}
	}

	_, found, err := store.Last(ctx, "proj-a", "2026-12", "tokens")
	if err != nil {
		t.Fatalf("Last of an unrecorded month: %v", err)
	}
	if found {
		t.Error("Last of an unrecorded month: found=true, want false")
	}
}
