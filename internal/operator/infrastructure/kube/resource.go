package kube

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

const (
	APIVersion = "nexus.dashboard/v1alpha1"
	Kind       = "WorkflowRun"
)

// WorkflowRun is the resource a client creates to request a run. The name is the run id and the namespace is the
// project. The spec carries the names of the inputs and never their values: those go to the input vault.
type WorkflowRun struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       Spec     `json:"spec"`
	Status     Status   `json:"status,omitzero"`
}

type Metadata struct {
	Name              string    `json:"name"`
	Namespace         string    `json:"namespace"`
	CreationTimestamp time.Time `json:"creationTimestamp,omitzero"`
}

type Spec struct {
	Workflow   string      `json:"workflow"`
	InputNames []string    `json:"inputNames,omitempty"`
	Resume     *ResumeSpec `json:"resume,omitempty"` // written by the operator for a run that resumes a suspended one, never by a client
}

// ResumeSpec names the suspended run that a run takes up, and the step to resume from.
type ResumeSpec struct {
	Predecessor string `json:"predecessor"`
	From        string `json:"from"`
}

// LostRange is a range of sequence numbers that an emitter declared it could no longer send.
type LostRange struct {
	Emitter string `json:"emitter"`
	First   uint64 `json:"first"`
	Last    uint64 `json:"last"`
}

// Status is what the operator writes back about the run.
type Status struct {
	State        string    `json:"state,omitempty"`
	CurrentStep  string    `json:"currentStep,omitempty"`
	StepAt       time.Time `json:"stepAt,omitzero"` // time of the event that set currentStep
	PluginAbsent bool      `json:"pluginAbsent,omitempty"`
	LastSeq      uint64    `json:"lastSeq,omitempty"` // last sequence number received from the agent
	// Seqs is the last sequence number received from each other emitter (plugin, collector). With LastSeq it tells a replay
	// from a new message after the operator restarted.
	Seqs map[string]uint64 `json:"seqs,omitempty"`
	// Lost lists the ranges of messages an emitter declared lost, oldest first; LostCount is the exact count per emitter.
	Lost      []LostRange       `json:"lost,omitempty"`
	LostCount map[string]uint64 `json:"lostCount,omitempty"`
	// Steps is the history of the steps that the agent reported, oldest first, at most domain.MaxSteps.
	Steps []StepRecord `json:"steps,omitempty"`
	// RequestedAt is the exact time of the request: the creation timestamp of the resource keeps whole seconds only,
	// which would order runs asked within the same second by their identifiers.
	RequestedAt     time.Time `json:"requestedAt,omitzero"`
	StartedAt       time.Time `json:"startedAt,omitzero"`
	FinishedAt      time.Time `json:"finishedAt,omitzero"`
	LastBeat        time.Time `json:"lastBeat,omitzero"`
	ExitCode        *int      `json:"exitCode,omitempty"`
	Signal          string    `json:"signal,omitempty"`
	CancelRequested bool      `json:"cancelRequested,omitempty"`
	// CancellationCause says why the cancellation was requested (domain.CancelCause), empty for a run never cancelled.
	CancellationCause string `json:"cancellationCause,omitempty"`
	// Reason and Field say why the operator failed a resource it could not read as a run. Field names the field at
	// fault, never a value. Reason and Message also say why a run failed before awf ran (domain.Cause).
	Reason  string `json:"reason,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message,omitempty"`
	// Push is what the workspace did with the branch of the clone, once the run is over.
	Push *PushRecord `json:"push,omitempty"`
	// Reserved is the CPU and memory the pod of the run requests, recorded at its start.
	Reserved *ReservedStatus `json:"reserved,omitempty"`
}

// ReservedStatus is what the pod of a run requests on the cluster.
type ReservedStatus struct {
	CPUMillicores int64 `json:"cpuMillicores"`
	MemoryBytes   int64 `json:"memoryBytes"`
}

// StepRecord is one execution of a step. A step of a sub-workflow is named "<sub-workflow>/<step>".
type StepRecord struct {
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	StartedAt  time.Time `json:"startedAt,omitzero"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
	// Output is the end of the output of a failed step; the run keeps it for its last domain.MaxStepOutputs failed steps.
	Output string `json:"output,omitempty"`
}

// PushRecord is what the workspace did with the branch of the clone at the end of the run.
type PushRecord struct {
	Status  string `json:"status"`
	Branch  string `json:"branch,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Message string `json:"message,omitempty"`
}

// ReasonInvalidResource is the Reason of a resource that contradicts the run model.
const ReasonInvalidResource = "InvalidResource"

// submission is what a client may send: a WorkflowRun without its status, which only the operator writes.
type submission struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       Spec     `json:"spec"`
}

// DecodeResource reads one WorkflowRun a client submits. It refuses a field the resource does not define, a status,
// anything after the first JSON document, and another apiVersion or kind. Together they keep input values out of the
// resource: a client that sends spec.inputs gets an error instead of a value stored in the cluster. The operator reads
// stored resources, status included, with the cluster client and RunFromResource.
func DecodeResource(data []byte) (WorkflowRun, error) {
	var res submission
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&res); err != nil {
		field, _ := strings.CutPrefix(err.Error(), `json: unknown field "`)
		field, isField := strings.CutSuffix(field, `"`)
		if !isField {
			field = ""
		}
		return WorkflowRun{}, &InvalidResourceError{Field: field, Err: err}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return WorkflowRun{}, &InvalidResourceError{Err: err}
	}
	switch {
	case res.Spec.Resume != nil:
		return WorkflowRun{}, &InvalidResourceError{Field: "spec.resume"} // only the operator links a run to its predecessor
	case res.APIVersion != APIVersion:
		return WorkflowRun{}, &InvalidResourceError{Field: "apiVersion"}
	case res.Kind != Kind:
		return WorkflowRun{}, &InvalidResourceError{Field: "kind"}
	}
	return WorkflowRun{APIVersion: res.APIVersion, Kind: res.Kind, Metadata: res.Metadata, Spec: res.Spec}, nil
}

// RunFromResource reads the run a resource describes: a queued run when it has no status yet, the stored run
// otherwise. The stored status is checked against the model, since whoever may write it can write anything.
func RunFromResource(res WorkflowRun) (*domain.Run, error) {
	if res.Status.State == "" {
		if r := res.Spec.Resume; r != nil {
			return domain.RequestResume(
				domain.RunID(res.Metadata.Name), domain.ProjectID(res.Metadata.Namespace), res.Spec.Workflow, res.Spec.InputNames,
				domain.Resume{Predecessor: domain.RunID(r.Predecessor), From: r.From}, res.Metadata.CreationTimestamp,
			)
		}
		return domain.Request(
			domain.RunID(res.Metadata.Name),
			domain.ProjectID(res.Metadata.Namespace),
			res.Spec.Workflow,
			res.Spec.InputNames,
			res.Metadata.CreationTimestamp,
		)
	}
	st := res.Status
	requestedAt := res.Metadata.CreationTimestamp
	if !st.RequestedAt.IsZero() {
		requestedAt = st.RequestedAt
	}
	return domain.Restore(domain.Snapshot{
		ID: domain.RunID(res.Metadata.Name), Project: domain.ProjectID(res.Metadata.Namespace),
		Workflow: res.Spec.Workflow, InputNames: res.Spec.InputNames, Resume: resumeFromSpec(res.Spec.Resume),
		State: domain.State(st.State), ExitCode: st.ExitCode, Signal: st.Signal, CancelRequested: st.CancelRequested, CancelCause: domain.CancelCause(st.CancellationCause),
		RequestedAt: requestedAt, StartedAt: st.StartedAt, FinishedAt: st.FinishedAt,
		LastBeat: st.LastBeat, CurrentStep: st.CurrentStep, StepAt: st.StepAt, PluginAbsent: st.PluginAbsent, LastSeq: st.LastSeq,
		Seqs: emitters(st.Seqs), Lost: lossesOf(st.Lost), LostCount: emitters(st.LostCount), Cause: causeOf(st), Steps: stepsOf(st.Steps), Push: pushOfRecord(st.Push),
		Reserved: reservationOf(st.Reserved),
	})
}

func reservationOf(r *ReservedStatus) *domain.Reservation {
	if r == nil {
		return nil
	}
	return &domain.Reservation{CPUMilli: r.CPUMillicores, MemoryBytes: r.MemoryBytes}
}

func pushOfRecord(p *PushRecord) *domain.Push {
	if p == nil {
		return nil
	}
	return &domain.Push{Status: domain.PushStatus(p.Status), Branch: p.Branch, Commit: p.Commit, Message: p.Message}
}

func causeOf(st Status) *domain.Cause {
	if st.Reason == "" {
		return nil
	}
	return &domain.Cause{Reason: st.Reason, Message: st.Message}
}

// ResourceFor is the resource that describes a run, status included.
func ResourceFor(run *domain.Run) WorkflowRun {
	return WorkflowRun{
		APIVersion: APIVersion,
		Kind:       Kind,
		Metadata:   Metadata{Name: string(run.ID()), Namespace: string(run.Project()), CreationTimestamp: run.RequestedAt()},
		Spec:       Spec{Workflow: run.Workflow(), InputNames: run.InputNames(), Resume: resumeSpecOf(run)},
		Status:     StatusOf(run),
	}
}

func resumeFromSpec(r *ResumeSpec) *domain.Resume {
	if r == nil {
		return nil
	}
	return &domain.Resume{Predecessor: domain.RunID(r.Predecessor), From: r.From}
}

func resumeSpecOf(run *domain.Run) *ResumeSpec {
	if r, ok := run.Resume(); ok {
		return &ResumeSpec{Predecessor: string(r.Predecessor), From: r.From}
	}
	return nil
}

func emitters(in map[string]uint64) map[domain.Emitter]uint64 {
	out := make(map[domain.Emitter]uint64, len(in))
	for name, n := range in {
		out[domain.Emitter(name)] = n
	}
	return out
}

// names is emitters the other way; skip leaves an emitter out, and an empty result is nil so that the field is not written.
func names(in map[domain.Emitter]uint64, skip domain.Emitter) map[string]uint64 {
	var out map[string]uint64
	for e, n := range in {
		if e == skip {
			continue
		}
		if out == nil {
			out = map[string]uint64{}
		}
		out[string(e)] = n
	}
	return out
}

func stepsOf(in []StepRecord) []domain.StepSpan {
	var out []domain.StepSpan
	for _, s := range in {
		out = append(out, domain.StepSpan{Name: s.Name, Status: domain.StepState(s.Status), StartedAt: s.StartedAt, FinishedAt: s.FinishedAt, Output: s.Output})
	}
	return out
}

func lossesOf(in []LostRange) []domain.Loss {
	var out []domain.Loss
	for _, l := range in {
		out = append(out, domain.Loss{Emitter: domain.Emitter(l.Emitter), First: l.First, Last: l.Last})
	}
	return out
}

// StatusOf is the status to write for a run.
func StatusOf(run *domain.Run) Status {
	s := run.Snapshot()
	var lost []LostRange
	for _, l := range s.Lost {
		lost = append(lost, LostRange{Emitter: string(l.Emitter), First: l.First, Last: l.Last})
	}
	var steps []StepRecord
	for _, st := range s.Steps {
		steps = append(steps, StepRecord{Name: st.Name, Status: string(st.Status), StartedAt: st.StartedAt, FinishedAt: st.FinishedAt, Output: st.Output})
	}
	status := Status{
		Steps:             steps,
		Seqs:              names(s.Seqs, domain.EmitterAgent), // the agent's number is LastSeq
		Lost:              lost,
		LostCount:         names(s.LostCount, ""),
		State:             string(s.State),
		CurrentStep:       s.CurrentStep,
		StepAt:            s.StepAt,
		PluginAbsent:      s.PluginAbsent,
		LastSeq:           s.LastSeq,
		RequestedAt:       s.RequestedAt,
		StartedAt:         s.StartedAt,
		FinishedAt:        s.FinishedAt,
		LastBeat:          s.LastBeat,
		ExitCode:          s.ExitCode,
		Signal:            s.Signal,
		CancelRequested:   s.CancelRequested,
		CancellationCause: string(s.CancelCause),
	}
	if s.Cause != nil {
		status.Reason, status.Message = s.Cause.Reason, s.Cause.Message
	}
	if p := s.Push; p != nil {
		status.Push = &PushRecord{Status: string(p.Status), Branch: p.Branch, Commit: p.Commit, Message: p.Message}
	}
	if r := s.Reserved; r != nil {
		status.Reserved = &ReservedStatus{CPUMillicores: r.CPUMilli, MemoryBytes: r.MemoryBytes}
	}
	return status
}
