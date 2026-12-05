package sqlite_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// A queued run finds its stack after a restart of the operator: the record lives in the database, until the run is over.
func TestTheStackOfARunIsKeptAcrossARestartUntilItIsDeleted(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "operator.db")
	record := application.StackRecord{
		Repository:  domain.Repository{URL: "https://forge.example/o/susan.git", Ref: "abc123"},
		Environment: domain.Environment{Warnings: []domain.Warning{{Severity: domain.WarningSeverity, Service: "idle"}}},
		Image:       "localhost:5000/nexus/nexus-runner-flow:1",
	}
	if err := open(t, path).Stacks().Put(ctx, "susan", "run-1", record); err != nil {
		t.Fatal(err)
	}

	stacks := open(t, path).Stacks()
	got, err := stacks.Get(ctx, "susan", "run-1")
	if err != nil || got.Repository != record.Repository || got.Image != record.Image || len(got.Environment.Warnings) != 1 {
		t.Fatalf("Get after a restart = %+v, %v", got, err)
	}
	if err := stacks.Delete(ctx, "susan", "run-1"); err != nil {
		t.Fatal(err)
	}
	var none *application.StackNotFoundError
	if _, err := stacks.Get(ctx, "susan", "run-1"); !errors.As(err, &none) || none.Run != "run-1" {
		t.Fatalf("Get after Delete = %v", err)
	}
}
