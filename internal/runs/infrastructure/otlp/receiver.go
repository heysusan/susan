// Package otlp is the driven adapter that turns the OpenTelemetry traces AWF exports into observations of runs.
//
// It is the anti-corruption layer for what a trace says. AWF 0.11.0 gives every span the status "unset", even for a
// run that failed: a trace tells when a run and its steps started and ended, which project it belongs to (the service
// name) and which run called it, never how it ended. The observations carry no outcome, and the snapshots built from
// them say so with a status that claims neither success nor failure. The command of a step (`shell.command`) is not
// kept: Span has no field for it.
package otlp

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

// Span is the part of an OpenTelemetry span that is read. A span reaches the receiver once it ended, so End is set.
type Span struct {
	TraceID, SpanID, ParentSpanID string
	Service                       string // service.name of the resource
	Start, End                    time.Time
	WorkflowName, ExecutionID     string // attributes of a workflow.run span
	StepName                      string // attribute of a step span
}

// StepObservation is a step seen in a trace, with its exact times.
type StepObservation struct {
	Name                  string
	StartedAt, FinishedAt time.Time
}

// Observation is a run seen in a trace. It has no status: the trace does not say how the run ended.
type Observation struct {
	ID                    domain.RunID
	Workflow              string
	Project               string
	ParentID              domain.RunID // the run that called this one as a sub-workflow, empty when unknown
	StartedAt, FinishedAt time.Time
	Steps                 []StepObservation
}

// Option configures a Receiver.
type Option func(*Receiver)

// WithRetention sets how long a trace is kept after its last span. Default: ten minutes.
func WithRetention(d time.Duration) Option { return func(r *Receiver) { r.retention = d } }

// WithMaxTraces bounds the traces kept. Default: 1000.
func WithMaxTraces(n int) Option { return func(r *Receiver) { r.maxTraces = n } }

// WithClock replaces the clock, for tests.
func WithClock(now func() time.Time) Option { return func(r *Receiver) { r.now = now } }

// Receiver collects spans and answers with the runs they describe. It is safe for concurrent use.
type Receiver struct {
	log       *slog.Logger
	retention time.Duration
	maxTraces int
	now       func() time.Time

	mu     sync.Mutex
	traces map[string]*trace
}

// trace is what is kept of one trace: its runs by span, and the step spans whose run has not arrived.
type trace struct {
	lastSeen time.Time
	runs     map[string]*runSpan
	pending  map[string][]Span // step spans by the span id of their parent
}

type runSpan struct {
	span  Span
	steps []Span
}

func New(log *slog.Logger, opts ...Option) *Receiver {
	r := &Receiver{log: log, retention: 10 * time.Minute, maxTraces: 1000, now: time.Now, traces: map[string]*trace{}}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Add takes a batch of spans. A span that does not follow the conventions of AWF is ignored and logged, the others
// are kept.
func (r *Receiver) Add(spans []Span) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweep()
	ignored := 0
	for _, s := range spans {
		switch {
		case s.WorkflowName != "" && s.ExecutionID != "":
			t := r.trace(s.TraceID)
			rs := &runSpan{span: s, steps: t.pending[s.SpanID]}
			delete(t.pending, s.SpanID)
			t.runs[s.SpanID] = rs
		case s.StepName != "" && s.WorkflowName == "":
			t := r.trace(s.TraceID)
			if rs, ok := t.runs[s.ParentSpanID]; ok {
				rs.steps = append(rs.steps, s)
			} else {
				t.pending[s.ParentSpanID] = append(t.pending[s.ParentSpanID], s)
			}
		default:
			ignored++
		}
	}
	if ignored > 0 {
		r.log.Info("otlp spans that do not follow the conventions of AWF were ignored", "count", ignored)
	}
}

func (r *Receiver) trace(id string) *trace {
	t := r.traces[id]
	if t == nil {
		if len(r.traces) >= r.maxTraces {
			r.dropOldest()
		}
		t = &trace{runs: map[string]*runSpan{}, pending: map[string][]Span{}}
		r.traces[id] = t
	}
	t.lastSeen = r.now()
	return t
}

// sweep drops the traces that were not fed for the retention. A trace that still holds step spans without their run
// was abandoned (the AWF process was killed before its root ended): the spans dropped are counted in the log.
func (r *Receiver) sweep() {
	for id, t := range r.traces {
		if r.now().Sub(t.lastSeen) > r.retention {
			if n := t.orphans(); n > 0 {
				r.log.Warn("otlp trace abandoned: its root span never arrived", "trace", id, "spans", n)
			}
			delete(r.traces, id)
		}
	}
}

func (r *Receiver) dropOldest() {
	oldest, oldestID := time.Time{}, ""
	for id, t := range r.traces {
		if oldestID == "" || t.lastSeen.Before(oldest) {
			oldest, oldestID = t.lastSeen, id
		}
	}
	r.log.Warn("otlp trace dropped: too many traces kept", "trace", oldestID, "spans", r.traces[oldestID].orphans(), "limit", r.maxTraces)
	delete(r.traces, oldestID)
}

func (t *trace) orphans() int {
	n := 0
	for _, steps := range t.pending {
		n += len(steps)
	}
	return n
}

// Observations returns the runs whose root span arrived, the parent being resolved among the runs of the same trace.
func (r *Receiver) Observations() []Observation {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweep()
	var out []Observation
	for _, t := range r.traces {
		for _, rs := range t.runs {
			o := Observation{
				ID: domain.RunID(rs.span.ExecutionID), Workflow: rs.span.WorkflowName, Project: rs.span.Service,
				StartedAt: rs.span.Start, FinishedAt: rs.span.End,
			}
			if parent, ok := t.runs[rs.span.ParentSpanID]; ok {
				o.ParentID = domain.RunID(parent.span.ExecutionID)
			}
			steps := append([]Span(nil), rs.steps...)
			sort.SliceStable(steps, func(i, j int) bool { return steps[i].Start.Before(steps[j].Start) })
			for _, s := range steps {
				o.Steps = append(o.Steps, StepObservation{Name: s.StepName, StartedAt: s.Start, FinishedAt: s.End})
			}
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Snapshots implements the RunSource port. It never fails: the receiver holds what it received.
func (r *Receiver) Snapshots(context.Context) ([]domain.Snapshot, error) {
	obs := r.Observations()
	out := make([]domain.Snapshot, len(obs))
	for i, o := range obs {
		s := domain.Snapshot{
			ID: o.ID, Workflow: o.Workflow, Project: o.Project, ParentID: o.ParentID, ExactTimes: true, Status: domain.RunUnknown,
			StartedAt: o.StartedAt, FinishedAt: o.FinishedAt,
		}
		for _, st := range o.Steps {
			s.Steps = append(s.Steps, domain.Step{Name: st.Name, Status: domain.StepUnknown, StartedAt: st.StartedAt, FinishedAt: st.FinishedAt})
		}
		out[i] = s
	}
	return out, nil
}
