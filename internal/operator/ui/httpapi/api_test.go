package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

const secretValue = "valeur-tres-secrete"
const token = "jeton-d-acces"

var t0 = time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Runs in the states the contract shows.
func queuedRun(t *testing.T, id string) *domain.Run {
	t.Helper()
	run, err := domain.Request(domain.RunID(id), "demo", "factory/apply-change", []string{"change", "branch"}, t0)
	must(t, err)
	return run
}

func runningRun(t *testing.T, id string) *domain.Run {
	t.Helper()
	run := queuedRun(t, id)
	must(t, run.Admit(at(5)))
	must(t, run.Hello(at(70)))
	_, err := run.StepSeen(1, "init")
	must(t, err)
	return run
}

func failedRun(t *testing.T, id string) *domain.Run {
	t.Helper()
	run := runningRun(t, id)
	must(t, run.Finish(domain.Outcome{ExitCode: 30}, at(2400)))
	return run
}

type fakeOperator struct {
	mu        sync.Mutex
	requested []application.RequestRun
	details   map[domain.RunID]application.Detail
	sequence  []application.Detail // successive answers of Get, for a followed run
	gets      int
	list      []application.Detail
	filter    application.ListFilter
	buckets   []domain.Bucket
	query     domain.UsageQuery
	err       error
	called    int
}

func (f *fakeOperator) Request(_ context.Context, req application.RequestRun) (application.View, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called++
	f.requested = append(f.requested, req)
	if f.err != nil {
		return application.View{}, f.err
	}
	run, err := domain.Request("wr-1", req.Project, req.Workflow, req.Inputs.Names(), t0)
	return application.View{Run: run, QueuePosition: 1}, err
}

func (f *fakeOperator) Cancel(_ context.Context, id domain.RunID) (application.View, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called++
	if f.err != nil {
		return application.View{}, f.err
	}
	return f.details[id].View, nil
}

func (f *fakeOperator) Get(_ context.Context, id domain.RunID) (application.Detail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called++
	if f.err != nil {
		return application.Detail{}, f.err
	}
	if f.sequence != nil {
		d := f.sequence[min(f.gets, len(f.sequence)-1)]
		f.gets++
		return d, nil
	}
	d, ok := f.details[id]
	if !ok {
		return application.Detail{}, &application.RunNotFoundError{Run: id}
	}
	return d, nil
}

func (f *fakeOperator) List(_ context.Context, filter application.ListFilter) ([]application.Detail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called++
	f.filter = filter
	return f.list, f.err
}

func (f *fakeOperator) Consumption(_ context.Context, q domain.UsageQuery) ([]domain.Bucket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called++
	f.query = q
	return f.buckets, f.err
}

func (f *fakeOperator) CheckStack(context.Context, domain.ProjectID, domain.Stack) (application.StackReport, error) {
	return application.StackReport{}, f.err
}

func (*fakeOperator) Budget(context.Context, domain.ProjectID) (application.BudgetView, error) {
	return application.BudgetView{}, nil
}

func (*fakeOperator) Budgets(context.Context) ([]application.BudgetEntry, error) { return nil, nil }

func (*fakeOperator) SetCaps(context.Context, domain.ProjectID, domain.Caps, string) (application.BudgetView, error) {
	return application.BudgetView{}, nil
}

type rig struct {
	op   *fakeOperator
	h    http.Handler
	logs *bytes.Buffer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{op: &fakeOperator{details: map[domain.RunID]application.Detail{}}, logs: &bytes.Buffer{}}
	r.h = httpapi.NewHandler(r.op, httpapi.BearerToken(token), httpapi.Options{
		Clock: func() time.Time { return t0.Add(24 * time.Hour) }, Poll: time.Millisecond, Log: slog.New(slog.NewJSONHandler(r.logs, nil)),
	})
	return r
}

func (r *rig) do(method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("the body is not JSON: %v\n%s", err, rec.Body)
	}
	return out
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	body, _ := decode(t, rec)["error"].(map[string]any)
	code, _ := body["code"].(string)
	return code
}

// shape is the set of keys of a JSON document, nested, with the shape of the first element of an array.
func shape(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range x {
			if k == "breakdown" { // the contract allows the word "unknown" or an object
				out[k] = "any"
				continue
			}
			out[k] = shape(child)
		}
		return out
	case []any:
		if len(x) == 0 {
			return []any{}
		}
		return []any{shape(x[0])}
	default:
		return "value"
	}
}

func example(t *testing.T, name string) any {
	t.Helper()
	data, err := os.ReadFile("../../../../docs/susan/examples/" + name)
	must(t, err)
	var v any
	must(t, json.Unmarshal(data, &v))
	return v
}

func detail(run *domain.Run, position int, usage application.RunUsage) application.Detail {
	return application.Detail{View: application.View{Run: run, QueuePosition: position}, Usage: usage}
}

var knownUsage = application.RunUsage{Total: 212430, Input: 150000, Output: 12430, Cache: 50000, BreakdownKnown: true}

func TestSubmittingARunAnswersTheRunInTheShapeOfTheContract(t *testing.T) {
	r := newRig(t)

	rec := r.do("POST", "/v1/runs", `{"project":"demo","workflow":"factory/apply-change","inputs":{"change":"`+secretValue+`","branch":"main"}}`)

	if rec.Code != http.StatusCreated || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("got %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if got := decode(t, rec); !reflect.DeepEqual(shape(got), shape(example(t, "run.json"))) {
		t.Errorf("got %v", got)
	}
	if strings.Contains(rec.Body.String(), secretValue) {
		t.Error("an input value is in the response")
	}
	req := r.op.requested[0]
	if value, _ := req.Inputs.Value("change"); req.Project != "demo" || req.Workflow != "factory/apply-change" || value != secretValue {
		t.Errorf("got %+v", req)
	}
}

func TestAQueuedRunShowsItsPositionAndNoDatesNorExitCode(t *testing.T) {
	r := newRig(t)
	r.op.details["wr-1"] = detail(queuedRun(t, "wr-1"), 2, application.RunUsage{BreakdownKnown: true})

	got := decode(t, r.do("GET", "/v1/runs/wr-1", ""))

	if got["state"] != "queued" || got["queue_position"] != float64(2) || got["exit_code"] != nil || got["started_at"] != nil || got["finished_at"] != nil {
		t.Errorf("got %v", got)
	}
	if !reflect.DeepEqual(got["inputs"], []any{"branch", "change"}) || got["created_at"] != "2026-10-14T09:00:00Z" {
		t.Errorf("got inputs %v created %v", got["inputs"], got["created_at"])
	}
	if usage := got["usage"].(map[string]any); usage["total"] != float64(0) {
		t.Errorf("got usage %v", usage)
	}
}

// Spec run-event-relay, « Perte visible » : la lecture d'un run donne le nombre de messages perdus par émetteur.
func TestARunThatLostMessagesShowsHowManyPerEmitter(t *testing.T) {
	r := newRig(t)
	run := runningRun(t, "wr-lost")
	run.DeclareLost(domain.EmitterAgent, 2, 3) // runningRun took message 1
	run.DeclareLost(domain.EmitterPlugin, 1, 5)
	r.op.details["wr-lost"] = detail(run, 0, application.RunUsage{BreakdownKnown: true})

	got := decode(t, r.do("GET", "/v1/runs/wr-lost", ""))

	want := map[string]any{"agent": float64(2), "plugin": float64(5)}
	if !reflect.DeepEqual(got["lost_messages"], want) {
		t.Errorf("got lost_messages %v, want %v", got["lost_messages"], want)
	}
}

func TestARunThatLostNothingShowsNoLostMessages(t *testing.T) {
	r := newRig(t)
	r.op.details["wr-1"] = detail(queuedRun(t, "wr-1"), 2, application.RunUsage{BreakdownKnown: true})

	if got := decode(t, r.do("GET", "/v1/runs/wr-1", "")); got["lost_messages"] != nil {
		t.Errorf("got lost_messages %v for a run that lost nothing", got["lost_messages"])
	}
}

func TestAFailedRunShowsItsExitCodeItsDatesAndItsTokensLikeTheExample(t *testing.T) {
	r := newRig(t)
	r.op.details["wr-7f3b"] = detail(failedRun(t, "wr-7f3b"), 0, knownUsage)

	got := decode(t, r.do("GET", "/v1/runs/wr-7f3b", ""))

	if got["state"] != "failed" || got["exit_code"] != float64(30) || got["queue_position"] != nil {
		t.Errorf("got %v", got)
	}
	if got["started_at"] != "2026-10-14T09:01:10Z" || got["finished_at"] != "2026-10-14T09:40:00Z" {
		t.Errorf("got dates %v %v", got["started_at"], got["finished_at"])
	}
	want := example(t, "run-failed.json").(map[string]any)["usage"]
	if !reflect.DeepEqual(got["usage"], want) {
		t.Errorf("got usage %v, want %v", got["usage"], want)
	}
}

func TestTheBreakdownIsTheWordUnknownWhenTheSourceGaveOnlyATotal(t *testing.T) {
	r := newRig(t)
	r.op.details["wr-1"] = detail(runningRun(t, "wr-1"), 0, application.RunUsage{Total: 500})

	got := decode(t, r.do("GET", "/v1/runs/wr-1", ""))

	usage := got["usage"].(map[string]any)
	if usage["total"] != float64(500) || usage["breakdown"] != "unknown" {
		t.Errorf("got %v", usage)
	}
}

func TestListingPassesTheFilterAndAnswersTheRunsOfTheContract(t *testing.T) {
	r := newRig(t)
	r.op.list = []application.Detail{detail(failedRun(t, "wr-7f3b"), 0, knownUsage)}

	rec := r.do("GET", "/v1/runs?project=demo&state=failed", "")

	if r.op.filter.Project != "demo" || r.op.filter.State != domain.Failed {
		t.Errorf("got filter %+v", r.op.filter)
	}
	if !reflect.DeepEqual(shape(decode(t, rec)), shape(example(t, "runs.json"))) {
		t.Errorf("got %s", rec.Body)
	}
}

func TestAListWithoutRunsIsAnEmptyArrayAndNeverNull(t *testing.T) {
	r := newRig(t)

	rec := r.do("GET", "/v1/runs", "")

	if !strings.Contains(rec.Body.String(), `"runs":[]`) {
		t.Errorf("got %s", rec.Body)
	}
}

func TestAnUnknownStateInTheFilterIsAnInvalidRequest(t *testing.T) {
	r := newRig(t)

	rec := r.do("GET", "/v1/runs?state=paused", "")

	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "input_invalid" || r.op.called != 0 {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
}

func TestCancellingARunAnswersItsStateAndAnEndedRunConflicts(t *testing.T) {
	r := newRig(t)
	r.op.details["wr-1"] = detail(runningRun(t, "wr-1"), 0, application.RunUsage{BreakdownKnown: true})

	rec := r.do("POST", "/v1/runs/wr-1/cancel", "")
	r.op.err = &domain.InvalidTransitionError{RunID: "wr-1", From: domain.Completed, Action: "cancel"}
	ended := r.do("POST", "/v1/runs/wr-1/cancel", "")

	if rec.Code != http.StatusOK || decode(t, rec)["id"] != "wr-1" {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
	if ended.Code != http.StatusConflict || errorCode(t, ended) != "run_terminal" {
		t.Errorf("got %d %s", ended.Code, ended.Body)
	}
}

func TestErrorsAreMappedToTheCodesOfTheContract(t *testing.T) {
	cases := map[string]struct {
		err    error
		status int
		code   string
	}{
		"unknown project": {&application.UnknownProjectError{Project: "demo"}, http.StatusNotFound, "project_unknown"},
		"unknown run":     {&application.RunNotFoundError{Run: "wr-1"}, http.StatusNotFound, "run_unknown"},
		"refused input":   {&application.InvalidInputError{Name: "bad name"}, http.StatusUnprocessableEntity, "input_invalid"},
		"invalid request": {&domain.InvalidRequestError{Field: "workflow"}, http.StatusUnprocessableEntity, "input_invalid"},
		"outage":          {&application.DependencyError{Port: "runs", Op: "save", Err: errors.New("connection to 10.0.0.7 refused")}, http.StatusServiceUnavailable, "unreachable"},
		"anything else":   {errors.New("panic in the stack trace at line 42"), http.StatusInternalServerError, "unreachable"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.op.err = c.err

			rec := r.do("POST", "/v1/runs", `{"project":"demo","workflow":"w"}`)

			if rec.Code != c.status || errorCode(t, rec) != c.code {
				t.Fatalf("got %d %s", rec.Code, rec.Body)
			}
			body := rec.Body.String()
			if strings.Contains(body, "10.0.0.7") || strings.Contains(body, "stack trace") {
				t.Errorf("the response shows an internal detail: %s", body)
			}
			if !reflect.DeepEqual(shape(decode(t, rec)), shape(example(t, "error.json"))) {
				t.Errorf("the error does not have the shape of the contract: %s", body)
			}
		})
	}
}

func TestAnOutageIsLoggedWithItsCause(t *testing.T) {
	r := newRig(t)
	r.op.err = &application.DependencyError{Port: "runs", Op: "save", Err: errors.New("connection to 10.0.0.7 refused")}

	r.do("POST", "/v1/runs", `{"project":"demo","workflow":"w"}`)

	if !strings.Contains(r.logs.String(), "10.0.0.7") || strings.Contains(r.logs.String(), secretValue) {
		t.Errorf("got %s", r.logs)
	}
}

func TestARequestWithoutAValidTokenIsRefusedBeforeAnythingElse(t *testing.T) {
	r := newRig(t)
	for name, header := range map[string]string{"none": "", "wrong": "Bearer autre", "scheme": "Basic " + token, "prefix": "Bearer " + token + "x"} {
		req := httptest.NewRequest("GET", "/v1/runs", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()

		r.h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" || strings.Contains(rec.Body.String(), token) {
			t.Errorf("%s: got %d %s", name, rec.Code, rec.Body)
		}
	}
	if r.op.called != 0 {
		t.Error("the operator was reached without a token")
	}
}

func TestARequestBodyThatIsNotTheDocumentOfTheContractIsAnInvalidRequest(t *testing.T) {
	for name, body := range map[string]string{
		"not json": "project=demo", "unknown field": `{"project":"demo","workflow":"w","retries":3}`, "trailing": `{"project":"demo","workflow":"w"} {}`,
		"inputs not strings": `{"project":"demo","workflow":"w","inputs":{"change":3}}`, "empty": "",
		"too large": `{"project":"demo","workflow":"w","inputs":{"change":"` + strings.Repeat("a", 2<<20) + `"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)

			rec := r.do("POST", "/v1/runs", body)

			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "input_invalid" || r.op.called != 0 {
				t.Errorf("got %d %s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "retries") || strings.Contains(rec.Body.String(), "project=demo") {
				t.Errorf("the response repeats the request: %s", rec.Body)
			}
		})
	}
}

func TestFollowingARunStreamsOneLinePerChangeUntilItEnds(t *testing.T) {
	r := newRig(t)
	r.op.sequence = []application.Detail{
		detail(queuedRun(t, "wr-1"), 1, application.RunUsage{BreakdownKnown: true}),
		detail(queuedRun(t, "wr-1"), 1, application.RunUsage{BreakdownKnown: true}), // no change: no line
		detail(runningRun(t, "wr-1"), 0, application.RunUsage{BreakdownKnown: true}),
		detail(failedRun(t, "wr-1"), 0, knownUsage),
	}

	rec := r.do("GET", "/v1/runs/wr-1/events", "")

	if rec.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Errorf("got %s", rec.Header().Get("Content-Type"))
	}
	var lines []map[string]any
	scanner := bufio.NewScanner(rec.Body)
	for scanner.Scan() {
		var line map[string]any
		must(t, json.Unmarshal(scanner.Bytes(), &line))
		lines = append(lines, line)
	}
	if len(lines) != 3 || lines[0]["state"] != "queued" || lines[1]["state"] != "running" || lines[1]["step"] != "init" || lines[2]["state"] != "failed" || lines[2]["exit_code"] != float64(30) {
		t.Fatalf("got %v", lines)
	}
	if !reflect.DeepEqual(shape(lines[1]), shape(example(t, "event.json"))) {
		t.Errorf("got %v", lines[1])
	}
	if _, has := lines[0]["step"]; has {
		t.Errorf("a queued run has no step: %v", lines[0])
	}
}

func TestFollowingAnUnknownRunIsNotFoundBeforeAnyLine(t *testing.T) {
	r := newRig(t)

	rec := r.do("GET", "/v1/runs/none/events", "")

	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "run_unknown" {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
}

func TestFollowingStopsWhenTheClientLeaves(t *testing.T) {
	r := newRig(t)
	r.op.sequence = []application.Detail{detail(runningRun(t, "wr-1"), 0, application.RunUsage{BreakdownKnown: true})}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/v1/runs/wr-1/events", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	done := make(chan struct{})

	go func() { r.h.ServeHTTP(httptest.NewRecorder(), req); close(done) }()
	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the handler keeps polling after the client left")
	}
}

func TestUsageGroupsTheTokensByModelOverTheWindowOfTheQuery(t *testing.T) {
	r := newRig(t)
	r.op.buckets = []domain.Bucket{
		{Project: "demo", Model: "haiku", Calls: 7, Runs: 3, Total: 113991, UnknownBreakdown: 113991},
		{Project: "demo", Model: "opus", Calls: 2, Runs: 1, Total: 1000, Input: 600, Output: 300, Cache: 100},
	}

	rec := r.do("GET", "/v1/usage?project=demo&since=2026-10-13T09:00:00Z&until=2026-10-14T09:00:00Z", "")

	if !r.op.query.From.Equal(time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)) || !r.op.query.To.Equal(time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)) || r.op.query.Project != "demo" {
		t.Errorf("got query %+v", r.op.query)
	}
	got := decode(t, rec)
	if !reflect.DeepEqual(shape(got), shape(example(t, "usage.json"))) {
		t.Errorf("got %v", got)
	}
	groups := got["groups"].([]any)
	haiku, opus := groups[0].(map[string]any), groups[1].(map[string]any)
	if haiku["runs"] != float64(3) || haiku["tokens"].(map[string]any)["breakdown"] != "unknown" {
		t.Errorf("got %v", haiku)
	}
	if want := (map[string]any{"input": float64(600), "output": float64(300), "cache": float64(100)}); !reflect.DeepEqual(opus["tokens"].(map[string]any)["breakdown"], want) {
		t.Errorf("got %v", opus)
	}
}

func TestUsageWithoutAWindowCoversTheLast24Hours(t *testing.T) {
	r := newRig(t)

	rec := r.do("GET", "/v1/usage?project=demo", "")

	got := decode(t, rec)
	if got["until"] != "2026-10-15T09:00:00Z" || got["since"] != "2026-10-14T09:00:00Z" || !strings.Contains(rec.Body.String(), `"groups":[]`) {
		t.Errorf("got %s", rec.Body)
	}
}

func TestUsageRefusesAProjectlessQueryAndABadDate(t *testing.T) {
	for name, target := range map[string]string{
		"no project": "/v1/usage", "bad date": "/v1/usage?project=demo&since=yesterday",
		"reversed": "/v1/usage?project=demo&since=2026-10-14T00:00:00Z&until=2026-10-13T00:00:00Z",
	} {
		r := newRig(t)

		rec := r.do("GET", target, "")

		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "input_invalid" || r.op.called != 0 {
			t.Errorf("%s: got %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestTheResponsesAreNeverCached(t *testing.T) {
	r := newRig(t)

	rec := r.do("GET", "/v1/runs", "")

	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("got %q", rec.Header().Get("Cache-Control"))
	}
}

func TestASubmissionMayAskToResumeASuspendedRun(t *testing.T) {
	r := newRig(t)

	rec := r.do("POST", "/v1/runs", `{"project":"p","workflow":"factory/ask","inputs":{"reponse_1":"A"},"resume":{"predecessor":"run-1","from":"decide"}}`)

	if rec.Code != 201 || len(r.op.requested) != 1 {
		t.Fatalf("statut %d, demandes %d : %s", rec.Code, len(r.op.requested), rec.Body)
	}
	if got := r.op.requested[0].Resume; got == nil || got.Predecessor != "run-1" || got.From != "decide" {
		t.Errorf("reprise : %+v", got)
	}
	if strings.Contains(rec.Body.String(), "decide") {
		t.Error("la réponse répète l'étape de reprise")
	}
}

func TestTheOperatorNoLongerTakesPluginEventsFromTheDashboard(t *testing.T) {
	r := newRig(t)
	r.op.details["run-1"] = application.Detail{}

	rec := r.do("POST", "/v1/runs/run-1/plugin-events", `{"type":"step.started","step":"red"}`)

	if rec.Code != 404 && rec.Code != 405 {
		t.Errorf("got %d: the events of a run come by the stream of the run only", rec.Code)
	}
}

// Spec run-scheduling, « Historique des étapes d'un run » : le détail porte les étapes, la liste ne les porte pas.
func TestTheDetailOfARunCarriesItsStepsAndTheListDoesNot(t *testing.T) {
	r := newRig(t)
	run := runningRun(t, "wr-steps")
	run.RecordStep("check/lint", domain.StepCompleted, at(71).Add(250*time.Millisecond), at(72))
	run.RecordStep("build", domain.StepRunning, at(72), time.Time{})
	r.op.details["wr-steps"] = detail(run, 0, application.RunUsage{BreakdownKnown: true})
	r.op.list = []application.Detail{detail(run, 0, application.RunUsage{BreakdownKnown: true})}

	got := decode(t, r.do("GET", "/v1/runs/wr-steps", ""))

	want := []any{
		map[string]any{"name": "check/lint", "status": "completed", "started_at": "2026-10-14T09:01:11.25Z", "finished_at": "2026-10-14T09:01:12Z"},
		map[string]any{"name": "build", "status": "running", "started_at": "2026-10-14T09:01:12Z", "finished_at": nil},
	}
	if !reflect.DeepEqual(got["steps"], want) {
		t.Errorf("got steps %v, want %v", got["steps"], want)
	}
	listed := decode(t, r.do("GET", "/v1/runs", ""))["runs"].([]any)[0].(map[string]any)
	if _, ok := listed["steps"]; ok {
		t.Errorf("the list carries the steps: %v", listed["steps"])
	}
}

func TestARunWithoutStepsHasAnEmptyListOfSteps(t *testing.T) {
	r := newRig(t)
	r.op.details["wr-1"] = detail(queuedRun(t, "wr-1"), 2, application.RunUsage{BreakdownKnown: true})

	if got := decode(t, r.do("GET", "/v1/runs/wr-1", "")); !reflect.DeepEqual(got["steps"], []any{}) {
		t.Errorf("got steps %v, want []", got["steps"])
	}
}

// Spec run-scheduling, « Run repris exposé ».
func TestARunThatResumesASuspendedOneNamesItAndItsStep(t *testing.T) {
	r := newRig(t)
	run, err := domain.RequestResume("wr-2", "demo", "factory/ask", nil, domain.Resume{Predecessor: "wr-1", From: "check"}, t0)
	must(t, err)
	r.op.details["wr-2"] = detail(run, 1, application.RunUsage{BreakdownKnown: true})
	r.op.list = []application.Detail{detail(run, 1, application.RunUsage{BreakdownKnown: true}), detail(queuedRun(t, "wr-3"), 2, application.RunUsage{BreakdownKnown: true})}

	want := map[string]any{"run": "wr-1", "from": "check"}
	if got := decode(t, r.do("GET", "/v1/runs/wr-2", "")); !reflect.DeepEqual(got["resumes"], want) {
		t.Errorf("got resumes %v, want %v", got["resumes"], want)
	}
	runs := decode(t, r.do("GET", "/v1/runs", ""))["runs"].([]any)
	if got := runs[0].(map[string]any)["resumes"]; !reflect.DeepEqual(got, want) {
		t.Errorf("listed resumes %v, want %v", got, want)
	}
	if _, ok := runs[1].(map[string]any)["resumes"]; ok {
		t.Errorf("a run that resumes nothing carries resumes")
	}
}

// Change run-branches : le détail porte la sortie d'une étape en échec et le push du run.
func TestTheDetailOfARunCarriesTheOutputOfAFailedStepAndThePush(t *testing.T) {
	r := newRig(t)
	run := runningRun(t, "wr-push")
	run.RecordStep("init", domain.StepFailed, at(71), at(72))
	run.RecordOutput("init", "Invalid input\n")
	must(t, run.Finish(domain.Outcome{ExitCode: 1, Push: &domain.Push{Status: domain.PushRejected, Branch: "feature/y", Commit: "ab12", Message: "fetch first"}}, at(73)))
	r.op.details["wr-push"] = detail(run, 0, application.RunUsage{BreakdownKnown: true})

	got := decode(t, r.do("GET", "/v1/runs/wr-push", ""))
	if step := got["steps"].([]any)[0].(map[string]any); step["output"] != "Invalid input\n" {
		t.Errorf("step %v", step)
	}
	want := map[string]any{"status": "rejected", "branch": "feature/y", "commit": "ab12", "message": "fetch first"}
	if !reflect.DeepEqual(got["push"], want) {
		t.Errorf("push %v", got["push"])
	}
	if f := got["failure"].(map[string]any); f["reason"] != "BranchPushRejected" {
		t.Errorf("failure %v", f)
	}
}
