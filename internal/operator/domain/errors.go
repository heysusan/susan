package domain

// Messages are stable; the context lives in typed fields (never a value that could be sensitive).

type InvalidRequestError struct{ Field string }

func (*InvalidRequestError) Error() string {
	return "A run request needs a run id, a project and a workflow."
}

type InvalidTransitionError struct {
	RunID  RunID
	From   State
	Action string
}

func (*InvalidTransitionError) Error() string {
	return "The run cannot take this action in its current state."
}

// InvalidRepositoryError means a repository name is not one of the accepted forms.
type InvalidRepositoryError struct{ Repository string }

func (*InvalidRepositoryError) Error() string {
	return "The repository is not one of the accepted forms: owner/name, github.com:owner/name or gitlab.com:owner/name."
}

// InvalidSnapshotError reports a stored run that contradicts the model. Field names the first field that does.
type InvalidSnapshotError struct{ Field string }

func (*InvalidSnapshotError) Error() string {
	return "The stored run contradicts its state, so the operator does not restore it."
}

// InvalidCapError means a monthly cap is set to zero. Kind names the cap.
type InvalidCapError struct{ Kind CapKind }

func (*InvalidCapError) Error() string {
	return "A monthly cap must be greater than zero, or unset."
}

// InvalidBudgetError reports a stored budget that contradicts the model. Field names the first field that does.
type InvalidBudgetError struct{ Field string }

func (*InvalidBudgetError) Error() string {
	return "The stored budget contradicts the model, so the operator does not restore it."
}
