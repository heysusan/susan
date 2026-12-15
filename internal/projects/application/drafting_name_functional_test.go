package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

const flowPropose = "openspec-tdd/flow-propose"

// assertRefusedUntyped checks that err is an *domain.UntypedChangeNameError for change, and that the refusal read no
// item and started no run.
func assertRefusedUntyped(t *testing.T, r *startRig, err error, change string) {
	t.Helper()
	var untyped *domain.UntypedChangeNameError
	if !errors.As(err, &untyped) || untyped.Change != change {
		t.Fatalf("error %v, want *domain.UntypedChangeNameError for %q", err, change)
	}
	if n := r.runs.starts(); n != 0 {
		t.Errorf("starts %d", n)
	}
	if r.items.finds != 0 || r.items.alls != 0 {
		t.Errorf("item reads: %d Find, %d All", r.items.finds, r.items.alls)
	}
}

func TestDraftingNameUntypedStartsNothing(t *testing.T) {
	r := newStartRig(t)
	r.seed(t, "i1", "p1", "export-csv")

	_, err := r.svc.StartRun(context.Background(), "i1", application.StartSpec{
		Project: "p1", Workflow: flowPropose, Inputs: map[string]string{"change": "export-csv"},
	})

	assertRefusedUntyped(t, r, err, "export-csv")
}

func TestDraftingNameUntypedOrderStartsNothing(t *testing.T) {
	for name, change := range map[string]string{"untyped change": "export-csv", "empty change": ""} {
		t.Run(name, func(t *testing.T) {
			r := newStartRig(t)
			r.seed(t, "i1", "p1", change)
			order := runOrder("p1", change, "i1")
			order.Workflow = flowPropose

			_, err := r.svc.StartRunFor(context.Background(), order)

			assertRefusedUntyped(t, r, err, change)
		})
	}
}

func TestDraftingNameChecksOnlyFlowPropose(t *testing.T) {
	cases := []struct {
		name, workflow, change string
		refused                bool
	}{
		{"untyped drafting is refused", flowPropose, "export-csv", true},
		{"typed drafting starts", flowPropose, "feat-export-csv", false},
		{"apply of an untyped change starts", "openspec-tdd/flow-apply", "export-csv", false},
		{"update of an untyped change starts", "openspec-tdd/flow-update", "export-csv", false},
		{"flow-propose without the pack prefix starts", "flow-propose", "export-csv", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newStartRig(t)
			r.seed(t, "i1", "p1", c.change)

			_, err := r.svc.StartRun(context.Background(), "i1", application.StartSpec{
				Project: "p1", Workflow: c.workflow, Inputs: map[string]string{"change": c.change},
			})

			if c.refused {
				assertRefusedUntyped(t, r, err, c.change)
				return
			}
			if err != nil || r.runs.starts() != 1 {
				t.Fatalf("error %v, starts %d", err, r.runs.starts())
			}
		})
	}
}
