package httpapi_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// runStarter starts every run under the identifier r1.
type runStarter struct{}

func (runStarter) Start(context.Context, application.StartSpec) (application.OperatorRun, error) {
	return application.OperatorRun{ID: "r1"}, nil
}
func (runStarter) Cancel(context.Context, domain.RunID) error { return nil }

// runsReadsRig creates item-1, which newRig already links to run-1 and run-2, then item-2 and item-3,
// which have no run yet.
func runsReadsRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.svc.Runs, r.svc.Links = runStarter{}, r.store.Links()
	for range 3 {
		if status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1"}); status != 201 {
			t.Fatalf("creation: %d %s, want 201", status, body)
		}
	}
	return r
}

func assertRuns(t *testing.T, read string, item map[string]any, want []any, body []byte) {
	t.Helper()
	got, ok := item["runs"]
	if !ok {
		t.Errorf("%s has no runs key: %s", read, body)
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s returns the runs %v, want %v: %s", read, got, want, body)
	}
}

// Scenarios: Run started for an item; Item without a run (project-items « Runs of an item »).
func TestItemRunsInReads(t *testing.T) {
	t.Run("a run started for an item is returned by every read", func(t *testing.T) {
		r := runsReadsRig(t)

		status, body, _ := r.do(t, "POST", "/items/item-2/runs", map[string]any{"project": "susan", "workflow": "factory/ask"})
		if status != 201 {
			t.Fatalf("start: %d %s, want 201", status, body)
		}

		status, body, _ = r.do(t, "GET", "/items/item-2", nil)
		if status != 200 {
			t.Fatalf("detail: %d %s, want 200", status, body)
		}
		assertRuns(t, "detail", objectOf(t, body), []any{"r1"}, body)

		status, body, _ = r.do(t, "GET", "/items", nil)
		if status != 200 {
			t.Fatalf("list: %d %s, want 200", status, body)
		}
		assertRuns(t, "list", listedItem(t, body, "item-2"), []any{"r1"}, body)
	})

	t.Run("an item without a run returns an empty list of runs", func(t *testing.T) {
		r := runsReadsRig(t)

		status, body, _ := r.do(t, "GET", "/items/item-3", nil)
		if status != 200 {
			t.Fatalf("detail: %d %s, want 200", status, body)
		}
		assertRuns(t, "detail", objectOf(t, body), []any{}, body)

		status, body, _ = r.do(t, "GET", "/items", nil)
		if status != 200 {
			t.Fatalf("list: %d %s, want 200", status, body)
		}
		assertRuns(t, "list", listedItem(t, body, "item-3"), []any{}, body)
	})
}
