package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/susancli/domain"
	"github.com/gplanchat/susan/internal/susancli/infrastructure/httpclient"
)

// testToken is the client token of the tests: the fake dashboard answers 401 to any other.
const testToken = "tok-3f9a"

// reply is what a route of the fake dashboard answers.
type reply struct {
	status      int
	contentType string
	body        string
}

func jsonReply(status int, body string) reply { return reply{status, "application/json", body} }

// received is a request the fake dashboard received.
type received struct {
	method, path, query, body string
	header                    http.Header
}

// dashboard is the fake dashboard of the tests: it answers each route with the reply the test gives and records the
// requests, in order.
type dashboard struct {
	url      string
	mu       sync.Mutex
	requests []received
}

func (d *dashboard) seen() []received {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]received(nil), d.requests...)
}

// fakeDashboard serves routes keyed by their pattern ("POST /api/runs", "GET /api/operator/v1/runs/{id}"). A request
// without "Authorization: Bearer <testToken>" gets a 401 without a body. The exchange goes through the real HTTP
// client, built with testToken.
func fakeDashboard(t *testing.T, routes map[string]reply) (*dashboard, Deps, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	d := &dashboard{}
	mux := http.NewServeMux()
	for pattern, r := range routes {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", r.contentType)
			w.WriteHeader(r.status)
			_, _ = io.WriteString(w, r.body)
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		d.requests = append(d.requests, received{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(data), r.Header.Clone()})
		d.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	d.url = srv.URL
	endpoint, err := domain.NewEndpoint(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	return d, Deps{
		Open: func() (Session, error) {
			return Session{Dashboard: httpclient.New(endpoint, testToken, srv.Client()), Endpoint: srv.URL}, nil
		},
		Requester: func() string { return "alice" },
		Stdout:    &out, Stderr: &errOut,
	}, &out, &errOut
}

// only checks that the dashboard received exactly one request, with the client token, and returns it.
func only(t *testing.T, d *dashboard) received {
	t.Helper()
	seen := d.seen()
	if len(seen) != 1 {
		t.Fatalf("the dashboard received %d request(s), want 1: %+v", len(seen), seen)
	}
	if seen[0].header.Get("Authorization") != "Bearer "+testToken {
		t.Errorf("Authorization %q", seen[0].header.Get("Authorization"))
	}
	return seen[0]
}

// started201 is the answer of POST /api/runs (RunStart): the run of the operator, the item, itemCreated.
func started201(t *testing.T, item string, created bool) reply {
	t.Helper()
	data, err := json.Marshal(map[string]any{"run": json.RawMessage(example(t, "run.json")), "item": item, "itemCreated": created})
	if err != nil {
		t.Fatal(err)
	}
	return jsonReply(201, string(data))
}

func problemReply(status int, code string, extra map[string]any) reply {
	body := map[string]any{"type": "about:blank", "title": "t", "status": status, "code": code}
	for k, v := range extra {
		body[k] = v
	}
	data, _ := json.Marshal(body)
	return reply{status, "application/problem+json", string(data)}
}

// Scenarios "Soumission" and "Run en file d'attente".
func TestSubmitMakesOneCallAndShowsTheQueuedRunAndItsItem(t *testing.T) {
	d, deps, out, errOut := fakeDashboard(t, map[string]reply{"POST /api/runs": started201(t, "item-abc", true)})
	args := []string{"submit", "--project", "p", "--workflow", "factory/apply-change", "--input", "change=x"}
	if code := Execute(context.Background(), args, deps); code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	req := only(t, d)
	if req.method != "POST" || req.path != "/api/runs" {
		t.Errorf("request %s %s", req.method, req.path)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(req.body), &sent); err != nil {
		t.Fatalf("body %q: %v", req.body, err)
	}
	if sent["project"] != "p" || sent["workflow"] != "factory/apply-change" || sent["requester"] != "alice" {
		t.Errorf("body %s", req.body)
	}
	for _, want := range []string{"wr-7f3a", "queued (position 2)", "Item : item-abc"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout %q misses %q", out, want)
		}
	}
}

// Scenario "Soumission pour un item donné".
func TestSubmitForAGivenItemSendsItAndTheRequester(t *testing.T) {
	d, deps, out, errOut := fakeDashboard(t, map[string]reply{"POST /api/runs": started201(t, "item-abc", false)})
	args := []string{"submit", "--project", "p", "--workflow", "w", "--item", "item-abc", "--output", "json"}
	if code := Execute(context.Background(), args, deps); code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	req := only(t, d)
	var sent map[string]any
	if err := json.Unmarshal([]byte(req.body), &sent); err != nil {
		t.Fatalf("body %q: %v", req.body, err)
	}
	if req.path != "/api/runs" || sent["item"] != "item-abc" || sent["requester"] != "alice" {
		t.Errorf("request %s %s", req.path, req.body)
	}
	sameJSON(t, out.String(), submissionJSON(t, "item-abc", false))
}

// Scenarios "Liste", "Lecture d'un run" and "Annulation": each command calls the relay and exits with 0.
func TestReadCommandsCallTheRelay(t *testing.T) {
	cancelled := strings.Replace(string(example(t, "run-failed.json")), `"failed"`, `"cancelled"`, 1)
	cases := []struct {
		name         string
		args         []string
		route        string
		reply        reply
		method, path string
		query        string
		stdoutHas    string
	}{
		{"list", []string{"list", "--project", "p", "--state", "running"}, "GET /api/operator/v1/runs",
			jsonReply(200, string(example(t, "runs.json"))), "GET", "/api/operator/v1/runs", "project=p&state=running", "wr-7f3a  running"},
		{"get", []string{"get", "wr-1"}, "GET /api/operator/v1/runs/{id}",
			jsonReply(200, string(example(t, "run.json"))), "GET", "/api/operator/v1/runs/wr-1", "", "queued"},
		{"cancel", []string{"cancel", "wr-1"}, "POST /api/operator/v1/runs/{id}/cancel",
			jsonReply(200, cancelled), "POST", "/api/operator/v1/runs/wr-1/cancel", "", "cancelled"},
		// Scenario "Lecture d'un run en échec": the state is shown, the command succeeds.
		{"get of a failed run", []string{"get", "wr-1"}, "GET /api/operator/v1/runs/{id}",
			jsonReply(200, string(example(t, "run-failed.json"))), "GET", "/api/operator/v1/runs/wr-1", "", "failed"},
		{"list with a failed run", []string{"list"}, "GET /api/operator/v1/runs",
			jsonReply(200, `{"runs":[`+string(example(t, "run-failed.json"))+`]}`), "GET", "/api/operator/v1/runs", "", "failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, deps, out, errOut := fakeDashboard(t, map[string]reply{c.route: c.reply})
			if code := Execute(context.Background(), c.args, deps); code != 0 {
				t.Fatalf("exit %d, want 0: %s %s", code, out, errOut)
			}
			req := only(t, d)
			if req.method != c.method || req.path != c.path || req.query != c.query {
				t.Errorf("request %s %s?%s", req.method, req.path, req.query)
			}
			if !strings.Contains(out.String(), c.stdoutHas) {
				t.Errorf("stdout %q misses %q", out, c.stdoutHas)
			}
		})
	}
}

func TestJSONOutputRoundTripsThroughTheClient(t *testing.T) {
	_, deps, out, _ := fakeDashboard(t, map[string]reply{"GET /api/operator/v1/runs/{id}": jsonReply(200, string(example(t, "run-failed.json")))})
	if code := Execute(context.Background(), []string{"get", "wr-7f3b", "--output", "json"}, deps); code != 0 {
		t.Fatalf("exit %d", code)
	}
	sameJSON(t, out.String(), example(t, "run-failed.json"))
}

const (
	started   = `{"at":"2026-10-14T09:12:05Z","run_id":"wr-7f3a","state":"running","step":"init"}` + "\n"
	completed = `{"at":"2026-10-14T09:40:00Z","run_id":"wr-7f3a","state":"completed","exit_code":0}` + "\n"
	failedEv  = `{"at":"2026-10-14T09:40:00Z","run_id":"wr-7f3a","state":"failed","exit_code":30}` + "\n"
)

func events(body string) map[string]reply {
	return map[string]reply{"GET /api/operator/v1/runs/{id}/events": {200, "application/x-ndjson", body}}
}

// Scenarios "Suivi" and "Run en échec".
func TestWatchExitCodeFollowsTheFinalState(t *testing.T) {
	for _, c := range []struct {
		name, body string
		exit       int
	}{
		{"completed", started + completed, 0},
		{"failed", started + failedEv, 1},
		{"cancelled", started + strings.Replace(failedEv, "failed", "cancelled", 1), 1},
		{"lost", started + strings.Replace(failedEv, "failed", "lost", 1), 1},
		{"stream cut before a terminal state", started, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, deps, out, errOut := fakeDashboard(t, events(c.body))
			if code := Execute(context.Background(), []string{"watch", "wr-7f3a"}, deps); code != c.exit {
				t.Fatalf("exit %d, want %d: %s %s", code, c.exit, out, errOut)
			}
			if req := only(t, d); req.method != "GET" || req.path != "/api/operator/v1/runs/wr-7f3a/events" {
				t.Errorf("request %s %s", req.method, req.path)
			}
			if !strings.Contains(out.String(), "running  init") {
				t.Errorf("stdout %q", out)
			}
		})
	}
}

func TestWatchJSONIsOneEventPerLine(t *testing.T) {
	_, deps, out, _ := fakeDashboard(t, events(started+failedEv))
	if code := Execute(context.Background(), []string{"watch", "wr-7f3a", "--output", "json"}, deps); code != 1 {
		t.Fatalf("exit %d", code)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines: %q", lines)
	}
	sameJSON(t, lines[0], example(t, "event.json"))
}

func TestWatchOfAnUnknownRun(t *testing.T) {
	_, deps, _, errOut := fakeDashboard(t, map[string]reply{
		"GET /api/operator/v1/runs/{id}/events": jsonReply(404, `{"error":{"code":"run_unknown","title":"t","hint":"h"}}`),
	})
	if code := Execute(context.Background(), []string{"watch", "nope"}, deps); code != 2 || !strings.Contains(errOut.String(), "« nope »") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

// Scenario "Consommation".
func TestUsageReadsTheTotalsPerModel(t *testing.T) {
	usage := map[string]reply{"GET /api/operator/v1/usage": jsonReply(200, string(example(t, "usage.json")))}
	d, deps, out, _ := fakeDashboard(t, usage)
	args := []string{"usage", "--project", "nexus-dashboard", "--since", "2026-10-13T09:00:00Z", "--until", "2026-10-14T09:00:00Z"}
	if code := Execute(context.Background(), args, deps); code != 0 {
		t.Fatalf("exit %d", code)
	}
	req := only(t, d)
	if req.path != "/api/operator/v1/usage" || req.query != "project=nexus-dashboard&since=2026-10-13T09%3A00%3A00Z&until=2026-10-14T09%3A00%3A00Z" {
		t.Errorf("request %s?%s", req.path, req.query)
	}
	if !strings.Contains(out.String(), "haiku") || !strings.Contains(out.String(), "113991 (répartition inconnue)") {
		t.Errorf("stdout %q", out)
	}
	_, deps, out, _ = fakeDashboard(t, usage)
	Execute(context.Background(), []string{"usage", "--project", "nexus-dashboard", "--output", "json"}, deps)
	sameJSON(t, out.String(), example(t, "usage.json"))
}

func TestUsageSinceAsADuration(t *testing.T) {
	d, deps, _, _ := fakeDashboard(t, map[string]reply{"GET /api/operator/v1/usage": jsonReply(200, string(example(t, "usage.json")))})
	deps.Now = func() time.Time { return time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC) }
	if code := Execute(context.Background(), []string{"usage", "--project", "p", "--since", "24h"}, deps); code != 0 {
		t.Fatalf("exit %d", code)
	}
	query := only(t, d).query
	if !strings.Contains(query, "since=2026-10-13T09%3A00%3A00Z") || !strings.Contains(query, "until=2026-10-14T09%3A00%3A00Z") {
		t.Errorf("query %q", query)
	}
}

func TestUsageNeedsAProjectAndAReadableDate(t *testing.T) {
	for _, args := range [][]string{{"usage"}, {"usage", "--project", "p", "--since", "hier"}, {"usage", "--project", "p", "--until", "demain"}} {
		d, deps, _, _ := fakeDashboard(t, nil)
		if code := Execute(context.Background(), args, deps); code != 2 || len(d.seen()) != 0 {
			t.Errorf("%v: exit %d, %d request(s)", args, code, len(d.seen()))
		}
	}
}

// Every failure of the dashboard exits with 2 and its code, in JSON on standard error.
func TestDashboardFailuresExitWithTwo(t *testing.T) {
	submit := []string{"submit", "--project", "p", "--workflow", "w"}
	cases := []struct {
		name      string
		args      []string
		routes    map[string]reply
		code      string
		stderrHas []string
	}{
		{"scenario Jeton client refusé", []string{"list"},
			map[string]reply{"GET /api/operator/v1/runs": {401, "", ""}}, "unauthorized", []string{"susan solo login"}},
		{"scenario Opérateur injoignable derrière le tableau de bord", []string{"list"},
			map[string]reply{"GET /api/operator/v1/runs": problemReply(502, "operator_unreachable", nil)}, "operator_unreachable", []string{"docker compose ps"}},
		{"scenario Jeton de l'opérateur refusé", []string{"get", "wr-1"},
			map[string]reply{"GET /api/operator/v1/runs/{id}": problemReply(502, "operator_unauthorized", nil)}, "operator_unauthorized", []string{"docker compose restart dashboard"}},
		{"cancel of a finished run", []string{"cancel", "wr-7f3b"},
			map[string]reply{"POST /api/operator/v1/runs/{id}/cancel": jsonReply(409, `{"error":{"code":"run_terminal","title":"t","hint":"h"}}`)}, "run_terminal", []string{"wr-7f3b"}},
		{"scenario Projet inconnu", append(submit[:len(submit):len(submit)], "--project", "demo"),
			map[string]reply{"POST /api/runs": problemReply(502, "run_not_started", map[string]any{"refusal": map[string]string{"code": "project_unknown", "title": "rt", "hint": "rh"}})},
			"project_unknown", []string{"demo"}},
		{"scenario Item inconnu", append(submit[:len(submit):len(submit)], "--item", "item-x"),
			map[string]reply{"POST /api/runs": problemReply(404, "item_not_found", nil)}, "item_unknown", []string{"item-x"}},
		{"scenario Plusieurs items pour un change", append(submit[:len(submit):len(submit)], "--input", "change=c-42"),
			map[string]reply{"POST /api/runs": problemReply(409, "item_ambiguous", map[string]any{"items": []string{"item-a", "item-b"}})},
			"item_ambiguous", []string{"c-42", "item-a", "item-b", "--item"}},
		{"scenario Item d'un autre projet", []string{"submit", "--project", "p2", "--workflow", "w", "--item", "item-abc"},
			map[string]reply{"POST /api/runs": problemReply(409, "item_mismatch", nil)}, "item_mismatch", []string{"item-abc", "--item"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, deps, out, errOut := fakeDashboard(t, c.routes)
			if code := Execute(context.Background(), append(c.args, "--output", "json"), deps); code != 2 {
				t.Fatalf("exit %d, want 2: %s %s", code, out, errOut)
			}
			var got struct {
				Error struct{ Code, Title, Hint string }
			}
			if err := json.Unmarshal(errOut.Bytes(), &got); err != nil || got.Error.Code != c.code {
				t.Fatalf("stderr %q, want code %s (%v)", errOut, c.code, err)
			}
			for _, want := range c.stderrHas {
				if !strings.Contains(got.Error.Title+got.Error.Hint, want) {
					t.Errorf("failure %+v does not cite %q", got.Error, want)
				}
			}
		})
	}
}

// A client token that the dashboard does not know: 401 without a body, unauthorized.
func TestWrongClientTokenIsUnauthorized(t *testing.T) {
	d, deps, _, errOut := fakeDashboard(t, map[string]reply{"GET /api/operator/v1/runs": jsonReply(200, `{"runs":[]}`)})
	endpoint, err := domain.NewEndpoint(d.url)
	if err != nil {
		t.Fatal(err)
	}
	deps.Open = func() (Session, error) {
		return Session{Dashboard: httpclient.New(endpoint, "another-token", http.DefaultClient), Endpoint: d.url}, nil
	}
	if code := Execute(context.Background(), []string{"list", "--output", "json"}, deps); code != 2 || !strings.Contains(errOut.String(), `"unauthorized"`) {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

// Scenario "Tableau de bord injoignable": exit 2, unreachable, and the text cites the configured address.
func TestUnreachableDashboardCitesItsAddress(t *testing.T) {
	_, deps, _, errOut := fakeDashboard(t, nil)
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens on this address any more
	closed, err := domain.NewEndpoint(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	deps.Open = func() (Session, error) {
		return Session{Dashboard: httpclient.New(closed, testToken, http.DefaultClient), Endpoint: srv.URL}, nil
	}
	if code := Execute(context.Background(), []string{"get", "wr-1", "--output", "json"}, deps); code != 2 {
		t.Fatalf("exit %d", code)
	}
	var got struct {
		Error struct{ Code, Title, Hint string }
	}
	if err := json.Unmarshal(errOut.Bytes(), &got); err != nil || got.Error.Code != "unreachable" || !strings.Contains(got.Error.Title, srv.URL) {
		t.Errorf("stderr %q, want unreachable citing %s", errOut, srv.URL)
	}
}
