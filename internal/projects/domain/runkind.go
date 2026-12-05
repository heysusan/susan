package domain

// RunKind says whether a run linked to an item drafts its change or works on it.
type RunKind string

const (
	DraftingRun RunKind = "drafting"
	WorkRun     RunKind = "work"
)

// draftingWorkflows lists the workflows of the openspec-tdd pack that draft or settle a change.
var draftingWorkflows = map[string]bool{
	"openspec-tdd/flow-propose": true,
	"openspec-tdd/flow-update":  true,
	"openspec-tdd/flow-review":  true,
	"openspec-tdd/flow-accept":  true,
	"openspec-tdd/flow-archive": true,
	"openspec-tdd/flow-sync":    true,
}

// KindOfWorkflow classifies a workflow name: a drafting workflow of the pack gives DraftingRun, any other name WorkRun.
func KindOfWorkflow(workflow string) RunKind {
	if draftingWorkflows[workflow] {
		return DraftingRun
	}
	return WorkRun
}
