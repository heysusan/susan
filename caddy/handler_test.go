package nexusdashboard_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"

	nexusdashboard "github.com/gplanchat/susan/caddy"
)

func parse(t *testing.T, input string) (*nexusdashboard.Handler, error) {
	t.Helper()
	h := &nexusdashboard.Handler{}
	return h, h.UnmarshalCaddyfile(caddyfile.NewTestDispenser(input))
}

func TestReadsEveryDirectiveOfTheCaddyfile(t *testing.T) {
	h, err := parse(t, `nexus_dashboard {
		states_dir /var/awf/states
		mercure_hub_url http://localhost:2019/.well-known/mercure
		mercure_issuer https://issuer.test
		mercure_publisher_secret s3cret
		poll_interval 500ms
		servers_file /var/awf/servers.json
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if h.StatesDir != "/var/awf/states" || h.MercureHubURL != "http://localhost:2019/.well-known/mercure" ||
		h.MercureIssuer != "https://issuer.test" || h.MercurePublisherSecret != "s3cret" || time.Duration(h.PollInterval) != 500*time.Millisecond || h.ServersFile != "/var/awf/servers.json" {
		t.Fatalf("handler = %+v", h)
	}
}

func TestRejectsAnUnknownDirective(t *testing.T) {
	if _, err := parse(t, "nexus_dashboard {\n\tstate_dir /x\n}"); err == nil {
		t.Fatal("a misspelled directive must not be ignored")
	}
}

func TestRejectsABadPollInterval(t *testing.T) {
	_, err := parse(t, "nexus_dashboard {\n\tpoll_interval soon\n}")
	var invalid *nexusdashboard.InvalidDirectiveError
	if !errors.As(err, &invalid) || invalid.Directive != "poll_interval" {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateNamesTheMissingDirective(t *testing.T) {
	complete := func() *nexusdashboard.Handler {
		return &nexusdashboard.Handler{StatesDir: "/s", MercureHubURL: "http://h", MercurePublisherSecret: "x"}
	}
	for directive, mutate := range map[string]func(*nexusdashboard.Handler){
		"states_dir":               func(h *nexusdashboard.Handler) { h.StatesDir = "" },
		"mercure_hub_url":          func(h *nexusdashboard.Handler) { h.MercureHubURL = "" },
		"mercure_publisher_secret": func(h *nexusdashboard.Handler) { h.MercurePublisherSecret = "" },
	} {
		h := complete()
		mutate(h)
		err := h.Validate()
		var missing *nexusdashboard.MissingDirectiveError
		if !errors.As(err, &missing) || missing.Directive != directive || !strings.Contains(err.Error(), directive) {
			t.Fatalf("%s: err = %v", directive, err)
		}
	}
	if err := complete().Validate(); err != nil {
		t.Fatalf("a complete configuration is valid: %v", err)
	}
}

func TestValidateRefusesANegativePollInterval(t *testing.T) {
	h := &nexusdashboard.Handler{StatesDir: "/s", MercureHubURL: "http://h", MercurePublisherSecret: "x", PollInterval: caddy.Duration(-time.Second)}
	var invalid *nexusdashboard.InvalidDirectiveError
	if err := h.Validate(); !errors.As(err, &invalid) || invalid.Directive != "poll_interval" {
		t.Fatalf("err = %v", err)
	}
}

const stateFile = `{"WorkflowID":"run-1","WorkflowName":"apply-task","Status":"running","CurrentStep":"build",
 "States":{"init":{"Name":"init","Status":"completed","StartedAt":"2026-10-13T08:00:00Z","CompletedAt":"2026-10-13T08:00:05Z"}},
 "StartedAt":"2026-10-13T08:00:00Z","CompletedAt":"0001-01-01T00:00:00Z"}`

func provisioned(t *testing.T, dir, hub string) *nexusdashboard.Handler {
	t.Helper()
	h := &nexusdashboard.Handler{StatesDir: dir, MercureHubURL: hub, MercurePublisherSecret: "s", PollInterval: caddy.Duration(10 * time.Millisecond)}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := h.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.Validate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cleanup() })
	return h
}

func serve(t *testing.T, h *nexusdashboard.Handler, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	next := caddyNext(func(w http.ResponseWriter, _ *http.Request) error { w.WriteHeader(http.StatusTeapot); return nil })
	if err := h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil), next); err != nil {
		t.Fatal(err)
	}
	return rec.Code, rec.Body.String()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestServesTheRunsOfTheStatesFolderAndPublishesOnlyWhatHappensAfterStart(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("run-1.json", stateFile)
	var posts atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { posts.Add(1) }))
	t.Cleanup(hub.Close)

	h := provisioned(t, dir, hub.URL)

	eventually(t, "the existing run", func() bool { _, body := serve(t, h, "/runs"); return strings.Contains(body, `"run-1"`) })
	if n := posts.Load(); n != 0 {
		t.Fatalf("the history was published: %d posts", n)
	}

	write("run-2.json", strings.NewReplacer("run-1", "run-2").Replace(stateFile))
	eventually(t, "the new run", func() bool { _, body := serve(t, h, "/runs"); return strings.Contains(body, `"run-2"`) })
	eventually(t, "its publication", func() bool { return posts.Load() > 0 })
}

func TestReportsTheSourceAsUnavailableWhenTheFolderIsMissing(t *testing.T) {
	h := provisioned(t, filepath.Join(t.TempDir(), "nope"), "http://127.0.0.1:1")
	eventually(t, "the unavailable state", func() bool {
		code, body := serve(t, h, "/source")
		return code == 200 && strings.Contains(body, `"state":"unavailable"`)
	})
}

func TestCleanupStopsTheSynchronization(t *testing.T) {
	dir := t.TempDir()
	h := provisioned(t, dir, "http://127.0.0.1:1")
	if err := h.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if err := h.Cleanup(); err != nil {
		t.Fatalf("a second cleanup must be harmless: %v", err)
	}
}

func TestValidateRefusesAServersFileThatIsAFolder(t *testing.T) {
	h := &nexusdashboard.Handler{StatesDir: "/s", MercureHubURL: "http://h", MercurePublisherSecret: "x", ServersFile: "/var/awf/"}
	var invalid *nexusdashboard.InvalidDirectiveError
	if err := h.Validate(); !errors.As(err, &invalid) || invalid.Directive != "servers_file" {
		t.Fatalf("err = %v", err)
	}
	h.ServersFile = ""
	if err := h.Validate(); err != nil {
		t.Fatalf("the directive is optional: %v", err)
	}
}

func send(t *testing.T, h *nexusdashboard.Handler, method, target, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	next := caddyNext(func(w http.ResponseWriter, _ *http.Request) error { w.WriteHeader(http.StatusTeapot); return nil })
	if err := h.ServeHTTP(rec, req, next); err != nil {
		t.Fatal(err)
	}
	return rec.Code, rec.Body.String()
}

func provisionedWithServersFile(t *testing.T, serversFile string) *nexusdashboard.Handler {
	t.Helper()
	h := &nexusdashboard.Handler{StatesDir: t.TempDir(), MercureHubURL: "http://127.0.0.1:1", MercurePublisherSecret: "s", ServersFile: serversFile, PollInterval: caddy.Duration(time.Hour)}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := h.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cleanup() })
	return h
}

func TestServesTheRunsAndTheServersRoutesTogether(t *testing.T) {
	h := provisionedWithServersFile(t, filepath.Join(t.TempDir(), "servers.json"))
	if code, body := serve(t, h, "/runs"); code != 200 || !strings.Contains(body, `"items"`) {
		t.Fatalf("/runs: %d %s", code, body)
	}
	if code, body := serve(t, h, "/servers"); code != 200 || !strings.Contains(body, `"items":[]`) {
		t.Fatalf("/servers: %d %s", code, body)
	}
	if code, _ := serve(t, h, "/nope"); code != http.StatusNotFound {
		t.Fatalf("an unknown route is not found: %d", code)
	}
}

func TestRegisteredServersSurviveARestartWhenAFileIsGiven(t *testing.T) {
	file := filepath.Join(t.TempDir(), "servers.json")
	first := provisionedWithServersFile(t, file)
	if code, body := send(t, first, http.MethodPost, "/servers", `{"name":"park","url":"http://127.0.0.1:1"}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	if err := first.Cleanup(); err != nil {
		t.Fatal(err)
	}
	second := provisionedWithServersFile(t, file)
	code, body := serve(t, second, "/servers")
	if code != 200 || !strings.Contains(body, `"name":"park"`) || !strings.Contains(body, `"state":"unreachable"`) {
		t.Fatalf("after the restart: %d %s", code, body)
	}
}

func TestRegisteredServersAreKeptInMemoryWithoutAFile(t *testing.T) {
	h := provisionedWithServersFile(t, "")
	if code, body := send(t, h, http.MethodPost, "/servers", `{"name":"park","url":"http://127.0.0.1:1"}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	if code, body := serve(t, h, "/servers"); code != 200 || !strings.Contains(body, `"name":"park"`) {
		t.Fatalf("list: %d %s", code, body)
	}
}

func TestTheRunsOfARegisteredAwfServeAppearWithTheirProject(t *testing.T) {
	// A server that answers like awf serve: one finished execution and its event stream.
	event := func(data string) string { return "data: " + data + "\n\n" }
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/executions":
			_, _ = w.Write([]byte(`{"body":{"executions":[{"execution_id":"srv-1","workflow_name":"deploy","status":"completed","current_step":"","started_at":"2026-10-27T09:00:00Z","updated_at":"2026-10-27T09:00:07Z"}]}}`))
		case strings.HasSuffix(r.URL.Path, "/events"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(
				event(`{"kind":"step.started","run_id":"srv-1","status":"running","step":"package"}`) +
					event(`{"kind":"step.completed","run_id":"srv-1","status":"completed","step":"package"}`) +
					event(`{"kind":"workflow.completed","run_id":"srv-1","status":"completed"}`)))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)

	h := provisioned(t, t.TempDir(), "http://127.0.0.1:1")
	if _, body := serve(t, h, "/runs"); strings.Contains(body, "srv-1") {
		t.Fatalf("a run appeared before any server was registered: %s", body)
	}
	if code, body := send(t, h, http.MethodPost, "/servers", `{"name":"park","url":"`+fake.URL+`"}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	eventually(t, "the run of the registered server", func() bool {
		_, body := serve(t, h, "/runs/srv-1")
		return strings.Contains(body, `"project":"park"`) && strings.Contains(body, `"status":"completed"`) && strings.Contains(body, `"package"`)
	})
}

func TestTheWorkflowOfARunIsReadOnTheServerThatProducedIt(t *testing.T) {
	event := func(data string) string { return "data: " + data + "\n\n" }
	var asked atomic.Value
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/executions":
			_, _ = w.Write([]byte(`{"body":{"executions":[{"execution_id":"srv-1","workflow_name":"deploy","status":"completed","started_at":"2026-10-27T09:00:00Z","updated_at":"2026-10-27T09:00:07Z"}]}}`))
		case strings.HasSuffix(r.URL.Path, "/events"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(event(`{"kind":"step.started","run_id":"srv-1","status":"running","step":"package"}`) +
				event(`{"kind":"step.completed","run_id":"srv-1","status":"completed","step":"package"}`)))
		case r.URL.Path == "/api/workflows/local/deploy":
			asked.Store(r.URL.Path)
			_, _ = w.Write([]byte(`{"body":{"Name":"deploy","Version":"1.0.0","Initial":"package","SourceDir":"/var/lib/not-for-the-browser",
				"Steps":{"package":{"Name":"package","Type":"command","Command":"make","OnSuccess":"done"},"done":{"Name":"done","Type":"terminal","Status":"success"}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)

	h := provisioned(t, t.TempDir(), "http://127.0.0.1:1")
	if code, body := send(t, h, http.MethodPost, "/servers", `{"name":"park","url":"`+fake.URL+`"}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	eventually(t, "the run of the registered server", func() bool {
		_, body := serve(t, h, "/runs/srv-1")
		return strings.Contains(body, `"project":"park"`)
	})
	code, body := serve(t, h, "/runs/srv-1/workflow")
	if code != 200 || !strings.Contains(body, `"initial":"package"`) || !strings.Contains(body, `"command":"make"`) || !strings.Contains(body, `"type":"step"`) {
		t.Fatalf("workflow: %d %s", code, body)
	}
	if strings.Contains(body, "not-for-the-browser") {
		t.Fatalf("the folder of the server reaches the browser: %s", body)
	}
	if asked.Load() != "/api/workflows/local/deploy" {
		t.Fatalf("asked %v", asked.Load())
	}
	// Once the server is removed, the workflow is no longer readable and the answer says why.
	_, listing := serve(t, h, "/servers")
	var id string
	if i := strings.Index(listing, `"id":"`); i >= 0 {
		id = strings.SplitN(listing[i+6:], `"`, 2)[0]
	}
	if code, body := send(t, h, http.MethodDelete, "/servers/"+id, ""); code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", code, body)
	}
	if code, body := serve(t, h, "/runs/srv-1/workflow"); code != http.StatusConflict || !strings.Contains(body, "server_not_registered") {
		t.Fatalf("after the removal: %d %s", code, body)
	}
}
