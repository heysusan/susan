package domain

import "time"

// StepState is the state of one execution of a step, as the agent reads it in the state file of AWF.
type StepState string

const (
	StepRunning   StepState = "running"
	StepCompleted StepState = "completed"
	StepFailed    StepState = "failed"
)

// MaxSteps bounds the history of a run: its record lives in the status of a cluster resource, whose size etcd limits.
const MaxSteps = 500

// MaxStepOutputs bounds the outputs of failed steps a run keeps, for the same reason: the latest ones, 4 KiB each at most.
const MaxStepOutputs = 5

// StepSpan is one execution of a step. StartedAt is zero when the agent gave no start, FinishedAt while the step runs. The
// step of a sub-workflow is named "<sub-workflow>/<step>", as the agent names it.
type StepSpan struct {
	Name       string
	Status     StepState
	StartedAt  time.Time
	FinishedAt time.Time
	// Output is the end of the output of a failed step, bounded and masked by the agent; empty for another step, and for an
	// older failed step once MaxStepOutputs newer ones carry theirs.
	Output string
}

// StepOutcome tells what RecordStep did with a step change.
type StepOutcome int

const (
	StepUnchanged StepOutcome = iota // already recorded, or the run is over
	StepRecorded                     // the history changed
	StepDropped                      // the first change past MaxSteps: it is not kept, nor are the next ones
)

// Steps is the history of the steps of the run, in the order they were recorded.
func (r *Run) Steps() []StepSpan { return append([]StepSpan(nil), r.steps...) }

// RecordStep adds a step change to the history. A running step opens an entry unless the last one of that name is still open.
// A finished step closes the last open entry of that name and takes the start given with it: the start of a running step is
// estimated by the agent, the one of a finished step is read in the state file. Without an open entry, a finished step is a
// new entry, unless the last one of that name already ended at the same time. A running step after the end of an entry of the
// same name is a new execution (a loop, a retry).
func (r *Run) RecordStep(name string, status StepState, started, finished time.Time) StepOutcome {
	if !r.state.IsActive() || name == "" {
		return StepUnchanged
	}
	last := -1
	for i := len(r.steps) - 1; i >= 0; i-- {
		if r.steps[i].Name == name {
			last = i
			break
		}
	}
	open := last >= 0 && r.steps[last].FinishedAt.IsZero()
	if status == StepRunning {
		if open || (last >= 0 && r.steps[last].StartedAt.Equal(started)) {
			return StepUnchanged
		}
		return r.appendStep(StepSpan{Name: name, Status: status, StartedAt: started})
	}
	if open {
		s := &r.steps[last]
		s.Status, s.FinishedAt = status, finished
		if !started.IsZero() {
			s.StartedAt = started
		}
		return StepRecorded
	}
	if last >= 0 && r.steps[last].FinishedAt.Equal(finished) {
		return StepUnchanged
	}
	return r.appendStep(StepSpan{Name: name, Status: status, StartedAt: started, FinishedAt: finished})
}

func (r *Run) appendStep(s StepSpan) StepOutcome {
	if len(r.steps) >= MaxSteps {
		r.stepsDropped++
		if r.stepsDropped == 1 {
			return StepDropped
		}
		return StepUnchanged
	}
	r.steps = append(r.steps, s)
	return StepRecorded
}

// RecordOutput gives the last execution of a failed step the end of its output. Past MaxStepOutputs, the oldest output is
// cleared. An output for a step that is not failed, or a run that is over, changes nothing.
func (r *Run) RecordOutput(name, output string) {
	if !r.state.IsActive() || output == "" {
		return
	}
	for i := len(r.steps) - 1; i >= 0; i-- {
		if r.steps[i].Name != name {
			continue
		}
		if r.steps[i].Status != StepFailed {
			return
		}
		r.steps[i].Output = output
		break
	}
	kept := 0
	for i := len(r.steps) - 1; i >= 0; i-- {
		if r.steps[i].Output == "" {
			continue
		}
		if kept++; kept > MaxStepOutputs {
			r.steps[i].Output = ""
		}
	}
}
