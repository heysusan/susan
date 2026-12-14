// Package operator is the driven adapter that reads the runs of the workflow operator, over its HTTP API.
//
// It is the anti-corruption layer for what the operator says: its states, its error answers and its bearer token stop
// here. GET /v1/runs lists every run with its project; GET /v1/runs/{id} gives the steps of one, which the list leaves out.
// The steps of a running run are read at each synchronization, the ones of a run that is over once. The token is read
// from a file at each synchronization and is never logged nor put in an error.
package operator

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

const (
	runsPath  = "/v1/runs"
	maxList   = 8 << 20 // bytes read from the list of runs
	maxDetail = 1 << 20 // bytes read from the detail of a run: 500 steps fit in less than 100 KiB
)

// UnreachableError means the operator did not answer, or answered with a server error.
type UnreachableError struct{ Cause error }

func (*UnreachableError) Error() string   { return "The operator could not be read." }
func (e *UnreachableError) Unwrap() error { return e.Cause }

// RefusedError means the operator refused the token.
type RefusedError struct{}

func (*RefusedError) Error() string { return "The operator refused the token." }

// NotOperatorError means something answered, but not like the operator API.
type NotOperatorError struct{ Cause error }

func (*NotOperatorError) Error() string   { return "The answer is not the operator API." }
func (e *NotOperatorError) Unwrap() error { return e.Cause }

// TooLargeError means the list of runs is bigger than the limit read: it is not truncated, which would read as runs
// that no longer exist.
type TooLargeError struct{}

func (*TooLargeError) Error() string {
	return "The list of runs of the operator exceeds the size limit."
}

// TokenUnreadableError means the token file is missing, unreadable or empty.
type TokenUnreadableError struct{ Cause error }

func (*TokenUnreadableError) Error() string {
	return "The token file of the operator could not be read."
}
func (e *TokenUnreadableError) Unwrap() error { return e.Cause }

// PlaintextRefusedError means the operator address is http: nothing is sent where the token would go in clear text.
type PlaintextRefusedError struct{}

func (*PlaintextRefusedError) Error() string {
	return "The operator address is http, which is refused: use https."
}

type httpsOnly struct{ next http.RoundTripper }

func (h httpsOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, &PlaintextRefusedError{}
	}
	return h.next.RoundTrip(req)
}

// Source reads the runs of one operator.
type Source struct {
	address   string
	tokenFile string
	client    *http.Client
	log       *slog.Logger

	known func(workflow string) bool // tells whether the dashboard holds the definition of a workflow; nil: none is known

	mu      sync.Mutex
	failing bool
	unknown map[string]bool // states already reported as not understood

	// over holds the steps of the runs that are over, read once; brokenDetails the runs whose detail failed, reported once.
	over          map[string][]domain.Step
	brokenDetails map[string]bool
}

type Option func(*Source)

// WithTLS sets the authorities that sign the certificate of the operator. The configuration is shared, never modified.
func WithTLS(cfg *tls.Config) Option {
	return func(s *Source) { s.client = newClient(cfg) }
}

// WithPlaintext accepts an http address of the operator: the token then goes in clear text. It is made for the docker
// engine of the operator under Docker Compose, whose network does not leave the workstation. Without it an http address is
// refused.
func WithPlaintext() Option {
	return func(s *Source) {
		s.client.Transport = s.client.Transport.(httpsOnly).next
	}
}

// WithWorkflows sets the catalog that tells which workflows the dashboard holds. A run of a known workflow is marked so at each
// reading, and its workflow can be read. Without it no workflow of the operator is known.
func WithWorkflows(known func(workflow string) bool) Option {
	return func(s *Source) { s.known = known }
}

// newClient follows no redirect, which could send the token to another host, and uses no proxy of the environment.
func newClient(cfg *tls.Config) *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     httpsOnly{next: &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSClientConfig: cfg}},
		Timeout:       10 * time.Second,
	}
}

func New(address, tokenFile string, log *slog.Logger, opts ...Option) *Source {
	s := &Source{address: strings.TrimRight(address, "/"), tokenFile: tokenFile, log: log, client: newClient(nil), unknown: map[string]bool{}, over: map[string][]domain.Step{}, brokenDetails: map[string]bool{}}
	for _, o := range opts {
		o(s)
	}
	return s
}

type operatorRun struct {
	ID         string     `json:"id"`
	Project    string     `json:"project"`
	Workflow   string     `json:"workflow"`
	State      string     `json:"state"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Warnings   []struct {
		Service string `json:"service"`
		Feature string `json:"feature"`
		Reason  string `json:"reason"`
		Detail  string `json:"detail"`
	} `json:"warnings"`
	Failure *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"failure"`
	ExitCode     *int    `json:"exit_code"`
	Usage        *tokens `json:"usage"`
	UsageByModel []struct {
		Model  string `json:"model"`
		Tokens tokens `json:"tokens"`
	} `json:"usage_by_model"`
	Reserved *struct {
		CPUMilli    int64 `json:"cpu_millicores"`
		MemoryBytes int64 `json:"memory_bytes"`
	} `json:"reserved"`
	Cancellation *struct {
		Cause string `json:"cause"`
	} `json:"cancellation"`
	LostMessages map[string]int `json:"lost_messages"`
	Resumes      *struct {
		Run  string `json:"run"`
		From string `json:"from"`
	} `json:"resumes"`
	Push *struct {
		Status  string `json:"status"`
		Branch  string `json:"branch"`
		Commit  string `json:"commit"`
		Message string `json:"message"`
	} `json:"push"`
}

type operatorStep struct {
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Output     string     `json:"output"`
}

type tokens struct {
	Total int `json:"total"`
	// Breakdown is either the word "unknown" or {input, output, cache}: only the object decodes into the struct.
	Breakdown json.RawMessage `json:"breakdown"`
}

type breakdown struct{ Input, Output, Cache int }

func (t tokens) usage() domain.Usage {
	u := domain.Usage{Total: t.Total}
	var b breakdown
	// "unknown", or a breakdown that does not decode, leaves the total alone: the detail is never estimated.
	if len(t.Breakdown) > 0 && t.Breakdown[0] == '{' && json.Unmarshal(t.Breakdown, &b) == nil {
		u.Input, u.Output, u.Cache, u.BreakdownKnown = b.Input, b.Output, b.Cache, true
	}
	return u
}

// Snapshots lists the runs of the operator. A failure keeps the runs already known: the caller does not drop them.
func (s *Source) Snapshots(ctx context.Context) ([]domain.Snapshot, error) {
	runs, err := s.list(ctx)
	if err != nil {
		s.mu.Lock()
		first := !s.failing
		s.failing = true
		s.mu.Unlock()
		if first { // one trace per outage, not one per synchronization
			s.log.Warn("operator could not be read", "error", err)
		}
		return nil, err
	}
	s.mu.Lock()
	recovered := s.failing
	s.failing = false
	s.mu.Unlock()
	if recovered {
		s.log.Info("operator answers again")
	}
	out := make([]domain.Snapshot, 0, len(runs))
	listed := map[string]bool{}
	for _, r := range runs {
		if snap, ok := s.snapshotOf(r); ok {
			listed[r.ID] = true
			snap.Steps, snap.ExactTimes = s.steps(ctx, r.ID, snap.Status)
			out = append(out, snap)
		}
	}
	s.mu.Lock()
	for id := range s.over {
		if !listed[id] { // the operator no longer keeps the run: neither does the cache
			delete(s.over, id)
		}
	}
	s.mu.Unlock()
	return out, nil
}

// steps reads the steps of a run in its detail: at each synchronization while it runs, once when it is over. A queued
// run has none yet. A detail that cannot be read leaves the run without steps until the next synchronization, and is
// reported once until it is read again.
func (s *Source) steps(ctx context.Context, id string, status domain.RunStatus) ([]domain.Step, bool) {
	if status == domain.RunPending {
		return nil, false
	}
	s.mu.Lock()
	cached, done := s.over[id]
	s.mu.Unlock()
	if done {
		return cached, true
	}
	var detail struct {
		Steps *[]operatorStep `json:"steps"`
	}
	err := s.get(ctx, runsPath+"/"+url.PathEscape(id), maxDetail, &detail)
	if err == nil && detail.Steps == nil {
		err = &NotOperatorError{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if !s.brokenDetails[id] {
			s.brokenDetails[id] = true
			s.log.Warn("the steps of a run could not be read: it is shown without them until the next synchronization", "run", id, "error", err)
		}
		return nil, false
	}
	delete(s.brokenDetails, id)
	out := make([]domain.Step, 0, len(*detail.Steps))
	runs := map[string]int{}
	for _, st := range *detail.Steps {
		// The runs context knows a step by its name: a step that ran again (a loop, a retry) is named with its rank.
		runs[st.Name]++
		name := st.Name
		if n := runs[st.Name]; n > 1 {
			name += " #" + strconv.Itoa(n)
		}
		step := domain.Step{Name: name, Status: stepStatus(st.Status), Output: st.Output}
		if st.StartedAt != nil {
			step.StartedAt = *st.StartedAt
		}
		if st.FinishedAt != nil {
			step.FinishedAt = *st.FinishedAt
		}
		out = append(out, step)
	}
	if status.IsTerminal() {
		s.over[id] = out
	}
	return out, true
}

func stepStatus(status string) domain.StepStatus {
	switch status {
	case "running":
		return domain.StepRunning
	case "completed":
		return domain.StepCompleted
	case "failed":
		return domain.StepFailed
	}
	return domain.StepUnknown
}

func (s *Source) list(ctx context.Context) ([]operatorRun, error) {
	var answer struct {
		Runs *[]operatorRun `json:"runs"`
	}
	if err := s.get(ctx, runsPath, maxList, &answer); err != nil {
		return nil, err
	}
	if answer.Runs == nil {
		return nil, &NotOperatorError{}
	}
	return *answer.Runs, nil
}

// get reads one answer of the operator into out, at most limit bytes of it.
func (s *Source) get(ctx context.Context, path string, limit int, out any) error {
	raw, err := os.ReadFile(s.tokenFile)
	token := strings.TrimSpace(string(raw))
	if err != nil || token == "" {
		return &TokenUnreadableError{Cause: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.address+path, nil)
	if err != nil {
		return &UnreachableError{Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.client.Do(req)
	if err != nil {
		var plaintext *PlaintextRefusedError
		if errors.As(err, &plaintext) {
			return plaintext
		}
		return &UnreachableError{Cause: err}
	}
	defer resp.Body.Close()
	// The body of an error answer is not read: it could repeat what was sent.
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return &RefusedError{}
	case resp.StatusCode >= 500:
		return &UnreachableError{}
	case resp.StatusCode != http.StatusOK:
		return &NotOperatorError{}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return &UnreachableError{Cause: err}
	}
	if len(body) > limit {
		return &TooLargeError{}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &NotOperatorError{Cause: err}
	}
	return nil
}

// snapshotOf translates one run. It reports false for a run it cannot place: a state it does not understand, or no id.
func (s *Source) snapshotOf(r operatorRun) (domain.Snapshot, bool) {
	status, ok := runStatus(r.State)
	if !ok || r.ID == "" {
		s.mu.Lock()
		first := !s.unknown[r.State]
		s.unknown[r.State] = true
		s.mu.Unlock()
		if first {
			s.log.Warn("operator reports a state that is not understood: its runs are skipped", "state", r.State)
		}
		return domain.Snapshot{}, false
	}
	snap := domain.Snapshot{ID: domain.RunID(r.ID), Workflow: r.Workflow, Project: r.Project, FromOperator: true, Status: status, StartedAt: r.CreatedAt, RequestedAt: r.CreatedAt}
	if r.Resumes != nil && r.Resumes.Run != "" {
		snap.Resumes = &domain.Resume{Run: domain.RunID(r.Resumes.Run), From: r.Resumes.From}
	}
	snap.WorkflowKnown = s.known != nil && s.known(r.Workflow)
	for _, w := range r.Warnings {
		snap.Warnings = append(snap.Warnings, domain.StackWarning{Service: w.Service, Feature: w.Feature, Reason: w.Reason, Detail: w.Detail})
	}
	if r.Failure != nil {
		snap.Failure = &domain.Failure{Reason: r.Failure.Reason, Message: r.Failure.Message}
	}
	if p := r.Push; p != nil {
		snap.Push = &domain.Push{Status: p.Status, Branch: p.Branch, Commit: p.Commit, Message: p.Message}
	}
	snap.ExitCode = r.ExitCode
	if len(r.LostMessages) > 0 {
		snap.LostMessages = r.LostMessages
	}
	if r.Usage != nil {
		u := r.Usage.usage()
		snap.Usage = &u
	}
	for _, m := range r.UsageByModel {
		snap.UsageByModel = append(snap.UsageByModel, domain.ModelUsage{Model: m.Model, Usage: m.Tokens.usage()})
	}
	if r.Reserved != nil {
		snap.Reserved = &domain.Reservation{CPUMilli: r.Reserved.CPUMilli, MemoryBytes: r.Reserved.MemoryBytes}
	}
	if r.Cancellation != nil {
		snap.CancelCause = r.Cancellation.Cause
	}
	if r.StartedAt != nil {
		snap.StartedAt = *r.StartedAt
	}
	if status.IsTerminal() {
		snap.FinishedAt = snap.StartedAt // an end without a time would make the duration of a finished run grow for ever
		if r.FinishedAt != nil {
			snap.FinishedAt = *r.FinishedAt
		}
	}
	return snap, true
}

func runStatus(state string) (domain.RunStatus, bool) {
	switch state {
	case "queued", "starting":
		return domain.RunPending, true
	case "running":
		return domain.RunRunning, true
	case "completed":
		return domain.RunCompleted, true
	case "failed":
		return domain.RunFailed, true
	case "cancelled":
		return domain.RunCancelled, true
	case "lost":
		return domain.RunLost, true
	}
	return "", false
}
