package domain

// Messages are stable; the context lives in typed fields.

type InvalidRunIDError struct{}

func (*InvalidRunIDError) Error() string { return "A run needs a non-empty identifier." }

type UnknownStatusError struct{ Value string }

func (*UnknownStatusError) Error() string { return "The status is not one of the known statuses." }

type InvalidTransitionError struct {
	RunID RunID
	From  RunStatus
	To    RunStatus
}

func (*InvalidTransitionError) Error() string { return "The run cannot move to this status." }

type InvalidStepTransitionError struct {
	RunID RunID
	Step  string
	From  StepStatus
	To    StepStatus
}

func (*InvalidStepTransitionError) Error() string { return "The step cannot move to this status." }

type SnapshotMismatchError struct{ Expected, Actual RunID }

func (*SnapshotMismatchError) Error() string { return "The snapshot describes another run." }
