package domain_test

import (
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// Spec project-items, requirement "Kind of a run link": the drafting workflows of the pack give a drafting link,
// any other name gives a work link. Spec project-items, requirement "Merge run kind": the workflow merge-change gives a
// merge link, matched on the exact name.
func TestKindOfWorkflow(t *testing.T) {
	cases := []struct {
		name     string
		workflow string
		want     domain.RunKind
	}{
		{"drafting workflow flow-propose of the pack", "openspec-tdd/flow-propose", domain.DraftingRun},
		{"drafting workflow flow-update of the pack", "openspec-tdd/flow-update", domain.DraftingRun},
		{"drafting workflow flow-review of the pack", "openspec-tdd/flow-review", domain.DraftingRun},
		{"drafting workflow flow-accept of the pack", "openspec-tdd/flow-accept", domain.DraftingRun},
		{"drafting workflow flow-archive of the pack", "openspec-tdd/flow-archive", domain.DraftingRun},
		{"drafting workflow flow-sync of the pack", "openspec-tdd/flow-sync", domain.DraftingRun},
		{"applying workflow of the pack", "openspec-tdd/flow-apply", domain.WorkRun},
		{"workflow without the pack prefix", "flow-update", domain.WorkRun},
		{"name that only starts with a drafting workflow", "openspec-tdd/flow-propose-x", domain.WorkRun},
		{"drafting name under another pack", "other/flow-accept", domain.WorkRun},
		{"empty workflow", "", domain.WorkRun},
		{"merge workflow merge-change", "merge-change", domain.MergeRun},
		{"workflow of another pack: factory/merge-change", "factory/merge-change", domain.WorkRun},
		{"workflow of another pack: merge-change-x", "merge-change-x", domain.WorkRun},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := domain.KindOfWorkflow(c.workflow); got != c.want {
				t.Errorf("KindOfWorkflow(%q) = %q, want %q", c.workflow, got, c.want)
			}
		})
	}
}

// Spec project-items, requirement "Kind of a flow-resolve run link", scenario "Findings resolved before the
// acceptance": a run of the pack's flow-resolve gives a drafting link, so it does not start the item.
func TestKindOfWorkflowFlowResolve(t *testing.T) {
	cases := []struct {
		name     string
		workflow string
		want     domain.RunKind
	}{
		{"flow-resolve of the pack is a drafting workflow", "openspec-tdd/flow-resolve", domain.DraftingRun},
		{"flow-resolve without the pack prefix is a work workflow", "flow-resolve", domain.WorkRun},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := domain.KindOfWorkflow(c.workflow); got != c.want {
				t.Errorf("KindOfWorkflow(%q) = %q, want %q", c.workflow, got, c.want)
			}
		})
	}
}
