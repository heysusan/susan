package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

// The operator wires the application's Preparer as Options.Projects: it must prepare the project of a repository too.
var _ httpapi.RepositoryPreparer = (*application.Preparer)(nil)

// stubRepositories prepares the project of a repository: it answers what the test sets, and records the repository asked.
type stubRepositories struct {
	stubPreparer
	asked   string
	created bool
	failAt  domain.ProjectStep
	err     error
}

func (s *stubRepositories) PrepareRepository(_ context.Context, repository string) (application.PreparedRepository, error) {
	s.asked = repository
	if s.err != nil {
		return application.PreparedRepository{}, s.err
	}
	p := domain.NewPreparation("prj-7k3q9x2m")
	for _, step := range p.Steps() {
		if step.Step == s.failAt {
			p.Fail(step.Step, "The forge answered 500 to the account call of the operator.")
			break
		}
		p.Done(step.Step)
	}
	return application.PreparedRepository{Preparation: p, Repository: "GPlanchat/Park", Created: s.created}, nil
}

func repositoryAPI(prep httpapi.ProjectPreparer, admin bool) http.Handler {
	opts := httpapi.Options{Projects: prep}
	if admin {
		opts.Admin = httpapi.BearerToken("admin-token")
	}
	return httpapi.NewHandler(nil, httpapi.BearerToken("run-token"), opts)
}

func postRepository(h http.Handler, token, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type preparedJSON struct {
	Project    string `json:"project"`
	Repository string `json:"repository"`
	Ready      bool   `json:"ready"`
	Steps      []struct {
		Name, Status, Cause string
	} `json:"steps"`
}

// The dashboard prepares the project of a repository with the token it already holds, the token of the runs; the admin
// token opens the route too. A new project answers 201, an existing one 200.
func TestTheProjectOfARepositoryIsPreparedWithTheTokenOfTheRunsOrTheAdminToken(t *testing.T) {
	for _, tc := range []struct {
		token   string
		created bool
		status  int
	}{{"run-token", true, http.StatusCreated}, {"admin-token", false, http.StatusOK}} {
		prep := &stubRepositories{created: tc.created}
		rec := postRepository(repositoryAPI(prep, true), tc.token, "/v1/repositories/gplanchat/park/project")
		if rec.Code != tc.status {
			t.Fatalf("%s: status %d, body %s; want %d", tc.token, rec.Code, rec.Body, tc.status)
		}
		if prep.asked != "gplanchat/park" {
			t.Errorf("asked %q, want gplanchat/park", prep.asked)
		}
		var out preparedJSON
		must(t, json.Unmarshal(rec.Body.Bytes(), &out))
		if out.Project != "prj-7k3q9x2m" || out.Repository != "GPlanchat/Park" || !out.Ready || len(out.Steps) != 7 ||
			out.Steps[0].Name != "namespace" || out.Steps[0].Status != "done" {
			t.Errorf("%s: body %s", tc.token, rec.Body)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
		}
	}
}

func TestTheProjectOfARepositoryNeedsAToken(t *testing.T) {
	for _, token := range []string{"", "other"} {
		prep := &stubRepositories{}
		rec := postRepository(repositoryAPI(prep, true), token, "/v1/repositories/gplanchat/park/project")
		if rec.Code != http.StatusUnauthorized || prep.asked != "" {
			t.Errorf("token %q: status %d, asked %q; want 401 and nothing asked", token, rec.Code, prep.asked)
		}
	}
}

// Without the administration of the projects (no admin token, or the docker engine), the route is off.
func TestTheProjectOfARepositoryIsOffWithoutTheAdministration(t *testing.T) {
	for name, h := range map[string]http.Handler{
		"no admin":    repositoryAPI(&stubRepositories{}, false),
		"no preparer": httpapi.NewHandler(nil, httpapi.BearerToken("run-token"), httpapi.Options{}),
	} {
		rec := postRepository(h, "run-token", "/v1/repositories/gplanchat/park/project")
		if rec.Code != http.StatusServiceUnavailable || !strings.HasPrefix(code(t, rec), "admin_disabled") {
			t.Errorf("%s: status %d, body %s; want 503 admin_disabled", name, rec.Code, rec.Body)
		}
	}
}

// A failed step answers 409 project_not_ready with the project, the step and its cause: the next call resumes.
func TestAFailedStepAnswersProjectNotReady(t *testing.T) {
	rec := postRepository(repositoryAPI(&stubRepositories{failAt: domain.StepForgeAccount, created: true}, true), "run-token", "/v1/repositories/gplanchat/park/project")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var out struct {
		Error struct {
			Code, Title, Hint, Project, Step, Cause string
		}
	}
	must(t, json.Unmarshal(rec.Body.Bytes(), &out))
	e := out.Error
	if e.Code != "project_not_ready" || e.Project != "prj-7k3q9x2m" || e.Step != "forge-account" || !strings.Contains(e.Cause, "500") ||
		!strings.Contains(e.Title, "forge-account") || !strings.Contains(e.Hint, "Relancez") {
		t.Errorf("error = %+v", e)
	}
}

func TestTheRefusalsOfTheProjectOfARepository(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
		text   string
	}{
		{&application.RepositoryUnknownError{Repository: "gplanchat/nowhere"}, http.StatusNotFound, "repository_unknown", "Le dépôt gplanchat/nowhere n'existe pas sur la forge du cluster"},
		{&application.RepositoryExternalError{Repository: "github.com:gplanchat/park"}, http.StatusUnprocessableEntity, "repository_external", "github.com:gplanchat/park"},
		{&domain.InvalidRepositoryError{Repository: "x"}, http.StatusUnprocessableEntity, "repository_invalid", ""},
		{&application.ForgeStatusError{Call: application.ForgeCallRepository, Status: 401}, http.StatusBadGateway, "forge_refused", "repository"},
	} {
		rec := postRepository(repositoryAPI(&stubRepositories{err: tc.err}, true), "run-token", "/v1/repositories/gplanchat/park/project")
		var out struct {
			Error struct{ Code, Title, Hint string }
		}
		must(t, json.Unmarshal(rec.Body.Bytes(), &out))
		if rec.Code != tc.status || out.Error.Code != tc.code || !strings.Contains(out.Error.Title+out.Error.Hint, tc.text) {
			t.Errorf("%T: status %d, body %s; want %d %s", tc.err, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
}

// The owner segment of an external repository reaches the application as it is, which refuses it.
func TestTheOwnerAndTheNameOfThePathMakeTheRepository(t *testing.T) {
	prep := &stubRepositories{}
	postRepository(repositoryAPI(prep, true), "run-token", "/v1/repositories/github.com:gplanchat/park/project")
	if prep.asked != "github.com:gplanchat/park" {
		t.Errorf("asked %q", prep.asked)
	}
}

// The list of the projects gives the full name of the repository of a project created from it; a project recorded before
// the annotation has its recorded repository only.
func TestTheListOfTheProjectsGivesTheFullNameOfTheirRepository(t *testing.T) {
	list := fixedProjects{
		{Name: "park", Repository: "gplanchat/park-app"},
		{Name: "prj-7k3q9x2m", Repository: "GPlanchat/Park", FullName: "GPlanchat/Park"},
		{Name: "solo"},
	}
	h := httpapi.NewHandler(nil, httpapi.BearerToken("run-token"), httpapi.Options{ProjectList: list})
	req := httptest.NewRequest(http.MethodGet, "/v1/projects", nil)
	req.Header.Set("Authorization", "Bearer run-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	want := `{"projects":[{"name":"park","repository":"gplanchat/park-app"},` +
		`{"name":"prj-7k3q9x2m","repository":"GPlanchat/Park","full_name":"GPlanchat/Park"},{"name":"solo"}]}`
	if strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("body %s\nwant %s", rec.Body, want)
	}
}

type fixedProjects []application.ProjectRepository

func (f fixedProjects) Projects(context.Context) ([]application.ProjectRepository, error) {
	return f, nil
}
