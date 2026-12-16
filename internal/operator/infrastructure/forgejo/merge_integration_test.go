package forgejo_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
)

// The answers of this server copy those of Forgejo 17.0.1 recorded in task 1.1 (comment at the top of merge.go).

const (
	mergeRepo  = "heysusan/export"
	mergeToken = "project-token-5f3a9c"
)

// mergeForgejo is a repository with one open pull request at most, number 7, into main.
type mergeForgejo struct {
	mu        sync.Mutex
	t         *testing.T
	open      bool   // a pull request is open
	headRef   string // its branch
	merged    bool
	created   map[string]any // body of POST /pulls
	mergeBody map[string]any // body of POST /pulls/7/merge
	creations int
}

func (f *mergeForgejo) pull() map[string]any {
	state := "open"
	if f.merged {
		state = "closed"
	}
	p := map[string]any{
		"number": 7, "state": state, "mergeable": true, "merged": f.merged,
		"head": map[string]any{"ref": f.headRef, "sha": "abc123"},
		"base": map[string]any{"ref": "main", "sha": "main000"},
	}
	if f.merged {
		p["merge_commit_sha"] = "abc123"
	}
	return p
}

func (f *mergeForgejo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "token "+mergeToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	prefix := "/api/v1/repos/" + mergeRepo
	switch {
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/pulls" && r.URL.Query().Get("state") == "open":
		list := []any{}
		if f.open && !f.merged {
			list = append(list, f.pull())
		}
		_ = json.NewEncoder(w).Encode(list)
	case r.Method == http.MethodPost && r.URL.Path == prefix+"/pulls":
		f.created = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&f.created)
		f.creations++
		f.open = true
		f.headRef, _ = f.created["head"].(string)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(f.pull())
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/pulls/7" && f.open:
		_ = json.NewEncoder(w).Encode(f.pull())
	case r.Method == http.MethodPost && r.URL.Path == prefix+"/pulls/7/merge" && f.open:
		f.mergeBody = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&f.mergeBody)
		f.merged = true
		w.WriteHeader(http.StatusOK)
	default:
		f.t.Errorf("unexpected call %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusNotFound)
	}
}

// Scenarios: branch-merge « No merge request yet », « Acceptance merged » (delete_branch_after_merge).
func TestMergeRequestOpenThenMerge(t *testing.T) {
	cases := []struct {
		name         string
		branch       string
		deleteBranch bool
	}{
		{"the drafting branch is merged and deleted", "docs/propose-export-csv", true},
		{"the change branch is merged and kept", "change/export-csv", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &mergeForgejo{t: t}
			srv := httptest.NewServer(fake)
			defer srv.Close()
			m := &forgejo.Merger{BaseURL: srv.URL, Client: srv.Client()}
			ctx := context.Background()

			mr, err := m.Open(ctx, mergeRepo, mergeToken, c.branch, "main")
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			want := application.MergeRequest{Number: 7, Head: "abc123", HeadBranch: c.branch, Base: "main", Settled: true}
			if mr != want {
				t.Fatalf("Open = %+v, want %+v", mr, want)
			}
			if fake.creations != 1 || fake.created["head"] != c.branch || fake.created["base"] != "main" ||
				fake.created["title"] != c.branch {
				t.Fatalf("creation body = %v (%d creations), want head %s, base main, title %s", fake.created,
					fake.creations, c.branch, c.branch)
			}

			got, err := m.Get(ctx, mergeRepo, mergeToken, 7)
			if err != nil || got != want {
				t.Fatalf("Get = %+v, %v; want %+v", got, err, want)
			}

			commit, err := m.Merge(ctx, mergeRepo, mergeToken, 7, "abc123", c.deleteBranch)
			if err != nil {
				t.Fatalf("Merge: %v", err)
			}
			if commit != "abc123" {
				t.Fatalf("merged commit = %q, want abc123 (merge_commit_sha)", commit)
			}
			if fake.mergeBody["Do"] != "fast-forward-only" || fake.mergeBody["head_commit_id"] != "abc123" ||
				fake.mergeBody["delete_branch_after_merge"] != c.deleteBranch {
				t.Fatalf("merge body = %v, want Do fast-forward-only, head_commit_id abc123, delete_branch_after_merge %v",
					fake.mergeBody, c.deleteBranch)
			}
		})
	}
}

// Scenario: an open pull request of the branch is reused, not created again.
func TestMergeRequestOpenReusesTheOpenOne(t *testing.T) {
	fake := &mergeForgejo{t: t, open: true, headRef: "change/export-csv"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	m := &forgejo.Merger{BaseURL: srv.URL, Client: srv.Client()}

	mr, err := m.Open(context.Background(), mergeRepo, mergeToken, "change/export-csv", "main")
	if err != nil || mr.Number != 7 || fake.creations != 0 {
		t.Fatalf("Open = %+v, %v with %d creations; want number 7 and no creation", mr, err, fake.creations)
	}
}

// answer serves one fixed status and body on every route.
func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

const swagger = `,"url":"http://localhost:3000/api/swagger"}`

// Scenarios: branch-merge « Main moved after the test », « Branch pushed after the test ».
func TestMergeRequestRefusals(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		check  func(error) bool
	}{
		{"a wrong head gives HeadMovedError", 409, `{"message":"head out of date"` + swagger,
			func(err error) bool { var e *application.HeadMovedError; return errors.As(err, &e) }},
		// main moved between the check of the forge and its push (two merges at once): only "head out of date" says the
		// head of the branch moved, any other 409 is the default branch.
		{"a push of the merge out of date gives NotFastForwardError", 409, `{"message":"merge push out of date"` + swagger,
			func(err error) bool { var e *application.NotFastForwardError; return errors.As(err, &e) }},
		{"another 409 gives NotFastForwardError", 409, `{"message":""` + swagger,
			func(err error) bool { var e *application.NotFastForwardError; return errors.As(err, &e) }},
		{"a diverging main gives NotFastForwardError", 500,
			`{"message":"Merge DivergingFastForwardOnly Error: exit status 128: hint: Diverging branches can't be fast-forwarded, you need to either:\nfatal: Not possible to fast-forward, aborting.\n\n"` + swagger,
			func(err error) bool { var e *application.NotFastForwardError; return errors.As(err, &e) }},
		{"a merge during the check gives MergeCheckingError", 405, `{"message":"Please try again later"` + swagger,
			func(err error) bool { var e *application.MergeCheckingError; return errors.As(err, &e) }},
		{"fast-forward disabled gives ForgeRefusedError 405", 405,
			`{"message":"fast-forward-only is not an allowed merge style for this repository"` + swagger,
			func(err error) bool {
				var e *application.ForgeRefusedError
				return errors.As(err, &e) && e.Status == 405
			}},
		{"a second merge gives ForgeRefusedError 405", 405, `{"message":""` + swagger,
			func(err error) bool {
				var e *application.ForgeRefusedError
				return errors.As(err, &e) && e.Status == 405
			}},
		{"an unknown pull request gives MergeRequestNotFoundError", 404,
			`{"message":"GetPullRequestByIndex","errors":["pull request does not exist [id: 0, issue_id: 0, head_repo_id: 0, base_repo_id: 0, head_branch: , base_branch: ]"]` + swagger,
			func(err error) bool {
				var e *application.MergeRequestNotFoundError
				return errors.As(err, &e) && e.Number == 7
			}},
		{"another server error gives ForgeRefusedError 500", 500, `{"message":"internal"` + swagger,
			func(err error) bool {
				var e *application.ForgeRefusedError
				return errors.As(err, &e) && e.Status == 500
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(answer(c.status, c.body))
			defer srv.Close()
			m := &forgejo.Merger{BaseURL: srv.URL, Client: srv.Client()}

			_, err := m.Merge(context.Background(), mergeRepo, mergeToken, 7, "abc123", false)
			if err == nil || !c.check(err) {
				t.Fatalf("Merge error = %#v (%v)", err, err)
			}
			noToken(t, err)
		})
	}

	t.Run("an unknown pull request on read gives MergeRequestNotFoundError", func(t *testing.T) {
		srv := httptest.NewServer(answer(404, `{"message":"GetPullRequestByIndex","errors":["pull request does not exist"]`+swagger))
		defer srv.Close()
		m := &forgejo.Merger{BaseURL: srv.URL, Client: srv.Client()}
		_, err := m.Get(context.Background(), mergeRepo, mergeToken, 7)
		var e *application.MergeRequestNotFoundError
		if !errors.As(err, &e) || e.Number != 7 {
			t.Fatalf("Get error = %#v (%v), want MergeRequestNotFoundError{7}", err, err)
		}
		noToken(t, err)
	})

	t.Run("a closed server gives ForgeUnavailableError", func(t *testing.T) {
		srv := httptest.NewServer(answer(200, `{}`))
		url := srv.URL
		srv.Close()
		m := &forgejo.Merger{BaseURL: url}
		ctx := context.Background()
		calls := map[string]error{}
		_, calls["Merged"] = m.Merged(ctx, mergeRepo, mergeToken, "main", "abc123")
		_, calls["Open"] = m.Open(ctx, mergeRepo, mergeToken, "change/export-csv", "main")
		_, calls["Get"] = m.Get(ctx, mergeRepo, mergeToken, 7)
		_, calls["Merge"] = m.Merge(ctx, mergeRepo, mergeToken, 7, "abc123", false)
		_, calls["DefaultBranch"] = m.DefaultBranch(ctx, mergeRepo, mergeToken)
		for name, err := range calls {
			var e *application.ForgeUnavailableError
			if !errors.As(err, &e) || e.Err == nil {
				t.Errorf("%s error = %#v (%v), want ForgeUnavailableError with its cause", name, err, err)
				continue
			}
			noToken(t, err)
		}
	})
}

// Scenario: branch-merge « Branch without commits of its own » (Merge already on main).
func TestMergeRequestMerged(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		merged bool
	}{
		{"a commit without commit ahead of main is merged", `{"total_commits":0,"commits":[]}`, true},
		{"a commit one ahead of main is not merged", `{"total_commits":1,"commits":[{"sha":"abc123"}]}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var path, auth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path, auth = r.URL.Path, r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, c.body)
			}))
			defer srv.Close()
			m := &forgejo.Merger{BaseURL: srv.URL, Client: srv.Client()}

			merged, err := m.Merged(context.Background(), mergeRepo, mergeToken, "main", "abc123")
			if err != nil || merged != c.merged {
				t.Fatalf("Merged = %v, %v; want %v", merged, err, c.merged)
			}
			if path != "/api/v1/repos/"+mergeRepo+"/compare/main...abc123" || auth != "token "+mergeToken {
				t.Fatalf("request = %s with %q, want the compare route with the project token", path, auth)
			}
		})
	}

	t.Run("an unknown commit gives ForgeRefusedError 404", func(t *testing.T) {
		srv := httptest.NewServer(answer(404,
			`{"message":"The target couldn't be found.","errors":["could not find 'abc123' to be a commit, branch or tag in the head repository heysusan/export"]`+swagger))
		defer srv.Close()
		m := &forgejo.Merger{BaseURL: srv.URL, Client: srv.Client()}
		_, err := m.Merged(context.Background(), mergeRepo, mergeToken, "main", "abc123")
		var e *application.ForgeRefusedError
		if !errors.As(err, &e) || e.Status != 404 {
			t.Fatalf("Merged error = %#v (%v), want ForgeRefusedError 404", err, err)
		}
		noToken(t, err)
	})
}

// noToken fails when the token is in the message of the error or of any of its causes.
func noToken(t *testing.T, err error) {
	t.Helper()
	for e := err; e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), mergeToken) {
			t.Fatalf("an error message holds the token: %T", e)
		}
	}
}
