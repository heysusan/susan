package domain

import (
	"maps"
	"time"
)

type Step struct {
	Name       string
	Status     StepStatus
	StartedAt  time.Time
	FinishedAt time.Time
	// Output is the end of the output of a failed step, when the source gives it (the operator); empty otherwise.
	Output string
}

// StackWarning is a feature of the stack of a run that its pod does not carry, as the operator names it.
type StackWarning struct{ Service, Feature, Reason, Detail string }

// Failure is why a run failed outside awf: before it started (the clone of its repository), or at the push of its branch.
type Failure struct{ Reason, Message string }

// Push is what the workspace of a run of the operator did with the branch of its clone: its status (pushed, unchanged,
// default_branch, detached, rejected, failed), the branch and the commit, and the end of the output of git.
type Push struct{ Status, Branch, Commit, Message string }

// Snapshot is the state of a run as a source reports it.
type Snapshot struct {
	ID       RunID
	Workflow string
	// Project is the project the run belongs to, empty when the source does not know it.
	Project string
	// FromOperator is true when the workflow operator reported the run: it has a project but no awf serve server.
	FromOperator bool
	// WorkflowKnown is true when the dashboard holds the definition of the workflow of a run of the operator. It is read again at
	// each synchronization: a file that appears or disappears changes it. Other runs do not use it.
	WorkflowKnown bool
	// ParentID is the run that called this one as a sub-workflow, empty when no source knows it.
	ParentID RunID
	// ExactTimes is true when the times of the steps come from a trace, not deduced from the states of the steps.
	ExactTimes bool
	Status     RunStatus
	StartedAt  time.Time
	FinishedAt time.Time
	Steps      []Step
	// Warnings are what the pod of a run of the operator does not carry of its stack. The operator sends them while the run
	// keeps its stack, so until its end.
	Warnings []StackWarning
	Failure  *Failure
	// ExitCode, Usage and LostMessages are the report of the operator: how awf run ended, what the run spent, and how
	// many messages each emitter declared lost. Nil when the source does not give them.
	ExitCode     *int
	Usage        *Usage
	LostMessages map[string]int
	// RequestedAt is when the run was asked for, zero when the source does not say (only the operator does). StartedAt is
	// then when its agent connected, or RequestedAt when it never did.
	RequestedAt time.Time
	// Resumes is the suspended run this one takes up, nil when it takes up none or the source does not say.
	Resumes *Resume
	// Push is what the workspace did with the branch of the clone, nil when the source does not say.
	Push *Push
	// UsageByModel is the tokens of the run per model, empty when the run made no call or the source does not say.
	UsageByModel []ModelUsage
	// Reserved is the CPU and memory the pod of the run requests, nil when the source does not say (Docker, older runs).
	Reserved *Reservation
	// CancelCause is why a cancelled run was cancelled, "requested" or "budget"; empty when the source does not say.
	CancelCause string
}

// ModelUsage is the tokens a run spent with one model.
type ModelUsage struct {
	Model string
	Usage Usage
}

// Reservation is the CPU in millicores and the memory in bytes the pod of a run requests.
type Reservation struct{ CPUMilli, MemoryBytes int64 }

// Resume names the suspended run that a run takes up, and the step it resumes from.
type Resume struct {
	Run  RunID
	From string
}

// Usage is the tokens a run spent. Input, Output and Cache hold only when BreakdownKnown: a source that gives the total
// alone leaves them zero, never estimated.
type Usage struct {
	Total, Input, Output, Cache int
	BreakdownKnown              bool
}

// Run is the aggregate root: one execution of a workflow and its ordered steps.
type Run struct {
	id         RunID
	workflow   string
	project    string
	fromOp     bool
	known      bool // see Snapshot.WorkflowKnown
	status     RunStatus
	startedAt  time.Time
	finishedAt time.Time
	steps      []Step
	events     []Event
	warnings   []StackWarning
	failure    *Failure
	exitCode   *int
	usage      *Usage
	lost       map[string]int
	requested  time.Time
	resumes    *Resume
	push       *Push
	cause      string
	byModel    []ModelUsage
	reserved   *Reservation
}

func Open(s Snapshot) (*Run, error) {
	if s.ID == "" {
		return nil, &InvalidRunIDError{}
	}
	if !s.Status.known() {
		return nil, &UnknownStatusError{Value: string(s.Status)}
	}
	r := &Run{id: s.ID, workflow: s.Workflow, project: s.Project, fromOp: s.FromOperator, known: s.WorkflowKnown, status: RunPending, startedAt: s.StartedAt}
	r.events = append(r.events, RunStarted{RunID: r.id, Workflow: r.workflow, Project: r.project, WorkflowReadable: r.WorkflowReadable(), At: r.startedAt})
	if err := r.Sync(s); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Run) ID() RunID        { return r.id }
func (r *Run) Workflow() string { return r.workflow }
func (r *Run) Project() string  { return r.project }

// WorkflowReadable tells whether the dashboard can give the workflow. A run read from the states folder has no project, so
// nothing can give it. A run of an awf serve server is read from that server. A run of the operator has no server: its workflow
// is readable only when the dashboard holds the file of it (Snapshot.WorkflowKnown).
func (r *Run) WorkflowReadable() bool { return r.project != "" && (!r.fromOp || r.known) }
func (r *Run) FromOperator() bool     { return r.fromOp }
func (r *Run) Status() RunStatus      { return r.status }
func (r *Run) StartedAt() time.Time   { return r.startedAt }
func (r *Run) FinishedAt() time.Time  { return r.finishedAt }
func (r *Run) Steps() []Step          { return append([]Step(nil), r.steps...) }

// Warnings are the last warnings of its stack a source gave: they stay once the operator drops the stack of the run.
func (r *Run) Warnings() []StackWarning { return append([]StackWarning(nil), r.warnings...) }
func (r *Run) Failure() *Failure        { return r.failure }

// Push is what the workspace did with the branch of the clone, nil when no source says it.
func (r *Run) Push() *Push { return r.push }

// CancelCause is why the run was cancelled, "requested" or "budget"; empty when no source said.
func (r *Run) CancelCause() string { return r.cause }
func (r *Run) ExitCode() *int      { return r.exitCode }
func (r *Run) Usage() *Usage       { return r.usage }

// UsageByModel returns a copy of the tokens of the run per model.
func (r *Run) UsageByModel() []ModelUsage { return append([]ModelUsage(nil), r.byModel...) }

// Reserved returns a copy of the reservation of the run, nil without one.
func (r *Run) Reserved() *Reservation {
	if r.reserved == nil {
		return nil
	}
	v := *r.reserved
	return &v
}

// RequestedAt is when the run was asked for, zero when no source says it.
func (r *Run) RequestedAt() time.Time { return r.requested }

// Resumes is the suspended run this one takes up, nil when it takes up none or no source says it.
func (r *Run) Resumes() *Resume {
	if r.resumes == nil {
		return nil
	}
	v := *r.resumes
	return &v
}

func (r *Run) LostMessages() map[string]int {
	return maps.Clone(r.lost)
}

func (r *Run) Duration(now time.Time) time.Duration {
	if r.status.IsTerminal() && !r.finishedAt.IsZero() {
		return r.finishedAt.Sub(r.startedAt)
	}
	return now.Sub(r.startedAt)
}

func (r *Run) FailedStep() (Step, bool) {
	for _, s := range r.steps {
		if s.Status == StepFailed {
			return s, true
		}
	}
	return Step{}, false
}

func (r *Run) PullEvents() []Event {
	events := r.events
	r.events = nil
	return events
}

// Finish moves the run to a terminal status. The same status again changes nothing.
func (r *Run) Finish(status RunStatus, at time.Time) error {
	if status == r.status || (status == RunUnknown && r.status.IsTerminal()) { // an unknown outcome never overrules a known one
		return nil
	}
	if !status.IsTerminal() || (r.status.IsTerminal() && r.status != RunUnknown) {
		return &InvalidTransitionError{RunID: r.id, From: r.status, To: status}
	}
	r.status, r.finishedAt = status, at
	r.events = append(r.events, RunFinished{RunID: r.id, Status: status, At: at})
	return nil
}

// ChangeStep records a step, creating it in execution order. A failed step does not end the run:
// the workflow can route a failure to another step, only the source says when the run ends.
func (r *Run) ChangeStep(step Step) error {
	if !step.Status.known() {
		return &UnknownStatusError{Value: string(step.Status)}
	}
	i := r.stepIndex(step.Name)
	if i < 0 {
		r.steps = append(r.steps, step)
	} else {
		current := r.steps[i]
		if step.Status == StepUnknown && current.Status.IsTerminal() { // an unknown outcome never overrules a known one
			return nil
		}
		if current.Status != step.Status && current.Status.IsTerminal() && current.Status != StepUnknown {
			return &InvalidStepTransitionError{RunID: r.id, Step: step.Name, From: current.Status, To: step.Status}
		}
		if current.Status == step.Status {
			r.steps[i].StartedAt, r.steps[i].FinishedAt = step.StartedAt, step.FinishedAt
			if step.Output != "" {
				r.steps[i].Output = step.Output
			}
			return nil
		}
		r.steps[i] = step
	}
	at := step.StartedAt
	if step.Status.IsTerminal() {
		at = step.FinishedAt
	}
	r.events = append(r.events, StepChanged{RunID: r.id, Step: step.Name, Status: step.Status, At: at})
	return nil
}

// Sync aligns the run with a newer snapshot and records one event per difference.
func (r *Run) Sync(s Snapshot) error {
	if s.ID != r.id {
		return &SnapshotMismatchError{Expected: r.id, Actual: s.ID}
	}
	if !s.Status.known() {
		return &UnknownStatusError{Value: string(s.Status)}
	}
	// The first source that knows the project names it; a later source does not rename it.
	if r.project == "" {
		r.project = s.Project
	}
	r.fromOp = r.fromOp || s.FromOperator
	if len(s.Warnings) > 0 {
		r.warnings = append([]StackWarning(nil), s.Warnings...)
	}
	if s.Failure != nil {
		f := *s.Failure
		r.failure = &f
	}
	if s.ExitCode != nil {
		c := *s.ExitCode
		r.exitCode = &c
	}
	if s.Usage != nil {
		u := *s.Usage
		r.usage = &u
	}
	if len(s.LostMessages) > 0 {
		r.lost = maps.Clone(s.LostMessages)
	}
	if !s.RequestedAt.IsZero() {
		r.requested = s.RequestedAt
	}
	if s.Resumes != nil {
		v := *s.Resumes
		r.resumes = &v
	}
	if s.Push != nil {
		v := *s.Push
		r.push = &v
	}
	if s.CancelCause != "" {
		r.cause = s.CancelCause
	}
	if len(s.UsageByModel) > 0 {
		r.byModel = append([]ModelUsage(nil), s.UsageByModel...)
	}
	if s.Reserved != nil {
		v := *s.Reserved
		r.reserved = &v
	}
	if s.FromOperator {
		r.known = s.WorkflowKnown // only the operator source says it, and it says it again at each synchronization
	}
	for _, step := range s.Steps {
		if err := r.ChangeStep(step); err != nil {
			return err
		}
	}
	switch {
	case s.Status.IsTerminal():
		if err := r.Finish(s.Status, s.FinishedAt); err != nil {
			return err
		}
	case s.Status == RunRunning && r.status == RunPending:
		r.status = RunRunning
	case s.Status != r.status:
		return &InvalidTransitionError{RunID: r.id, From: r.status, To: s.Status}
	}
	return nil
}

func (r *Run) stepIndex(name string) int {
	for i, s := range r.steps {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// Clone returns an independent copy without the pending events.
func (r *Run) Clone() *Run {
	c := *r
	c.steps = append([]Step(nil), r.steps...)
	c.events = nil
	return &c
}
