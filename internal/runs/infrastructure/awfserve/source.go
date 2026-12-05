// Package awfserve is the driven adapter that reads the runs of awf serve servers, over their REST API.
//
// It is the anti-corruption layer for what an awf serve says: its statuses, its event kinds and its wrapped answers
// stop here. Two routes are used: GET /api/executions, which lists the executions with their status, and
// GET /api/executions/{id}/events, a Server-Sent Events stream that replays the steps of one execution from the
// start and ends with the execution. The stream carries no times, so the steps come without them; the error text
// that a failed step or workflow carries is never read, it can hold the output of commands. The status of a run and
// the time it ended come from the list only: the stream says a run ended before the list does, and without a time.
package awfserve

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/domain"
)

const (
	executionsPath = "/api/executions"
	maxList        = 8 << 20 // bytes read from a list of executions
	maxLine        = 1 << 20 // bytes of one event
)

// UnreachableError means a server did not answer, or answered with an error status.
type UnreachableError struct {
	Address string
	Cause   error
}

func (*UnreachableError) Error() string   { return "The awf serve server could not be read." }
func (e *UnreachableError) Unwrap() error { return e.Cause }

// NotAWFError means something answered, but not like the awf serve API.
type NotAWFError struct{ Address string }

func (*NotAWFError) Error() string { return "The answer is not the awf serve API." }

// Source reads the runs of every server of a directory.
type Source struct {
	directory  application.ServeDirectory
	client     *http.Client
	log        *slog.Logger
	window     time.Duration
	maxStreams int

	mu      sync.Mutex
	servers map[string]*serverState
}

// serverState is what the source remembers of one server between two reads.
type serverState struct {
	failing  bool
	finished map[domain.RunID]domain.Snapshot // runs seen to the end: they do not change, they are not read again
	unknown  map[string]bool                  // statuses already reported as not understood
}

// PlaintextRefusedError means a server is registered with an http address while a TLS configuration is set: the
// request is not sent, so that nothing goes in clear text where the operator asked for mutual TLS.
type PlaintextRefusedError struct{ Address string }

func (*PlaintextRefusedError) Error() string {
	return "The server is registered with an http address, which is refused while TLS is configured."
}

// newClient is the HTTP client for servers whose address a person typed: it follows no redirect, which could lead
// to another host than the one that was registered, and uses no proxy of the environment. With a TLS configuration
// it presents the client certificate that configuration holds, and sends nothing over plain http.
func newClient(tlsConfig *tls.Config) *http.Client {
	var transport http.RoundTripper = &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSClientConfig: tlsConfig}
	if tlsConfig != nil {
		transport = httpsOnly{next: transport}
	}
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     transport,
	}
}

type httpsOnly struct{ next http.RoundTripper }

func (h httpsOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, &PlaintextRefusedError{Address: req.URL.Host}
	}
	return h.next.RoundTrip(req)
}

type Option func(*Source)

// WithTLS sets the TLS configuration of the connections to the servers: the client certificate they ask for and the
// authorities that sign theirs. The configuration is shared, never modified. It also makes http addresses refused.
func WithTLS(cfg *tls.Config) Option { return func(s *Source) { s.client = newClient(cfg) } }

// WithStreamWindow sets how long the event stream of a running execution is read at each synchronization. The stream
// replays what already happened at once, then waits: the window only has to cover the replay.
func WithStreamWindow(d time.Duration) Option { return func(s *Source) { s.window = d } }

// WithMaxStreams bounds the event streams a server is asked for at the same time.
func WithMaxStreams(n int) Option { return func(s *Source) { s.maxStreams = n } }

func New(directory application.ServeDirectory, log *slog.Logger, opts ...Option) *Source {
	s := &Source{
		directory: directory, log: log, window: 500 * time.Millisecond, maxStreams: 8,
		servers: map[string]*serverState{},
		client:  newClient(nil),
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Snapshots reads every server at once. A server that does not answer is skipped (the runs already known stay); the
// call fails only when no server answered.
func (s *Source) Snapshots(ctx context.Context) ([]domain.Snapshot, error) {
	targets, err := s.directory.Targets(ctx)
	if err != nil {
		return nil, err
	}
	s.forget(targets)
	if len(targets) == 0 {
		return nil, nil
	}
	type result struct {
		snaps []domain.Snapshot
		err   error
	}
	results := make([]result, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snaps, err := s.read(ctx, target)
			results[i] = result{snaps, err}
		}()
	}
	wg.Wait()
	var out []domain.Snapshot
	var failures []error
	for _, r := range results {
		if r.err != nil {
			failures = append(failures, r.err)
			continue
		}
		out = append(out, r.snaps...)
	}
	if len(failures) == len(targets) {
		return nil, errors.Join(failures...)
	}
	return out, nil
}

// forget drops what is kept of the servers that are not in the directory any more.
func (s *Source) forget(targets []application.ServeTarget) {
	current := map[string]bool{}
	for _, t := range targets {
		current[t.Address] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for address := range s.servers {
		if !current[address] {
			delete(s.servers, address)
		}
	}
}

func (s *Source) state(address string) *serverState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.servers[address]
	if st == nil {
		st = &serverState{finished: map[domain.RunID]domain.Snapshot{}, unknown: map[string]bool{}}
		s.servers[address] = st
	}
	return st
}

// read lists the executions of one server and, for those not seen to the end, reads their events.
func (s *Source) read(ctx context.Context, target application.ServeTarget) ([]domain.Snapshot, error) {
	st := s.state(target.Address)
	executions, err := s.list(ctx, target.Address)
	if err != nil {
		s.mu.Lock()
		first := !st.failing
		st.failing = true
		s.mu.Unlock()
		if first { // one trace per outage, not one per synchronization
			s.log.Warn("awf serve server unreachable", "project", target.Project, "address", target.Address, "error", err, "cause", rootCause(err))
		}
		return nil, err
	}
	s.mu.Lock()
	recovered := st.failing
	st.failing = false
	s.mu.Unlock()
	if recovered {
		s.log.Info("awf serve server answers again", "project", target.Project, "address", target.Address)
	}

	out := make([]domain.Snapshot, len(executions))
	keep := make([]bool, len(executions))
	slots := make(chan struct{}, s.maxStreams)
	var wg sync.WaitGroup
	delayed := false
	for i, e := range executions {
		snap, ok := s.snapshotOf(st, target, e)
		if !ok {
			continue
		}
		keep[i] = true
		s.mu.Lock()
		cached, done := st.finished[snap.ID]
		s.mu.Unlock()
		if done {
			out[i] = cached
			continue
		}
		out[i] = snap
		wg.Add(1)
		select {
		case slots <- struct{}{}:
		default:
			if !delayed { // one trace per read, not one per delayed run
				delayed = true
				s.log.Warn("awf serve stream ceiling reached: the other executions wait for a stream to end", "project", target.Project, "address", target.Address, "ceiling", s.maxStreams)
			}
			slots <- struct{}{}
		}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			events, err := s.events(ctx, target.Address, string(snap.ID))
			if err != nil {
				s.log.Debug("events of an execution could not be read", "address", target.Address, "run", snap.ID, "error", err, "cause", rootCause(err))
				return // the run is shown without its steps and read again at the next synchronization
			}
			out[i] = apply(snap, events)
			if out[i].Status.IsTerminal() {
				s.mu.Lock()
				st.finished[snap.ID] = out[i]
				s.mu.Unlock()
			}
		}()
	}
	wg.Wait()
	kept := make([]domain.Snapshot, 0, len(out))
	for i := range out {
		if keep[i] {
			kept = append(kept, out[i])
		}
	}
	return kept, nil
}

type execution struct {
	ID        string `json:"execution_id"`
	Workflow  string `json:"workflow_name"`
	Status    string `json:"status"`
	StartedAt string `json:"started_at"`
	UpdatedAt string `json:"updated_at"`
}

func (s *Source) list(ctx context.Context, address string) ([]execution, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+executionsPath, nil)
	if err != nil {
		return nil, &UnreachableError{Address: address, Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, &UnreachableError{Address: address, Cause: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &NotAWFError{Address: address}
	}
	// awf serve wraps its answers: {"body": {"executions": [...]}}.
	var answer struct {
		Body *struct {
			Executions []execution `json:"executions"`
		} `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxList)).Decode(&answer); err != nil || answer.Body == nil {
		return nil, &NotAWFError{Address: address}
	}
	return answer.Body.Executions, nil
}

// snapshotOf translates one execution of the list. It reports false for a status it does not understand.
func (s *Source) snapshotOf(st *serverState, target application.ServeTarget, e execution) (domain.Snapshot, bool) {
	status, ok := runStatus(e.Status)
	if !ok || e.ID == "" {
		s.mu.Lock()
		first := !st.unknown[e.Status]
		st.unknown[e.Status] = true
		s.mu.Unlock()
		if first {
			s.log.Warn("awf serve reports a status that is not understood: its runs are skipped", "project", target.Project, "status", e.Status)
		}
		return domain.Snapshot{}, false
	}
	snap := domain.Snapshot{ID: domain.RunID(e.ID), Workflow: e.Workflow, Project: target.Project, Status: status, StartedAt: parseTime(e.StartedAt)}
	if status.IsTerminal() {
		snap.FinishedAt = parseTime(e.UpdatedAt)
		if snap.FinishedAt.IsZero() {
			// An end without a time would make the duration of a finished run grow for ever.
			snap.FinishedAt = snap.StartedAt
		}
	}
	return snap, true
}

func runStatus(s string) (domain.RunStatus, bool) {
	switch strings.ToLower(s) {
	case "running":
		return domain.RunRunning, true
	case "completed", "success", "succeeded":
		return domain.RunCompleted, true
	case "failed", "failure", "error":
		return domain.RunFailed, true
	case "cancelled", "canceled":
		return domain.RunCancelled, true
	case "pending", "queued", "accepted":
		return domain.RunPending, true
	}
	return "", false
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// event is the part of an awf serve event that is read. The `error` and `prompt` fields are deliberately absent.
type event struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Step   string `json:"step"`
}

// events reads the event stream of one execution. A running execution keeps its stream open: it is read for the
// stream window, which ends the read without an error. The caller gets what was replayed.
func (s *Source) events(ctx context.Context, address, id string) ([]event, error) {
	ctx, cancel := context.WithTimeout(ctx, s.window)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+executionsPath+"/"+id+"/events", nil)
	if err != nil {
		return nil, &UnreachableError{Address: address, Cause: err}
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := s.client.Do(req)
	if err != nil {
		if isTimeout(err) {
			return nil, nil // not even the headers in the window: nothing replayed yet
		}
		return nil, &UnreachableError{Address: address, Cause: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &NotAWFError{Address: address}
	}
	var events []event
	reader := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, err := readLine(reader)
		if payload, ok := strings.CutPrefix(line, "data:"); ok {
			var e event
			if json.Unmarshal([]byte(strings.TrimSpace(payload)), &e) == nil { // a malformed event is skipped
				events = append(events, e)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) || isTimeout(err) {
				return events, nil
			}
			return events, &UnreachableError{Address: address, Cause: err}
		}
	}
}

// readLine reads one line, refusing a line longer than maxLine: it skips the rest of it.
func readLine(r *bufio.Reader) (string, error) {
	var sb strings.Builder
	for {
		part, isPrefix, err := r.ReadLine()
		if sb.Len() < maxLine {
			sb.Write(part)
		}
		if err != nil || !isPrefix {
			return sb.String(), err
		}
	}
}

// apply puts the steps of an execution on its snapshot, in the order they appear. It does not touch the status of the
// run: that comes from the list, with the time it ended.
func apply(snap domain.Snapshot, events []event) domain.Snapshot {
	index := map[string]int{}
	for _, e := range events {
		switch e.Kind {
		case "step.started", "step.completed", "step.failed":
			status, ok := stepStatus(e.Kind)
			if !ok || e.Step == "" {
				continue
			}
			if i, seen := index[e.Step]; seen {
				snap.Steps[i].Status = status
				continue
			}
			index[e.Step] = len(snap.Steps)
			snap.Steps = append(snap.Steps, domain.Step{Name: e.Step, Status: status})
		}
	}
	return snap
}

func stepStatus(kind string) (domain.StepStatus, bool) {
	switch kind {
	case "step.started":
		return domain.StepRunning, true
	case "step.completed":
		return domain.StepCompleted, true
	case "step.failed":
		return domain.StepFailed, true
	}
	return "", false
}

func isTimeout(err error) bool {
	var network net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout())
}

func rootCause(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}
