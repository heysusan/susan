package httpclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
	"github.com/gplanchat/susan/internal/susancli/infrastructure/httpclient"
)

// token is the client token that susan presents to the dashboard.
const token = "tok-3f9a"

func example(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "susan", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// dashboard serves one canned answer, records the last request it received and counts the requests.
type dashboard struct {
	mu          sync.Mutex
	status      int
	contentType string
	body        string
	calls       int
	method      string
	path        string // escaped path and query, as the client sent them
	header      http.Header
	sent        []byte
}

func serve(t *testing.T, status int, body string) (*dashboard, application.Dashboard) {
	t.Helper()
	return serveAs(t, status, "application/json", body)
}

func serveAs(t *testing.T, status int, contentType, body string) (*dashboard, application.Dashboard) {
	t.Helper()
	d := &dashboard{status: status, contentType: contentType, body: body}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		d.calls++
		d.method, d.path, d.header, d.sent = r.Method, r.URL.RequestURI(), r.Header.Clone(), sent
		d.mu.Unlock()
		w.Header().Set("Content-Type", d.contentType)
		w.WriteHeader(d.status)
		_, _ = io.WriteString(w, d.body)
	}))
	t.Cleanup(srv.Close)
	endpoint, err := domain.NewEndpoint(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return d, httpclient.New(endpoint, token, srv.Client())
}

// submission is the 201 answer of POST /api/runs: the run of the operator as it is, the item, itemCreated.
func submission(t *testing.T, item string, created bool) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"run": json.RawMessage(example(t, "run.json")), "item": item, "itemCreated": created})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// problem is an error document of the dashboard (api/openapi.yaml, Problem).
func problem(status int, code string, extra map[string]any) string {
	body := map[string]any{"type": "about:blank", "title": "t", "status": status, "code": code}
	for k, v := range extra {
		body[k] = v
	}
	data, _ := json.Marshal(body)
	return string(data)
}

// rejection is an error document of the operator, which the relay passes as it is.
func rejection(code string) string {
	return `{"error":{"code":"` + code + `","title":"t","hint":"h"}}`
}

func dashboardError(t *testing.T, err error) *application.DashboardError {
	t.Helper()
	var got *application.DashboardError
	if !errors.As(err, &got) {
		t.Fatalf("got %v, want a *DashboardError", err)
	}
	return got
}

// Scenario "Soumission" and "Soumission pour un item donné": one POST /api/runs, with item and requester, whose
// answer gives the run, the item and itemCreated.
func TestSubmitSendsOneRunOrderAndReadsTheSubmission(t *testing.T) {
	d, client := serve(t, 201, submission(t, "item-abc", true))

	got, err := client.Submit(context.Background(), application.Submission{
		Project: "nexus-dashboard", Workflow: "factory/apply-change", Inputs: map[string]string{"change": "x", "max_tasks": "3"},
		Item: "item-abc", Requester: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.calls != 1 || d.method != "POST" || d.path != "/api/runs" {
		t.Errorf("request: %d call(s), last %s %s", d.calls, d.method, d.path)
	}
	if d.header.Get("Authorization") != "Bearer "+token || d.header.Get("Content-Type") != "application/json" {
		t.Errorf("headers: %v", d.header)
	}
	var sent map[string]any
	if err := json.Unmarshal(d.sent, &sent); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"project": "nexus-dashboard", "workflow": "factory/apply-change", "inputs": map[string]any{"change": "x", "max_tasks": "3"},
		"item": "item-abc", "requester": "alice",
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("body = %s", d.sent)
	}
	run := got.Run
	if run.ID != "wr-7f3a" || run.State != domain.Queued || run.QueuePosition == nil || *run.QueuePosition != 2 {
		t.Errorf("run = %+v", run)
	}
	if got.Item != "item-abc" || !got.ItemCreated {
		t.Errorf("item %q, created %v", got.Item, got.ItemCreated)
	}
}

func TestSubmitWithoutItemRequesterOrInputsSendsNone(t *testing.T) {
	d, client := serve(t, 201, submission(t, "item-new", false))
	got, err := client.Submit(context.Background(), application.Submission{Project: "p", Workflow: "w"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"inputs", "item", "requester"} {
		if strings.Contains(string(d.sent), `"`+key+`"`) {
			t.Errorf("body sends %s: %s", key, d.sent)
		}
	}
	if d.path != "/api/runs" || got.Item != "item-new" || got.ItemCreated {
		t.Errorf("path %s, submitted %+v", d.path, got)
	}
}

func TestGetEscapesTheRunIdentifier(t *testing.T) {
	d, client := serve(t, 200, example(t, "run.json"))
	if _, err := client.Get(context.Background(), "wr-7f3a"); err != nil {
		t.Fatal(err)
	}
	if d.method != "GET" || d.path != "/api/operator/v1/runs/wr-7f3a" || d.header.Get("Authorization") != "Bearer "+token {
		t.Errorf("request: %s %s %v", d.method, d.path, d.header)
	}
	if _, err := client.Get(context.Background(), "a/b?c"); err != nil {
		t.Fatal(err)
	}
	if d.path != "/api/operator/v1/runs/a%2Fb%3Fc" {
		t.Errorf("path = %s", d.path)
	}
}

func TestListFiltersAndDecodes(t *testing.T) {
	d, client := serve(t, 200, example(t, "runs.json"))
	runs, err := client.List(context.Background(), application.ListFilter{Project: "nexus-dashboard", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if d.method != "GET" || d.path != "/api/operator/v1/runs?project=nexus-dashboard&state=running" || d.header.Get("Authorization") != "Bearer "+token {
		t.Errorf("request: %s %s", d.method, d.path)
	}
	if len(runs) != 1 || runs[0].ID != "wr-7f3a" || runs[0].State != domain.Running {
		t.Errorf("runs = %+v", runs)
	}
	if _, err := client.List(context.Background(), application.ListFilter{}); err != nil {
		t.Fatal(err)
	}
	if d.path != "/api/operator/v1/runs" {
		t.Errorf("an empty filter sends no query: %s", d.path)
	}
}

func TestCancelPostsToTheRun(t *testing.T) {
	d, client := serve(t, 200, example(t, "run-failed.json"))
	if _, err := client.Cancel(context.Background(), "wr-7f3b"); err != nil {
		t.Fatal(err)
	}
	if d.method != "POST" || d.path != "/api/operator/v1/runs/wr-7f3b/cancel" || d.header.Get("Authorization") != "Bearer "+token {
		t.Errorf("request: %s %s", d.method, d.path)
	}
}

func TestUsageAsksTheRelay(t *testing.T) {
	d, client := serve(t, 200, example(t, "usage.json"))
	if _, err := client.Usage(context.Background(), application.UsageQuery{Project: "nexus-dashboard"}); err != nil {
		t.Fatal(err)
	}
	if d.method != "GET" || d.path != "/api/operator/v1/usage?project=nexus-dashboard" || d.header.Get("Authorization") != "Bearer "+token {
		t.Errorf("request: %s %s", d.method, d.path)
	}
}

const (
	started   = `{"at":"2026-10-14T09:12:05Z","run_id":"wr-7f3a","state":"running","step":"init"}` + "\n"
	completed = `{"at":"2026-10-14T09:40:00Z","run_id":"wr-7f3a","state":"completed","exit_code":0}` + "\n"
)

func TestFollowReadsTheNDJSONStreamOfTheRelay(t *testing.T) {
	d, client := serveAs(t, 200, "application/x-ndjson", started+completed)
	var states []domain.State
	err := client.Follow(context.Background(), "wr-7f3a", func(ev domain.Event) error {
		states = append(states, ev.State)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.method != "GET" || d.path != "/api/operator/v1/runs/wr-7f3a/events" || d.header.Get("Authorization") != "Bearer "+token {
		t.Errorf("request: %s %s", d.method, d.path)
	}
	if !reflect.DeepEqual(states, []domain.State{domain.Running, domain.Completed}) {
		t.Errorf("states = %v", states)
	}
}

func TestFollowOfAStreamCutBeforeATerminalStateIsUnreachable(t *testing.T) {
	_, client := serveAs(t, 200, "application/x-ndjson", started)
	err := client.Follow(context.Background(), "wr-7f3a", func(domain.Event) error { return nil })
	if got := dashboardError(t, err); got.Code != "unreachable" || got.Subject != "wr-7f3a" {
		t.Fatalf("got %+v", got)
	}
}

// The relayed answers of the operator and the problems of the dashboard both become coded errors.
func TestAnswersBecomeCodedErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		code   string
	}{
		{"operator 401", 401, rejection("unauthorized"), "unauthorized"},
		{"401 without a body (scenario Jeton client refusé)", 401, "", "unauthorized"},
		{"dashboard 401 problem", 401, problem(401, "unauthorized", nil), "unauthorized"},
		{"run unknown", 404, rejection("run_unknown"), "run_unknown"},
		{"input invalid", 422, rejection("input_invalid"), "input_invalid"},
		{"run terminal", 409, rejection("run_terminal"), "run_terminal"},
		{"scenario Opérateur injoignable derrière le tableau de bord", 502, problem(502, "operator_unreachable", nil), "operator_unreachable"},
		{"scenario Jeton de l'opérateur refusé", 502, problem(502, "operator_unauthorized", nil), "operator_unauthorized"},
		// Not an error body: a proxy page, an empty answer.
		{"proxy page", 502, "<html>Bad gateway</html>", "unreachable"},
		{"empty 500", 500, "", "unreachable"},
		// A code the client does not know reads as unreachable: it must not print what it cannot explain.
		{"unknown operator code", 418, rejection("teapot"), "unreachable"},
		{"unknown dashboard code", 400, problem(400, "teapot", nil), "unreachable"},
		{"unreadable 2xx", 200, "{not json", "unreachable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, client := serve(t, c.status, c.body)
			_, err := client.Get(context.Background(), "wr-1")
			if got := dashboardError(t, err); got.Code != c.code {
				t.Errorf("%d %q: got code %q, want %s", c.status, c.body, got.Code, c.code)
			}
		})
	}
}

// Scenario "Item inconnu": a 404 item_not_found after a submission for item-x reads as item_unknown about item-x.
func TestSubmitOfAnUnknownItemIsItemUnknown(t *testing.T) {
	_, client := serve(t, 404, problem(404, "item_not_found", nil))
	_, err := client.Submit(context.Background(), application.Submission{Project: "p", Workflow: "w", Item: "item-x"})
	if got := dashboardError(t, err); got.Code != "item_unknown" || got.Subject != "item-x" {
		t.Fatalf("got %+v", got)
	}
}

// Scenario "Item d'un autre projet".
func TestSubmitForAnItemOfAnotherProjectIsItemMismatch(t *testing.T) {
	_, client := serve(t, 409, problem(409, "item_mismatch", nil))
	_, err := client.Submit(context.Background(), application.Submission{Project: "p2", Workflow: "w", Item: "item-x"})
	if got := dashboardError(t, err); got.Code != "item_mismatch" || got.Subject != "item-x" {
		t.Fatalf("got %+v", got)
	}
}

// Scenario "Plusieurs items pour un change": the change comes from the change input, the items from the problem.
func TestSubmitForAnAmbiguousChangeIsItemAmbiguous(t *testing.T) {
	_, client := serve(t, 409, problem(409, "item_ambiguous", map[string]any{"items": []string{"item-a", "item-b"}}))
	_, err := client.Submit(context.Background(), application.Submission{Project: "p", Workflow: "w", Inputs: map[string]string{"change": "c"}})
	got := dashboardError(t, err)
	if got.Code != "item_ambiguous" || got.Change != "c" || !reflect.DeepEqual(got.Items, []string{"item-a", "item-b"}) {
		t.Fatalf("got %+v", got)
	}
}

// Scenario "Projet inconnu": a run_not_started whose refusal has a known code takes that code.
func TestRunNotStartedTakesTheKnownCodeOfTheRefusal(t *testing.T) {
	for _, code := range []string{"project_unknown", "input_invalid"} {
		t.Run(code, func(t *testing.T) {
			refusal := map[string]any{"refusal": map[string]string{"code": code, "title": "rt", "hint": "rh"}}
			_, client := serve(t, 502, problem(502, "run_not_started", refusal))
			_, err := client.Submit(context.Background(), application.Submission{Project: "demo", Workflow: "w"})
			if got := dashboardError(t, err); got.Code != code || got.Subject != "demo" {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestRunNotStartedKeepsAnOtherRefusal(t *testing.T) {
	refusal := map[string]any{"refusal": map[string]string{"code": "credentials_missing", "title": "Les identifiants manquent.", "hint": "Ajoutez-les."}}
	_, client := serve(t, 502, problem(502, "run_not_started", refusal))
	_, err := client.Submit(context.Background(), application.Submission{Project: "p", Workflow: "w"})
	got := dashboardError(t, err)
	want := &application.Refusal{Code: "credentials_missing", Title: "Les identifiants manquent.", Hint: "Ajoutez-les."}
	if got.Code != "run_not_started" || !reflect.DeepEqual(got.Refusal, want) {
		t.Fatalf("got %+v, refusal %+v", got, got.Refusal)
	}
}

func TestRunNotStartedWithoutRefusal(t *testing.T) {
	_, client := serve(t, 502, problem(502, "run_not_started", map[string]any{"run": "wr-9"}))
	_, err := client.Submit(context.Background(), application.Submission{Project: "p", Workflow: "w"})
	if got := dashboardError(t, err); got.Code != "run_not_started" || got.Refusal != nil {
		t.Fatalf("got %+v", got)
	}
}

func TestErrorsNameWhatWasAskedFor(t *testing.T) {
	_, client := serve(t, 404, rejection("run_unknown"))
	_, err := client.Get(context.Background(), "wr-9")
	if got := dashboardError(t, err); got.Subject != "wr-9" {
		t.Fatalf("got %+v", got)
	}
}

func TestErrorsNeverCarryTheTokenOrInputValues(t *testing.T) {
	_, client := serve(t, 401, "")
	_, err := client.Submit(context.Background(), application.Submission{Project: "p", Workflow: "w", Inputs: map[string]string{"key": "s3cret-value"}})
	got := dashboardError(t, err)
	for _, text := range []string{err.Error(), got.Subject, got.Change} {
		if strings.Contains(text, token) || strings.Contains(text, "s3cret-value") {
			t.Errorf("leak: %q", text)
		}
	}
}

// Scenario "Tableau de bord injoignable": a refused connection reads as unreachable and keeps its cause.
func TestUnreachableDashboardKeepsItsCause(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	endpoint, _ := domain.NewEndpoint(srv.URL)
	client := httpclient.New(endpoint, token, srv.Client())
	srv.Close() // nothing listens any more

	_, err := client.Get(context.Background(), "wr-1")
	if got := dashboardError(t, err); got.Code != "unreachable" || got.Unwrap() == nil {
		t.Fatalf("got %+v", got)
	}
}

func TestCancelledContextStopsTheCall(t *testing.T) {
	_, client := serve(t, 200, example(t, "run.json"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := client.Get(ctx, "wr-1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
