package domain_test

import (
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// Spec project-items, requirement "Kind of a run link": the drafting workflows of the pack give a drafting link,
// any other name gives a work link.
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
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := domain.KindOfWorkflow(c.workflow); got != c.want {
				t.Errorf("KindOfWorkflow(%q) = %q, want %q", c.workflow, got, c.want)
			}
		})
	}
}
