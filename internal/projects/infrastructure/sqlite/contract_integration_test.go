package sqlite_test

import (
	"path/filepath"
	"testing"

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
