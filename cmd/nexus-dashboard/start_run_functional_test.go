package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	opapp "github.com/gplanchat/susan/internal/operator/application"
	opdomain "github.com/gplanchat/susan/internal/operator/domain"
	opapi "github.com/gplanchat/susan/internal/operator/ui/httpapi"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

// starting is the fake operator of a new run: a request without a predecessor queues run-new, a resume behaves as in
// operator.
type starting struct{ *operator }

func (o starting) Request(ctx context.Context, req opapp.RequestRun) (opapp.View, error) {
	if req.Resume != nil {
		return o.operator.Request(ctx, req)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.requested = append(o.requested, req)
	run, err := opdomain.Request("run-new", req.Project, req.Workflow, req.Inputs.Names(), t0)
	if err == nil {
		o.runs[run.ID()] = run
	}
	return opapp.View{Run: run}, err
}

// newStartingDashboard is the whole dashboard in front of the fake operator of a new run.
func newStartingDashboard(t *testing.T) *dashboard {
	t.Helper()
	return newStartingDashboardWith(t, opapi.Options{}, slog.New(slog.DiscardHandler))
}

// newStartingDashboardWith is newStartingDashboard with the options of the handler of the operator and the log of the dashboard.
func newStartingDashboardWith(t *testing.T, opts opapi.Options, log *slog.Logger) *dashboard {
	t.Helper()
	op := &operator{runs: map[opdomain.RunID]*opdomain.Run{}}
	operatorSrv := httptest.NewServer(opapi.NewHandler(starting{op}, opapi.BearerToken("operator-secret"), opts))
	t.Cleanup(operatorSrv.Close)
	key := []byte(strings.Repeat("k", 32))
	cfg, err := parse(env(map[string]string{
		"NEXUS_DASHBOARD_DB": filepath.Join(t.TempDir(), "db.sqlite"), "NEXUS_OPERATOR_URL": operatorSrv.URL,
	}), func(name string) ([]byte, error) {
		switch name {
		case "token-key":
			return key, nil
		case "client-token":
			return []byte("client-secret\n"), nil
		}
		return []byte("operator-secret"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := build(cfg, noForge{}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)
	tokens, _ := opapp.NewRunTokens(key)
	return &dashboard{srv: srv, app: a, op: op, tokens: tokens}
}

func (d *dashboard) requestCount() int {
	d.op.mu.Lock()
	defer d.op.mu.Unlock()
	return len(d.op.requested)
}

// Spec dashboard-api « Jeton absent », through the whole application: POST /api/runs reaches the items API mounted under
// /api/, not the GET routes of the runs API, so the answer is the 401 of the client token and not a 405.
func TestARunOrderWithoutTheClientTokenIsUnauthorizedThroughTheWholeDashboard(t *testing.T) {
	d := newStartingDashboard(t)

	status, body := d.call(t, "POST", "/api/runs", map[string]any{"project": "p", "workflow": "factory/ask"}, "")

	if status != 401 {
		t.Fatalf("POST /api/runs sans jeton : %d %s", status, body)
	}
	var p struct{ Title, Code string }
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("problème illisible : %v %s", err, body)
	}
	if p.Title != httpapi.ClientTokenTitle || p.Code != "unauthorized" {
		t.Errorf("problème = %+v, attendu le titre %q", p, httpapi.ClientTokenTitle)
	}
	if n := d.requestCount(); n != 0 {
		t.Errorf("%d runs demandés à l'opérateur", n)
	}
}

// Spec dashboard-api « Run démarré », through the whole application: with the client token, POST /api/runs starts the
// run at the operator and answers 201.
func TestARunOrderWithTheClientTokenStartsTheRunThroughTheWholeDashboard(t *testing.T) {
	d := newStartingDashboard(t)

	status, body := d.call(t, "POST", "/api/runs", map[string]any{"project": "p", "workflow": "factory/ask"}, "client-secret")

	if status != 201 {
		t.Fatalf("POST /api/runs avec le jeton client : %d %s", status, body)
	}
	var start struct {
		Run         map[string]any
		Item        string
		ItemCreated bool
	}
	if err := json.Unmarshal(body, &start); err != nil || start.Item == "" || !start.ItemCreated || start.Run == nil {
		t.Errorf("réponse : %v %s", err, body)
	}
	if n := d.requestCount(); n != 1 {
		t.Fatalf("%d runs demandés à l'opérateur", n)
	}
	if req := d.op.requested[0]; req.Project != "p" || req.Workflow != "factory/ask" {
		t.Errorf("demande à l'opérateur : %+v", req)
	}
}

// Spec dashboard-api « Démarrage par l'item sans jeton », through the whole application.
func TestARunStartedFromAnItemWithoutAuthorizationReachesTheOperator(t *testing.T) {
	d := newStartingDashboard(t)
	status, body := d.call(t, "POST", "/api/items", map[string]any{"type": "Task", "title": "essai", "priority": "P1"}, "")
	var item struct{ ID string }
	if err := json.Unmarshal(body, &item); err != nil || status != 201 || item.ID == "" {
		t.Fatalf("item : %d %s", status, body)
	}

	status, body = d.call(t, "POST", "/api/items/"+item.ID+"/runs", map[string]any{"project": "p", "workflow": "factory/ask"}, "")

	if status == 401 {
		t.Fatalf("POST /api/items/{id}/runs sans en-tête Authorization : %d %s", status, body)
	}
	if n := d.requestCount(); n != 1 {
		t.Errorf("%d runs demandés à l'opérateur, réponse %d %s", n, status, body)
	}
}
