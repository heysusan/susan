package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	opapp "github.com/gplanchat/susan/internal/operator/application"
	opdomain "github.com/gplanchat/susan/internal/operator/domain"
	opapi "github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

// registry is the registry of the projects of the fake operator: preparing a repository records its prj- project.
type registry struct {
	mu       sync.Mutex
	projects []opapp.ProjectRepository
	prepared []string
	failAt   opdomain.ProjectStep // a step that fails, with failCause
	err      error                // when set, the preparation fails with it
}

const failCause = "The forge answered 500 to the account call of the operator."

func (r *registry) Projects(context.Context) ([]opapp.ProjectRepository, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]opapp.ProjectRepository(nil), r.projects...), nil
}

func (*registry) Prepare(context.Context, opapp.PrepareProject) (*opdomain.Preparation, error) {
	return nil, nil
}

func (r *registry) PrepareRepository(_ context.Context, repository string) (opapp.PreparedRepository, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prepared = append(r.prepared, repository)
	if r.err != nil {
		return opapp.PreparedRepository{}, r.err
	}
	p := opdomain.NewPreparation("prj-7k3q9x2m")
	for _, step := range p.Steps() {
		if step.Step == r.failAt {
			p.Fail(step.Step, failCause)
			break
		}
		p.Done(step.Step)
	}
	r.projects = append(r.projects, opapp.ProjectRepository{Name: "prj-7k3q9x2m", Repository: repository, FullName: repository})
	return opapp.PreparedRepository{Preparation: p, Repository: repository, Created: true}, nil
}

// preparingDashboard is the whole dashboard in front of an operator that lists park and prepares projects when admin is true.
func preparingDashboard(t *testing.T, admin bool) (*dashboard, *registry) {
	t.Helper()
	return preparingDashboardWith(t, admin, &registry{}, slog.New(slog.DiscardHandler))
}

func preparingDashboardWith(t *testing.T, admin bool, reg *registry, log *slog.Logger) (*dashboard, *registry) {
	t.Helper()
	reg.projects = append(reg.projects, opapp.ProjectRepository{Name: "park", Repository: "gplanchat/park"})
	opts := opapi.Options{Projects: reg, ProjectList: reg}
	if admin {
		opts.Admin = opapi.BearerToken("admin-secret")
	}
	d := newStartingDashboardWith(t, opts, log)
	if err := d.app.sync.Directory.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return d, reg
}

func itemOf(t *testing.T, d *dashboard, project string) string {
	t.Helper()
	status, body := d.call(t, "POST", "/api/items", map[string]any{"type": "Task", "title": "essai", "priority": "P1", "project": project}, "")
	var item struct{ ID string }
	if err := json.Unmarshal(body, &item); err != nil || status != 201 || item.ID == "" {
		t.Fatalf("item : %d %s", status, body)
	}
	return item.ID
}

// The first run of a repository without a cluster project prepares it and starts under the attributed name; the item keeps
// its repository. The next run goes to the same project without a second preparation.
func TestTheFirstRunOfARepositoryPreparesItsProjectThroughTheWholeDashboard(t *testing.T) {
	d, reg := preparingDashboard(t, true)
	id := itemOf(t, d, "gplanchat/shop")

	status, body := d.call(t, "POST", "/api/items/"+id+"/runs", map[string]any{"project": "gplanchat/shop", "workflow": "factory/ask"}, "")

	if status != 201 {
		t.Fatalf("POST /api/items/{id}/runs : %d %s", status, body)
	}
	if len(reg.prepared) != 1 || reg.prepared[0] != "gplanchat/shop" {
		t.Errorf("prepared %v", reg.prepared)
	}
	if n := d.requestCount(); n != 1 || d.op.requested[0].Project != "prj-7k3q9x2m" {
		t.Fatalf("runs demandés : %+v", d.op.requested)
	}
	_, body = d.call(t, "GET", "/api/items/"+id, nil, "")
	var item struct{ Project string }
	if err := json.Unmarshal(body, &item); err != nil || item.Project != "gplanchat/shop" {
		t.Errorf("project of the item %q (%v), want gplanchat/shop", item.Project, err)
	}

	other := itemOf(t, d, "gplanchat/shop")
	if status, body := d.call(t, "POST", "/api/items/"+other+"/runs", map[string]any{"project": "gplanchat/shop", "workflow": "factory/ask"}, ""); status != 201 {
		t.Fatalf("second run : %d %s", status, body)
	}
	if len(reg.prepared) != 1 || d.op.requested[1].Project != "prj-7k3q9x2m" {
		t.Errorf("prepared %v, second run under %q", reg.prepared, d.op.requested[1].Project)
	}
}

// A repository that a project already holds starts under that project, without preparation.
func TestARunOfARepositoryWithAProjectStartsUnderItThroughTheWholeDashboard(t *testing.T) {
	d, reg := preparingDashboard(t, true)
	id := itemOf(t, d, "gplanchat/park")

	if status, body := d.call(t, "POST", "/api/items/"+id+"/runs", map[string]any{"project": "gplanchat/park", "workflow": "factory/ask"}, ""); status != 201 {
		t.Fatalf("POST /api/items/{id}/runs : %d %s", status, body)
	}
	if len(reg.prepared) != 0 || d.op.requested[0].Project != "park" {
		t.Errorf("prepared %v, run under %q", reg.prepared, d.op.requested[0].Project)
	}
}

// With the preparation off at the operator, the board reads why the run did not start and what to do.
func TestADisabledPreparationIsARefusalThroughTheWholeDashboard(t *testing.T) {
	d, _ := preparingDashboard(t, false)
	id := itemOf(t, d, "gplanchat/shop")

	status, body := d.call(t, "POST", "/api/items/"+id+"/runs", map[string]any{"project": "gplanchat/shop", "workflow": "factory/ask"}, "")

	var p struct {
		Code    string
		Refusal struct{ Code, Title, Hint string }
	}
	if err := json.Unmarshal(body, &p); err != nil || status != 502 || p.Code != "run_not_started" {
		t.Fatalf("answer %d %s", status, body)
	}
	if p.Refusal.Code != "admin_disabled" || !strings.HasPrefix(p.Refusal.Title, "La préparation automatique des projets est désactivée") || p.Refusal.Hint == "" {
		t.Errorf("refusal %+v", p.Refusal)
	}
	if n := d.requestCount(); n != 0 {
		t.Errorf("%d runs demandés à l'opérateur", n)
	}
}

// The board names the failed step, or Forgejo, and sends the person to the log of the dashboard: the log holds the cause of
// the step, and the call and status of Forgejo.
func TestTheLogOfTheDashboardHoldsWhatTheBoardSendsThePersonToRead(t *testing.T) {
	for code, tc := range map[string]struct {
		reg  *registry
		want []string
	}{
		"project_not_ready": {&registry{failAt: opdomain.ProjectStep("forge-account")}, []string{failCause, "forge-account"}},
		"forge_refused":     {&registry{err: &opapp.ForgeStatusError{Call: opapp.ForgeCallAccount, Status: 500}}, []string{"500", "account"}},
	} {
		var out bytes.Buffer
		d, _ := preparingDashboardWith(t, true, tc.reg, slog.New(slog.NewTextHandler(&out, nil)))
		id := itemOf(t, d, "gplanchat/shop")

		status, body := d.call(t, "POST", "/api/items/"+id+"/runs", map[string]any{"project": "gplanchat/shop", "workflow": "factory/ask"}, "")

		var p struct{ Refusal struct{ Code, Hint string } }
		if err := json.Unmarshal(body, &p); err != nil || status != 502 || p.Refusal.Code != code || !strings.Contains(p.Refusal.Hint, "journal du tableau de bord") {
			t.Fatalf("%s: answer %d %s", code, status, body)
		}
		for _, w := range tc.want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%s: the log lacks %q:\n%s", code, w, out.String())
			}
		}
	}
}
