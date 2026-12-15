package domain

// RunKind says whether a run linked to an item drafts its change or works on it.
type RunKind string

const (
	DraftingRun RunKind = "drafting"
	WorkRun     RunKind = "work"
	MergeRun    RunKind = "merge"
)

// draftingWorkflows lists the workflows of the openspec-tdd pack that draft or settle a change.
var draftingWorkflows = map[string]bool{
	"openspec-tdd/flow-propose": true,
	"openspec-tdd/flow-update":  true,
	"openspec-tdd/flow-review":  true,
	"openspec-tdd/flow-accept":  true,
	"openspec-tdd/flow-archive": true,
	"openspec-tdd/flow-sync":    true,
	"openspec-tdd/flow-resolve": true,
}

// mergeWorkflow is the workflow that merges a change and deploys it, matched on its exact name.
const mergeWorkflow = "merge-change"

// KindOfWorkflow classifies a workflow name: a drafting workflow of the pack gives DraftingRun, merge-change gives
// MergeRun, any other name WorkRun.
func KindOfWorkflow(workflow string) RunKind {
	if workflow == mergeWorkflow {
		return MergeRun
	}
	if draftingWorkflows[workflow] {
		return DraftingRun
	}
	return WorkRun
}
