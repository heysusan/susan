package domain

import "time"

type Event interface {
	OccurredAt() time.Time
	event()
}

type RunStarted struct {
	RunID    RunID
	Workflow string
	Project  string
	// WorkflowReadable tells whether a registered server can give the workflow of the run.
	WorkflowReadable bool
	At               time.Time
}

type StepChanged struct {
	RunID  RunID
	Step   string
	Status StepStatus
	At     time.Time
}

type RunFinished struct {
	RunID  RunID
	Status RunStatus
	At     time.Time
}

func (e RunStarted) OccurredAt() time.Time  { return e.At }
func (e StepChanged) OccurredAt() time.Time { return e.At }
func (e RunFinished) OccurredAt() time.Time { return e.At }
func (RunStarted) event()                   {}
func (StepChanged) event()                  {}
func (RunFinished) event()                  {}
