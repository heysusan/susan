package domain

// MergeOutcome is the end of a merge run, recorded on its link. An empty outcome is a merge not yet followed up.
type MergeOutcome string

const (
	MergeMerged       MergeOutcome = "merged"
	MergeConflict     MergeOutcome = "conflict"
	MergeTestsFailed  MergeOutcome = "tests_failed"
	MergeBranchMoved  MergeOutcome = "branch_moved"
	MergeMainMoved    MergeOutcome = "main_moved"
	MergeForgeRefused MergeOutcome = "forge_refused"
	MergeRunFailed    MergeOutcome = "run_failed"
	MergeVerified     MergeOutcome = "verified"
)
