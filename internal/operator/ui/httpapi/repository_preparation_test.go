package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

var _ httpapi.RepositoryFilesPreparer = (*application.Preparer)(nil)

type stubFiles struct {
	stubPreparer
	asked     string
	requested []application.RequestedFile
	author    *application.Identity
	out       application.PreparedFiles
	err       error
}

func (s *stubFiles) PrepareFiles(_ context.Context, repository string, requested []application.RequestedFile, author *application.Identity) (application.PreparedFiles, error) {
	s.asked, s.requested, s.author = repository, requested, author
	return s.out, s.err
}

func postPreparation(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/repositories/acme/shop/preparation", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPreparationCommitsUnderTheRunToken(t *testing.T) {
	stub := &stubFiles{out: application.PreparedFiles{Repository: "acme/shop", Branch: "main", Commit: "c0ffee",
		Files: []application.SetupFile{{Path: ".gitignore", Action: "create", Content: []byte("x")}}}}
	rec := postPreparation(repositoryAPI(stub, true), "run-token",
		`{"files":[{"path":".gitignore","action":"create"}],"author":{"name":"Ada","email":"ada@example.org"}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if stub.asked != "acme/shop" || len(stub.requested) != 1 || stub.author == nil || stub.author.Email != "ada@example.org" {
		t.Fatalf("asked %+v", stub)
	}
	var out struct {
		Repository, Branch, Commit string
		Committed                  bool
		Files                      []struct{ Path, Action string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.Committed || out.Commit != "c0ffee" || out.Files[0].Path != ".gitignore" {
		t.Fatalf("got %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "content") {
		t.Fatalf("no content is sent back: %s", rec.Body)
	}
}

func TestPreparationWithNothingToDoIs200(t *testing.T) {
	stub := &stubFiles{out: application.PreparedFiles{Repository: "acme/shop", Branch: "main"}}
	rec := postPreparation(repositoryAPI(stub, true), "admin-token", `{"files":[]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"committed":false`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if stub.author != nil {
		t.Fatal("no author was given")
	}
}

func TestPreparationRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		body   string
		token  string
		status int
		code   string
	}{
		"no token":      {token: "", status: http.StatusUnauthorized, code: "unauthorized"},
		"content given": {body: `{"files":[{"path":"a","action":"create","content":"eA=="}]}`, status: http.StatusBadRequest, code: "input_invalid"},
		"outdated":      {err: &application.PreparationOutdatedError{}, status: http.StatusConflict, code: "preparation_outdated"},
		"external":      {err: &application.RepositoryExternalError{Repository: "acme/shop"}, status: http.StatusUnprocessableEntity, code: "repository_external"},
		"unknown":       {err: &application.RepositoryUnknownError{Repository: "acme/shop"}, status: http.StatusNotFound, code: "repository_unknown"},
		"protected":     {err: &application.DefaultBranchProtectedError{Repository: "acme/shop", Branch: "main"}, status: http.StatusConflict, code: "branch_protected"},
		"author":        {err: &application.InvalidAuthorError{}, status: http.StatusUnprocessableEntity, code: "author_invalid"},
		"disabled":      {err: &application.RepositorySetupDisabledError{}, status: http.StatusServiceUnavailable, code: "repository_setup_disabled"},
		"forge":         {err: &application.ForgeStatusError{Call: application.ForgeCallCommit, Status: 500}, status: http.StatusBadGateway, code: "forge_refused"},
	} {
		t.Run(name, func(t *testing.T) {
			token := c.token
			if token == "" && name != "no token" {
				token = "run-token"
			}
			body := c.body
			if body == "" {
				body = `{"files":[]}`
			}
			rec := postPreparation(repositoryAPI(&stubFiles{err: c.err}, true), token, body)
			var out struct {
				Error struct{ Code, Title, Hint string }
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
			if rec.Code != c.status || out.Error.Code != c.code || out.Error.Title == "" {
				t.Fatalf("got %d %s", rec.Code, rec.Body)
			}
		})
	}
}
