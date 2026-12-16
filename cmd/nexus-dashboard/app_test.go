package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/operatorclient"
	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	opapp "github.com/gplanchat/susan/internal/operator/application"
	opdomain "github.com/gplanchat/susan/internal/operator/domain"
	opapi "github.com/gplanchat/susan/internal/operator/ui/httpapi"
	"github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
	"github.com/gplanchat/susan/internal/projects/infrastructure/ntfy"
	"github.com/gplanchat/susan/internal/projects/infrastructure/openspec"
)

var t0 = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

// operator is the real HTTP handler of the operator over a minimal application: it holds one failed run, and a resume request
// creates run-9.
type operator struct {
	mu        sync.Mutex
	runs      map[opdomain.RunID]*opdomain.Run
	requested []opapp.RequestRun
	cancelled []opdomain.RunID
}

func (o *operator) Request(_ context.Context, req opapp.RequestRun) (opapp.View, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.requested = append(o.requested, req)
	run, err := opdomain.RequestResume("run-9", req.Project, req.Workflow, req.Inputs.Names(), *req.Resume, t0)
	if err == nil {
		o.runs[run.ID()] = run
	}
	return opapp.View{Run: run}, err
}
func (o *operator) Cancel(_ context.Context, id opdomain.RunID) (opapp.View, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cancelled = append(o.cancelled, id)
	return opapp.View{}, nil
}
func (o *operator) Get(_ context.Context, id opdomain.RunID) (opapp.Detail, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	run, ok := o.runs[id]
	if !ok {
		return opapp.Detail{}, &opapp.RunNotFoundError{Run: id}
	}
	return opapp.Detail{View: opapp.View{Run: run}, Usage: opapp.RunUsage{BreakdownKnown: true}}, nil
}
func (o *operator) List(context.Context, opapp.ListFilter) ([]opapp.Detail, error) { return nil, nil }
func (o *operator) Consumption(context.Context, opdomain.UsageQuery) ([]opdomain.Bucket, error) {
	return nil, nil
}

func (o *operator) CheckStack(context.Context, opdomain.ProjectID, opdomain.Stack) (opapp.StackReport, error) {
	return opapp.StackReport{}, nil
}

func (o *operator) Budget(context.Context, opdomain.ProjectID) (opapp.BudgetView, error) {
	return opapp.BudgetView{}, nil
}

func (o *operator) Budgets(context.Context) ([]opapp.BudgetEntry, error) { return nil, nil }

func (o *operator) SetCaps(context.Context, opdomain.ProjectID, opdomain.Caps, string) (opapp.BudgetView, error) {
	return opapp.BudgetView{}, nil
}

type noForge struct{}

func (noForge) PullRequest(context.Context, string, int) (application.PullRequest, error) {
	return application.PullRequest{}, nil
}
func (noForge) OpenPullRequests(context.Context, string) ([]application.PullRequest, error) {
	return nil, nil
}
func (noForge) Decode(application.Webhook) (application.WebhookNotice, bool, error) {
	return application.WebhookNotice{}, false, &application.InvalidWebhookError{}
}

type dashboard struct {
	srv    *httptest.Server
	app    *app
	op     *operator
	tokens *opapp.RunTokens
	cfg    Config
}

func newDashboard(t *testing.T) *dashboard {
	t.Helper()
	return newDashboardWith(t, nil)
}

// newDashboardWith builds the dashboard with extra environment variables on top of the ones of newDashboard.
func newDashboardWith(t *testing.T, extra map[string]string) *dashboard {
	t.Helper()
	failed, err := opdomain.Request("run-1", "p", "factory/ask", []string{"reponse_0"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	op := &operator{runs: map[opdomain.RunID]*opdomain.Run{"run-1": failed}}
	operatorSrv := httptest.NewServer(opapi.NewHandler(op, opapi.BearerToken("operator-secret"), opapi.Options{}))
	t.Cleanup(operatorSrv.Close)
	key := []byte(strings.Repeat("k", 32))
	vars := map[string]string{
		"NEXUS_DASHBOARD_DB": filepath.Join(t.TempDir(), "db.sqlite"), "NEXUS_OPERATOR_URL": operatorSrv.URL,
	}
	for k, v := range extra {
		vars[k] = v
	}
	cfg, err := parse(env(vars), func(name string) ([]byte, error) {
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
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)
	tokens, _ := opapp.NewRunTokens(key)
	return &dashboard{srv: srv, app: a, op: op, tokens: tokens, cfg: cfg}
}

func (d *dashboard) call(t *testing.T, method, path string, body any, token string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	contentType := "application/json"
	switch b := body.(type) {
	case nil:
	case []byte:
		reader, contentType = bytes.NewReader(b), "application/octet-stream"
	default:
		raw, _ := json.Marshal(b)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, d.srv.URL+path, reader)
	req.Header.Set("Content-Type", contentType)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestAQuestionIsDepositedAnsweredAndTheRunResumesInANewRunThatFetchesTheState(t *testing.T) {
	d := newDashboard(t)
	ctx := context.Background()
	status, body := d.call(t, "POST", "/api/items", map[string]any{"type": "Task", "title": "essai", "priority": "P1"}, "")
	var item struct{ ID string }
	if err := json.Unmarshal(body, &item); err != nil || status != 201 || item.ID == "" {
		t.Fatalf("item : %d %s", status, body)
	}
	if err := d.app.db.Links().Link(ctx, "run-1", projdomain.ItemID(item.ID), "run-1", projdomain.WorkRun); err != nil {
		t.Fatal(err)
	}
	run1 := d.tokens.Token("run-1")

	status, body = d.call(t, "POST", "/api/runs/run-1/requests", map[string]any{
		"run_id": "run-1", "question_id": "q1", "kind": "decision", "question": "A ou B ?", "options": []string{"A", "B"}, "resume_step": "decide",
	}, run1)
	if status != 201 {
		t.Fatalf("dépôt : %d %s", status, body)
	}
	if status, _ = d.call(t, "PUT", "/api/runs/run-1/state", []byte(`{"WorkflowID":"exec-1","CurrentStep":"waiting"}`), run1); status != 204 {
		t.Fatalf("état : %d", status)
	}
	if status, body = d.call(t, "GET", "/api/requests?state=open", nil, ""); status != 200 || !strings.Contains(string(body), "run-1/q1") {
		t.Fatalf("liste : %d %s", status, body)
	}

	if status, body = d.call(t, "POST", "/api/requests/run-1%2Fq1/answer", map[string]any{"answer": "A"}, ""); status != 202 {
		t.Fatalf("réponse : %d %s", status, body)
	}

	if len(d.op.requested) != 1 {
		t.Fatalf("demandes à l'opérateur : %d", len(d.op.requested))
	}
	req := d.op.requested[0]
	if req.Project != "p" || req.Workflow != "factory/ask" || req.Resume.Predecessor != "run-1" || req.Resume.From != "decide" || req.Inputs.Names()[0] != "reponse_1" {
		t.Errorf("demande de reprise : %+v", req)
	}
	// The resumed pod, with the token of run-9, fetches the state of the chain.
	status, body = d.call(t, "GET", "/api/runs/run-9/state", nil, d.tokens.Token("run-9"))
	if status != 200 || !strings.Contains(string(body), "exec-1") {
		t.Fatalf("état du run repris : %d %s", status, body)
	}
	// The token of another run does not open it.
	if status, _ = d.call(t, "GET", "/api/runs/run-9/state", nil, run1); status != 401 {
		t.Errorf("jeton d'un autre run : %d", status)
	}
}

func TestTheHealthEndpointAndAnUnsignedWebhookAnswerWithoutTheForge(t *testing.T) {
	d := newDashboard(t)

	if status, _ := d.call(t, "GET", "/healthz", nil, ""); status != 204 {
		t.Errorf("santé : %d", status)
	}
	if status, _ := d.call(t, "POST", "/api/forge/webhook", map[string]any{}, ""); status != 401 {
		t.Errorf("webhook sans signature : %d", status)
	}
}

// changeForge is a fake forge that can read heads, files and directories, as the Forgejo adapter does.
type changeForge struct{ noForge }

func (changeForge) Commit(context.Context, string, string) (string, bool, error) {
	return "", false, nil
}
func (changeForge) File(context.Context, string, string, string) ([]byte, bool, error) {
	return nil, false, nil
}
func (changeForge) CloneURL(string) string { return "" }
func (changeForge) Entries(context.Context, string, string, string) ([]string, bool, error) {
	return nil, false, nil
}
func (changeForge) BranchURL(string, string) string { return "" }

type treeForge struct{ changeForge }

func (treeForge) Tree(context.Context, string, string, string) ([]string, bool, error) {
	return nil, false, nil
}

// NEXUS_DASHBOARD_CHANGE_SOURCE picks the validator of « Prêt »: the working copy in NEXUS_DASHBOARD_REPO_DIR, or the
// repository of the item on the forge, at the head of the branch the board reads.
func TestChangeValidatorWiring(t *testing.T) {
	t.Run("repo-dir validates in the working copy", func(t *testing.T) {
		v, err := changeValidator(Config{ChangeSource: changeSourceRepoDir, RepoDir: "/repo"}, noForge{})
		local, ok := v.(*openspec.Validator)
		if err != nil || !ok || local.Dir != "/repo" {
			t.Fatalf("validator %#v, error %v", v, err)
		}
	})
	t.Run("forge validates in the repository of the item at the head of the stack branch", func(t *testing.T) {
		v, err := changeValidator(Config{ChangeSource: changeSourceForge, StackBranch: "trunk"}, treeForge{})
		remote, ok := v.(*openspec.ForgeValidator)
		if err != nil || !ok || remote.Branch != "trunk" || remote.Files == nil {
			t.Fatalf("validator %#v, error %v", v, err)
		}
	})
	t.Run("forge without a forge that reads trees stops the startup", func(t *testing.T) {
		_, err := changeValidator(Config{ChangeSource: changeSourceForge}, noForge{})
		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_DASHBOARD_CHANGE_SOURCE" || !errors.Is(err, errNoForgeFiles) {
			t.Fatalf("error: %v", err)
		}
	})
}

func TestChangeProgressWiring(t *testing.T) {
	cfg := Config{StackBranch: "main"}

	directory := &application.ProjectDirectory{}

	t.Run("a forge that reads files and directories gives a reader kept 30 s on the project directory", func(t *testing.T) {
		reader := changeProgress(cfg, changeForge{}, directory)
		if reader == nil {
			t.Fatal("changeProgress returned nil for a forge that implements wiring.ChangeFiles")
		}
		if got, ok := reader.Directory.(*application.ProjectDirectory); !ok || got != directory {
			t.Errorf("Directory = %#v, want the project directory given to changeProgress", reader.Directory)
		}
		if reader.TTL != 30*time.Second {
			t.Errorf("TTL = %v, want 30s", reader.TTL)
		}
		if reader.Branch != "main" {
			t.Errorf("Branch = %q, want main", reader.Branch)
		}
		if reader.Files == nil || reader.Now == nil {
			t.Errorf("Files and Now must be set, got Files=%v Now set=%v", reader.Files, reader.Now != nil)
		}
	})

	t.Run("the fake forge of the tests gives no reader", func(t *testing.T) {
		if reader := changeProgress(cfg, noForge{}, directory); reader != nil {
			t.Errorf("changeProgress = %+v, want nil", reader)
		}
	})

	t.Run("build with the fake forge leaves the progress of the items unset", func(t *testing.T) {
		d := newDashboard(t)
		if d.app.svc.Progress != nil {
			t.Errorf("svc.Progress = %#v, want nil", d.app.svc.Progress)
		}
	})
}

func TestProgressEvictionWired(t *testing.T) {
	cfg, err := parse(env(map[string]string{
		"NEXUS_DASHBOARD_DB": filepath.Join(t.TempDir(), "db.sqlite"), "NEXUS_OPERATOR_URL": "http://operator.test",
		"NEXUS_DASHBOARD_REPOSITORIES": "gplanchat/susan",
	}), func(name string) ([]byte, error) {
		if name == "token-key" {
			return []byte(strings.Repeat("k", 32)), nil
		}
		return []byte("secret"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := build(cfg, changeForge{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })

	eviction, ok := a.runs.publisher.(wiring.ProgressEviction)
	if !ok {
		t.Fatalf("publisher of the runs = %T, want a wiring.ProgressEviction wrapping it", a.runs.publisher)
	}
	if eviction.Progress == nil || application.ChangeProgressReader(eviction.Progress) != a.svc.Progress {
		t.Errorf("eviction.Progress = %p, want the reader of svc.Progress", eviction.Progress)
	}
	merges, ok := eviction.Next.(*wiring.MergeFollowUp)
	if !ok {
		t.Fatalf("eviction.Next = %T, want the follow-up of the merge runs", eviction.Next)
	}
	if _, silent := merges.Next.(silentPublisher); !silent {
		t.Errorf("merges.Next = %T, want the silent publisher without a Mercure hub", merges.Next)
	}
	if eviction.Runs == nil || eviction.Items == nil || eviction.Log == nil {
		t.Errorf("eviction = %+v, want Runs, Items and Log set", eviction)
	}
}

func TestEstimateCostsWired(t *testing.T) {
	d := newDashboard(t)

	costs, ok := d.app.svc.Costs.(wiring.EstimateCosts)
	if !ok {
		t.Fatalf("svc.Costs = %T, want a wiring.EstimateCosts", d.app.svc.Costs)
	}
	if costs.Repo != d.app.runs.repo {
		t.Errorf("costs.Repo = %v, want the runs repository of the dashboard", costs.Repo)
	}
	if costs.Now == nil {
		t.Error("costs.Now is nil, want the clock")
	}
}

// Design D11: the dashboard checks the last run of an item at the operator before it starts another one.
func TestRunActiveWired(t *testing.T) {
	d := newDashboard(t)

	activity, ok := d.app.svc.Activity.(wiring.RunActivity)
	if !ok {
		t.Fatalf("svc.Activity = %T, want a wiring.RunActivity", d.app.svc.Activity)
	}
	if activity.Op == nil {
		t.Error("activity.Op is nil, want the operator client")
	}
}

// Design D9: build sets LocalWrites, so that off a loopback host a cancellation needs NEXUS_DASHBOARD_SSO set to true.
func TestWriteGateWired(t *testing.T) {
	cancel := func(t *testing.T, d *dashboard) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest("POST", d.srv.URL+"/api/runs/r1/cancellation", nil)
		req.Host = "dashboard.nexus.kube.home"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	t.Run("without the sign-in a cancellation off a loopback host answers 403 sign_in_required", func(t *testing.T) {
		d := newDashboardWith(t, map[string]string{"NEXUS_DASHBOARD_SSO": "false"})
		status, body := cancel(t, d)
		if status != http.StatusForbidden || !strings.Contains(string(body), `"sign_in_required"`) {
			t.Errorf("cancellation = %d %s, want 403 sign_in_required", status, body)
		}
		if len(d.op.cancelled) != 0 {
			t.Errorf("operator cancelled %v, want nothing", d.op.cancelled)
		}
	})

	t.Run("behind the sign-in a cancellation off a loopback host reaches the operator", func(t *testing.T) {
		d := newDashboardWith(t, map[string]string{"NEXUS_DASHBOARD_SSO": "true"})
		status, body := cancel(t, d)
		if status == http.StatusForbidden {
			t.Errorf("cancellation = %d %s, want it passed on to the operator", status, body)
		}
		if len(d.op.cancelled) != 1 || d.op.cancelled[0] != "r1" {
			t.Errorf("operator cancelled %v, want [r1]", d.op.cancelled)
		}
	})
}

// Design D10: without an ntfy server the overrun notice goes to the log, as for the requests; with one it goes to ntfy.
func TestOverrunNotifierFallsBackToTheLog(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("no ntfy server gives the log notifier", func(t *testing.T) {
		n := overrunNotifier(Config{}, log)
		if _, ok := n.(logNotifier); !ok {
			t.Errorf("overrunNotifier = %T, want a logNotifier", n)
		}
	})

	t.Run("a set ntfy server gives the ntfy client", func(t *testing.T) {
		n := overrunNotifier(Config{NtfyURL: "https://ntfy.example", NtfyTopic: "usine", NtfyToken: []byte("tk_abc")}, log)
		got, ok := n.(*ntfy.Notifier)
		if !ok {
			t.Fatalf("overrunNotifier = %T, want a *ntfy.Notifier", n)
		}
		if got.Server != "https://ntfy.example" || got.Topic != "usine" || got.Token != "tk_abc" {
			t.Errorf("ntfy client = %+v, want server https://ntfy.example, topic usine, token tk_abc", *got)
		}
	})
}

// GET /budgets answered 500 « The service lacks a port » on nexus: the client of the operator implements the port Budgets,
// and build must give it to the service.
func TestBuildWiresTheBudgetsOfTheOperator(t *testing.T) {
	d := newDashboard(t)
	if d.app.svc.Budgets == nil {
		t.Fatal("svc.Budgets is nil: GET /budgets answers 500")
	}
}

// Design D3: the shared client of the operator carries no Timeout, which would cut MergeAt at 15 s; each call sets its own
// deadline through its context, and the client keeps the TLS transport of NEXUS_OPERATOR_CA.
func TestTheOperatorClientHasNoGlobalTimeout(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	tlsSrv.Close()
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := parse(env(map[string]string{
		"NEXUS_DASHBOARD_DB": filepath.Join(t.TempDir(), "db.sqlite"), "NEXUS_OPERATOR_URL": "https://operator.test",
		"NEXUS_OPERATOR_CA": caFile,
	}), func(name string) ([]byte, error) {
		if name == "token-key" {
			return []byte(strings.Repeat("k", 32)), nil
		}
		return []byte("secret"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := build(cfg, noForge{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })

	client, ok := a.svc.MergeRequests.(*operatorclient.Client)
	if !ok {
		t.Fatalf("svc.MergeRequests = %T, want the *operatorclient.Client", a.svc.MergeRequests)
	}
	if client.HTTP == nil || client.HTTP.Timeout != 0 {
		t.Fatalf("HTTP = %+v, want a client without Timeout", client.HTTP)
	}
	transport, ok := client.HTTP.Transport.(*http.Transport)
	if !ok || transport.TLSClientConfig == nil {
		t.Errorf("Transport = %T, want an *http.Transport with the TLS configuration of NEXUS_OPERATOR_CA", client.HTTP.Transport)
	}
}

// « Fusionner » answered 500 « The service lacks a port » on nexus: build must give the service the merge records and the
// heads of the branches on the forge, and follow up the merge runs that end.
func TestBuildWiresTheMergeOfACard(t *testing.T) {
	d := newDashboard(t)
	if d.app.svc.MergeRecords == nil {
		t.Error("svc.MergeRecords is nil: POST /items/{id}/merge answers 500")
	}
	if d.app.merges == nil || d.app.merges.Merges == nil || d.app.merges.Finish == nil {
		t.Errorf("merges = %#v, want a follow-up of the merge runs", d.app.merges)
	}
	forge, err := forgeFromEnv(env(map[string]string{forgejo.EnvURL: "https://forge.example", forgejo.EnvToken: "t", forgejo.EnvWebhookSecret: "s"}))
	if err != nil {
		t.Fatal(err)
	}
	cfg := d.cfg
	cfg.DatabasePath = filepath.Join(t.TempDir(), "db.sqlite")
	a, err := build(cfg, forge, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	if a.svc.BranchHeads == nil {
		t.Error("svc.BranchHeads is nil with a forge that reads branches: POST /items/{id}/merge answers 500")
	}
}

// gateForge is a fake forge that also reads the default branch and the changed paths, as the Forgejo adapter does.
type gateForge struct{ changeForge }

func (gateForge) DefaultBranch(context.Context, string) (string, bool, error) { return "", false, nil }
func (gateForge) ChangedPaths(context.Context, string, string, string) ([]string, error) {
	return nil, nil
}

var _ wiring.GateFiles = gateForge{}

// Design D7: build gives the service the gate events, the reader of the gate on a forge that reads it, which projects are
// gated, the project name of a reference, and the sign-in setting.
func TestGateWiring(t *testing.T) {
	d := newDashboard(t)
	cfg := d.cfg
	cfg.DatabasePath = filepath.Join(t.TempDir(), "db.sqlite")
	cfg.SSO = true
	a, err := build(cfg, gateForge{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })

	if reader, ok := a.svc.GateReader.(*wiring.GateReader); !ok || reader.Files == nil || reader.Directory == nil {
		t.Errorf("svc.GateReader = %#v, want a *wiring.GateReader on the forge and the directory", a.svc.GateReader)
	}
	if a.svc.GateEvents == nil {
		t.Error("svc.GateEvents is nil")
	}
	if a.svc.Gated == nil {
		t.Error("svc.Gated is nil: no project is gated")
	}
	if a.svc.ProjectName == nil {
		t.Error("svc.ProjectName is nil: gate streams take the reference unchanged")
	}
	if !a.svc.Settings.SSO {
		t.Error("svc.Settings.SSO = false, want the SSO of the configuration")
	}
	if d.app.svc.GateReader != nil {
		t.Errorf("svc.GateReader = %#v with the fake forge, want nil", d.app.svc.GateReader)
	}
}

// Design D8: the service reads the acceptors of the configuration.
func TestGateWiringAcceptors(t *testing.T) {
	d := newDashboard(t)
	cfg := d.cfg
	cfg.DatabasePath = filepath.Join(t.TempDir(), "db.sqlite")
	cfg.Acceptors = []string{"alice", "bob"}
	a, err := build(cfg, gateForge{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })

	if !slices.Equal(a.svc.Settings.Acceptors, cfg.Acceptors) {
		t.Errorf("svc.Settings.Acceptors = %q, want %q", a.svc.Settings.Acceptors, cfg.Acceptors)
	}
}

// Spec project-items « Computed status » and forge-status « Pull request of the change branch » (design D7): the
// ForgeFacts and the ChangeReader that build wires read Gated from the directory, so that a gated project's pull
// requests and acceptance.yaml play no part in its status.
func TestGateWiringFacts(t *testing.T) {
	projects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"projects":[{"name":"susan","repository":"heysusan/susan-dev","gated":true},{"name":"gladia","repository":"heysusan/gladia","gated":false}]}`)
	}))
	t.Cleanup(projects.Close)
	d := newDashboard(t)
	cfg := d.cfg
	cfg.DatabasePath = filepath.Join(t.TempDir(), "db.sqlite")
	cfg.OperatorURL = projects.URL
	a, err := build(cfg, gateForge{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	if err := a.svc.Directory.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	t.Run("the ForgeFacts of the status read Gated from the directory", func(t *testing.T) {
		var found bool
		for _, source := range a.svc.Facts.(application.CombineFacts) {
			facts, ok := source.(application.ForgeFacts)
			if !ok {
				continue
			}
			found = true
			if facts.Gated == nil {
				t.Fatal("ForgeFacts.Gated is nil in svc.Facts: the pull requests of a gated project set its status")
			}
			if !facts.Gated("susan") || facts.Gated("gladia") {
				t.Errorf("ForgeFacts.Gated(susan, gladia) = %v, %v, want true, false", facts.Gated("susan"), facts.Gated("gladia"))
			}
		}
		if !found {
			t.Fatal("svc.Facts holds no ForgeFacts")
		}
		branches, ok := a.svc.Branches.(application.ForgeFacts)
		if !ok {
			t.Fatalf("svc.Branches = %T, want application.ForgeFacts", a.svc.Branches)
		}
		if branches.Gated == nil || !branches.Gated("susan") {
			t.Error("svc.Branches.Gated does not answer true for susan, which the directory lists as gated")
		}
	})

	t.Run("the ChangeReader of the progress reads Gated from the directory", func(t *testing.T) {
		reader, ok := a.svc.Progress.(*wiring.ChangeReader)
		if !ok {
			t.Fatalf("svc.Progress = %T, want *wiring.ChangeReader", a.svc.Progress)
		}
		if reader.Gated == nil {
			t.Fatal("ChangeReader.Gated is nil: the progress of a gated project reads acceptance.yaml")
		}
		if !reader.Gated("susan") || reader.Gated("gladia") {
			t.Errorf("ChangeReader.Gated(susan, gladia) = %v, %v, want true, false", reader.Gated("susan"), reader.Gated("gladia"))
		}
	})
}

// Spec dashboard-api « Waivers of a change »: build wires the waiver repository of the database, so that the change page
// records and lists waivers instead of failing with 500.
func TestWaiversWired(t *testing.T) {
	d := newDashboard(t)
	if d.app.svc.Waivers == nil {
		t.Fatal("svc.Waivers is nil: GET and POST /items/{id}/waivers fail with 500")
	}
}
