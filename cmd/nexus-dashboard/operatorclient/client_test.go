package operatorclient_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/operatorclient"
	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
)

var t0 = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

// operator is the real HTTP handler of the operator over a minimal application: the client is tested against the contract it
// calls, not against a copy of it.
type operator struct {
	mu        sync.Mutex
	runs      map[domain.RunID]*domain.Run
	requested []application.RequestRun
	cancelled []domain.RunID
}

func (o *operator) Request(_ context.Context, req application.RequestRun) (application.View, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.requested = append(o.requested, req)
	if req.Stack != nil { // the stub checks the shape of a stack as the operator does, so a refusal reaches the client
		if err := req.Stack.Validate(); err != nil {
			return application.View{}, err
		}
	}
	var run *domain.Run
	var err error
	id := domain.RunID("run-9")
	if req.Resume != nil {
		run, err = domain.RequestResume(id, req.Project, req.Workflow, req.Inputs.Names(), *req.Resume, t0)
	} else {
		run, err = domain.Request(id, req.Project, req.Workflow, req.Inputs.Names(), t0)
	}
	return application.View{Run: run}, err
}

func (o *operator) Cancel(_ context.Context, id domain.RunID) (application.View, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cancelled = append(o.cancelled, id)
	return application.View{Run: o.runs[id]}, nil
}

func (o *operator) Get(_ context.Context, id domain.RunID) (application.Detail, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	run, ok := o.runs[id]
	if !ok {
		return application.Detail{}, &application.RunNotFoundError{Run: id}
	}
	return application.Detail{View: application.View{Run: run}, Usage: application.RunUsage{BreakdownKnown: true}}, nil
}

func (o *operator) List(context.Context, application.ListFilter) ([]application.Detail, error) {
	return nil, nil
}

func (o *operator) Consumption(context.Context, domain.UsageQuery) ([]domain.Bucket, error) {
	return nil, nil
}

func (o *operator) CheckStack(context.Context, domain.ProjectID, domain.Stack) (application.StackReport, error) {
	return application.StackReport{}, nil
}

func (*operator) Budget(context.Context, domain.ProjectID) (application.BudgetView, error) {
	return application.BudgetView{}, nil
}

func (*operator) Budgets(context.Context) ([]application.BudgetEntry, error) { return nil, nil }

func (*operator) SetCaps(context.Context, domain.ProjectID, domain.Caps, string) (application.BudgetView, error) {
	return application.BudgetView{}, nil
}

func rig(t *testing.T) (*operatorclient.Client, *operator) {
	t.Helper()
	run, err := domain.Request("run-1", "p", "factory/ask", []string{"reponse_1"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	op := &operator{runs: map[domain.RunID]*domain.Run{"run-1": run}}
	srv := httptest.NewServer(httpapi.NewHandler(op, httpapi.BearerToken("operator-token"), httpapi.Options{}))
	t.Cleanup(srv.Close)
	return &operatorclient.Client{BaseURL: srv.URL, Token: "operator-token"}, op
}

func TestARunIsReadWithItsProjectItsWorkflowAndItsState(t *testing.T) {
	c, _ := rig(t)

	info, found, err := c.Run(context.Background(), "run-1")

	if err != nil || !found || !reflect.DeepEqual(info, wiring.RunInfo{ID: "run-1", Project: "p", Workflow: "factory/ask", State: "queued"}) {
		t.Fatalf("%+v, %v, %v", info, found, err)
	}
	if _, found, err := c.Run(context.Background(), "nope"); found || err != nil {
		t.Errorf("run inconnu : %v, %v", found, err)
	}
}

func TestAResumeIsSubmittedWithItsPredecessorItsStepAndTheAnswer(t *testing.T) {
	c, op := rig(t)

	info, err := c.Resume(context.Background(), wiring.ResumeRequest{
		Project: "p", Workflow: "factory/ask", Predecessor: "run-1", From: "decide", Inputs: map[string]string{"reponse_1": "A"},
	})

	if err != nil || info.ID != "run-9" || len(op.requested) != 1 {
		t.Fatalf("%+v, %v, demandes %d", info, err, len(op.requested))
	}
	req := op.requested[0]
	if req.Resume == nil || req.Resume.Predecessor != "run-1" || req.Resume.From != "decide" || req.Inputs.Names()[0] != "reponse_1" || req.Project != "p" {
		t.Errorf("demande reçue : %+v", req)
	}
}

func TestARunIsCancelled(t *testing.T) {
	c, op := rig(t)

	if err := c.Cancel(context.Background(), "run-1"); err != nil || len(op.cancelled) != 1 || op.cancelled[0] != "run-1" {
		t.Fatalf("erreur %v, annulés %v", err, op.cancelled)
	}
}

func TestAWrongTokenIsARefusalThatDoesNotShowTheToken(t *testing.T) {
	c, _ := rig(t)
	c.Token = "wrong-token"

	_, _, err := c.Run(context.Background(), "run-1")

	var status *operatorclient.StatusError
	if !errors.As(err, &status) || status.HTTPStatus != http.StatusUnauthorized {
		t.Fatalf("erreur : %v", err)
	}
	if got := err.Error(); got == "" || contains(got, "wrong-token") {
		t.Errorf("le message montre le jeton : %q", got)
	}
}

func TestAnUnreachableOperatorIsATypedErrorWithItsCause(t *testing.T) {
	c := &operatorclient.Client{BaseURL: "http://127.0.0.1:1", Token: "t"}

	_, _, err := c.Run(context.Background(), "run-1")

	var req *operatorclient.RequestError
	if !errors.As(err, &req) || req.Err == nil {
		t.Fatalf("erreur : %v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestARunIsSubmittedWithItsProjectItsWorkflowAndItsInputs(t *testing.T) {
	c, op := rig(t)

	info, err := c.Submit(context.Background(), wiring.SubmitRequest{Project: "p", Workflow: "factory/ask", Inputs: map[string]string{"a": "1"}})

	if err != nil || info.ID != "run-9" || len(op.requested) != 1 {
		t.Fatalf("%+v, %v, demandes %d", info, err, len(op.requested))
	}
	if req := op.requested[0]; req.Project != "p" || req.Workflow != "factory/ask" || req.Resume != nil || req.Inputs.Names()[0] != "a" {
		t.Errorf("demande reçue : %+v", req)
	}
}

func TestASubmissionCarriesTheStackAndALaterRefusalCarriesTheReasonOfTheOperator(t *testing.T) {
	c, op := rig(t)
	stack := &wiring.Stack{
		Compose: []string{"compose.yaml"}, Files: map[string]string{"compose.yaml": "services: {}"}, Profiles: []string{"ci"}, AllowRoot: []string{"db"},
		Repository: wiring.StackRepository{URL: "https://forge.test/p.git", Ref: "ab12cd3"}, Image: "localhost:32000/p/runner-php:1",
	}
	if _, err := c.Submit(context.Background(), wiring.SubmitRequest{Project: "p", Workflow: "w", Stack: stack}); err != nil {
		t.Fatal(err)
	}
	got := op.requested[0].Stack
	if got == nil || got.Compose[0] != "compose.yaml" || got.Files["compose.yaml"] != "services: {}" || got.Profiles[0] != "ci" ||
		got.AllowRoot[0] != "db" || got.Repository.URL != "https://forge.test/p.git" || got.Repository.Ref != "ab12cd3" || got.Image != "localhost:32000/p/runner-php:1" {
		t.Errorf("the operator received %+v", got)
	}

	bad := &wiring.Stack{Compose: []string{"missing.yaml"}, Files: map[string]string{}, Repository: stack.Repository}
	_, err := c.Submit(context.Background(), wiring.SubmitRequest{Project: "p", Workflow: "w", Stack: bad})
	var status *operatorclient.StatusError
	if !errors.As(err, &status) || status.HTTPStatus != 422 || status.Code == "" {
		t.Fatalf("err = %v, want a 422 carrying the code of the operator", err)
	}
}

// The message of a refusal stays fixed; a log shows what the operator said of it, from the fields of the error.
func TestARefusalShowsInALogWhatTheOperatorSaid(t *testing.T) {
	var buf bytes.Buffer
	err := &operatorclient.StatusError{HTTPStatus: 422, Code: "stack_refused", Title: "Stack refused", Hint: "the service db mounts a host path"}
	slog.New(slog.NewTextHandler(&buf, nil)).Warn("refused", "cause", err)
	for _, want := range []string{"422", "stack_refused", "Stack refused", "the service db mounts a host path"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("%q manque au journal : %s", want, buf.String())
		}
	}
}

// Spec dashboard-api « Refus de l'opérateur dans le document de problème » : l'erreur rend ce que l'opérateur a dit, pour
// la personne, et une reprise refusée le lit aussi.
func TestARefusalOfAResumeCarriesWhatTheOperatorSaid(t *testing.T) {
	c, _ := rig(t)
	_, err := c.Resume(context.Background(), wiring.ResumeRequest{Project: "p", Workflow: "w", Predecessor: "", From: "x"})
	var status *operatorclient.StatusError
	if !errors.As(err, &status) || status.Code == "" {
		t.Fatalf("err = %v, want the code of the operator", err)
	}
	code, title, hint := status.Refusal()
	if code != status.Code || title != status.Title || hint != status.Hint {
		t.Errorf("Refusal() = %q %q %q", code, title, hint)
	}
}

// Spec project-items « Item donné » : la réponse 201 de POST /runs porte le run de l'opérateur. Submit garde le corps de la
// réponse 201 de l'opérateur, octet pour octet, pour que le tableau de bord le rende sans le recomposer.
func TestASubmissionKeepsTheBodyOfTheAnswerOfTheOperatorByteForByte(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/susan/examples/run.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(doc)
	}))
	t.Cleanup(srv.Close)
	c := &operatorclient.Client{BaseURL: srv.URL, Token: "operator-token"}

	info, err := c.Submit(context.Background(), wiring.SubmitRequest{Project: "nexus-dashboard", Workflow: "factory/apply-change"})

	if err != nil || info.ID != "wr-7f3a" {
		t.Fatalf("%+v, %v", info, err)
	}
	if !bytes.Equal(info.Document, doc) {
		t.Errorf("Document = %q, want the body of the operator %q", info.Document, doc)
	}
}

// answering is an operator that answers every call with status.
func answering(t *testing.T, status int) *operatorclient.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	t.Cleanup(srv.Close)
	return &operatorclient.Client{BaseURL: srv.URL, Token: "t"}
}

func TestCancelRunMapsTheOperatorAnswers(t *testing.T) {
	t.Run("an accepted cancellation gives no error", func(t *testing.T) {
		if err := answering(t, http.StatusOK).CancelRun(context.Background(), "r1"); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
	})

	cases := []struct {
		name   string
		status int
		as     func(error) (projdomain.RunID, error, bool)
	}{
		{"a run unknown to the operator gives RunNotFoundError", http.StatusNotFound, func(err error) (projdomain.RunID, error, bool) {
			var e *projapp.RunNotFoundError
			if !errors.As(err, &e) {
				return "", nil, false
			}
			return e.Run, e.Unwrap(), true
		}},
		{"an ended run gives RunFinishedError", http.StatusConflict, func(err error) (projdomain.RunID, error, bool) {
			var e *projapp.RunFinishedError
			if !errors.As(err, &e) {
				return "", nil, false
			}
			return e.Run, e.Unwrap(), true
		}},
		{"an unavailable operator gives OperatorUnreachableError", http.StatusServiceUnavailable, func(err error) (projdomain.RunID, error, bool) {
			var e *projapp.OperatorUnreachableError
			if !errors.As(err, &e) {
				return "", nil, false
			}
			return e.Run, e.Unwrap(), true
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := answering(t, tc.status).CancelRun(context.Background(), "r1")

			run, cause, ok := tc.as(err)
			if !ok {
				t.Fatalf("err = %v (%T), want the error of the projects application for %d", err, err, tc.status)
			}
			var status *operatorclient.StatusError
			if run != "r1" || !errors.As(cause, &status) || status.HTTPStatus != tc.status {
				t.Errorf("run = %q, cause = %v (%T), want r1 and a *StatusError %d", run, cause, cause, tc.status)
			}
		})
	}

	t.Run("a closed operator gives OperatorUnreachableError with the failed call as cause", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		c := &operatorclient.Client{BaseURL: srv.URL, Token: "t"}

		err := c.CancelRun(context.Background(), "r1")

		var e *projapp.OperatorUnreachableError
		if !errors.As(err, &e) {
			t.Fatalf("err = %v (%T), want *OperatorUnreachableError", err, err)
		}
		if _, ok := e.Unwrap().(*operatorclient.RequestError); !ok || e.Run != "r1" {
			t.Errorf("run = %q, cause = %v (%T), want r1 and a *RequestError", e.Run, e.Unwrap(), e.Unwrap())
		}
	})

	t.Run("another refusal stays a StatusError", func(t *testing.T) {
		err := answering(t, http.StatusBadRequest).CancelRun(context.Background(), "r1")

		var status *operatorclient.StatusError
		if !errors.As(err, &status) || status.HTTPStatus != http.StatusBadRequest {
			t.Fatalf("err = %v (%T), want a *StatusError 400", err, err)
		}
		var notFound *projapp.RunNotFoundError
		var finished *projapp.RunFinishedError
		var unreachable *projapp.OperatorUnreachableError
		if errors.As(err, &notFound) || errors.As(err, &finished) || errors.As(err, &unreachable) {
			t.Errorf("err = %v (%T), want no error of the projects application", err, err)
		}
	})
}

func TestCancelKeepsItsErrors(t *testing.T) {
	err := answering(t, http.StatusNotFound).Cancel(context.Background(), "r1")

	var status *operatorclient.StatusError
	if !errors.As(err, &status) || status.HTTPStatus != http.StatusNotFound {
		t.Fatalf("err = %v (%T), want a *StatusError 404", err, err)
	}
	var notFound *projapp.RunNotFoundError
	var finished *projapp.RunFinishedError
	var unreachable *projapp.OperatorUnreachableError
	if errors.As(err, &notFound) || errors.As(err, &finished) || errors.As(err, &unreachable) {
		t.Errorf("err = %v (%T), want no error of the projects application", err, err)
	}
}

// received is the request the operator stub saw: method, path and Authorization header.
type received struct {
	mu                  sync.Mutex
	method, path, token string
}

func (r *received) get() (method, path, token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.method, r.path, r.token
}

// projectsServer answers with a fixed status and body, and keeps the request it received.
func projectsServer(t *testing.T, status int, body string) (*operatorclient.Client, *received) {
	t.Helper()
	got := &received{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.mu.Lock()
		got.method, got.path, got.token = r.Method, r.URL.Path, r.Header.Get("Authorization")
		got.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &operatorclient.Client{BaseURL: srv.URL, Token: "operator-token"}, got
}

// Scenario « List on the cluster », read by the dashboard: the client gives each project with its repository.
func TestProjectsReadsTheList(t *testing.T) {
	c, got := projectsServer(t, http.StatusOK,
		`{"projects":[{"name":"app","repository":"github.com:org/app"},{"name":"park","repository":"gplanchat/park-app"}]}`)

	list, err := c.Projects(context.Background())

	if err != nil {
		t.Fatalf("erreur : %v", err)
	}
	want := []projapp.ProjectRepository{{Project: "app", Repository: "github.com:org/app"}, {Project: "park", Repository: "gplanchat/park-app"}}
	if !reflect.DeepEqual(list, want) {
		t.Errorf("liste = %+v, attendu %+v", list, want)
	}
	method, path, auth := got.get()
	if method != http.MethodGet || path != "/v1/projects" {
		t.Errorf("requête = %s %s", method, path)
	}
	if auth != "Bearer operator-token" {
		t.Errorf("Authorization = %q", auth)
	}
}

// Spec branch-merge « Gate account on the forge »: the dashboard reads which projects are gated from the list of the operator.
func TestProjectsGated(t *testing.T) {
	c, _ := projectsServer(t, http.StatusOK,
		`{"projects":[{"name":"susan","repository":"heysusan/susan-dev","gated":true},{"name":"gladia","repository":"heysusan/gladia"}]}`)

	list, err := c.Projects(context.Background())

	if err != nil {
		t.Fatalf("erreur : %v", err)
	}
	want := []projapp.ProjectRepository{
		{Project: "susan", Repository: "heysusan/susan-dev", Gated: true},
		{Project: "gladia", Repository: "heysusan/gladia"},
	}
	if !reflect.DeepEqual(list, want) {
		t.Errorf("liste = %+v, attendu %+v", list, want)
	}
}

// Scenario « Token missing »: the refusal of the operator reaches the dashboard as a *StatusError with its code.
func TestProjectsRefusalIsAStatusError(t *testing.T) {
	c, _ := projectsServer(t, http.StatusUnauthorized,
		`{"error":{"code":"unauthorized","title":"Accès refusé","hint":"Vérifiez le jeton."}}`)

	list, err := c.Projects(context.Background())

	var status *operatorclient.StatusError
	if !errors.As(err, &status) || status.HTTPStatus != http.StatusUnauthorized || status.Code != "unauthorized" {
		t.Fatalf("liste %+v, erreur : %v", list, err)
	}
	if list != nil {
		t.Errorf("liste = %+v, attendu aucune", list)
	}
}

// An answer that is not the document of the contract is a *DecodeError.
func TestProjectsUnreadableAnswer(t *testing.T) {
	c, _ := projectsServer(t, http.StatusOK, `{`)

	list, err := c.Projects(context.Background())

	var decode *operatorclient.DecodeError
	if !errors.As(err, &decode) || decode.Err == nil {
		t.Fatalf("liste %+v, erreur : %v", list, err)
	}
}

// A resumed run needs its clone, its push and the key of the model as the first run did: the resume carries the stack, and the
// operator takes both in one body.
func TestAResumeCarriesTheStackOfTheProject(t *testing.T) {
	c, op := rig(t)
	stack := &wiring.Stack{
		Compose: []string{"compose.yaml"}, Files: map[string]string{"compose.yaml": "services: {}"},
		Repository: wiring.StackRepository{URL: "https://forge.test/p.git", Ref: "ab12cd3"}, Image: "localhost:32000/p/runner-flow:1",
	}
	_, err := c.Resume(context.Background(), wiring.ResumeRequest{
		Project: "p", Workflow: "openspec-tdd/flow-review", Predecessor: "run-1", From: "check", Inputs: map[string]string{"egm_decision": "proceed"}, Stack: stack,
	})
	if err != nil || len(op.requested) != 1 {
		t.Fatalf("err %v, requests %d", err, len(op.requested))
	}
	req := op.requested[0]
	if req.Resume == nil || req.Resume.Predecessor != "run-1" || req.Stack == nil || req.Stack.Repository.Ref != "ab12cd3" ||
		req.Stack.Compose[0] != "compose.yaml" || req.Stack.Image != "localhost:32000/p/runner-flow:1" {
		t.Errorf("the operator received %+v", req)
	}
}

// budgetServer answers every call with a fixed status and body, and keeps the method, the path and the body it received.
type budgetCall struct {
	mu                 sync.Mutex
	method, path, body string
}

func budgetServer(t *testing.T, status int, body string) (*operatorclient.Client, *budgetCall) {
	t.Helper()
	got := &budgetCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got.mu.Lock()
		got.method, got.path, got.body = r.Method, r.URL.Path, string(raw)
		got.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &operatorclient.Client{BaseURL: srv.URL, Token: "operator-token"}, got
}

func (b *budgetCall) get() (method, path, body string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.method, b.path, b.body
}

const acmeBudget = `{"project":"acme","month_end":"2026-12-01T00:00:00Z",
"tokens":{"spent":900,"cap":1000,"remaining":100,"share":90,"state":"warning"},
"euros":{"spent":0,"cap":null,"remaining":0,"share":0,"state":"unset"},
"cancelled_runs":["run-3"],
"history":[{"at":"2026-11-20T10:00:00Z","author":"local","kind":"tokens","old":null,"new":1000}]}`

func u64(n uint64) *uint64 { return &n }

// Scenario « Reading a budget »: the client reads the budget of a project, and SetCaps sends the caps and the author it is given.
func TestBudgetRoundTrip(t *testing.T) {
	want := projapp.BudgetReading{
		Project: "acme", MonthEnd: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Tokens:        projapp.CapReading{Spent: 900, Cap: u64(1000), Remaining: 100, Share: 90, State: "warning"},
		Euros:         projapp.CapReading{State: "unset"},
		CancelledRuns: []string{"run-3"},
		History:       []projapp.CapChange{{At: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC), Author: "local", Kind: "tokens", New: u64(1000)}},
	}

	t.Run("Get reads the budget of a project", func(t *testing.T) {
		c, got := budgetServer(t, http.StatusOK, acmeBudget)

		reading, err := c.Get(context.Background(), "acme")

		if err != nil || !reflect.DeepEqual(reading, want) {
			t.Fatalf("reading = %+v, %v, want %+v", reading, err, want)
		}
		if method, path, _ := got.get(); method != http.MethodGet || path != "/v1/projects/acme/budget" {
			t.Errorf("request = %s %s", method, path)
		}
	})

	t.Run("SetCaps sends the caps and the author passed as argument", func(t *testing.T) {
		c, got := budgetServer(t, http.StatusOK, acmeBudget)

		reading, err := c.SetCaps(context.Background(), "acme", projapp.CapsUpdate{Tokens: u64(1000), EurosMicros: u64(5_000_000)}, "local")

		if err != nil || !reflect.DeepEqual(reading, want) {
			t.Fatalf("reading = %+v, %v, want %+v", reading, err, want)
		}
		method, path, raw := got.get()
		if method != http.MethodPut || path != "/v1/projects/acme/budget" {
			t.Errorf("request = %s %s", method, path)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatalf("body %q: %v", raw, err)
		}
		if body["tokens"] != float64(1000) || body["euros_micros"] != float64(5_000_000) || body["author"] != "local" {
			t.Errorf("body = %s, want tokens 1000, euros_micros 5000000 and author local", raw)
		}
	})
}

// Scenario « List with an unreadable project »: the entry of acme carries the refusal of the operator, next to the reading of beta.
func TestBudgetListEntryWithAnError(t *testing.T) {
	c, got := budgetServer(t, http.StatusOK, `{"budgets":[
{"project":"acme","error":{"code":"budget_unreadable","title":"Dépense illisible","hint":"Réessayez dans une minute."}},
{"project":"beta","reading":`+strings.Replace(acmeBudget, `"project":"acme"`, `"project":"beta"`, 1)+`}]}`)

	list, err := c.List(context.Background())

	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v, want two entries", list, err)
	}
	if method, path, _ := got.get(); method != http.MethodGet || path != "/v1/budgets" {
		t.Errorf("request = %s %s", method, path)
	}
	acme, beta := list[0], list[1]
	wantRefusal := &projapp.Refusal{Code: "budget_unreadable", Title: "Dépense illisible", Hint: "Réessayez dans une minute."}
	if acme.Project != "acme" || acme.Reading != nil || !reflect.DeepEqual(acme.Refusal, wantRefusal) {
		t.Errorf("acme = %+v, want the refusal %+v and no reading", acme, wantRefusal)
	}
	if beta.Project != "beta" || beta.Refusal != nil || beta.Reading == nil || beta.Reading.Project != "beta" || beta.Reading.Tokens.Spent != 900 {
		t.Errorf("beta = %+v, want its reading and no refusal", beta)
	}
}

// Scenario « Cap of zero »: the 422 budget_invalid of the operator reaches the dashboard as a *StatusError with its status,
// its code, its title and its hint.
func TestBudgetRefusalKeptInStatusError(t *testing.T) {
	c, _ := budgetServer(t, http.StatusUnprocessableEntity,
		`{"error":{"code":"budget_invalid","title":"Plafond refusé","hint":"Saisissez un montant supérieur à zéro, ou laissez le champ vide."}}`)

	_, err := c.SetCaps(context.Background(), "acme", projapp.CapsUpdate{EurosMicros: u64(0)}, "local")

	var status *operatorclient.StatusError
	if !errors.As(err, &status) {
		t.Fatalf("err = %v (%T), want a *StatusError", err, err)
	}
	if status.Status() != http.StatusUnprocessableEntity || status.HTTPStatus != http.StatusUnprocessableEntity {
		t.Errorf("Status() = %d, HTTPStatus = %d, want 422", status.Status(), status.HTTPStatus)
	}
	code, title, hint := status.Refusal()
	if code != "budget_invalid" || title != "Plafond refusé" || hint != "Saisissez un montant supérieur à zéro, ou laissez le champ vide." {
		t.Errorf("Refusal() = %q %q %q", code, title, hint)
	}
}

// Scenario « Card of a confirmed item stopped for budget »: the run info carries the cause of the cancellation the operator gives.
func TestRunInfoCancelCause(t *testing.T) {
	c, op := rig(t)
	if _, err := op.runs["run-1"].Cancel(t0, domain.CancelBudget); err != nil {
		t.Fatal(err)
	}

	info, found, err := c.Run(context.Background(), "run-1")

	if err != nil || !found || info.State != "cancelled" || info.CancelCause != "budget" {
		t.Fatalf("info = %+v, %v, %v, want a cancelled run with the cause budget", info, found, err)
	}

	never, _ := domain.Request("run-2", "p", "factory/ask", nil, t0)
	op.runs["run-2"] = never
	if info, _, err := c.Run(context.Background(), "run-2"); err != nil || info.CancelCause != "" {
		t.Errorf("info = %+v, %v, want no cause for a run never cancelled", info, err)
	}
}

// mergeServer answers every call with status and the error document of the operator for code, and keeps the request it
// received. forgeStatus is the status of the forge that a forge_refused answer carries.
func mergeServer(t *testing.T, status int, code string, forgeStatus int) (*operatorclient.Client, *received) {
	t.Helper()
	body := `{"error":{"code":"` + code + `","title":"Refused","hint":"See the operator."}}`
	if forgeStatus != 0 {
		body = `{"error":{"code":"` + code + `","title":"Refused","hint":"See the operator.","status":` + strconv.Itoa(forgeStatus) + `}}`
	}
	return projectsServer(t, status, body)
}

// Spec branch-merge « Forge merge by the operator » and « Merge follow-up in the dashboard »: each refusal of the merge
// routes reaches the dashboard as the error of the projects application that the follow-up records, with the answer of
// the operator as its cause.
func TestMergeRequestCodes(t *testing.T) {
	statusCause := func(t *testing.T, err error, status int) {
		t.Helper()
		var cause *operatorclient.StatusError
		if !errors.As(err, &cause) || cause.HTTPStatus != status {
			t.Errorf("cause of %v = %v, want the *StatusError %d of the operator", err, cause, status)
		}
	}
	cases := []struct {
		name        string
		status      int
		code        string
		forgeStatus int
		check       func(t *testing.T, err error)
	}{
		{"409 not_fast_forward gives MainMovedError", 409, "not_fast_forward", 0, func(t *testing.T, err error) {
			var e *projapp.MainMovedError
			if !errors.As(err, &e) {
				t.Fatalf("err = %v (%T), want *MainMovedError", err, err)
			}
			statusCause(t, err, 409)
		}},
		{"409 head_moved gives BranchMovedError", 409, "head_moved", 0, func(t *testing.T, err error) {
			var e *projapp.BranchMovedError
			if !errors.As(err, &e) {
				t.Fatalf("err = %v (%T), want *BranchMovedError", err, err)
			}
			statusCause(t, err, 409)
		}},
		{"502 forge_refused gives MergeRefusedError with the status of the forge", 502, "forge_refused", 405, func(t *testing.T, err error) {
			var e *projapp.MergeRefusedError
			if !errors.As(err, &e) || e.Code != "forge_refused" || e.Status != 405 {
				t.Fatalf("err = %+v (%T), want *MergeRefusedError{forge_refused, 405}", err, err)
			}
			statusCause(t, err, 502)
		}},
		{"400 branch_not_mergeable gives MergeRefusedError with its code and status", 400, "branch_not_mergeable", 0, func(t *testing.T, err error) {
			var e *projapp.MergeRefusedError
			if !errors.As(err, &e) || e.Code != "branch_not_mergeable" || e.Status != 400 {
				t.Fatalf("err = %+v (%T), want *MergeRefusedError{branch_not_mergeable, 400}", err, err)
			}
			statusCause(t, err, 400)
		}},
		{"404 merge_request_not_found gives MergeRefusedError with its code and status", 404, "merge_request_not_found", 0, func(t *testing.T, err error) {
			var e *projapp.MergeRefusedError
			if !errors.As(err, &e) || e.Code != "merge_request_not_found" || e.Status != 404 {
				t.Fatalf("err = %+v (%T), want *MergeRefusedError{merge_request_not_found, 404}", err, err)
			}
			statusCause(t, err, 404)
		}},
		{"502 forge_unavailable gives ForgeUnavailableError for the project", 502, "forge_unavailable", 0, func(t *testing.T, err error) {
			var e *projapp.ForgeUnavailableError
			if !errors.As(err, &e) || e.Repository != "proj-a" {
				t.Fatalf("err = %+v (%T), want *ForgeUnavailableError{Repository: proj-a}", err, err)
			}
			statusCause(t, err, 502)
		}},
		{"502 merge_pending gives MergePendingError with the project and the number", 502, "merge_pending", 0, func(t *testing.T, err error) {
			var e *projapp.MergePendingError
			if !errors.As(err, &e) || e.Project != "proj-a" || e.Number != 7 {
				t.Fatalf("err = %+v (%T), want *MergePendingError{proj-a, 7}", err, err)
			}
			statusCause(t, err, 502)
		}},
		{"502 gate_not_configured gives GateNotConfiguredError", 502, "gate_not_configured", 0, func(t *testing.T, err error) {
			var e *projapp.GateNotConfiguredError
			if !errors.As(err, &e) {
				t.Fatalf("err = %v (%T), want *GateNotConfiguredError", err, err)
			}
			statusCause(t, err, 502)
		}},
		{"another answer gives OperatorUnreachableError", 500, "unreachable", 0, func(t *testing.T, err error) {
			var e *projapp.OperatorUnreachableError
			if !errors.As(err, &e) {
				t.Fatalf("err = %v (%T), want *OperatorUnreachableError", err, err)
			}
			statusCause(t, err, 500)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, got := mergeServer(t, tc.status, tc.code, tc.forgeStatus)

			_, err := c.MergeAt(context.Background(), "proj-a", 7, "m1")

			tc.check(t, err)
			if method, path, auth := got.get(); method != http.MethodPost || path != "/v1/projects/proj-a/merge-requests/7/merge" || auth != "Bearer operator-token" {
				t.Errorf("request = %s %s (%q), want POST /v1/projects/proj-a/merge-requests/7/merge with the token", method, path, auth)
			}
		})
	}

	t.Run("a failed call gives OperatorUnreachableError with the failed call as cause", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		c := &operatorclient.Client{BaseURL: srv.URL, Token: "t"}

		_, err := c.MergeAt(context.Background(), "proj-a", 7, "m1")

		var e *projapp.OperatorUnreachableError
		var cause *operatorclient.RequestError
		if !errors.As(err, &e) || !errors.As(err, &cause) {
			t.Fatalf("err = %v (%T), want *OperatorUnreachableError caused by a *RequestError", err, err)
		}
	})
}

// slowMergeServer answers each merge request route after delay: State not merged, Open the request 7, MergeAt the commit m1.
func slowMergeServer(t *testing.T, delay time.Duration) *operatorclient.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/merge-requests/state"):
			_, _ = w.Write([]byte(`{"merged":false,"mergedCommit":""}`))
		case strings.HasSuffix(r.URL.Path, "/merge"):
			_, _ = w.Write([]byte(`{"mergedCommit":"m1"}`))
		default:
			_, _ = w.Write([]byte(`{"number":7,"head":"m1"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return &operatorclient.Client{BaseURL: srv.URL, Token: "t", Timeout: 50 * time.Millisecond, MergeTimeout: 200 * time.Millisecond}
}

// Design D3: MergeAt waits for the operator longer than every other call, and each call is bounded by its own deadline.
func TestMergeRequestTimeout(t *testing.T) {
	unreachable := func(t *testing.T, err error) {
		t.Helper()
		var e *projapp.OperatorUnreachableError
		if !errors.As(err, &e) {
			t.Errorf("err = %v (%T), want *OperatorUnreachableError", err, err)
		}
	}

	t.Run("State and Open past Timeout give OperatorUnreachableError, MergeAt within MergeTimeout returns the merged commit", func(t *testing.T) {
		c := slowMergeServer(t, 100*time.Millisecond)

		_, _, err := c.State(context.Background(), "proj-a", "change/export-csv", "m1")
		unreachable(t, err)
		_, err = c.Open(context.Background(), "proj-a", "change/export-csv")
		unreachable(t, err)
		merged, err := c.MergeAt(context.Background(), "proj-a", 7, "m1")
		if err != nil || merged != "m1" {
			t.Errorf("MergeAt = %q, %v, want m1 and no error", merged, err)
		}
	})

	t.Run("MergeAt past MergeTimeout gives OperatorUnreachableError", func(t *testing.T) {
		c := slowMergeServer(t, 300*time.Millisecond)

		_, err := c.MergeAt(context.Background(), "proj-a", 7, "m1")

		unreachable(t, err)
	})
}

// Spec branch-merge « Merge follow-up in the dashboard » and « Integrity of the verified commit »: the run of the operator
// gives the push of the workspace, its message and the failed step, which decide the outcome of a merge.
func TestRunDetail(t *testing.T) {
	t.Run("a failed merge step and a pushed commit are read", func(t *testing.T) {
		c, _ := projectsServer(t, http.StatusOK, `{"id":"r1","project":"proj-a","workflow":"factory/merge-change","state":"failed",
			"push":{"status":"pushed","branch":"change/export-csv","commit":"m1"},
			"steps":[{"name":"head","status":"completed","started_at":null,"finished_at":null},
			         {"name":"merge","status":"failed","started_at":null,"finished_at":null}]}`)

		info, found, err := c.Run(context.Background(), "r1")

		if err != nil || !found {
			t.Fatalf("found %v, err %v", found, err)
		}
		if info.Push != (wiring.Push{Status: "pushed", Commit: "m1"}) || info.FailedStep != "merge" {
			t.Errorf("Push = %+v, FailedStep = %q, want {pushed m1} and merge", info.Push, info.FailedStep)
		}
	})

	t.Run("a push failed with tree_mismatch gives its message", func(t *testing.T) {
		c, _ := projectsServer(t, http.StatusOK, `{"id":"r1","project":"proj-a","workflow":"factory/merge-change","state":"completed",
			"push":{"status":"failed","branch":"change/export-csv","commit":"","message":"tree_mismatch: x"},"steps":[]}`)

		info, found, err := c.Run(context.Background(), "r1")

		if err != nil || !found {
			t.Fatalf("found %v, err %v", found, err)
		}
		if info.PushMessage != "tree_mismatch: x" || info.Push.Status != "failed" {
			t.Errorf("PushMessage = %q, Push = %+v, want tree_mismatch: x and failed", info.PushMessage, info.Push)
		}
	})

	t.Run("a push unchanged keeps its commit", func(t *testing.T) {
		c, _ := projectsServer(t, http.StatusOK, `{"id":"r1","project":"proj-a","workflow":"factory/merge-change","state":"completed",
			"push":{"status":"unchanged","branch":"change/export-csv","commit":"m1"},"steps":[]}`)

		info, found, err := c.Run(context.Background(), "r1")

		if err != nil || !found {
			t.Fatalf("found %v, err %v", found, err)
		}
		if info.Push != (wiring.Push{Status: "unchanged", Commit: "m1"}) {
			t.Errorf("Push = %+v, want {unchanged m1}", info.Push)
		}
	})
}
