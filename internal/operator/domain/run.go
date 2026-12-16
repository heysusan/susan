// Package domain holds the operator's model of a workflow run: its states, its transitions and how runs are admitted.
package domain

import "time"

type (
	RunID     string
	ProjectID string
	State     string
)

const (
	Queued    State = "queued"
	Starting  State = "starting"
	Running   State = "running"
	Completed State = "completed"
	Failed    State = "failed"
	Cancelled State = "cancelled"
	Lost      State = "lost"
)

// States lists every state of a run, in the order of its life cycle.
func States() []State {
	return []State{Queued, Starting, Running, Completed, Failed, Cancelled, Lost}
}

// IsTerminal tells whether the run is over: no transition leaves a terminal state.
func (s State) IsTerminal() bool {
	return s == Completed || s == Failed || s == Cancelled || s == Lost
}

// IsActive tells whether the run holds a slot: its workload exists or is being created.
func (s State) IsActive() bool { return s == Starting || s == Running }

// Outcome is how awf run ended, as the agent reports it. ExitCode is -1 when a signal killed the process.
type Outcome struct {
	ExitCode  int
	Signal    string
	Cancelled bool
	// Cause says why a run failed before awf ran (the clone of its repository); nil when awf ran.
	Cause *Cause
	// Push is what the workspace did with the branch of the clone, before the agent reported; nil for a run without a
	// repository, or an agent that predates it.
	Push *Push
}

// PushStatus says what the workspace did with the current branch of the clone at the end of the run.
type PushStatus string

const (
	PushPushed        PushStatus = "pushed"
	PushUnchanged     PushStatus = "unchanged"
	PushDefaultBranch PushStatus = "default_branch"
	PushDetached      PushStatus = "detached"
	PushRejected      PushStatus = "rejected"
	PushFailed        PushStatus = "failed"
)

// Push is the report of the push: the branch and the commit, and the end of the output of git, without the forge token.
type Push struct {
	Status         PushStatus
	Branch, Commit string
	Message        string
}

// ReasonBranchPushRejected is the Cause of a run whose branch the forge refused: the push was not a fast-forward.
const ReasonBranchPushRejected = "BranchPushRejected"

// ReasonBranchPushFailed is the Cause of a run whose branch could not be pushed for another reason.
const ReasonBranchPushFailed = "BranchPushFailed"

// pushCause is the Cause of a push that did not reach the forge, nil for one that did or had nothing to send. The message
// is for the person who reads the run: it names the branch and says what to do; the output of git stays in Push.Message.
func pushCause(p *Push) *Cause {
	switch {
	case p == nil:
		return nil
	case p.Status == PushRejected:
		return &Cause{Reason: ReasonBranchPushRejected, Message: "La forge a refusé le push de la branche " + p.Branch +
			" : elle porte des commits que le run n'avait pas (un autre run ou une personne a poussé entre-temps), et un run ne pousse jamais en force. " +
			"Les commits du run ne sont pas sur la forge. Relancez le run : il repartira de l'état actuel de " + p.Branch + "."}
	case p.Status == PushFailed:
		return &Cause{Reason: ReasonBranchPushFailed, Message: "Le push de la branche " + p.Branch +
			" n'a pas abouti, et les commits du run ne sont pas sur la forge. Le détail du push donne la sortie de git ; " +
			"vérifiez que la forge répond et que le compte du projet peut y pousser, puis relancez le run."}
	}
	return nil
}

// Cause is why a run failed outside awf: a code and a message for the person who reads the run. The message names what
// failed (a repository, a commit), never a secret.
type Cause struct {
	Reason  string
	Message string
}

// ReasonWorkspaceClone is the Cause of a run whose repository could not be cloned.
const ReasonWorkspaceClone = "WorkspaceCloneFailed"

// ReasonWorkloadStart is the Cause of a run whose workload (Job, container) the engine could not start.
const ReasonWorkloadStart = "WorkloadStartFailed"

// workloadStartMessage is shown on the screen of the run. The detail of the failure goes to the log of the operator.
const workloadStartMessage = "Le run n'a pas pu démarrer : le moteur de l'opérateur (cluster ou moteur Docker) n'a pas lancé sa charge. " +
	"Vérifiez qu'il répond, puis relancez le run. Le journal de l'opérateur donne le détail."

// CancelEffect tells the caller what a cancellation requires beyond the state change.
type CancelEffect int

const (
	CancelledNow             CancelEffect = iota // nothing was running: the run is cancelled
	CancelledNowStopWorkload                     // the workload exists but its agent never reported: stop it, the run is cancelled
	AskAgentToStop                               // the agent must stop awf and confirm; the run stays running until then
)

// CancelCause says why a cancellation was requested.
type CancelCause string

const (
	CancelRequested CancelCause = "requested" // a client of the operator asked for it
	CancelBudget    CancelCause = "budget"    // the operator stopped a run of a project over its cap
)

// Resume says that a run takes up a suspended one: awf resumes the execution stored for Predecessor, from the step From,
// instead of starting the workflow. The predecessor stays what it was, a failed run that stopped on a request.
type Resume struct {
	Predecessor RunID
	From        string
}

// Run is the aggregate of one workflow run. It keeps the names of the inputs, never their values.
type Run struct {
	id              RunID
	project         ProjectID
	workflow        string
	inputNames      []string
	state           State
	exitCode        *int
	signal          string
	cause           *Cause
	cancelRequested bool
	cancelCause     CancelCause
	requestedAt     time.Time
	startedAt       time.Time
	finishedAt      time.Time
	lastBeat        time.Time
	currentStep     string
	stepAt          time.Time          // time of the event that set currentStep
	pluginAbsent    bool               // the agent saw no sign of the dashboard plugin: the run goes on with the agent's events only
	lastSeq         uint64             // last number of the agent, the emitter of a pod before the collector relayed
	seqs            map[Emitter]uint64 // last number of the other emitters
	lost            []Loss             // ranges an emitter declared lost, oldest first, at most MaxLosses
	lostCount       map[Emitter]uint64 // messages lost per emitter, exact
	resume          *Resume            // set for a run that resumes a suspended one
	steps           []StepSpan         // history of the steps, at most MaxSteps
	stepsDropped    int                // step changes past MaxSteps since the run was loaded
	push            *Push              // what the workspace did with the branch of the clone
	reserved        *Reservation       // what the workload reserves on the cluster, nil when not recorded
	held            *Outcome           // outcome kept while the run waits for the report of its push container
}

// Request creates a run in the queued state.
func Request(id RunID, project ProjectID, workflow string, inputNames []string, now time.Time) (*Run, error) {
	switch {
	case id == "":
		return nil, &InvalidRequestError{Field: "id"}
	case project == "":
		return nil, &InvalidRequestError{Field: "project"}
	case workflow == "":
		return nil, &InvalidRequestError{Field: "workflow"}
	}
	return &Run{id: id, project: project, workflow: workflow, inputNames: append([]string(nil), inputNames...), state: Queued, requestedAt: now}, nil
}

// RequestResume creates a queued run that resumes the execution of a suspended run. It is a new run, with its own life cycle
// and its own event numbering; Resume links it to its predecessor.
func RequestResume(id RunID, project ProjectID, workflow string, inputNames []string, resume Resume, now time.Time) (*Run, error) {
	switch {
	case resume.Predecessor == "":
		return nil, &InvalidRequestError{Field: "predecessor"}
	case resume.From == "":
		return nil, &InvalidRequestError{Field: "from"}
	}
	run, err := Request(id, project, workflow, inputNames, now)
	if err != nil {
		return nil, err
	}
	run.resume = &resume
	return run, nil
}

// Resume tells which suspended run this one takes up, and from which step.
func (r *Run) Resume() (Resume, bool) {
	if r.resume == nil {
		return Resume{}, false
	}
	return *r.resume, true
}

func (r *Run) ID() RunID            { return r.id }
func (r *Run) Project() ProjectID   { return r.project }
func (r *Run) Workflow() string     { return r.workflow }
func (r *Run) InputNames() []string { return append([]string(nil), r.inputNames...) }
func (r *Run) State() State         { return r.state }
func (r *Run) ExitCode() *int       { return r.exitCode }
func (r *Run) Signal() string       { return r.signal }

// Cause is why the run failed outside awf, or nil.
func (r *Run) Cause() *Cause { return copyCause(r.cause) }

// Push is what the workspace did with the branch of the clone at the end of the run, or nil.
func (r *Run) Push() *Push           { return copyPush(r.push) }
func (r *Run) CancelRequested() bool { return r.cancelRequested }

// CancelCause returns the cause of the cancellation, empty for a run never cancelled.
func (r *Run) CancelCause() CancelCause { return r.cancelCause }

func (r *Run) RequestedAt() time.Time { return r.requestedAt }
func (r *Run) StartedAt() time.Time   { return r.startedAt }
func (r *Run) FinishedAt() time.Time  { return r.finishedAt }
func (r *Run) LastBeat() time.Time    { return r.lastBeat }
func (r *Run) CurrentStep() string    { return r.currentStep }
func (r *Run) LastSeq() uint64        { return r.lastSeq }
func (r *Run) PluginAbsent() bool     { return r.pluginAbsent }

// MarkPluginAbsent records that the plugin did not start in the pod. It returns false when it was already recorded or the
// run is over.
func (r *Run) MarkPluginAbsent() bool {
	if !r.state.IsActive() || r.pluginAbsent {
		return false
	}
	r.pluginAbsent = true
	return true
}

func (r *Run) refuse(action string) error {
	return &InvalidTransitionError{RunID: r.id, From: r.state, Action: action}
}

// Admit moves a queued run to starting: the scheduler gave it a slot. The silence clock starts now.
func (r *Run) Admit(now time.Time) error {
	if r.state != Queued {
		return r.refuse("admit")
	}
	r.state, r.lastBeat = Starting, now
	return nil
}

// Hello records that the agent opened its connection: the run is running.
func (r *Run) Hello(now time.Time) error {
	if r.state != Starting {
		return r.refuse("hello")
	}
	r.state, r.startedAt, r.lastBeat = Running, now, now
	return nil
}

// Beat records a sign of life from the agent.
func (r *Run) Beat(now time.Time) error {
	if !r.state.IsActive() {
		return r.refuse("beat")
	}
	r.lastBeat = now
	return nil
}

// StepSeen applies an agent event once: a sequence number already seen (a resend after a reconnection) is ignored.
func (r *Run) StepSeen(seq uint64, step string) (bool, error) {
	return r.StepSeenAt(seq, step, time.Time{})
}

// StepSeenAt is StepSeen for an event that carries the time of its step. The current step follows Observe, so that an
// agent event older than what the plugin already showed does not bring the step back. Without a time the step is set as is.
func (r *Run) StepSeenAt(seq uint64, step string, at time.Time) (bool, error) {
	if !r.state.IsActive() {
		return false, r.refuse("step")
	}
	if seq <= r.lastSeq {
		return false, nil
	}
	r.lastSeq = seq
	if at.IsZero() {
		r.currentStep = step
	} else {
		r.Observe(step, at)
	}
	return true, nil
}

// AckSeq takes the sequence number of an agent event whose step another channel already reported, so that the agent gets its
// acknowledgement without the event changing the current step.
func (r *Run) AckSeq(seq uint64) bool {
	if !r.state.IsActive() || seq <= r.lastSeq {
		return false
	}
	r.lastSeq = seq
	return true
}

// Observe applies a step event from the plugin: the current step becomes this one when the event is newer than the one that
// set it. An event already applied (same time) or older, as a resend or a late arrival, changes nothing and returns false.
func (r *Run) Observe(step string, at time.Time) bool {
	if !r.state.IsActive() || at.IsZero() || !at.After(r.stepAt) {
		return false
	}
	r.currentStep, r.stepAt = step, at
	return true
}

// Finish records the end of awf run. A cancelled outcome only counts when a cancellation was requested.
func (r *Run) Finish(o Outcome, now time.Time) error {
	if !r.state.IsActive() {
		return r.refuse("finish")
	}
	code := o.ExitCode
	r.held = nil
	r.exitCode, r.signal, r.cause, r.finishedAt, r.push = &code, o.Signal, copyCause(o.Cause), now, copyPush(o.Push)
	cancelled := o.Cancelled && r.cancelRequested
	if r.cause == nil && !cancelled {
		r.cause = pushCause(o.Push) // a push that did not reach the forge fails the run: its commits are not there
	}
	switch {
	case r.cause != nil:
		r.state = Failed
	case cancelled:
		r.state = Cancelled
	case o.ExitCode == 0 && o.Signal == "":
		r.state = Completed
	default:
		r.state = Failed
	}
	return nil
}

// AwaitPush keeps o, without its Push, as the held outcome of a run whose push report comes from the push container.
// The run stays in its state until that report arrives. It fails on a terminal run, as Finish does.
func (r *Run) AwaitPush(o Outcome, now time.Time) error {
	if !r.state.IsActive() {
		return r.refuse("await push")
	}
	o.Push = nil
	r.held = copyOutcome(&o)
	return nil
}

// HeldOutcome is the outcome that AwaitPush keeps, and false when the run holds none.
func (r *Run) HeldOutcome() (Outcome, bool) {
	if r.held == nil {
		return Outcome{}, false
	}
	return *copyOutcome(r.held), true
}

// Cancel asks to stop the run and says what the caller must do next.
func (r *Run) Cancel(now time.Time, cause CancelCause) (CancelEffect, error) {
	if (r.state == Queued || r.state.IsActive()) && r.cancelCause == "" {
		r.cancelCause = cause // the first cause is kept: a second request changes nothing for the agent
	}
	switch r.state {
	case Queued:
		r.state, r.finishedAt = Cancelled, now
		return CancelledNow, nil
	case Starting:
		r.state, r.finishedAt = Cancelled, now
		return CancelledNowStopWorkload, nil
	case Running:
		r.cancelRequested = true
		return AskAgentToStop, nil
	}
	return 0, r.refuse("cancel")
}

// MarkLost records that the agent went silent or its pod disappeared. The run is not restarted.
func (r *Run) MarkLost(now time.Time) error {
	if !r.state.IsActive() {
		return r.refuse("lose")
	}
	r.state, r.finishedAt = Lost, now
	return nil
}

// FailToStart records that the workload could not be created. There is no exit code: awf never ran.
func (r *Run) FailToStart(now time.Time) error {
	if r.state != Starting {
		return r.refuse("fail-to-start")
	}
	r.state, r.finishedAt = Failed, now
	r.cause = &Cause{Reason: ReasonWorkloadStart, Message: workloadStartMessage}
	return nil
}

// Reservation is what the workload of a run requests on the cluster: CPU in millicores, memory in bytes.
type Reservation struct {
	CPUMilli, MemoryBytes int64
}

// Reserve records what the workload of the run reserves. It is allowed while the run is starting only.
func (r *Run) Reserve(res Reservation) error {
	if r.state != Starting {
		return r.refuse("reserve")
	}
	r.reserved = &res
	return nil
}

// Reserved is what the workload of the run reserves, or nil when nothing was recorded.
func (r *Run) Reserved() *Reservation { return copyReservation(r.reserved) }

func copyReservation(res *Reservation) *Reservation {
	if res == nil {
		return nil
	}
	c := *res
	return &c
}

func copyPush(p *Push) *Push {
	if p == nil {
		return nil
	}
	out := *p
	return &out
}

func copyOutcome(o *Outcome) *Outcome {
	if o == nil {
		return nil
	}
	out := *o
	out.Cause, out.Push = copyCause(o.Cause), copyPush(o.Push)
	return &out
}

func copyCause(c *Cause) *Cause {
	if c == nil {
		return nil
	}
	out := *c
	return &out
}
