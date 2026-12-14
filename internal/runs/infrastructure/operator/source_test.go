package operator_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/domain"
	"github.com/gplanchat/susan/internal/runs/infrastructure/operator"
)

const secret = "s3cret-token-value"

var t0 = time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)

// fixture is a fake operator over TLS and a source that trusts it.
type fixture struct {
	srv    *httptest.Server
	source *operator.Source
	token  string // path of the token file
	logs   *bytes.Buffer
	body   func(w http.ResponseWriter, r *http.Request)
}

func setup(t *testing.T, body func(w http.ResponseWriter, r *http.Request)) *fixture {
	t.Helper()
	f := &fixture{body: body, logs: &bytes.Buffer{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.body(w, r) }))
	t.Cleanup(f.srv.Close)
	f.token = filepath.Join(t.TempDir(), "token")
	writeToken(t, f.token, secret)
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	f.source = operator.New(f.srv.URL, f.token, slog.New(slog.NewTextHandler(f.logs, nil)), operator.WithTLS(&tls.Config{RootCAs: pool}))
	return f
}

func writeToken(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// list serves the runs at /v1/runs and each of them, with no step, at /v1/runs/{id}.
func list(runs ...map[string]any) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if runs == nil {
			runs = []map[string]any{} // the operator answers [], never null
		}
		if id, ok := strings.CutPrefix(r.URL.Path, "/v1/runs/"); ok {
			for _, run := range runs {
				if run["id"] == id {
					detail := map[string]any{"steps": []any{}}
					for k, v := range run {
						detail[k] = v
					}
					_ = json.NewEncoder(w).Encode(detail)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"runs": runs})
	}
}

func run(id, project, state string, extra map[string]any) map[string]any {
	r := map[string]any{
		"id": id, "project": project, "workflow": "deploy", "state": state, "queue_position": nil, "exit_code": nil,
		"inputs": []string{}, "created_at": t0.Format(time.RFC3339), "started_at": nil, "finished_at": nil,
		"usage": map[string]any{"total": 0, "breakdown": "unknown"},
	}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

func TestARunKeepsItsProjectAndTranslatesItsState(t *testing.T) {
	started, finished := t0.Add(time.Minute), t0.Add(2*time.Minute)
	f := setup(t, list(
		run("r1", "park", "running", map[string]any{"started_at": started.Format(time.RFC3339)}),
		run("r2", "park", "completed", map[string]any{"started_at": started.Format(time.RFC3339), "finished_at": finished.Format(time.RFC3339)}),
		run("r3", "atlas", "lost", map[string]any{"started_at": started.Format(time.RFC3339), "finished_at": finished.Format(time.RFC3339)}),
		run("r4", "atlas", "starting", nil),
		run("r5", "atlas", "failed", map[string]any{"started_at": started.Format(time.RFC3339), "finished_at": finished.Format(time.RFC3339)}),
		run("r6", "atlas", "cancelled", map[string]any{"started_at": started.Format(time.RFC3339), "finished_at": finished.Format(time.RFC3339)}),
	))
	got, err := f.source.Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[domain.RunID]domain.RunStatus{"r1": domain.RunRunning, "r2": domain.RunCompleted, "r3": domain.RunLost, "r4": domain.RunPending, "r5": domain.RunFailed, "r6": domain.RunCancelled}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for _, s := range got {
		if s.Status != want[s.ID] {
			t.Errorf("%s: status %s, want %s", s.ID, s.Status, want[s.ID])
		}
		if s.Workflow != "deploy" || s.Project == "" || len(s.Steps) != 0 {
			t.Errorf("%s: %+v", s.ID, s)
		}
	}
	for _, s := range got {
		if !s.FromOperator {
			t.Errorf("%s does not say it comes from the operator", s.ID)
		}
	}
	if got[0].Project != "park" || !got[0].StartedAt.Equal(started) || !got[1].FinishedAt.Equal(finished) {
		t.Errorf("project or times: %+v %+v", got[0], got[1])
	}
}

func TestAQueuedRunStartsAtItsCreationTime(t *testing.T) {
	f := setup(t, list(run("q", "park", "queued", map[string]any{"queue_position": 1})))
	got, err := f.source.Snapshots(context.Background())
	if err != nil || len(got) != 1 || got[0].Status != domain.RunPending || !got[0].StartedAt.Equal(t0) {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestNoRunIsAnEmptyListNotAnError(t *testing.T) {
	f := setup(t, list())
	got, err := f.source.Snapshots(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestAnUnknownStateSkipsTheRunAndIsReportedOncePerValue(t *testing.T) {
	f := setup(t, list(run("a", "park", "paused", nil), run("b", "park", "paused", nil), run("c", "park", "running", nil)))
	for i := 0; i < 2; i++ {
		got, err := f.source.Snapshots(context.Background())
		if err != nil || len(got) != 1 || got[0].ID != "c" {
			t.Fatalf("got %+v, err %v", got, err)
		}
	}
	if n := strings.Count(f.logs.String(), "paused"); n != 1 {
		t.Fatalf("reported %d times:\n%s", n, f.logs)
	}
}

func TestAPlainHTTPAddressSendsNothing(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	token := filepath.Join(t.TempDir(), "token")
	writeToken(t, token, secret)
	_, err := operator.New(srv.URL, token, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).Snapshots(context.Background())
	var refused *operator.PlaintextRefusedError
	if !errors.As(err, &refused) || hits.Load() != 0 {
		t.Fatalf("err %v, hits %d", err, hits.Load())
	}
}

func TestTheTokenIsReadAgainAtEachSynchronization(t *testing.T) {
	var seen []string
	f := setup(t, nil)
	f.body = func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		list()(w, r)
	}
	_, _ = f.source.Snapshots(context.Background())
	writeToken(t, f.token, "rotated")
	_, _ = f.source.Snapshots(context.Background())
	if len(seen) != 2 || seen[0] != "Bearer "+secret || seen[1] != "Bearer rotated" {
		t.Fatalf("seen %v", seen)
	}
}

func TestARefusedTokenIsReportedWithoutBeingEchoed(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"code":"unauthorized","message":"bad %s"}}`, r.Header.Get("Authorization"))
	})
	_, err := f.source.Snapshots(context.Background())
	var refused *operator.RefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(f.logs.String(), secret) {
		t.Fatalf("token leaked: %v\n%s", err, f.logs)
	}
}

func TestNoRedirectIsFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	f := setup(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	_, err := f.source.Snapshots(context.Background())
	var notOperator *operator.NotOperatorError
	if !errors.As(err, &notOperator) || elsewhere.Load() != 0 {
		t.Fatalf("err %v, followed %d", err, elsewhere.Load())
	}
}

func TestAListBeyondTheLimitFailsInsteadOfBeingTruncated(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"runs":[],"pad":"`))
		_, _ = w.Write(bytes.Repeat([]byte("x"), 8<<20))
		_, _ = w.Write([]byte(`"}`))
	})
	_, err := f.source.Snapshots(context.Background())
	var tooLarge *operator.TooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestAnUnreachableOperatorIsATypedErrorWithItsCause(t *testing.T) {
	f := setup(t, list())
	f.srv.Close()
	_, err := f.source.Snapshots(context.Background())
	var unreachable *operator.UnreachableError
	if !errors.As(err, &unreachable) || unreachable.Cause == nil {
		t.Fatalf("err = %v", err)
	}
}

func TestAnAnswerThatIsNotTheOperatorAPI(t *testing.T) {
	for name, body := range map[string]string{"html": "<html></html>", "no runs": `{"executions":[]}`} {
		f := setup(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		_, err := f.source.Snapshots(context.Background())
		var notOperator *operator.NotOperatorError
		if !errors.As(err, &notOperator) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestAMissingTokenFileIsATypedError(t *testing.T) {
	f := setup(t, list())
	if err := os.Remove(f.token); err != nil {
		t.Fatal(err)
	}
	_, err := f.source.Snapshots(context.Background())
	var unreadable *operator.TokenUnreadableError
	if !errors.As(err, &unreadable) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

type failing struct{ err error }

func (f failing) Snapshots(context.Context) ([]domain.Snapshot, error) { return nil, f.err }

type fixed []domain.Snapshot

func (f fixed) Snapshots(context.Context) ([]domain.Snapshot, error) { return f, nil }

func TestADownOperatorLeavesTheOtherSourcesServingAndFailsWhenAllFail(t *testing.T) {
	f := setup(t, list())
	f.srv.Close()
	states := fixed{{ID: "u1", Status: domain.RunCompleted}}
	got, err := application.NewMergedSource(states, f.source).Snapshots(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	_, err = application.NewMergedSource(failing{errors.New("folder")}, f.source).Snapshots(context.Background())
	var unreachable *operator.UnreachableError
	if !errors.As(err, &unreachable) {
		t.Fatalf("err = %v", err)
	}
}

// The runs the fake serves are checked against the contract of the operator, so a change of api/operator/openapi.yaml
// that breaks what the source reads fails here.
func TestTheRunsServedByTheFakeMatchTheOperatorContract(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../../../api/operator/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	schema := doc.Components.Schemas["Run"].Value
	for _, state := range []string{"queued", "starting", "running", "completed", "failed", "cancelled", "lost"} {
		raw, _ := json.Marshal(run("r1", "park", state, nil))
		var value any
		_ = json.Unmarshal(raw, &value)
		if err := schema.VisitJSON(value); err != nil {
			t.Errorf("%s: %v", state, err)
		}
	}
	states := doc.Components.Schemas["State"].Value.Enum
	if len(states) != 7 {
		t.Fatalf("the operator states changed, update the translation table: %v", states)
	}
}

func TestTheCatalogDecidesWhichWorkflowsOfTheOperatorAreKnownAtEachReading(t *testing.T) {
	f := setup(t, list(
		run("r-ask", "park", "running", map[string]any{"workflow": "ask"}),
		run("r-other", "park", "running", map[string]any{"workflow": "other"}),
	))
	known := map[string]bool{"ask": true}
	f.source = operator.New(f.srv.URL, f.token, slog.New(slog.NewTextHandler(f.logs, nil)), operator.WithTLS(f.tlsConfig(t)),
		operator.WithWorkflows(func(workflow string) bool { return known[workflow] }))

	byRun := func() map[domain.RunID]bool {
		snaps, err := f.source.Snapshots(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		out := map[domain.RunID]bool{}
		for _, s := range snaps {
			out[s.ID] = s.WorkflowKnown
		}
		return out
	}

	got := byRun()
	if !got["r-ask"] || got["r-other"] {
		t.Errorf("known %v, want only r-ask", got)
	}

	known["other"] = true // its file appears
	delete(known, "ask")  // and the other disappears
	got = byRun()
	if got["r-ask"] || !got["r-other"] {
		t.Errorf("known after the change %v, want only r-other", got)
	}
}

func TestWithoutACatalogNoWorkflowOfTheOperatorIsKnown(t *testing.T) {
	f := setup(t, list(run("r1", "park", "running", map[string]any{"workflow": "ask"})))

	snaps, err := f.source.Snapshots(context.Background())

	if err != nil || len(snaps) != 1 || snaps[0].WorkflowKnown {
		t.Fatalf("snapshots %+v, %v: the workflow must not be known without a catalog", snaps, err)
	}
}

// tlsConfig trusts the fake operator, like setup does.
func (f *fixture) tlsConfig(t *testing.T) *tls.Config {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	return &tls.Config{RootCAs: pool}
}

func TestARunCarriesTheWarningsOfItsStackAndWhyItFailedBeforeAwf(t *testing.T) {
	f := setup(t, list(
		run("r1", "park", "queued", map[string]any{"warnings": []map[string]any{
			{"severity": "warning", "service": "db", "feature": "published_port", "reason": "the pod publishes no port", "detail": "5432:5432"},
		}}),
		run("r2", "park", "failed", map[string]any{"finished_at": t0.Format(time.RFC3339),
			"failure": map[string]any{"reason": "WorkspaceCloneFailed", "message": "The clone of https://forge.test/p.git at ab12cd3 failed"}}),
	))
	got, err := f.source.Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := domain.StackWarning{Service: "db", Feature: "published_port", Reason: "the pod publishes no port", Detail: "5432:5432"}
	if len(got[0].Warnings) != 1 || got[0].Warnings[0] != want {
		t.Errorf("warnings = %+v", got[0].Warnings)
	}
	if f := got[1].Failure; f == nil || f.Reason != "WorkspaceCloneFailed" || !strings.Contains(f.Message, "ab12cd3") {
		t.Errorf("failure = %+v", f)
	}
	if got[0].Failure != nil || len(got[1].Warnings) != 0 {
		t.Errorf("r1 failure = %+v, r2 warnings = %+v", got[0].Failure, got[1].Warnings)
	}
}

// With WithPlaintext, an http address is read: the docker engine of the operator serves its API in clear under Docker
// Compose.
func TestAPlainHTTPAddressIsReadWhenPlaintextIsAccepted(t *testing.T) {
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"runs":[]}`))
	}))
	defer srv.Close()
	token := filepath.Join(t.TempDir(), "token")
	writeToken(t, token, secret)
	_, err := operator.New(srv.URL, token, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), operator.WithPlaintext()).Snapshots(context.Background())
	if err != nil || auth.Load() != "Bearer "+secret {
		t.Fatalf("Snapshots = %v, authorization %v", err, auth.Load())
	}
}

func TestARunCarriesItsExitCodeItsTokensAndItsLostMessages(t *testing.T) {
	f := setup(t, list(
		run("done", "park", "completed", map[string]any{"finished_at": t0.Format(time.RFC3339), "exit_code": 0,
			"usage":         map[string]any{"total": 500, "breakdown": map[string]any{"input": 300, "output": 150, "cache": 50}},
			"lost_messages": map[string]any{"agent": 2}}),
		run("total", "park", "completed", map[string]any{"finished_at": t0.Format(time.RFC3339), "exit_code": 1,
			"usage": map[string]any{"total": 500, "breakdown": "unknown"}}),
		run("live", "park", "running", nil),
	))
	got, err := f.source.Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c := got[0].ExitCode; c == nil || *c != 0 {
		t.Errorf("exit code = %v", c)
	}
	if u := got[0].Usage; u == nil || *u != (domain.Usage{Total: 500, Input: 300, Output: 150, Cache: 50, BreakdownKnown: true}) {
		t.Errorf("usage = %+v", u)
	}
	if got[0].LostMessages["agent"] != 2 {
		t.Errorf("lost = %+v", got[0].LostMessages)
	}
	if u := got[1].Usage; u == nil || *u != (domain.Usage{Total: 500}) {
		t.Errorf("total only = %+v", u)
	}
	if got[2].ExitCode != nil || got[2].LostMessages != nil {
		t.Errorf("live run = %v, %v", got[2].ExitCode, got[2].LostMessages)
	}
}

// withSteps serves the list of runs, and their details with the steps given per run; it counts the readings of each detail.
func withSteps(reads map[string]*atomic.Int32, steps map[string][]any, runs ...map[string]any) func(http.ResponseWriter, *http.Request) {
	listing := list(runs...)
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := strings.CutPrefix(r.URL.Path, "/v1/runs/")
		if !ok {
			listing(w, r)
			return
		}
		if reads[id] == nil {
			reads[id] = &atomic.Int32{}
		}
		reads[id].Add(1)
		for _, run := range runs {
			if run["id"] == id {
				detail := map[string]any{"steps": steps[id]}
				for k, v := range run {
					detail[k] = v
				}
				_ = json.NewEncoder(w).Encode(detail)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}
}

// Spec operator-source, « Lecture des étapes d'un run de l'opérateur ».
func TestTheStepsOfARunAreReadInItsDetailOnceItIsOver(t *testing.T) {
	started, finished := t0.Add(time.Minute), t0.Add(2*time.Minute)
	times := map[string]any{"started_at": started.Format(time.RFC3339), "finished_at": finished.Format(time.RFC3339)}
	reads := map[string]*atomic.Int32{}
	steps := map[string][]any{
		"done": {
			map[string]any{"name": "plan", "status": "completed", "started_at": "2026-10-28T09:01:00.5Z", "finished_at": "2026-10-28T09:01:10Z"},
			map[string]any{"name": "check/lint", "status": "failed", "started_at": "2026-10-28T09:01:10Z", "finished_at": "2026-10-28T09:01:20Z"},
		},
		"live": {map[string]any{"name": "build", "status": "running", "started_at": "2026-10-28T09:01:00Z", "finished_at": nil}},
	}
	f := setup(t, withSteps(reads, steps,
		run("done", "park", "completed", times),
		run("live", "park", "running", map[string]any{"started_at": started.Format(time.RFC3339)}),
		run("wait", "park", "queued", nil),
	))

	var got []domain.Snapshot
	for range 2 {
		var err error
		if got, err = f.source.Snapshots(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	byID := map[domain.RunID]domain.Snapshot{}
	for _, s := range got {
		byID[s.ID] = s
	}
	want := []domain.Step{
		{Name: "plan", Status: domain.StepCompleted, StartedAt: t0.Add(time.Minute + 500*time.Millisecond), FinishedAt: t0.Add(time.Minute + 10*time.Second)},
		{Name: "check/lint", Status: domain.StepFailed, StartedAt: t0.Add(time.Minute + 10*time.Second), FinishedAt: t0.Add(time.Minute + 20*time.Second)},
	}
	if done := byID["done"]; len(done.Steps) != 2 || done.Steps[0] != want[0] || done.Steps[1] != want[1] || !done.ExactTimes {
		t.Errorf("steps of done: %+v (exact %v)", done.Steps, done.ExactTimes)
	}
	if live := byID["live"]; len(live.Steps) != 1 || live.Steps[0].Status != domain.StepRunning || !live.Steps[0].FinishedAt.IsZero() {
		t.Errorf("steps of live: %+v", live.Steps)
	}
	if n := reads["done"].Load(); n != 1 {
		t.Errorf("the detail of a run that is over was read %d times, want once", n)
	}
	if n := reads["live"].Load(); n != 2 {
		t.Errorf("the detail of a running run was read %d times in two synchronizations", n)
	}
	if reads["wait"] != nil {
		t.Errorf("the detail of a queued run was read")
	}
}

func TestADetailThatFailsLeavesTheRunWithoutStepsAndIsReadAgain(t *testing.T) {
	finished := t0.Add(2 * time.Minute)
	reads := 0
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/runs/broken" {
			reads++
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		list(
			run("broken", "park", "completed", map[string]any{"started_at": t0.Format(time.RFC3339), "finished_at": finished.Format(time.RFC3339)}),
			run("other", "park", "completed", map[string]any{"started_at": t0.Format(time.RFC3339), "finished_at": finished.Format(time.RFC3339)}),
		)(w, r)
	})

	for range 2 {
		got, err := f.source.Snapshots(context.Background())
		if err != nil || len(got) != 2 || len(got[0].Steps) != 0 {
			t.Fatalf("got %+v, err %v", got, err)
		}
	}
	if reads != 2 {
		t.Errorf("the failed detail was read %d times in two synchronizations, want 2", reads)
	}
	if n := strings.Count(f.logs.String(), "steps of a run could not be read"); n != 1 {
		t.Errorf("the failure was logged %d times, want once:\n%s", n, f.logs.String())
	}
}

// Spec operator-source, « Lecture de la demande et de la reprise d'un run ».
func TestARunCarriesTheTimeOfItsRequestAndTheRunItResumes(t *testing.T) {
	started := t0.Add(time.Minute)
	f := setup(t, list(
		run("r2", "park", "running", map[string]any{"started_at": started.Format(time.RFC3339), "resumes": map[string]any{"run": "r1", "from": "check"}}),
		run("r3", "park", "queued", nil),
	))
	got, err := f.source.Snapshots(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if !got[0].RequestedAt.Equal(t0) || got[0].Resumes == nil || *got[0].Resumes != (domain.Resume{Run: "r1", From: "check"}) {
		t.Errorf("r2: requested %v, resumes %+v", got[0].RequestedAt, got[0].Resumes)
	}
	if !got[1].RequestedAt.Equal(t0) || got[1].Resumes != nil {
		t.Errorf("r3: requested %v, resumes %+v", got[1].RequestedAt, got[1].Resumes)
	}
}

// The runs context knows a step by its name: a step that ran again gets its rank, so that its second execution is not taken
// for a change of the first one.
func TestAStepThatRanAgainIsNamedWithItsRank(t *testing.T) {
	finished := t0.Add(2 * time.Minute)
	steps := map[string][]any{"r": {
		map[string]any{"name": "retry", "status": "failed", "started_at": "2026-10-28T09:01:00Z", "finished_at": "2026-10-28T09:01:10Z"},
		map[string]any{"name": "retry", "status": "completed", "started_at": "2026-10-28T09:01:10Z", "finished_at": "2026-10-28T09:01:20Z"},
	}}
	f := setup(t, withSteps(map[string]*atomic.Int32{}, steps, run("r", "park", "completed", map[string]any{"started_at": t0.Format(time.RFC3339), "finished_at": finished.Format(time.RFC3339)})))
	got, err := f.source.Snapshots(context.Background())
	if err != nil || len(got) != 1 || len(got[0].Steps) != 2 || got[0].Steps[0].Name != "retry" || got[0].Steps[1].Name != "retry #2" {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

// Spec operator-source « Push et sortie des étapes d'un run de l'opérateur ».
func TestARunCarriesItsPushAndTheOutputOfItsFailedSteps(t *testing.T) {
	finished := t0.Add(2 * time.Minute)
	reads := map[string]*atomic.Int32{}
	steps := map[string][]any{"r1": {map[string]any{"name": "init", "status": "failed", "started_at": "2026-10-28T09:01:00Z", "finished_at": "2026-10-28T09:01:10Z", "output": "Invalid input\n"}}}
	f := setup(t, withSteps(reads, steps, run("r1", "park", "failed", map[string]any{"finished_at": finished.Format(time.RFC3339),
		"push": map[string]any{"status": "rejected", "branch": "feature/y", "commit": "ab12", "message": "fetch first"}})))
	got, err := f.source.Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p := got[0].Push; p == nil || *p != (domain.Push{Status: "rejected", Branch: "feature/y", Commit: "ab12", Message: "fetch first"}) {
		t.Errorf("push = %+v", p)
	}
	if s := got[0].Steps; len(s) != 1 || s[0].Output != "Invalid input\n" {
		t.Errorf("steps = %+v", s)
	}
}

// Spec usage-collection, « Two models in one run », « Run on Kubernetes » and « Run on Docker ».
func TestARunCarriesItsUsageByModelAndItsReservation(t *testing.T) {
	f := setup(t, list(
		run("kube", "park", "completed", map[string]any{"finished_at": t0.Format(time.RFC3339),
			"usage_by_model": []any{
				map[string]any{"model": "claude-haiku-5-5", "tokens": map[string]any{"total": 40, "breakdown": "unknown"}},
				map[string]any{"model": "claude-sonnet-5-5", "tokens": map[string]any{"total": 300,
					"breakdown": map[string]any{"input": 200, "output": 80, "cache": 20}}},
			},
			"reserved": map[string]any{"cpu_millicores": 1000, "memory_bytes": 2147483648}}),
		run("docker", "park", "completed", map[string]any{"finished_at": t0.Format(time.RFC3339),
			"usage_by_model": []any{}, "reserved": nil}),
	))
	got, err := f.source.Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.ModelUsage{
		{Model: "claude-haiku-5-5", Usage: domain.Usage{Total: 40}},
		{Model: "claude-sonnet-5-5", Usage: domain.Usage{Total: 300, Input: 200, Output: 80, Cache: 20, BreakdownKnown: true}},
	}
	if !slices.Equal(got[0].UsageByModel, want) {
		t.Errorf("usage by model = %+v", got[0].UsageByModel)
	}
	if r := got[0].Reserved; r == nil || *r != (domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}) {
		t.Errorf("reserved = %+v", r)
	}
	if got[1].Reserved != nil || len(got[1].UsageByModel) != 0 {
		t.Errorf("docker run = %+v, %+v", got[1].Reserved, got[1].UsageByModel)
	}
}

func TestARunCarriesItsCancelCause(t *testing.T) {
	end := map[string]any{"finished_at": t0.Format(time.RFC3339)}
	with := func(cause string) map[string]any {
		return map[string]any{"finished_at": t0.Format(time.RFC3339), "cancellation": map[string]any{"cause": cause}}
	}
	f := setup(t, list(
		run("budget", "park", "cancelled", with("budget")),
		run("requested", "park", "cancelled", with("requested")),
		run("old", "park", "cancelled", end),
		run("done", "park", "completed", end),
	))
	got, err := f.source.Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[domain.RunID]string{"budget": "budget", "requested": "requested", "old": "", "done": ""}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for _, s := range got {
		if s.CancelCause != want[s.ID] {
			t.Errorf("%s: cancel cause %q, want %q", s.ID, s.CancelCause, want[s.ID])
		}
	}
}
