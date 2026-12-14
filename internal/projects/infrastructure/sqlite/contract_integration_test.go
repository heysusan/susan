package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/contract"
	"github.com/gplanchat/susan/internal/projects/infrastructure/sqlite"
)

// TestSQLitePassesTheContract plays the contract suite over a fresh database file, the request times included
// (TimesAreKept, ARequestRecordedBeforeTheMigrationHasNoTimes): asked_at and answered_at are written in RFC 3339 with
// nanoseconds and read back, an empty column giving the zero time.
func TestSQLitePassesTheContract(t *testing.T) {
	contract.Run(t, func(t *testing.T) contract.Repositories {
		db, err := sqlite.Open(filepath.Join(t.TempDir(), "p.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return contract.Repositories{Items: db.Items(), Requests: db.Requests(), States: db.States(), Confirmations: db.Confirmations(), Links: db.Links(), Favorites: db.Favorites()}
	})
}

// Scenario "Forge webhook unreachable": the merge record survives a restart of the dashboard.
func TestSQLiteMergeRecordSurvivesAReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "p.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	links := db.Links()
	if err := links.Link(ctx, "run-m", "a", "run-m", domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if err := links.BeginMerge(ctx, "run-m", "change/export-csv", "h1"); err != nil {
		t.Fatal(err)
	}
	recorded := application.MergeRecord{Outcome: domain.MergeForgeRefused, PullRequest: 12, Commit: "m1", ForgeStatus: 405}
	if ok, err := links.RecordMerge(ctx, "run-m", recorded); !ok || err != nil {
		t.Fatalf("RecordMerge = %v (%v), want true", ok, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	got, found, err := reopened.Links().MergeOf(ctx, "run-m")

	want := application.MergeRecord{Run: "run-m", Item: "a", Branch: "change/export-csv", Head: "h1",
		Outcome: domain.MergeForgeRefused, PullRequest: 12, Commit: "m1", ForgeStatus: 405}
	if err != nil || !found || got != want {
		t.Fatalf("MergeOf(run-m) after reopen = %+v, %v, %v, want %+v", got, found, err, want)
	}
}
