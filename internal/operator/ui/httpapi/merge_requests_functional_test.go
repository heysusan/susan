package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

// routeForge is a forge in memory: it records the token and the repository of each call, and answers err when set.
type routeForge struct {
	headBranch string // head branch of the merge request that Get returns
	err        error  // answer of Get and Merge
	calls      int
	tokens     []string
	repos      []string
}

func (f *routeForge) seen(repo, token string) {
	f.calls++
	f.repos = append(f.repos, repo)
	f.tokens = append(f.tokens, token)
}

func (f *routeForge) Merged(_ context.Context, repo, token, _, _ string) (bool, error) {
	f.seen(repo, token)
	return true, nil
}

func (f *routeForge) Open(_ context.Context, repo, token, branch, base string) (application.MergeRequest, error) {
	f.seen(repo, token)
	return application.MergeRequest{Number: 7, Head: "abc123", HeadBranch: branch, Base: base, Settled: true}, nil
}

func (f *routeForge) Get(_ context.Context, repo, token string, number int) (application.MergeRequest, error) {
	f.seen(repo, token)
	if f.err != nil {
		return application.MergeRequest{}, f.err
	}
	return application.MergeRequest{Number: number, Head: "abc123", HeadBranch: f.headBranch, Base: "main", Settled: true}, nil
}

func (f *routeForge) Merge(_ context.Context, repo, token string, _ int, _ string, _ bool) (string, error) {
	f.seen(repo, token)
	if f.err != nil {
		return "", f.err
	}
	return "abc123", nil
}

func (f *routeForge) DefaultBranch(_ context.Context, repo, token string) (string, error) {
	f.seen(repo, token)
	return "main", nil
}

// routeTokens gives each project its own forge token.
type routeTokens struct{}

func (routeTokens) Token(_ context.Context, project domain.ProjectID) (string, error) {
	return string(project) + "-forge-token", nil
}

// mergeAPI is the handler with the token of the runs and the merge requests of proj-a on forge; a nil forge leaves the
// forge adapter out.
func mergeAPI(forge application.MergeForge) http.Handler {
	service := &application.Service{
		Tokens:   routeTokens{},
		Projects: &memProjectSource{projects: []application.ProjectRepository{{Name: "proj-a", Repository: "susan/proj-a"}}},
		Clock:    func() time.Time { return t0 },
		Sleep:    func(context.Context, time.Duration) error { return nil },
	}
	if forge != nil {
		service.Forge = forge
	}
	return httpapi.NewHandler(memOperator(), httpapi.BearerToken("run-token"), httpapi.Options{
		Clock:  func() time.Time { return t0 },
		Merges: service,
	})
}

func mergeCall(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer run-token")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type mergeErrorJSON struct {
	Error struct {
		Code   string `json:"code"`
		Title  string `json:"title"`
		Hint   string `json:"hint"`
		Status int    `json:"status"`
	} `json:"error"`
}

func decodeMergeError(t *testing.T, rec *httptest.ResponseRecorder) mergeErrorJSON {
	t.Helper()
	var got mergeErrorJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the body is not the error shape: %v: %s", err, rec.Body)
	}
	return got
}

// Scenarios « No merge request yet », « Other branch », « Merge only at the tested commit » and « Forge merge by the
// operator » of branch-merge, through the three routes of the operator.
func TestMergeRequestRoutes(t *testing.T) {
	for _, branch := range []string{"docs/propose-export-csv", "change/export-csv", "feat/export-csv"} {
		t.Run("the merge request routes of "+branch+" answer 200 and call the forge with the project token", func(t *testing.T) {
			f := &routeForge{headBranch: branch}
			h := mergeAPI(f)

			state := mergeCall(h, http.MethodGet, "/v1/projects/proj-a/merge-requests/state?branch="+branch+"&commit=abc123", "")
			if state.Code != http.StatusOK {
				t.Fatalf("state: status = %d: %s", state.Code, state.Body)
			}
			var stateBody struct {
				Merged       bool   `json:"merged"`
				MergedCommit string `json:"mergedCommit"`
			}
			if err := json.Unmarshal(state.Body.Bytes(), &stateBody); err != nil || !stateBody.Merged || stateBody.MergedCommit != "abc123" {
				t.Errorf("state: body = %s, want merged at abc123", state.Body)
			}

			open := mergeCall(h, http.MethodPost, "/v1/projects/proj-a/merge-requests", `{"branch":"`+branch+`"}`)
			if open.Code != http.StatusOK {
				t.Fatalf("open: status = %d: %s", open.Code, open.Body)
			}
			var openBody struct {
				Number int    `json:"number"`
				Head   string `json:"head"`
			}
			if err := json.Unmarshal(open.Body.Bytes(), &openBody); err != nil || openBody.Number != 7 || openBody.Head != "abc123" {
				t.Errorf("open: body = %s, want number 7 at abc123", open.Body)
			}

			merge := mergeCall(h, http.MethodPost, "/v1/projects/proj-a/merge-requests/7/merge", `{"commit":"abc123"}`)
			if merge.Code != http.StatusOK {
				t.Fatalf("merge: status = %d: %s", merge.Code, merge.Body)
			}
			var mergeBody struct {
				MergedCommit string `json:"mergedCommit"`
			}
			if err := json.Unmarshal(merge.Body.Bytes(), &mergeBody); err != nil || mergeBody.MergedCommit != "abc123" {
				t.Errorf("merge: body = %s, want mergedCommit abc123", merge.Body)
			}

			if f.calls == 0 {
				t.Fatal("the forge received no call")
			}
			for i, token := range f.tokens {
				if token != "proj-a-forge-token" || f.repos[i] != "susan/proj-a" {
					t.Errorf("call %d: repo %q, token %q, want susan/proj-a with the project token", i, f.repos[i], token)
				}
			}
		})
	}

	for _, branch := range []string{"feature/x", "wip/x"} {
		t.Run(branch+", not a build branch nor docs/propose-, gives 400 branch_not_mergeable and no forge call", func(t *testing.T) {
			f := &routeForge{}
			h := mergeAPI(f)

			for name, rec := range map[string]*httptest.ResponseRecorder{
				"state": mergeCall(h, http.MethodGet, "/v1/projects/proj-a/merge-requests/state?branch="+branch+"&commit=abc123", ""),
				"open":  mergeCall(h, http.MethodPost, "/v1/projects/proj-a/merge-requests", `{"branch":"`+branch+`"}`),
			} {
				if rec.Code != http.StatusBadRequest {
					t.Errorf("%s: status = %d, want 400: %s", name, rec.Code, rec.Body)
					continue
				}
				if got := decodeMergeError(t, rec); got.Error.Code != "branch_not_mergeable" {
					t.Errorf("%s: code = %q, want branch_not_mergeable", name, got.Error.Code)
				}
			}
			if f.calls != 0 {
				t.Errorf("the forge received %d calls, want none", f.calls)
			}
		})
	}

	for _, c := range []struct {
		name   string
		err    error
		status int
		code   string
		forge  int // status of the forge in the answer, 0 when absent
	}{
		{"a merge request the forge does not have gives 404 merge_request_not_found", &application.MergeRequestNotFoundError{Number: 7}, http.StatusNotFound, "merge_request_not_found", 0},
		{"a default branch that moved gives 409 not_fast_forward", &application.NotFastForwardError{}, http.StatusConflict, "not_fast_forward", 0},
		{"a branch that moved gives 409 head_moved", &application.HeadMovedError{}, http.StatusConflict, "head_moved", 0},
		{"a refusal of the forge gives 502 forge_refused with its status", &application.ForgeRefusedError{Status: 405}, http.StatusBadGateway, "forge_refused", 405},
		{"a forge that does not answer gives 502 forge_unavailable", &application.ForgeUnavailableError{Err: context.DeadlineExceeded}, http.StatusBadGateway, "forge_unavailable", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &routeForge{headBranch: "change/export-csv", err: c.err}
			rec := mergeCall(mergeAPI(f), http.MethodPost, "/v1/projects/proj-a/merge-requests/7/merge", `{"commit":"abc123"}`)

			if rec.Code != c.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, c.status, rec.Body)
			}
			got := decodeMergeError(t, rec)
			if got.Error.Code != c.code || got.Error.Status != c.forge {
				t.Errorf("error = %+v, want code %q and status %d", got.Error, c.code, c.forge)
			}
			if got.Error.Title == "" || got.Error.Hint == "" {
				t.Errorf("error = %+v, want a title and a hint", got.Error)
			}
			if strings.Contains(rec.Body.String(), "proj-a-forge-token") {
				t.Errorf("the answer holds the forge token: %s", rec.Body)
			}
		})
	}

	t.Run("without a forge adapter each route gives 502 forge_unavailable", func(t *testing.T) {
		h := mergeAPI(nil)

		for name, rec := range map[string]*httptest.ResponseRecorder{
			"state": mergeCall(h, http.MethodGet, "/v1/projects/proj-a/merge-requests/state?branch=change/export-csv&commit=abc123", ""),
			"open":  mergeCall(h, http.MethodPost, "/v1/projects/proj-a/merge-requests", `{"branch":"change/export-csv"}`),
			"merge": mergeCall(h, http.MethodPost, "/v1/projects/proj-a/merge-requests/7/merge", `{"commit":"abc123"}`),
		} {
			if rec.Code != http.StatusBadGateway {
				t.Errorf("%s: status = %d, want 502: %s", name, rec.Code, rec.Body)
				continue
			}
			if got := decodeMergeError(t, rec); got.Error.Code != "forge_unavailable" {
				t.Errorf("%s: code = %q, want forge_unavailable", name, got.Error.Code)
			}
		}
	})
}

// pendingForge is a forge whose merge request stays at abc123 and is never settled; it counts the Merge calls.
type pendingForge struct {
	routeForge
	merges int
}

func (f *pendingForge) Get(_ context.Context, _, _ string, number int) (application.MergeRequest, error) {
	return application.MergeRequest{Number: number, Head: "abc123", HeadBranch: "change/export-csv", Base: "main", Settled: false}, nil
}

func (f *pendingForge) Merge(context.Context, string, string, int, string, bool) (string, error) {
	f.merges++
	return "abc123", nil
}

// Scenario « Merge request not settled » of branch-merge, through the merge route of the operator.
func TestMergePendingRoute(t *testing.T) {
	t.Run("a merge request never settled within 60 s gives 502 merge_pending and no merge", func(t *testing.T) {
		f := &pendingForge{}
		now := t0
		service := &application.Service{
			Forge:    f,
			Tokens:   routeTokens{},
			Projects: &memProjectSource{projects: []application.ProjectRepository{{Name: "proj-a", Repository: "susan/proj-a"}}},
			Clock:    func() time.Time { return now },
			Sleep: func(_ context.Context, d time.Duration) error {
				now = now.Add(d)
				return nil
			},
		}
		h := httpapi.NewHandler(memOperator(), httpapi.BearerToken("run-token"), httpapi.Options{
			Clock:  func() time.Time { return t0 },
			Merges: service,
		})

		rec := mergeCall(h, http.MethodPost, "/v1/projects/proj-a/merge-requests/7/merge", `{"commit":"abc123"}`)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502: %s", rec.Code, rec.Body)
		}
		got := decodeMergeError(t, rec)
		if got.Error.Code != "merge_pending" {
			t.Errorf("code = %q, want merge_pending", got.Error.Code)
		}
		if got.Error.Title == "" || got.Error.Hint == "" {
			t.Errorf("error = %+v, want a title and a hint", got.Error)
		}
		if now.Sub(t0) < 60*time.Second {
			t.Errorf("the wait ended after %s, want 60 s at least", now.Sub(t0))
		}
		if f.merges != 0 {
			t.Errorf("the forge received %d Merge calls, want none", f.merges)
		}
	})
}

// Scenario « Gate token missing » of branch-merge, through the three routes of the operator.
func TestGateNotConfiguredRoute(t *testing.T) {
	for _, c := range []struct {
		name      string
		gateToken func(context.Context) (string, error)
	}{
		{"without a gate token, each route of a gated project gives 502 gate_not_configured and no forge call", nil},
		{"with a gate token file missing, each route of a gated project gives 502 gate_not_configured and no forge call", func(context.Context) (string, error) {
			return "", &application.GateTokenMissingError{Path: "/run/nexus/gate/token"}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &routeForge{headBranch: "feat/export-csv"}
			service := &application.Service{
				Forge:        f,
				Tokens:       routeTokens{},
				Projects:     &memProjectSource{projects: []application.ProjectRepository{{Name: "proj-a", Repository: "susan/proj-a"}}},
				Clock:        func() time.Time { return t0 },
				Sleep:        func(context.Context, time.Duration) error { return nil },
				GateToken:    c.gateToken,
				GateProjects: []domain.ProjectID{"proj-a"},
			}
			h := httpapi.NewHandler(memOperator(), httpapi.BearerToken("run-token"), httpapi.Options{
				Clock:  func() time.Time { return t0 },
				Merges: service,
			})

			for name, rec := range map[string]*httptest.ResponseRecorder{
				"state": mergeCall(h, http.MethodGet, "/v1/projects/proj-a/merge-requests/state?branch=feat/export-csv&commit=abc123", ""),
				"open":  mergeCall(h, http.MethodPost, "/v1/projects/proj-a/merge-requests", `{"branch":"feat/export-csv"}`),
				"merge": mergeCall(h, http.MethodPost, "/v1/projects/proj-a/merge-requests/7/merge", `{"commit":"abc123"}`),
			} {
				if rec.Code != http.StatusBadGateway {
					t.Errorf("%s: status = %d, want 502: %s", name, rec.Code, rec.Body)
					continue
				}
				got := decodeMergeError(t, rec)
				if got.Error.Code != "gate_not_configured" {
					t.Errorf("%s: code = %q, want gate_not_configured", name, got.Error.Code)
				}
				if got.Error.Title == "" || got.Error.Hint == "" {
					t.Errorf("%s: error = %+v, want a title and a hint", name, got.Error)
				}
				if strings.Contains(rec.Body.String(), "/run/nexus/gate/token") {
					t.Errorf("%s: the answer holds the path of the token file: %s", name, rec.Body)
				}
			}
			if f.calls != 0 {
				t.Errorf("the forge received %d calls, want none", f.calls)
			}
		})
	}
}
