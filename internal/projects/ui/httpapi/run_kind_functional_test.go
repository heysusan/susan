package httpapi_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// Scenarios: Revision of a change; Workflow without the pack prefix (project-items « Kind of a run link »).
func TestStartedRunKind(t *testing.T) {
	for name, tc := range map[string]struct {
		workflow string
		kind     domain.RunKind
	}{
		"a revision of a change is linked as a drafting run":   {"openspec-tdd/flow-update", domain.DraftingRun},
		"a workflow without the pack prefix is linked as work": {"flow-update", domain.WorkRun},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStartRig(t, nil)
			id := r.seed(t, "p1", "export-csv")

			status, body, _ := r.do(t, "POST", "/items/"+string(id)+"/runs", map[string]any{"project": "p1", "workflow": tc.workflow})
			if status != 201 {
				t.Fatalf("POST /items/%s/runs: %d %s, want 201", id, status, body)
			}

			links, err := r.store.Links().LinksOf(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			want := []application.RunLink{{Run: "wr-1", Kind: tc.kind}}
			if !reflect.DeepEqual(links, want) {
				t.Errorf("LinksOf = %v, want %v", links, want)
			}
		})
	}
}
