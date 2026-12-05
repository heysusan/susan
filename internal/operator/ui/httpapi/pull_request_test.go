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

var _ httpapi.PullRequestOpener = (*application.Preparer)(nil)

type stubPulls struct {
	stubPreparer
	asked application.PullRequestRequest
	out   application.OpenedPullRequest
	err   error
}

func (s *stubPulls) OpenPullRequest(_ context.Context, req application.PullRequestRequest) (application.OpenedPullRequest, error) {
	s.asked = req
	return s.out, s.err
}

func postPull(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/repositories/acme/shop/pulls", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPullRequestOpensUnderTheRunToken(t *testing.T) {
	stub := &stubPulls{out: application.OpenedPullRequest{Number: 7, URL: "https://forge.example/acme/shop/pulls/7", Created: true}}
	rec := postPull(repositoryAPI(stub, true), "run-token", `{"head":"feat/cart","base":"main","change":"feat-cart","item":"item-1","link":"https://board.example/board"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	want := application.PullRequestRequest{Repository: "acme/shop", Head: "feat/cart", Base: "main", Change: "feat-cart", Item: "item-1", Link: "https://board.example/board"}
	if stub.asked != want {
		t.Fatalf("asked %+v", stub.asked)
	}
	var out struct {
		Number  int    `json:"number"`
		URL     string `json:"url"`
		Created bool   `json:"created"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Number != 7 || !out.Created || out.URL == "" {
		t.Fatalf("got %s", rec.Body)
	}
}

func TestAnOpenPullRequestIs200(t *testing.T) {
	stub := &stubPulls{out: application.OpenedPullRequest{Number: 4, URL: "u"}}
	rec := postPull(repositoryAPI(stub, true), "admin-token", `{"head":"feat/cart","change":"feat-cart"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"created":false`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
}

func TestPullRequestRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		body   string
		token  string
		status int
		code   string
	}{
		"no token":         {status: http.StatusUnauthorized, code: "unauthorized"},
		"unknown field":    {body: `{"head":"feat/cart","change":"feat-cart","title":"x"}`, status: http.StatusBadRequest, code: "input_invalid"},
		"invalid":          {err: &application.InvalidPullRequestError{}, status: http.StatusBadRequest, code: "input_invalid"},
		"unknown":          {err: &application.RepositoryUnknownError{Repository: "acme/shop"}, status: http.StatusNotFound, code: "repository_unknown"},
		"branch missing":   {err: &application.BranchMissingError{Repository: "acme/shop", Branch: "feat/cart"}, status: http.StatusNotFound, code: "branch_missing"},
		"nothing to merge": {err: &application.NothingToMergeError{Repository: "acme/shop", Head: "feat/cart", Base: "main"}, status: http.StatusConflict, code: "nothing_to_merge"},
		"forge":            {err: &application.ForgeStatusError{Call: application.ForgeCallPull, Status: 403}, status: http.StatusBadGateway, code: "forge_refused"},
		"disabled":         {err: &application.PullRequestsDisabledError{}, status: http.StatusServiceUnavailable, code: "pull_requests_disabled"},
	} {
		t.Run(name, func(t *testing.T) {
			token := c.token
			if token == "" && name != "no token" {
				token = "run-token"
			}
			body := c.body
			if body == "" {
				body = `{"head":"feat/cart","change":"feat-cart"}`
			}
			rec := postPull(repositoryAPI(&stubPulls{err: c.err}, true), token, body)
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
