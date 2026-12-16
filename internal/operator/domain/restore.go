package domain

import "time"

// Snapshot is the state of a run in a form that storage can keep. It holds the names of the inputs, never their values.
type Snapshot struct {
	ID              RunID
	Project         ProjectID
	Workflow        string
	InputNames      []string
	State           State
	ExitCode        *int
	Signal          string
	Cause           *Cause
	CancelRequested bool
	CancelCause     CancelCause
	RequestedAt     time.Time
	StartedAt       time.Time
	FinishedAt      time.Time
	LastBeat        time.Time
	CurrentStep     string
	StepAt          time.Time
	PluginAbsent    bool
	LastSeq         uint64
	Seqs            map[Emitter]uint64 // last sequence number of each emitter; the agent's is also LastSeq
	Lost            []Loss             // ranges declared lost, oldest first
	LostCount       map[Emitter]uint64 // messages lost per emitter
	Resume          *Resume
	Steps           []StepSpan // history of the steps, oldest first
	Push            *Push      // what the workspace did with the branch of the clone
	Reserved        *Reservation
	Held            *Outcome // the outcome a run keeps while it waits for the report of its push container
}

// Snapshot returns the state of the run. The result shares nothing with the run.
func (r *Run) Snapshot() Snapshot {
	return Snapshot{
		ID: r.id, Project: r.project, Workflow: r.workflow, InputNames: append([]string(nil), r.inputNames...),
		State: r.state, ExitCode: copyInt(r.exitCode), Signal: r.signal, Cause: copyCause(r.cause), CancelRequested: r.cancelRequested, CancelCause: r.cancelCause,
		RequestedAt: r.requestedAt, StartedAt: r.startedAt, FinishedAt: r.finishedAt, LastBeat: r.lastBeat,
		CurrentStep: r.currentStep, StepAt: r.stepAt, PluginAbsent: r.pluginAbsent, LastSeq: r.lastSeq, Seqs: r.allSeqs(), Lost: r.Losses(), LostCount: copyCounts(r.lostCount), Resume: copyResume(r.resume),
		Steps: r.Steps(), Push: copyPush(r.push), Reserved: copyReservation(r.reserved), Held: copyOutcome(r.held),
	}
}

// Restore rebuilds a run from a snapshot. Storage can be written by others, so Restore refuses a snapshot that no
// sequence of transitions could have produced.
func Restore(s Snapshot) (*Run, error) {
	switch {
	case s.ID == "":
		return nil, &InvalidRequestError{Field: "id"}
	case s.Project == "":
		return nil, &InvalidRequestError{Field: "project"}
	case s.Workflow == "":
		return nil, &InvalidRequestError{Field: "workflow"}
	}
	if field := s.inconsistentField(); field != "" {
		return nil, &InvalidSnapshotError{Field: field}
	}
	cancelCause := s.CancelCause
	if cancelCause == "" && (s.CancelRequested || s.State == Cancelled) {
		cancelCause = CancelRequested // a run stored before the cause existed was cancelled by a client
	}
	seqs := map[Emitter]uint64{}
	for e, seq := range s.Seqs {
		if e != EmitterAgent {
			seqs[e] = seq
		}
	}
	return &Run{
		id: s.ID, project: s.Project, workflow: s.Workflow, inputNames: append([]string(nil), s.InputNames...),
		state: s.State, exitCode: copyInt(s.ExitCode), signal: s.Signal, cause: copyCause(s.Cause), cancelRequested: s.CancelRequested, cancelCause: cancelCause,
		requestedAt: s.RequestedAt, startedAt: s.StartedAt, finishedAt: s.FinishedAt, lastBeat: s.LastBeat,
		currentStep: s.CurrentStep, stepAt: s.StepAt, pluginAbsent: s.PluginAbsent, lastSeq: max(s.LastSeq, s.Seqs[EmitterAgent]), seqs: seqs, lost: append([]Loss(nil), s.Lost...), lostCount: copyCounts(s.LostCount), resume: copyResume(s.Resume),
		steps: append([]StepSpan(nil), s.Steps...), push: copyPush(s.Push), reserved: copyReservation(s.Reserved), held: copyOutcome(s.Held),
	}, nil
}

// inconsistentField names the first field that contradicts the state, or is empty when the snapshot holds together.
func (s Snapshot) inconsistentField() string {
	switch s.State {
	case Queued:
	case Starting:
		if s.LastBeat.IsZero() {
			return "lastBeat"
		}
	case Running:
		if s.StartedAt.IsZero() {
			return "startedAt"
		}
		if s.LastBeat.IsZero() {
			return "lastBeat"
		}
	case Completed, Failed, Cancelled, Lost:
		if s.FinishedAt.IsZero() {
			return "finishedAt"
		}
	default:
		return "state"
	}
	if !s.State.IsTerminal() && s.ExitCode != nil {
		return "exitCode"
	}
	return ""
}

func copyResume(r *Resume) *Resume {
	if r == nil {
		return nil
	}
	v := *r
	return &v
}

func copyInt(n *int) *int {
	if n == nil {
		return nil
	}
	v := *n
	return &v
}
