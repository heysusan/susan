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

type stubPreparer struct{ got application.PrepareProject }

func (s *stubPreparer) Prepare(_ context.Context, req application.PrepareProject) (*domain.Preparation, error) {
	s.got = req
	project, err := domain.NewProjectName(req.Name)
	if err != nil {
		return nil, err
	}
	p := domain.NewPreparation(project)
	p.Done(domain.StepNamespace)
	p.Fail(domain.StepQueue, "The cluster queue is missing.")
	return p, nil
}

func projectsAPI(prep *stubPreparer, admin string) http.Handler {
	opts := httpapi.Options{Projects: prep}
	if admin != "" {
		opts.Admin = httpapi.BearerToken(admin)
	}
	return httpapi.NewHandler(nil, httpapi.BearerToken("run-token"), opts)
}

func post(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/projects", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func code(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct{ Code, Hint string }
	}
	must(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return body.Error.Code + " " + body.Error.Hint
}

// Scenario « Jeton absent »: without an admin token, the routes are off and say how to turn them on.
func TestTheProjectRoutesAreOffWithoutAnAdminToken(t *testing.T) {
	rec := post(projectsAPI(&stubPreparer{}, ""), "run-token", `{"name":"park"}`)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(code(t, rec), "admin_disabled") || !strings.Contains(code(t, rec), "NEXUS_OPERATOR_ADMIN_TOKEN_FILE") {
		t.Fatalf("status %d, body %s; want 503 admin_disabled naming the variable", rec.Code, rec.Body)
	}
}

// Scenario « Jeton invalide »: the token of the runs does not open the project routes.
func TestTheTokenOfTheRunsDoesNotPrepareAProject(t *testing.T) {
	prep := &stubPreparer{}
	rec := post(projectsAPI(prep, "admin-token"), "run-token", `{"name":"park"}`)
	if rec.Code != http.StatusUnauthorized || prep.got.Name != "" {
		t.Fatalf("status %d, prepared %q; want 401 and nothing prepared", rec.Code, prep.got.Name)
	}
}

func TestAPreparationAnswersTheStateOfEachStep(t *testing.T) {
	prep := &stubPreparer{}
	rec := post(projectsAPI(prep, "admin-token"), "admin-token", `{"name":"park","repository":"gplanchat/park","api_key":"model-key"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if prep.got != (application.PrepareProject{Name: "park", Repository: "gplanchat/park", APIKey: "model-key"}) {
		t.Errorf("request = %+v", prep.got)
	}
	if strings.Contains(rec.Body.String(), "model-key") {
		t.Error("the answer holds the key of the model")
	}
	var out struct {
		Project string `json:"project"`
		Ready   bool   `json:"ready"`
		Steps   []struct{ Step, Status, Cause string }
	}
	must(t, json.Unmarshal(rec.Body.Bytes(), &out))
	if out.Project != "park" || out.Ready || len(out.Steps) != 7 || out.Steps[1].Status != "failed" || out.Steps[1].Cause == "" {
		t.Errorf("answer = %+v", out)
	}
}

func TestAnInvalidProjectNameIsABadRequest(t *testing.T) {
	rec := post(projectsAPI(&stubPreparer{}, "admin-token"), "admin-token", `{"name":"Park"}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(code(t, rec), "project_name_invalid") {
		t.Fatalf("status %d, body %s; want 422 project_name_invalid", rec.Code, rec.Body)
	}
}

type refusingPreparer struct{ err error }

func (r refusingPreparer) Prepare(context.Context, application.PrepareProject) (*domain.Preparation, error) {
	return nil, r.err
}

// Scenario « Refused forms »: a refused repository gives 422 repository_invalid, its title names it, its hint names the three forms.
func TestARefusedRepositoryNamesTheThreeForms(t *testing.T) {
	h := httpapi.NewHandler(nil, httpapi.BearerToken("run-token"), httpapi.Options{
		Projects: refusingPreparer{err: &domain.InvalidRepositoryError{Repository: "https://github.com/org/app"}},
		Admin:    httpapi.BearerToken("admin-token"),
	})
	rec := post(h, "admin-token", `{"name":"app","repository":"https://github.com/org/app"}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, body %s; want 422", rec.Code, rec.Body)
	}
	var body struct {
		Error struct{ Code, Title, Hint string }
	}
	must(t, json.Unmarshal(rec.Body.Bytes(), &body))
	if body.Error.Code != "repository_invalid" {
		t.Errorf("code = %q, want repository_invalid", body.Error.Code)
	}
	if !strings.Contains(body.Error.Title, "https://github.com/org/app") {
		t.Errorf("title = %q, want the refused repository", body.Error.Title)
	}
	for _, form := range []string{"propriétaire/dépôt", "github.com:propriétaire/dépôt", "gitlab.com:propriétaire/dépôt"} {
		if !strings.Contains(body.Error.Hint, form) {
			t.Errorf("hint = %q, want the form %q", body.Error.Hint, form)
		}
	}
}

// Scenario « Conflict »: a preparation that names another repository than the recorded one gives 409
// repository_conflict, its title names the project and the recorded repository, its hint says how to keep or restore it.
func TestAConflictOfRepositoryIs409(t *testing.T) {
	h := httpapi.NewHandler(nil, httpapi.BearerToken("run-token"), httpapi.Options{
		Projects: refusingPreparer{err: &application.RepositoryConflictError{Project: "park", Recorded: "gplanchat/park-app", Requested: "gplanchat/other"}},
		Admin:    httpapi.BearerToken("admin-token"),
	})
	rec := post(h, "admin-token", `{"name":"park","repository":"gplanchat/other"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d, body %s; want 409", rec.Code, rec.Body)
	}
	var body struct {
		Error struct{ Code, Title, Hint string }
	}
	must(t, json.Unmarshal(rec.Body.Bytes(), &body))
	if body.Error.Code != "repository_conflict" {
		t.Errorf("code = %q, want repository_conflict", body.Error.Code)
	}
	for _, part := range []string{"park", "gplanchat/park-app"} {
		if !strings.Contains(body.Error.Title, part) {
			t.Errorf("title = %q, want %q", body.Error.Title, part)
		}
	}
	for _, part := range []string{"sans --repository", "spec.repository"} {
		if !strings.Contains(body.Error.Hint, part) {
			t.Errorf("hint = %q, want %q", body.Error.Hint, part)
		}
	}
}

type stubRotator struct {
	stubPreparer
	rotated application.RotateCredentials
	err     error
}

func (s *stubRotator) Rotate(_ context.Context, req application.RotateCredentials) error {
	s.rotated = req
	return s.err
}

func rotateAPI(r *stubRotator) http.Handler {
	return httpapi.NewHandler(nil, httpapi.BearerToken("run-token"), httpapi.Options{Projects: r, Admin: httpapi.BearerToken("admin-token")})
}

func postTo(h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTheCredentialsOfAProjectAreReplacedWithTheAdminTokenOnly(t *testing.T) {
	r := &stubRotator{}
	if rec := postTo(rotateAPI(r), "/v1/projects/park/credentials", "run-token", `{}`); rec.Code != http.StatusUnauthorized || r.rotated.Name != "" {
		t.Fatalf("with the token of the runs: %d, rotated %+v", rec.Code, r.rotated)
	}
	rec := postTo(rotateAPI(r), "/v1/projects/park/credentials", "admin-token", `{"api_key":"k2"}`)
	if rec.Code != http.StatusNoContent || r.rotated != (application.RotateCredentials{Name: "park", APIKey: "k2"}) {
		t.Fatalf("status %d, rotated %+v, body %s", rec.Code, r.rotated, rec.Body)
	}
	r.err = &application.UnknownProjectError{Project: "nope"}
	if rec := postTo(rotateAPI(r), "/v1/projects/nope/credentials", "admin-token", `{}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown project: %d, want 404", rec.Code)
	}
}

func TestTheOAuthTokenOfClaudeCodeReachesTheApplication(t *testing.T) {
	r := &stubRotator{}
	if rec := postTo(rotateAPI(r), "/v1/projects/park/credentials", "admin-token", `{"oauth_token":"oat"}`); rec.Code != http.StatusNoContent || r.rotated.OAuthToken != "oat" {
		t.Fatalf("status %d, rotated %+v", rec.Code, r.rotated)
	}
	r.err = &application.ModelCredentialsConflictError{}
	if rec := postTo(rotateAPI(r), "/v1/projects/park/credentials", "admin-token", `{"api_key":"k","oauth_token":"oat"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("both given: %d, want 422", rec.Code)
	}
	prep := &stubPreparer{}
	post(projectsAPI(prep, "admin-token"), "admin-token", `{"name":"park","oauth_token":"oat"}`)
	if prep.got.OAuthToken != "oat" {
		t.Errorf("prepare: %+v", prep.got)
	}
}

// A refusal of the forge during a rotation is a 502 that names the call and the status, not a generic error.
func TestARefusalOfTheForgeDuringARotationNamesTheCallAndTheStatus(t *testing.T) {
	r := &stubRotator{err: &application.ForgeStatusError{Call: application.ForgeCallToken, Status: http.StatusForbidden}}
	rec := postTo(rotateAPI(r), "/v1/projects/park/credentials", "admin-token", `{}`)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"code":"forge_refused"`) {
		t.Fatalf("status %d, body %s; want 502 forge_refused", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "403") || !strings.Contains(rec.Body.String(), "token") {
		t.Errorf("the title names neither the status nor the call: %s", rec.Body)
	}
}
