package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	opapp "github.com/gplanchat/susan/internal/operator/application"
	opdomain "github.com/gplanchat/susan/internal/operator/domain"
	opapi "github.com/gplanchat/susan/internal/operator/ui/httpapi"
	runsapp "github.com/gplanchat/susan/internal/runs/application"
	runsdomain "github.com/gplanchat/susan/internal/runs/domain"
	runsmemory "github.com/gplanchat/susan/internal/runs/infrastructure/memory"
)

// listing is an operator that lists one run. The rest of the operator is not used by these tests.
type listing struct{ operator }

func (l *listing) List(context.Context, opapp.ListFilter) ([]opapp.Detail, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []opapp.Detail
	for _, run := range l.runs {
		out = append(out, opapp.Detail{View: opapp.View{Run: run}})
	}
	return out, nil
}

// withRunsFromTheOperator assembles the dashboard in front of an https operator that holds run-1, and synchronizes once.
func withRunsFromTheOperator(t *testing.T) *dashboard {
	t.Helper()
	return operatorRunOf(t, "factory/ask", nil)
}

// operatorRunOf is withRunsFromTheOperator for a run of the given workflow, with the given folders of workflows declared.
func operatorRunOf(t *testing.T, workflow string, workflowDirs []string) *dashboard {
	t.Helper()
	run, err := opdomain.Request("run-1", "p", workflow, []string{"reponse_0"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	op := &listing{operator{runs: map[opdomain.RunID]*opdomain.Run{"run-1": run}}}
	srv := httptest.NewTLSServer(opapi.NewHandler(op, opapi.BearerToken("operator-secret"), opapi.Options{}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	caFile, tokenFile := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "token")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenFile, []byte("operator-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	key := []byte(strings.Repeat("k", 32))
	cfg, err := parse(env(map[string]string{
		"NEXUS_DASHBOARD_DB": filepath.Join(dir, "db.sqlite"), "NEXUS_OPERATOR_URL": srv.URL, "NEXUS_OPERATOR_CA": caFile,
		"NEXUS_OPERATOR_API_TOKEN_FILE": tokenFile, "NEXUS_DASHBOARD_WORKFLOW_DIRS": strings.Join(workflowDirs, ","),
	}), func(name string) ([]byte, error) {
		if name == "token-key" {
			return key, nil
		}
		if name == "client-token" {
			return []byte("client-secret\n"), nil
		}
		return []byte("operator-secret"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := build(cfg, noForge{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	front := httptest.NewServer(a.handler)
	t.Cleanup(front.Close)
	if err := a.syncRuns(context.Background()); err != nil {
		t.Fatalf("synchronization with the operator: %v", err)
	}
	return &dashboard{srv: front, app: a}
}

func TestTheDashboardServesTheRunsItReadsFromTheOperator(t *testing.T) {
	d := withRunsFromTheOperator(t)

	status, body := d.call(t, "GET", "/api/runs", nil, "")
	if status != 200 || !strings.Contains(string(body), "run-1") {
		t.Fatalf("GET /api/runs: %d %s, want 200 with run-1", status, body)
	}
	status, body = d.call(t, "GET", "/api/runs/run-1", nil, "")
	if status != 200 || !strings.Contains(string(body), `"project":"p"`) {
		t.Fatalf("GET /api/runs/run-1: %d %s, want 200 with the project", status, body)
	}
	status, body = d.call(t, "GET", "/api/source", nil, "")
	var source struct {
		State string `json:"state"`
	}
	if status != 200 || json.Unmarshal(body, &source) != nil || source.State != "available" {
		t.Fatalf("GET /api/source: %d %s, want 200 and an available source", status, body)
	}
}

func TestTheRoutesOfTheAgentsAndOfTheRequestsStillAnswerNextToTheRuns(t *testing.T) {
	d := withRunsFromTheOperator(t)

	if status, body := d.call(t, "GET", "/api/requests?state=open", nil, ""); status != 200 {
		t.Fatalf("GET /api/requests: %d %s, want 200", status, body)
	}
	// An agent route keeps its own authentication: no token, no access, and the runs route does not shadow it.
	if status, _ := d.call(t, "POST", "/api/runs/run-1/usage", map[string]any{"run_id": "run-1", "step": "red", "total_tokens": 1}, ""); status != 401 {
		t.Fatalf("POST /api/runs/run-1/usage without a token: %d, want 401", status)
	}
}

// pagesDashboard assembles the dashboard with a web folder that holds one file per page.
func pagesDashboard(t *testing.T) *dashboard {
	t.Helper()
	web := t.TempDir()
	for name, body := range map[string]string{
		"index.html": "<nexus-run-list>", "editor.html": "page-editor", "servers.html": "page-servers", "requests.html": "page-requests",
	} {
		if err := os.WriteFile(filepath.Join(web, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := parse(env(map[string]string{
		"NEXUS_DASHBOARD_DB": filepath.Join(t.TempDir(), "db.sqlite"), "NEXUS_DASHBOARD_WEB_DIR": web,
	}), func(name string) ([]byte, error) {
		if name == "token-key" {
			return []byte(strings.Repeat("k", 32)), nil
		}
		if name == "client-token" {
			return []byte("client-secret\n"), nil
		}
		return []byte("operator-secret"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := build(cfg, noForge{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	front := httptest.NewServer(a.handler)
	t.Cleanup(front.Close)
	return &dashboard{srv: front, app: a}
}

func TestThePagesAnswerAtTheirShortAddress(t *testing.T) {
	d := pagesDashboard(t)
	for path, want := range map[string]string{"/": "<nexus-run-list>", "/editor": "page-editor", "/servers": "page-servers", "/requests": "page-requests"} {
		status, body := d.call(t, "GET", path, nil, "")
		if status != 200 || !strings.Contains(string(body), want) {
			t.Errorf("GET %s: %d %q, want 200 with %q", path, status, body, want)
		}
	}
}

func TestAnUnknownPageIsStillNotFound(t *testing.T) {
	d := pagesDashboard(t)
	if status, _ := d.call(t, "GET", "/nowhere", nil, ""); status != 404 {
		t.Fatalf("GET /nowhere: %d, want 404", status)
	}
}

const askWorkflow = `name: ask
version: "1.0.0"
states:
  initial: before
  before:
    type: step
    command: echo avant
    on_success: check
  check:
    type: step
    command: "test x"
    on_success: done
  done:
    type: terminal
`

func workflowFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTheWorkflowOfAnOperatorRunTheDashboardHoldsCanBeRead(t *testing.T) {
	dir := workflowFolder(t, map[string]string{"ask.yaml": askWorkflow})
	d := operatorRunOf(t, "ask", []string{dir})

	status, body := d.call(t, "GET", "/api/runs/run-1", nil, "")
	if status != 200 || !strings.Contains(string(body), `"workflowReadable":true`) {
		t.Fatalf("GET /api/runs/run-1: %d %s, want workflowReadable true", status, body)
	}
	status, body = d.call(t, "GET", "/api/runs/run-1/workflow", nil, "")
	if status != 200 || !strings.Contains(string(body), "before") || !strings.Contains(string(body), "check") {
		t.Fatalf("GET /api/runs/run-1/workflow: %d %s, want 200 with the steps of the workflow", status, body)
	}
}

func TestTheWorkflowOfAnOperatorRunTheDashboardDoesNotHoldIsNotReadableAndSaysSo(t *testing.T) {
	dir := workflowFolder(t, map[string]string{"other.yaml": askWorkflow})
	d := operatorRunOf(t, "ask", []string{dir})

	status, body := d.call(t, "GET", "/api/runs/run-1", nil, "")
	if status != 200 || !strings.Contains(string(body), `"workflowReadable":false`) {
		t.Fatalf("GET /api/runs/run-1: %d %s, want workflowReadable false", status, body)
	}
	status, body = d.call(t, "GET", "/api/runs/run-1/workflow", nil, "")
	if status != 409 || !strings.Contains(string(body), "run_has_no_server") || !strings.Contains(string(body), "does not hold") {
		t.Fatalf("GET /api/runs/run-1/workflow: %d %s, want 409 run_has_no_server saying the dashboard does not hold the workflow", status, body)
	}
	if strings.Contains(string(body), "read its workflow on the operator") {
		t.Errorf("the answer still sends the reader to the operator, which cannot serve a workflow: %s", body)
	}
}

func TestWithoutFoldersTheWorkflowOfAnOperatorRunStaysUnreadable(t *testing.T) {
	d := operatorRunOf(t, "ask", nil)

	status, body := d.call(t, "GET", "/api/runs/run-1", nil, "")
	if status != 200 || !strings.Contains(string(body), `"workflowReadable":false`) {
		t.Fatalf("GET /api/runs/run-1: %d %s", status, body)
	}
	if status, _ := d.call(t, "GET", "/api/runs/run-1/workflow", nil, ""); status != 409 {
		t.Fatalf("GET /api/runs/run-1/workflow: %d, want 409", status)
	}
}

// errOperatorDown is the failure of steppedSource.
type errOperatorDown struct{}

func (errOperatorDown) Error() string { return "operator down" }

// steppedSource answers one read, with no run or with a failure, then ends the poll by cancelling its context.
type steppedSource struct {
	fail   bool
	cancel context.CancelFunc
}

func (s steppedSource) Snapshots(context.Context) ([]runsdomain.Snapshot, error) {
	defer s.cancel()
	if s.fail {
		return nil, errOperatorDown{}
	}
	return nil, nil
}

func TestPollThenWatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fail  bool
		calls int
	}{
		{"after runs after a successful read", false, 1},
		{"after is skipped after a failed read", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sync := runsapp.NewSyncRuns(steppedSource{fail: tc.fail, cancel: cancel}, runsmemory.NewRepository(), silentPublisher{}, time.Now)
			calls := 0
			r := &runsAPI{sync: sync, after: func(context.Context) { calls++ }}
			r.poll(ctx, time.Hour, slog.New(slog.DiscardHandler))
			if calls != tc.calls {
				t.Fatalf("after called %d times, want %d", calls, tc.calls)
			}
		})
	}
}
