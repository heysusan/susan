package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

// memProjectSource is the list of projects held in memory, in the order it was given.
type memProjectSource struct {
	projects []application.ProjectRepository
	err      error
}

func (m *memProjectSource) Projects(context.Context) ([]application.ProjectRepository, error) {
	if m.err != nil {
		return nil, m.err
	}
	return append([]application.ProjectRepository(nil), m.projects...), nil
}

// memOperator is the real operator on in-memory adapters.
func memOperator() *application.Operator {
	return application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, Logger: slog.New(slog.DiscardHandler),
	}, application.Deps{
		Runs: &memRuns{}, Projects: knownProjects{}, Vault: &countingVault{}, Stacks: &countingStacks{},
		Usage: noUsage{}, IDs: &countingIDs{}, Clock: func() time.Time { return t0 },
	})
}

// listAPI is the handler with the token of the runs, the admin token and the preparation, unless edit changes them.
func listAPI(source application.ProjectSource, edit func(o *httpapi.Options)) http.Handler {
	opts := httpapi.Options{
		Clock:       func() time.Time { return t0 },
		Projects:    &stubPreparer{},
		Admin:       httpapi.BearerToken("admin-token"),
		ProjectList: source,
	}
	if edit != nil {
		edit(&opts)
	}
	return httpapi.NewHandler(memOperator(), httpapi.BearerToken("run-token"), opts)
}

func listProjects(h http.Handler, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/v1/projects", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func twoProjects() *memProjectSource {
	return &memProjectSource{projects: []application.ProjectRepository{
		{Name: "park", Repository: "gplanchat/park-app"},
		{Name: "app", Repository: "github.com:org/app"},
	}}
}

const twoProjectsBody = `{"projects":[{"name":"app","repository":"github.com:org/app"},{"name":"park","repository":"gplanchat/park-app"}]}`

// Scenario « List on the cluster ».
func TestListProjectsWithTheRunToken(t *testing.T) {
	rec := listProjects(listAPI(twoProjects(), nil), "run-token")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != twoProjectsBody {
		t.Errorf("body = %s, want %s", got, twoProjectsBody)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

// Scenario « Token missing »: no token.
func TestListProjectsWithoutTokenIs401(t *testing.T) {
	rec := listProjects(listAPI(twoProjects(), nil), "")

	if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(code(t, rec), "unauthorized ") {
		t.Errorf("status = %d, body = %s, want 401 unauthorized", rec.Code, rec.Body)
	}
}

// Scenario « Token missing »: the admin token is not the token of the runs.
func TestListProjectsWithTheAdminTokenIs401(t *testing.T) {
	rec := listProjects(listAPI(twoProjects(), nil), "admin-token")

	if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(code(t, rec), "unauthorized ") {
		t.Errorf("status = %d, body = %s, want 401 unauthorized", rec.Code, rec.Body)
	}
}

// Scenario « Administration off ».
func TestListProjectsWhenAdministrationIsOff(t *testing.T) {
	h := listAPI(twoProjects(), func(o *httpapi.Options) { o.Admin, o.Projects = nil, nil })

	rec := listProjects(h, "run-token")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != twoProjectsBody {
		t.Errorf("body = %s, want %s", got, twoProjectsBody)
	}
}

// Requirement « List of the projects of the operator »: no repository field when a project has none.
func TestListProjectsOmitsAnEmptyRepository(t *testing.T) {
	source := &memProjectSource{projects: []application.ProjectRepository{{Name: "local"}}}

	rec := listProjects(listAPI(source, nil), "run-token")

	want := `{"projects":[{"name":"local"}]}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("status = %d, body = %s, want 200 and %s", rec.Code, rec.Body, want)
	}
}

// Without a source, the route answers that the list is off.
func TestListProjectsNotWiredIs503(t *testing.T) {
	rec := listProjects(listAPI(nil, nil), "run-token")

	if rec.Code != http.StatusServiceUnavailable || !strings.HasPrefix(code(t, rec), "project_list_off ") {
		t.Errorf("status = %d, body = %s, want 503 project_list_off", rec.Code, rec.Body)
	}
}

// Requirement « Last merge of an item »: the operator lists whether each project is gated, as GateProjects says.
func TestProjectListGated(t *testing.T) {
	source := &memProjectSource{projects: []application.ProjectRepository{{Name: "susan"}, {Name: "gladia"}}}
	h := listAPI(source, func(o *httpapi.Options) { o.GateProjects = []domain.ProjectID{"susan"} })

	rec := listProjects(h, "run-token")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var body struct {
		Projects []struct {
			Name  string `json:"name"`
			Gated *bool  `json:"gated"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body = %s: %v", rec.Body, err)
	}
	want := map[string]bool{"susan": true, "gladia": false}
	if len(body.Projects) != len(want) {
		t.Fatalf("body = %s, want the projects susan and gladia", rec.Body)
	}
	for _, p := range body.Projects {
		if p.Gated == nil || *p.Gated != want[p.Name] {
			t.Errorf("project %s: body = %s, want gated %t", p.Name, rec.Body, want[p.Name])
		}
	}
}

// Scenario « Source unreadable ».
func TestListProjectsSourceErrorIs503Unreachable(t *testing.T) {
	source := &memProjectSource{err: &application.DependencyError{Port: "projects", Op: "list", Err: errors.New("boom")}}

	rec := listProjects(listAPI(source, nil), "run-token")

	if rec.Code != http.StatusServiceUnavailable || !strings.HasPrefix(code(t, rec), "unreachable ") {
		t.Errorf("status = %d, body = %s, want 503 unreachable", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "boom") {
		t.Errorf("the body shows the cause: %s", rec.Body)
	}
}
