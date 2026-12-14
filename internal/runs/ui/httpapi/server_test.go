package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/domain"
	"github.com/gplanchat/susan/internal/runs/infrastructure/memory"
	"github.com/gplanchat/susan/internal/runs/ui/httpapi"
)

var t0 = time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)

type fixture struct {
	handler http.Handler
	repo    application.RunRepository
	logs    *strings.Builder
}

// noWorkflows is a source that knows no server: the tests of the workflow route use their own.
type noWorkflows struct{}

func (noWorkflows) Definition(context.Context, string, string) (application.WorkflowDefinition, error) {
	return application.WorkflowDefinition{}, &application.ServerNotRegisteredError{}
}

type staticSource struct{ status application.SourceStatus }

func (s staticSource) Status() application.SourceStatus { return s.status }

func setup(t *testing.T, repo application.RunRepository, status application.SourceStatus) fixture {
	t.Helper()
	logs := &strings.Builder{}
	server := httpapi.NewServer(
		application.NewListRuns(repo), application.NewGetRun(repo), application.NewGetRunWorkflow(repo, noWorkflows{}), staticSource{status},
		func() time.Time { return t0.Add(10 * time.Minute) },
		slog.New(slog.NewTextHandler(logs, nil)),
	)
	return fixture{handler: server.Handler(), repo: repo, logs: logs}
}

func seeded(t *testing.T) *memory.Repository {
	t.Helper()
	repo := memory.NewRepository()
	for _, s := range []domain.Snapshot{
		{ID: "old", Workflow: "build", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Second),
			Steps: []domain.Step{{Name: "init", Status: domain.StepCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Second)}}},
		{ID: "mid", Workflow: "deploy", Status: domain.RunFailed, StartedAt: t0.Add(time.Minute), FinishedAt: t0.Add(2 * time.Minute),
			Steps: []domain.Step{
				{Name: "a", Status: domain.StepCompleted, StartedAt: t0.Add(time.Minute), FinishedAt: t0.Add(90 * time.Second)},
				{Name: "b", Status: domain.StepFailed, StartedAt: t0.Add(90 * time.Second), FinishedAt: t0.Add(2 * time.Minute)},
			}},
		{ID: "new", Workflow: "build", Status: domain.RunRunning, StartedAt: t0.Add(5 * time.Minute),
			Steps: []domain.Step{{Name: "init", Status: domain.StepRunning, StartedAt: t0.Add(5 * time.Minute)}}},
	} {
		run, err := domain.Open(s)
		if err != nil {
			t.Fatal(err)
		}
		_ = repo.Save(context.Background(), run)
	}
	return repo
}

func get(t *testing.T, h http.Handler, target string) (int, string, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	body, _ := io.ReadAll(rec.Body)
	return rec.Code, rec.Header().Get("Content-Type"), body
}

type page struct {
	Items []struct {
		ID         string  `json:"id"`
		Status     string  `json:"status"`
		DurationMs int64   `json:"durationMs"`
		FinishedAt *string `json:"finishedAt"`
	} `json:"items"`
	Total int `json:"total"`
}

func TestListsRunsMostRecentFirstAndMatchesTheContract(t *testing.T) {
	f := setup(t, seeded(t), application.SourceStatus{})
	code, ctype, body := get(t, f.handler, "/runs")

	if code != 200 || !strings.HasPrefix(ctype, "application/json") {
		t.Fatalf("%d %s", code, ctype)
	}
	assertMatches(t, runPage, body)
	var p page
	_ = json.Unmarshal(body, &p)
	if len(p.Items) != 3 || p.Items[0].ID != "new" || p.Items[2].ID != "old" || p.Total != 3 {
		t.Fatalf("page = %+v", p)
	}
	if p.Items[0].DurationMs != 5*60*1000 || p.Items[0].FinishedAt != nil {
		t.Fatalf("a running run lasts until the response time: %+v", p.Items[0])
	}
	if p.Items[2].DurationMs != 1000 {
		t.Fatalf("a finished run keeps its duration: %+v", p.Items[2])
	}
}

func TestFiltersByStatusAndWorkflow(t *testing.T) {
	f := setup(t, seeded(t), application.SourceStatus{})

	_, _, body := get(t, f.handler, "/runs?status=failed")
	var p page
	_ = json.Unmarshal(body, &p)
	if len(p.Items) != 1 || p.Items[0].ID != "mid" {
		t.Fatalf("by status = %+v", p)
	}
	_, _, body = get(t, f.handler, "/runs?workflow=build")
	p = page{}
	_ = json.Unmarshal(body, &p)
	if len(p.Items) != 2 {
		t.Fatalf("by workflow = %+v", p)
	}
}

func TestPaginatesWithTheTotalOfTheFilteredRuns(t *testing.T) {
	f := setup(t, seeded(t), application.SourceStatus{})
	_, _, body := get(t, f.handler, "/runs?limit=1&offset=1")
	var p page
	_ = json.Unmarshal(body, &p)
	if len(p.Items) != 1 || p.Items[0].ID != "mid" || p.Total != 3 {
		t.Fatalf("page = %+v", p)
	}
	assertMatches(t, runPage, body)
}

func TestRejectsInvalidParametersWithAProblem(t *testing.T) {
	f := setup(t, seeded(t), application.SourceStatus{})
	for _, target := range []string{"/runs?limit=0", "/runs?limit=201", "/runs?limit=abc", "/runs?offset=-1", "/runs?status=weird"} {
		code, ctype, body := get(t, f.handler, target)
		if code != 400 || !strings.HasPrefix(ctype, "application/problem+json") {
			t.Fatalf("%s: %d %s %s", target, code, ctype, body)
		}
		assertMatches(t, problem, body)
		if !strings.Contains(string(body), `"code":"invalid_request"`) {
			t.Fatalf("%s: %s", target, body)
		}
	}
}

func TestReturnsARunWithItsOrderedSteps(t *testing.T) {
	f := setup(t, seeded(t), application.SourceStatus{})
	code, _, body := get(t, f.handler, "/runs/mid")

	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	assertMatches(t, runDetail, body)
	var run struct {
		Steps []struct{ Name, Status string } `json:"steps"`
	}
	_ = json.Unmarshal(body, &run)
	if len(run.Steps) != 2 || run.Steps[0].Name != "a" || run.Steps[1].Status != "failed" {
		t.Fatalf("steps = %+v", run.Steps)
	}
}

func TestARunOfTheOperatorShowsTheWarningsOfItsStackAndWhyItFailedBeforeAwf(t *testing.T) {
	repo := memory.NewRepository()
	run, err := domain.Open(domain.Snapshot{ID: "op", Project: "park", FromOperator: true, Status: domain.RunFailed, StartedAt: t0, FinishedAt: t0,
		Warnings: []domain.StackWarning{{Service: "db", Feature: "published_port", Reason: "the pod publishes no port"}},
		Failure:  &domain.Failure{Reason: "WorkspaceCloneFailed", Message: "The clone of https://forge.test/p.git at ab12cd3 failed"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = repo.Save(context.Background(), run)
	f := setup(t, repo, application.SourceStatus{})

	code, _, body := get(t, f.handler, "/runs/op")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	assertMatches(t, runDetail, body)
	var got struct {
		Warnings []struct{ Service, Feature, Reason string } `json:"warnings"`
		Failure  *struct{ Reason, Message string }           `json:"failure"`
	}
	_ = json.Unmarshal(body, &got)
	if len(got.Warnings) != 1 || got.Warnings[0].Service != "db" || got.Warnings[0].Feature != "published_port" {
		t.Errorf("warnings = %+v", got.Warnings)
	}
	if got.Failure == nil || got.Failure.Reason != "WorkspaceCloneFailed" {
		t.Errorf("failure = %+v", got.Failure)
	}
	_, _, plain := get(t, setup(t, seeded(t), application.SourceStatus{}).handler, "/runs/mid")
	if strings.Contains(string(plain), "warnings") || strings.Contains(string(plain), "failure") {
		t.Errorf("a run without stack shows %s", plain)
	}
}

func TestAnUnknownRunIsA404ThatNamesNoInternals(t *testing.T) {
	f := setup(t, seeded(t), application.SourceStatus{})
	code, ctype, body := get(t, f.handler, "/runs/nope")

	if code != 404 || !strings.HasPrefix(ctype, "application/problem+json") {
		t.Fatalf("%d %s", code, ctype)
	}
	assertMatches(t, problem, body)
	if !strings.Contains(string(body), `"code":"run_not_found"`) || !strings.Contains(string(body), "GET /runs") {
		t.Fatalf("body = %s", body)
	}
}

func TestSourceStateBeforeAndAfterASync(t *testing.T) {
	down := setup(t, seeded(t), application.SourceStatus{})
	_, _, body := get(t, down.handler, "/source")
	assertMatches(t, source, body)
	if !strings.Contains(string(body), `"state":"unavailable"`) || !strings.Contains(string(body), `"lastSyncAt":null`) {
		t.Fatalf("body = %s", body)
	}

	up := setup(t, seeded(t), application.SourceStatus{Available: true, LastSyncAt: t0})
	_, _, body = get(t, up.handler, "/source")
	assertMatches(t, source, body)
	if !strings.Contains(string(body), `"state":"available"`) || !strings.Contains(string(body), "2026-10-13T09:00:00Z") {
		t.Fatalf("body = %s", body)
	}

	stale := setup(t, seeded(t), application.SourceStatus{Available: false, LastSyncAt: t0})
	_, _, body = get(t, stale.handler, "/source")
	if !strings.Contains(string(body), `"state":"unavailable"`) || !strings.Contains(string(body), "2026-10-13T09:00:00Z") {
		t.Fatalf("the last successful sync stays visible during an outage: %s", body)
	}
}

func TestSourceListsEachSourceWithItsState(t *testing.T) {
	f := setup(t, seeded(t), application.SourceStatus{Available: true, LastSyncAt: t0, Sources: []application.SourceEntry{
		{Name: "states", State: application.SourceAvailable, LastSyncAt: t0},
		{Name: "otlp", State: application.SourceDisabled},
	}})
	_, _, body := get(t, f.handler, "/source")
	assertMatches(t, source, body)
	for _, want := range []string{`"name":"states"`, `"name":"otlp"`, `"state":"disabled"`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
	_, _, body = get(t, setup(t, seeded(t), application.SourceStatus{}).handler, "/source")
	if !strings.Contains(string(body), `"sources":[]`) {
		t.Fatalf("an empty list is an empty array: %s", body)
	}
}

type brokenRepo struct{ application.RunRepository }

func (brokenRepo) All(context.Context) ([]*domain.Run, error) {
	return nil, context.DeadlineExceeded
}

func TestAnInternalFailureIsLoggedOnceAndNeverShown(t *testing.T) {
	f := setup(t, brokenRepo{seeded(t)}, application.SourceStatus{})
	code, ctype, body := get(t, f.handler, "/runs")

	if code != 500 || !strings.HasPrefix(ctype, "application/problem+json") {
		t.Fatalf("%d %s", code, ctype)
	}
	assertMatches(t, problem, body)
	if !strings.Contains(string(body), `"code":"internal_error"`) || strings.Contains(string(body), "deadline") {
		t.Fatalf("body = %s", body)
	}
	if n := strings.Count(f.logs.String(), "level=ERROR"); n != 1 || !strings.Contains(f.logs.String(), "deadline exceeded") {
		t.Fatalf("logs = %q", f.logs.String())
	}
}

func TestFiltersByProject(t *testing.T) {
	repo := memory.NewRepository()
	for _, s := range []domain.Snapshot{
		{ID: "with", Workflow: "deploy", Project: "park", Status: domain.RunRunning, StartedAt: t0},
		{ID: "without", Workflow: "build", Status: domain.RunRunning, StartedAt: t0.Add(time.Minute)},
	} {
		run, err := domain.Open(s)
		if err != nil {
			t.Fatal(err)
		}
		_ = repo.Save(context.Background(), run)
	}
	f := setup(t, repo, application.SourceStatus{})

	code, _, body := get(t, f.handler, "/runs?project=park")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	assertMatches(t, runPage, body)
	var p page
	_ = json.Unmarshal(body, &p)
	if len(p.Items) != 1 || p.Items[0].ID != "with" || p.Total != 1 {
		t.Fatalf("by project = %+v", p)
	}
	_, _, body = get(t, f.handler, "/runs?project=inconnu")
	p = page{}
	_ = json.Unmarshal(body, &p)
	if len(p.Items) != 0 || p.Total != 0 {
		t.Fatalf("unknown project = %+v", p)
	}
}

func TestARunShowsItsProjectWhenASourceKnowsIt_AndNullWhenNoneDoes(t *testing.T) {
	repo := memory.NewRepository()
	for _, s := range []domain.Snapshot{
		{ID: "with", Workflow: "deploy", Project: "park", Status: domain.RunRunning, StartedAt: t0},
		{ID: "without", Workflow: "build", Status: domain.RunRunning, StartedAt: t0.Add(time.Minute)},
	} {
		run, err := domain.Open(s)
		if err != nil {
			t.Fatal(err)
		}
		_ = repo.Save(context.Background(), run)
	}
	f := setup(t, repo, application.SourceStatus{})
	code, _, body := get(t, f.handler, "/runs")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	assertMatches(t, runPage, body)
	var list struct {
		Items []struct {
			ID      string  `json:"id"`
			Project *string `json:"project"`
		}
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 || list.Items[0].ID != "without" || list.Items[0].Project != nil || list.Items[1].Project == nil || *list.Items[1].Project != "park" {
		t.Fatalf("items = %+v", list.Items)
	}
	if !strings.Contains(string(body), `"project":null`) {
		t.Fatalf("an unknown project is null in the contract, not absent: %s", body)
	}
	code, _, body = get(t, f.handler, "/runs/with")
	assertMatches(t, runDetail, body)
	if code != 200 || !strings.Contains(string(body), `"project":"park"`) {
		t.Fatalf("detail: %d %s", code, body)
	}
}

// workflowSource is a source of workflows that answers what a test gives it.
type workflowSource struct {
	definition application.WorkflowDefinition
	err        error
}

func (w workflowSource) Definition(context.Context, string, string) (application.WorkflowDefinition, error) {
	return w.definition, w.err
}

func setupWorkflow(t *testing.T, source application.WorkflowSource) fixture {
	t.Helper()
	repo := memory.NewRepository()
	for _, s := range []domain.Snapshot{
		{ID: "served", Workflow: "deploy", Project: "park", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Second),
			Steps: []domain.Step{{Name: "build", Status: domain.StepCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Second)}, {Name: "ship", Status: domain.StepFailed}}},
		{ID: "orphan", Workflow: "build", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Second)},
		{ID: "ops", Workflow: "deploy", Project: "park", FromOperator: true, Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Second)},
	} {
		run, err := domain.Open(s)
		if err != nil {
			t.Fatal(err)
		}
		_ = repo.Save(context.Background(), run)
	}
	logs := &strings.Builder{}
	server := httpapi.NewServer(
		application.NewListRuns(repo), application.NewGetRun(repo), application.NewGetRunWorkflow(repo, source), staticSource{},
		func() time.Time { return t0.Add(10 * time.Minute) }, slog.New(slog.NewTextHandler(logs, nil)),
	)
	return fixture{handler: server.Handler(), repo: repo, logs: logs}
}

const workflowSchema = "/components/schemas/RunWorkflow"

func TestTheWorkflowOfARunComesInTheContractShapeWithTheStateOfItsSteps(t *testing.T) {
	f := setupWorkflow(t, workflowSource{definition: application.WorkflowDefinition{
		Name: "deploy", Version: "1.0.0", Description: "d", Initial: "build",
		Inputs:        []map[string]any{{"name": "target", "type": "string", "default": "dev"}},
		Steps:         []map[string]any{{"name": "build", "type": "step", "command": "make", "on_success": "ship"}, {"name": "ship", "type": "terminal", "status": "success"}},
		OmittedFields: []string{"capture"}, RetrievedAt: t0,
	}})
	code, ctype, body := get(t, f.handler, "/runs/served/workflow")
	if code != 200 || !strings.HasPrefix(ctype, "application/json") {
		t.Fatalf("%d %s %s", code, ctype, body)
	}
	assertMatches(t, workflowSchema, body)
	var got struct {
		Project    string
		Workflow   string
		Definition struct {
			Initial string
			Steps   []map[string]any
		}
		OmittedFields []string
		StepStates    []struct{ Name, Status string }
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Project != "park" || got.Workflow != "deploy" || got.Definition.Initial != "build" || len(got.Definition.Steps) != 2 {
		t.Fatalf("got = %+v", got)
	}
	if got.Definition.Steps[0]["command"] != "make" || got.Definition.Steps[0]["on_success"] != "ship" || got.Definition.Steps[0]["name"] != "build" {
		t.Fatalf("the fields of a step must sit next to its name and type: %v", got.Definition.Steps[0])
	}
	if len(got.StepStates) != 2 || got.StepStates[0].Name != "build" || got.StepStates[0].Status != "completed" || got.StepStates[1].Status != "failed" {
		t.Fatalf("step states = %+v", got.StepStates)
	}
	if len(got.OmittedFields) != 1 || got.OmittedFields[0] != "capture" {
		t.Fatalf("omitted = %v", got.OmittedFields)
	}
}

func TestAWorkflowWithNoInputAndNothingOmittedGivesEmptyListsAndNotNull(t *testing.T) {
	f := setupWorkflow(t, workflowSource{definition: application.WorkflowDefinition{Name: "w", Initial: "a", Steps: []map[string]any{{"name": "a", "type": "terminal"}}}})
	_, _, body := get(t, f.handler, "/runs/served/workflow")
	assertMatches(t, workflowSchema, body)
	for _, want := range []string{`"inputs":[]`, `"omittedFields":[]`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("%s is not in %s", want, body)
		}
	}
}

func TestEachReasonThereIsNoWorkflowToShowHasItsOwnStatusAndStableCode(t *testing.T) {
	cases := []struct {
		label  string
		target string
		source workflowSource
		status int
		code   string
	}{
		{"unknown run", "/runs/nope/workflow", workflowSource{}, 404, "run_not_found"},
		{"run of the operator", "/runs/ops/workflow", workflowSource{}, 409, "run_has_no_server"},
		{"run of the states folder only", "/runs/orphan/workflow", workflowSource{}, 409, "run_has_no_server"},
		{"server removed", "/runs/served/workflow", workflowSource{err: &application.ServerNotRegisteredError{Project: "park"}}, 409, "server_not_registered"},
		{"workflow gone", "/runs/served/workflow", workflowSource{err: &application.WorkflowNotFoundError{Project: "park", Workflow: "deploy"}}, 404, "workflow_not_found"},
		{"server down", "/runs/served/workflow", workflowSource{err: &application.WorkflowSourceUnavailableError{Project: "park", Cause: errors.New("dial tcp 10.1.2.3:2511: refused")}}, 502, "server_unreachable"},
	}
	for _, c := range cases {
		f := setupWorkflow(t, c.source)
		code, ctype, body := get(t, f.handler, c.target)
		var p struct {
			Code   string `json:"code"`
			Status int    `json:"status"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(body, &p)
		if code != c.status || ctype != "application/problem+json" || p.Code != c.code || p.Status != c.status || p.Detail == "" {
			t.Errorf("%s: %d %s %s", c.label, code, ctype, body)
			continue
		}
		assertMatches(t, problem, body)
		if strings.Contains(string(body), "10.1.2.3") {
			t.Errorf("%s: the cause reaches the response: %s", c.label, body)
		}
	}
}

func TestAServerThatIsDownIsLoggedWithItsCauseAndAnUnexpectedFailureIsAnInternalError(t *testing.T) {
	down := setupWorkflow(t, workflowSource{err: &application.WorkflowSourceUnavailableError{Project: "park", Cause: errors.New("connection refused")}})
	get(t, down.handler, "/runs/served/workflow")
	if !strings.Contains(down.logs.String(), "connection refused") || !strings.Contains(down.logs.String(), "park") {
		t.Fatalf("log = %s", down.logs.String())
	}
	broken := setupWorkflow(t, workflowSource{err: errors.New("bug")})
	code, _, body := get(t, broken.handler, "/runs/served/workflow")
	if code != 500 || strings.Contains(string(body), "bug") {
		t.Fatalf("%d %s", code, body)
	}
	assertMatches(t, problem, body)
}

func TestFiltersByTheLostStatus(t *testing.T) {
	repo := seeded(t)
	lost, err := domain.Open(domain.Snapshot{ID: "gone", Workflow: "deploy", Status: domain.RunLost, StartedAt: t0.Add(time.Hour), FinishedAt: t0.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), lost); err != nil {
		t.Fatal(err)
	}
	f := setup(t, repo, application.SourceStatus{})

	code, _, body := get(t, f.handler, "/runs?status=lost")
	var p page
	_ = json.Unmarshal(body, &p)
	if code != http.StatusOK || len(p.Items) != 1 || p.Items[0].ID != "gone" {
		t.Fatalf("code %d, by status = %+v", code, p)
	}
}

func TestFiltersByTheUnknownOutcomeAndShowsItsSteps(t *testing.T) {
	repo := seeded(t)
	traced, err := domain.Open(domain.Snapshot{
		ID: "traced", Workflow: "deploy", Status: domain.RunUnknown, StartedAt: t0.Add(time.Hour), FinishedAt: t0.Add(2 * time.Hour),
		Steps: []domain.Step{{Name: "build", Status: domain.StepUnknown, StartedAt: t0.Add(time.Hour), FinishedAt: t0.Add(2 * time.Hour)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), traced); err != nil {
		t.Fatal(err)
	}
	f := setup(t, repo, application.SourceStatus{})

	code, _, body := get(t, f.handler, "/runs?status=unknown")
	var p page
	_ = json.Unmarshal(body, &p)
	if code != http.StatusOK || len(p.Items) != 1 || p.Items[0].ID != "traced" {
		t.Fatalf("code %d, by status = %+v", code, p)
	}
	_, _, detail := get(t, f.handler, "/runs/traced")
	if !strings.Contains(string(detail), `"status":"unknown"`) {
		t.Fatalf("detail = %s", detail)
	}
}

func TestARunSaysWhetherItsWorkflowCanBeRead(t *testing.T) {
	f := setupWorkflow(t, workflowSource{})
	for id, want := range map[string]bool{"served": true, "orphan": false, "ops": false} {
		_, _, body := get(t, f.handler, "/runs/"+id)
		var r struct {
			WorkflowReadable *bool `json:"workflowReadable"`
		}
		_ = json.Unmarshal(body, &r)
		if r.WorkflowReadable == nil || *r.WorkflowReadable != want {
			t.Errorf("%s: %s", id, body)
		}
		assertMatches(t, runDetail, body)
	}
	_, _, body := get(t, f.handler, "/runs/ops/workflow")
	if !strings.Contains(string(body), "operator") {
		t.Errorf("the answer for an operator run must name the operator: %s", body)
	}
}

func TestARunOfTheOperatorShowsItsExitCodeItsTokensAndItsLostMessages(t *testing.T) {
	repo := memory.NewRepository()
	code := 1
	run, err := domain.Open(domain.Snapshot{ID: "op", Project: "park", FromOperator: true, Status: domain.RunFailed, StartedAt: t0, FinishedAt: t0,
		ExitCode: &code, Usage: &domain.Usage{Total: 1200, Input: 800, Output: 300, Cache: 100, BreakdownKnown: true}, LostMessages: map[string]int{"agent": 2}})
	if err != nil {
		t.Fatal(err)
	}
	_ = repo.Save(context.Background(), run)
	totalOnly, err := domain.Open(domain.Snapshot{ID: "total", Project: "park", FromOperator: true, Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0,
		Usage: &domain.Usage{Total: 500}})
	if err != nil {
		t.Fatal(err)
	}
	_ = repo.Save(context.Background(), totalOnly)
	f := setup(t, repo, application.SourceStatus{})

	_, _, body := get(t, f.handler, "/runs/op")
	assertMatches(t, runDetail, body)
	for _, want := range []string{`"exitCode":1`, `"usage":{"cache":100,"input":800,"output":300,"total":1200}`, `"lostMessages":{"agent":2}`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("%s misses %s", body, want)
		}
	}
	_, _, body = get(t, f.handler, "/runs/total")
	assertMatches(t, runDetail, body)
	if !strings.Contains(string(body), `"usage":{"total":500}`) || strings.Contains(string(body), "exitCode") || strings.Contains(string(body), "lostMessages") {
		t.Errorf("total only: %s", body)
	}
	_, _, plain := get(t, setup(t, seeded(t), application.SourceStatus{}).handler, "/runs/mid")
	if strings.Contains(string(plain), "usage") || strings.Contains(string(plain), "exitCode") {
		t.Errorf("a run of another source shows %s", plain)
	}
}

// Spec dashboard-api, « Demande et reprise dans le détail d'un run ».
func TestTheDetailOfARunNamesItsRequestTheRunItResumesAndTheRunThatResumesIt(t *testing.T) {
	repo := memory.NewRepository()
	for _, s := range []domain.Snapshot{
		{ID: "r1", Project: "park", FromOperator: true, Status: domain.RunFailed, RequestedAt: t0, StartedAt: t0.Add(time.Second), FinishedAt: t0.Add(time.Minute)},
		{ID: "r2", Project: "park", FromOperator: true, Status: domain.RunRunning, RequestedAt: t0.Add(5 * time.Minute), StartedAt: t0.Add(6 * time.Minute), Resumes: &domain.Resume{Run: "r1", From: "check"}},
	} {
		run, err := domain.Open(s)
		if err != nil {
			t.Fatal(err)
		}
		_ = repo.Save(context.Background(), run)
	}
	f := setup(t, repo, application.SourceStatus{})

	_, _, body := get(t, f.handler, "/runs/r1")
	assertMatches(t, runDetail, body)
	for _, want := range []string{`"requestedAt":"2026`, `"resumedBy":{"requestedAt":"` + t0.Add(5*time.Minute).Format(time.RFC3339) + `","run":"r2"}`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("%s misses %s", body, want)
		}
	}
	_, _, body = get(t, f.handler, "/runs/r2")
	assertMatches(t, runDetail, body)
	if !strings.Contains(string(body), `"resumes":{"from":"check","run":"r1"}`) || strings.Contains(string(body), "resumedBy") {
		t.Errorf("r2: %s", body)
	}
	_, _, plain := get(t, setup(t, seeded(t), application.SourceStatus{}).handler, "/runs/mid")
	if strings.Contains(string(plain), "requestedAt") || strings.Contains(string(plain), "resum") {
		t.Errorf("a run of another source shows %s", plain)
	}
}

// Spec dashboard-api « Push et sortie d'étape dans le détail d'un run ».
func TestTheDetailOfARunShowsItsPushAndTheOutputOfItsFailedSteps(t *testing.T) {
	repo := memory.NewRepository()
	run, err := domain.Open(domain.Snapshot{ID: "op", Project: "park", FromOperator: true, Status: domain.RunFailed, StartedAt: t0, FinishedAt: t0,
		Steps: []domain.Step{{Name: "init", Status: domain.StepFailed, StartedAt: t0, FinishedAt: t0, Output: "Invalid input\n"}},
		Push:  &domain.Push{Status: "rejected", Branch: "feature/y", Commit: "ab12", Message: "fetch first"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = repo.Save(context.Background(), run)
	code, _, body := get(t, setup(t, repo, application.SourceStatus{}).handler, "/runs/op")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	assertMatches(t, runDetail, body)
	var got struct {
		Steps []struct{ Output string } `json:"steps"`
		Push  *struct{ Status, Branch, Commit, Message string }
	}
	_ = json.Unmarshal(body, &got)
	if len(got.Steps) != 1 || got.Steps[0].Output != "Invalid input\n" {
		t.Errorf("steps = %+v", got.Steps)
	}
	if got.Push == nil || got.Push.Status != "rejected" || got.Push.Branch != "feature/y" || got.Push.Commit != "ab12" {
		t.Errorf("push = %+v", got.Push)
	}
}

// Spec dashboard-ui « Card of an item stopped for budget », scenario « Run list »: the runs routes carry the cause
// of a cancellation, so the dashboard can read « Annulé · budget ».
func TestRunReadCarriesTheCancelCause(t *testing.T) {
	repo := memory.NewRepository()
	for _, s := range []domain.Snapshot{
		{ID: "budget", Project: "park", FromOperator: true, Status: domain.RunCancelled, StartedAt: t0, FinishedAt: t0.Add(time.Minute), CancelCause: "budget"},
		{ID: "asked", Project: "park", FromOperator: true, Status: domain.RunCancelled, StartedAt: t0, FinishedAt: t0.Add(time.Minute), CancelCause: "requested"},
		{ID: "done", Project: "park", FromOperator: true, Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Minute)},
	} {
		run, err := domain.Open(s)
		if err != nil {
			t.Fatal(err)
		}
		_ = repo.Save(context.Background(), run)
	}
	f := setup(t, repo, application.SourceStatus{})

	for id, cause := range map[string]string{"budget": "budget", "asked": "requested"} {
		want := `"cancellation_cause":"` + cause + `"`
		t.Run("the detail of a run cancelled with the cause "+cause, func(t *testing.T) {
			_, _, body := get(t, f.handler, "/runs/"+id)
			assertMatches(t, runDetail, body)
			if !strings.Contains(string(body), want) {
				t.Errorf("%s misses %s", body, want)
			}
		})
	}
	t.Run("the list of runs shows a run cancelled for budget with its cause", func(t *testing.T) {
		_, _, body := get(t, f.handler, "/runs?status=cancelled")
		var got struct {
			Items []struct {
				ID    string  `json:"id"`
				Cause *string `json:"cancellation_cause"`
			} `json:"items"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		causes := map[string]string{}
		for _, it := range got.Items {
			if it.Cause != nil {
				causes[it.ID] = *it.Cause
			}
		}
		if causes["budget"] != "budget" || causes["asked"] != "requested" {
			t.Errorf("causes = %v in %s", causes, body)
		}
	})
	t.Run("a run never cancelled carries no cause", func(t *testing.T) {
		_, _, body := get(t, f.handler, "/runs/done")
		if strings.Contains(string(body), "cancellation_cause") {
			t.Errorf("a completed run shows %s", body)
		}
	})
}
