package awfserve_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/domain"
	"github.com/gplanchat/susan/internal/runs/infrastructure/awfserve"
)

type directory struct {
	mu      sync.Mutex
	targets []application.ServeTarget
	err     error
}

func (d *directory) Targets(context.Context) ([]application.ServeTarget, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]application.ServeTarget(nil), d.targets...), d.err
}

func (d *directory) set(t ...application.ServeTarget) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.targets = t
}

// fakeServe is an awf serve: a list of executions and, for each, the events its stream replays.
type fakeServe struct {
	*httptest.Server
	mu         sync.Mutex
	executions []map[string]string
	events     map[string][]string // id -> data lines
	holdOpen   map[string]bool     // the stream stays open after the replay, like a running execution's
	listCalls  atomic.Int32
	streams    atomic.Int32
	inflight   atomic.Int32
	peak       atomic.Int32
	streamWait time.Duration
}

func newFakeServe(t *testing.T) *fakeServe {
	t.Helper()
	f := &fakeServe{events: map[string][]string{}, holdOpen: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/executions", func(w http.ResponseWriter, _ *http.Request) {
		f.listCalls.Add(1)
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"$schema":"x","body":{"executions":[`)
		for i, e := range f.executions {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"execution_id":%q,"workflow_name":%q,"status":%q,"current_step":"","started_at":%q,"updated_at":%q}`,
				e["id"], e["workflow"], e["status"], e["started"], e["updated"])
		}
		fmt.Fprint(w, `]}}`)
	})
	mux.HandleFunc("GET /api/executions/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		f.streams.Add(1)
		n := f.inflight.Add(1)
		defer f.inflight.Add(-1)
		for {
			peak := f.peak.Load()
			if n <= peak || f.peak.CompareAndSwap(peak, n) {
				break
			}
		}
		id := r.PathValue("id")
		f.mu.Lock()
		lines, hold := f.events[id], f.holdOpen[id]
		f.mu.Unlock()
		time.Sleep(f.streamWait)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, l := range lines {
			fmt.Fprintf(w, "data: %s\n\n", l)
		}
		w.(http.Flusher).Flush()
		if hold {
			<-r.Context().Done()
		}
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServe) add(id, workflow, status string, events ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.executions = append(f.executions, map[string]string{
		"id": id, "workflow": workflow, "status": status, "started": "2026-10-27T09:00:00+01:00", "updated": "2026-10-27T09:00:05+01:00",
	})
	f.events[id] = events
}

func ev(kind, step, status string) string {
	return fmt.Sprintf(`{"kind":%q,"run_id":"x","seq":1,"status":%q,"step":%q}`, kind, status, step)
}

type logs struct {
	mu sync.Mutex
	sb strings.Builder
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sb.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sb.String()
}

func source(d *directory, l *logs, opts ...awfserve.Option) *awfserve.Source {
	return awfserve.New(d, slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug})), append([]awfserve.Option{awfserve.WithStreamWindow(150 * time.Millisecond)}, opts...)...)
}

func TestAFailedRunComesWithItsProjectItsStepsAndItsEnd(t *testing.T) {
	f := newFakeServe(t)
	f.add("r1", "demo-flaky", "failed",
		ev("step.started", "fetch", "running"), ev("step.completed", "fetch", "completed"),
		ev("step.started", "publish", "running"), `{"kind":"step.failed","run_id":"r1","seq":6,"status":"failed","step":"publish","error":"password=hunter2 in the output"}`,
		`{"kind":"workflow.failed","run_id":"r1","status":"failed","error":"workflow reached terminal failure state"}`)
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: f.URL})
	got, err := source(d, &logs{}).Snapshots(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	s := got[0]
	if s.ID != "r1" || s.Workflow != "demo-flaky" || s.Project != "park" || s.Status != domain.RunFailed {
		t.Fatalf("snapshot = %+v", s)
	}
	if !s.StartedAt.Equal(time.Date(2026, 10, 27, 8, 0, 0, 0, time.UTC)) || !s.FinishedAt.Equal(time.Date(2026, 10, 27, 8, 0, 5, 0, time.UTC)) {
		t.Fatalf("times = %v %v", s.StartedAt, s.FinishedAt)
	}
	if len(s.Steps) != 2 || s.Steps[0].Name != "fetch" || s.Steps[0].Status != domain.StepCompleted || s.Steps[1].Name != "publish" || s.Steps[1].Status != domain.StepFailed {
		t.Fatalf("steps = %+v", s.Steps)
	}
	if !s.Steps[0].StartedAt.IsZero() {
		t.Fatalf("the stream carries no times, none must be invented: %+v", s.Steps[0])
	}
	if strings.Contains(fmt.Sprintf("%+v", got), "hunter2") {
		t.Fatalf("the text of an error reached the snapshot: %+v", got)
	}
}

func TestARunningExecutionIsReadForTheWindowOnlyAndKeepsItsStepsSoFar(t *testing.T) {
	f := newFakeServe(t)
	f.add("r1", "demo-long", "running", ev("step.started", "collect", "running"), ev("step.completed", "collect", "completed"), ev("step.started", "analyze", "running"))
	f.holdOpen["r1"] = true
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: f.URL})
	start := time.Now()
	got, err := source(d, &logs{}).Snapshots(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the read waited for a stream that never ends: %v", elapsed)
	}
	if got[0].Status != domain.RunRunning || len(got[0].Steps) != 2 || got[0].Steps[1].Status != domain.StepRunning {
		t.Fatalf("snapshot = %+v", got[0])
	}
}

func TestARunSeenToTheEndIsNotReadAgain(t *testing.T) {
	f := newFakeServe(t)
	f.add("done", "a", "completed", ev("step.started", "s", "running"), ev("step.completed", "s", "completed"), `{"kind":"workflow.completed","run_id":"done","status":"completed"}`)
	f.add("live", "b", "running", ev("step.started", "s", "running"))
	f.holdOpen["live"] = true
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: f.URL})
	s := source(d, &logs{})
	for i := 0; i < 3; i++ {
		got, err := s.Snapshots(context.Background())
		if err != nil || len(got) != 2 {
			t.Fatalf("read %d: %+v, err %v", i, got, err)
		}
	}
	if f.listCalls.Load() != 3 {
		t.Fatalf("list calls = %d", f.listCalls.Load())
	}
	if f.streams.Load() != 1+3 { // done: once; live: at each read
		t.Fatalf("streams = %d, want 4", f.streams.Load())
	}
}

func TestTheStreamsOfOneServerAreBounded(t *testing.T) {
	f := newFakeServe(t)
	f.streamWait = 40 * time.Millisecond
	for i := 0; i < 9; i++ {
		f.add(fmt.Sprintf("r%d", i), "w", "running", ev("step.started", "s", "running"))
	}
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: f.URL})
	got, err := source(d, &logs{}, awfserve.WithMaxStreams(3)).Snapshots(context.Background())
	if err != nil || len(got) != 9 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
	if f.peak.Load() > 3 || f.peak.Load() < 2 {
		t.Fatalf("peak of simultaneous streams = %d, want 2 or 3", f.peak.Load())
	}
}

func TestAStreamCeilingThatDelaysRunsIsLoggedOncePerRead(t *testing.T) {
	f := newFakeServe(t)
	f.streamWait = 40 * time.Millisecond
	for i := 0; i < 6; i++ {
		f.add(fmt.Sprintf("r%d", i), "w", "running", ev("step.started", "s", "running"))
	}
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: f.URL})
	l := &logs{}
	if _, err := source(d, l, awfserve.WithMaxStreams(2)).Snapshots(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(l.String(), "awf serve stream ceiling reached"); n != 1 {
		t.Fatalf("the delay was logged %d times: %s", n, l.String())
	}
	quiet := &logs{}
	if _, err := source(d, quiet, awfserve.WithMaxStreams(20)).Snapshots(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(quiet.String(), "ceiling") {
		t.Fatalf("nothing was delayed, nothing to log: %s", quiet.String())
	}
}

func TestAServerThatIsStoppedIsSkippedAndLoggedOnceUntilItAnswersAgain(t *testing.T) {
	up := newFakeServe(t)
	up.add("r1", "w", "completed", `{"kind":"workflow.completed","run_id":"r1","status":"completed"}`)
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: up.URL}, application.ServeTarget{Project: "shop", Address: downURL})
	l := &logs{}
	s := source(d, l)
	for i := 0; i < 3; i++ {
		got, err := s.Snapshots(context.Background())
		if err != nil || len(got) != 1 || got[0].Project != "park" {
			t.Fatalf("read %d: %+v, err %v", i, got, err)
		}
	}
	if n := strings.Count(l.String(), "awf serve server unreachable"); n != 1 {
		t.Fatalf("the outage was logged %d times: %s", n, l.String())
	}
}

func TestAServerThatComesBackIsReadAgainAndAnotherOutageIsLoggedAgain(t *testing.T) {
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			http.Error(w, "stopped", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, `{"body":{"executions":[{"execution_id":"r1","workflow_name":"w","status":"completed","started_at":"2026-10-27T08:00:00Z","updated_at":"2026-10-27T08:00:05Z"}]}}`)
	}))
	defer srv.Close()
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: srv.URL})
	l := &logs{}
	s := source(d, l)
	reads := func(wantRuns int, wantErr bool) {
		t.Helper()
		got, err := s.Snapshots(context.Background())
		if (err != nil) != wantErr || len(got) != wantRuns {
			t.Fatalf("got %d runs, err %v", len(got), err)
		}
	}
	reads(1, false)
	down.Store(true)
	reads(0, true)
	reads(0, true)
	down.Store(false)
	reads(1, false)
	down.Store(true)
	reads(0, true)
	if n := strings.Count(l.String(), "awf serve server unreachable"); n != 2 {
		t.Fatalf("two outages must leave two traces, got %d: %s", n, l.String())
	}
	if n := strings.Count(l.String(), "answers again"); n != 1 {
		t.Fatalf("the return was logged %d times: %s", n, l.String())
	}
}

func TestTheCallFailsOnlyWhenNoServerAnswers(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	url := down.URL
	down.Close()
	d := &directory{}
	d.set(application.ServeTarget{Project: "a", Address: url})
	_, err := source(d, &logs{}).Snapshots(context.Background())
	var unreachable *awfserve.UnreachableError
	if !errors.As(err, &unreachable) || unreachable.Address != url || unreachable.Cause == nil {
		t.Fatalf("err = %v", err)
	}
}

func TestSomethingThatIsNotAwfServeIsReportedAsSuch(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"executions":[]}`) }))
	defer other.Close()
	d := &directory{}
	d.set(application.ServeTarget{Project: "a", Address: other.URL})
	_, err := source(d, &logs{}).Snapshots(context.Background())
	var notAWF *awfserve.NotAWFError
	if !errors.As(err, &notAWF) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoServerIsNoSnapshotAndNoError(t *testing.T) {
	got, err := source(&directory{}, &logs{}).Snapshots(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestAnUnreadableDirectoryFailsTheCall(t *testing.T) {
	boom := errors.New("registry unreadable")
	_, err := source(&directory{err: boom}, &logs{}).Snapshots(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestAStatusThatIsNotUnderstoodSkipsTheRunAndIsReportedOnce(t *testing.T) {
	f := newFakeServe(t)
	f.add("r1", "w", "levitating")
	f.add("r2", "w", "levitating")
	f.add("r3", "w", "running", ev("step.started", "s", "running"))
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: f.URL})
	l := &logs{}
	s := source(d, l)
	for i := 0; i < 2; i++ {
		got, err := s.Snapshots(context.Background())
		if err != nil || len(got) != 1 || got[0].ID != "r3" {
			t.Fatalf("got %+v, err %v", got, err)
		}
	}
	if n := strings.Count(l.String(), "status that is not understood"); n != 1 {
		t.Fatalf("reported %d times: %s", n, l.String())
	}
}

func TestTheStatusesOfAwfServeAreTranslated(t *testing.T) {
	f := newFakeServe(t)
	for id, status := range map[string]string{"a": "completed", "b": "success", "c": "failed", "d": "cancelled", "e": "pending", "f": "running"} {
		f.add(id, "w", status)
	}
	d := &directory{}
	d.set(application.ServeTarget{Project: "p", Address: f.URL})
	got, err := source(d, &logs{}).Snapshots(context.Background())
	if err != nil || len(got) != 6 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
	want := map[domain.RunID]domain.RunStatus{"a": domain.RunCompleted, "b": domain.RunCompleted, "c": domain.RunFailed, "d": domain.RunCancelled, "e": domain.RunPending, "f": domain.RunRunning}
	for _, s := range got {
		if s.Status != want[s.ID] {
			t.Errorf("%s: %s, want %s", s.ID, s.Status, want[s.ID])
		}
	}
}

func TestAMalformedEventIsSkippedAndTheRestIsKept(t *testing.T) {
	f := newFakeServe(t)
	f.add("r1", "w", "running", ev("step.started", "a", "running"), `{not json`, ev("step.completed", "a", "completed"), ev("step.unknown-kind", "z", "x"))
	d := &directory{}
	d.set(application.ServeTarget{Project: "p", Address: f.URL})
	got, err := source(d, &logs{}).Snapshots(context.Background())
	if err != nil || len(got) != 1 || len(got[0].Steps) != 1 || got[0].Steps[0].Status != domain.StepCompleted {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestARemovedServerIsForgottenSoItsRunsAreReadAgainIfItComesBack(t *testing.T) {
	f := newFakeServe(t)
	f.add("done", "a", "completed", `{"kind":"workflow.completed","run_id":"done","status":"completed"}`)
	d := &directory{}
	target := application.ServeTarget{Project: "park", Address: f.URL}
	d.set(target)
	s := source(d, &logs{})
	_, _ = s.Snapshots(context.Background())
	d.set() // the server is removed
	_, _ = s.Snapshots(context.Background())
	d.set(target)
	_, _ = s.Snapshots(context.Background())
	if f.streams.Load() != 2 {
		t.Fatalf("streams = %d: what was kept of a removed server must be dropped", f.streams.Load())
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	var followed atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followed.Store(true)
		io.WriteString(w, `{"body":{"executions":[]}}`)
	}))
	defer elsewhere.Close()
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirecting.Close()
	d := &directory{}
	d.set(application.ServeTarget{Project: "p", Address: redirecting.URL})
	if _, err := source(d, &logs{}).Snapshots(context.Background()); err == nil || followed.Load() {
		t.Fatalf("err = %v, followed = %v", err, followed.Load())
	}
}

func TestTheStreamSayingARunEndedDoesNotEndItBeforeTheListDoes(t *testing.T) {
	f := newFakeServe(t)
	f.add("r1", "w", "running", ev("step.started", "s", "running"), ev("step.completed", "s", "completed"),
		`{"kind":"workflow.completed","run_id":"r1","status":"completed"}`)
	d := &directory{}
	d.set(application.ServeTarget{Project: "p", Address: f.URL})
	got, err := source(d, &logs{}).Snapshots(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if got[0].Status != domain.RunRunning || !got[0].FinishedAt.IsZero() {
		t.Fatalf("the run ended on the word of the stream, without the time of its end: %+v", got[0])
	}
	if len(got[0].Steps) != 1 || got[0].Steps[0].Status != domain.StepCompleted {
		t.Fatalf("steps = %+v", got[0].Steps)
	}
}

func TestAFinishedRunWithoutAnUpdateTimeEndsWhereItStartedAndItsDurationDoesNotGrow(t *testing.T) {
	f := newFakeServe(t)
	f.add("r1", "w", "completed")
	f.mu.Lock()
	f.executions[0]["updated"] = ""
	f.mu.Unlock()
	d := &directory{}
	d.set(application.ServeTarget{Project: "p", Address: f.URL})
	got, _ := source(d, &logs{}).Snapshots(context.Background())
	if len(got) != 1 || got[0].FinishedAt.IsZero() || !got[0].FinishedAt.Equal(got[0].StartedAt) {
		t.Fatalf("got %+v", got)
	}
}
