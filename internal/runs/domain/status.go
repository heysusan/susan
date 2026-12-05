package domain

type RunID string

type RunStatus string

const (
	RunPending   RunStatus = "pending"
	RunRunning   RunStatus = "running"
	RunCompleted RunStatus = "completed"
	RunFailed    RunStatus = "failed"
	RunCancelled RunStatus = "cancelled"
	// RunLost is a run whose source stopped answering for good: nobody knows how it ended.
	RunLost RunStatus = "lost"
	// RunUnknown is a run a trace saw end without saying how: finished, outcome unknown. A source that knows the
	// outcome replaces it, and it never replaces a known one.
	RunUnknown RunStatus = "unknown"
)

func (s RunStatus) known() bool {
	switch s {
	case RunPending, RunRunning, RunCompleted, RunFailed, RunCancelled, RunLost, RunUnknown:
		return true
	}
	return false
}

func (s RunStatus) IsTerminal() bool {
	return s == RunCompleted || s == RunFailed || s == RunCancelled || s == RunLost || s == RunUnknown
}

type StepStatus string

const (
	StepPending   StepStatus = "pending"
	StepRunning   StepStatus = "running"
	StepCompleted StepStatus = "completed"
	StepFailed    StepStatus = "failed"
	// StepUnknown is a step a trace saw end without saying how, replaced by a known outcome like RunUnknown.
	StepUnknown StepStatus = "unknown"
)

func (s StepStatus) known() bool {
	switch s {
	case StepPending, StepRunning, StepCompleted, StepFailed, StepUnknown:
		return true
	}
	return false
}

func (s StepStatus) IsTerminal() bool {
	return s == StepCompleted || s == StepFailed || s == StepUnknown
}
