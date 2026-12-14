//go:build integration

package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Spec run-scheduling, « Cause of a cancellation »: the cause stored with the run survives a reopen of the file.
func TestSQLiteRunKeepsCancelCause(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operator.db")
	run := runWithPluginAt(t, 5)
	if _, err := run.Cancel(time.Date(2026, 11, 14, 9, 1, 0, 0, time.UTC), domain.CancelBudget); err != nil {
		t.Fatal(err)
	}
	before := open(t, path)
	if err := before.Runs().Save(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}

	found, ok, err := open(t, path).Runs().Find(context.Background(), "run-1")

	if err != nil || !ok || found.CancelCause() != domain.CancelBudget {
		t.Fatalf("attendu budget après réouverture, reçu %v %v", ok, err)
	}
}
