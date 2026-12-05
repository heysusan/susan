package forgejo_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// answer is what the fake forge says for one path.
type answer struct {
	status int
	body   string
}

// routes serves fixed answers by path and records the paths it was asked, so that a test can tell whether the repository itself was read.
type routes struct {
	mu      sync.Mutex
	answers map[string]answer
	asked   []string
}

func (r *routes) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.asked = append(r.asked, req.URL.Path)
	a, ok := r.answers[req.URL.Path]
	r.mu.Unlock()
	if !ok {
		a = answer{http.StatusNotFound, `{"message":"not found"}`}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(a.status)
	_, _ = w.Write([]byte(a.body))
}

func (r *routes) askedFor(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.asked {
		if p == path {
			return true
		}
	}
	return false
}

func forgeOver(t *testing.T, answers map[string]answer) (*forgejo.Forge, *routes) {
	t.Helper()
	r := &routes{answers: answers}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &forgejo.Forge{BaseURL: srv.URL, Token: "tk"}, r
}

const (
	pullsPath = "/api/v1/repos/o/r/pulls"
	repoPath  = "/api/v1/repos/o/r"
)

// Forgejo answers 404 to the list of the pull requests of a repository that has no commit yet, and 200 to the repository itself,
// which says "empty": true.
func TestARepositoryThatExistsAndIsEmptyHasNoOpenPullRequest(t *testing.T) {
	forge, routes := forgeOver(t, map[string]answer{
		pullsPath: {404, `{"message":"The target couldn't be found."}`},
		repoPath:  {200, `{"full_name":"o/r","empty":true}`},
	})

	got, err := forge.OpenPullRequests(context.Background(), "o/r")

	if err != nil || len(got) != 0 {
		t.Fatalf("pull requests %v, error %v, want none and no error", got, err)
	}
	if !routes.askedFor(repoPath) {
		t.Error("the repository was not read to tell an empty one from an unknown one")
	}
}

func TestARepositoryTheForgeDoesNotKnowStaysAnError(t *testing.T) {
	forge, _ := forgeOver(t, map[string]answer{}) // 404 everywhere

	_, err := forge.OpenPullRequests(context.Background(), "o/r")

	var status *forgejo.StatusError
	if !errors.As(err, &status) || status.Status != 404 {
		t.Fatalf("error %v, want a 404 StatusError", err)
	}
}

func TestARepositoryThatExistsAndIsNotEmptyKeepsTheErrorOfTheList(t *testing.T) {
	forge, _ := forgeOver(t, map[string]answer{
		pullsPath: {404, `{}`},
		repoPath:  {200, `{"full_name":"o/r","empty":false}`},
	})

	_, err := forge.OpenPullRequests(context.Background(), "o/r")

	var status *forgejo.StatusError
	if !errors.As(err, &status) || status.Status != 404 {
		t.Fatalf("error %v: a 404 on the list of a repository that has commits is not an empty repository", err)
	}
}

func TestARefusalIsNotMistakenForAnEmptyRepository(t *testing.T) {
	forge, routes := forgeOver(t, map[string]answer{
		pullsPath: {403, `{}`},
		repoPath:  {200, `{"empty":true}`},
	})

	_, err := forge.OpenPullRequests(context.Background(), "o/r")

	var status *forgejo.StatusError
	if !errors.As(err, &status) || status.Status != 403 {
		t.Fatalf("error %v, want the 403 of the list", err)
	}
	if routes.askedFor(repoPath) {
		t.Error("the repository was read after a 403: only a 404 can mean an empty repository")
	}
}

func TestTheFirstPushMakesThePullRequestsReadable(t *testing.T) {
	forge, _ := forgeOver(t, map[string]answer{
		pullsPath:                                {200, `[{"number":1,"state":"open","merged":false,"head":{"ref":"e2e-item","sha":"abc"}}]`},
		repoPath:                                 {200, `{"empty":false}`},
		"/api/v1/repos/o/r/commits/abc/statuses": {200, `[]`},
	})

	got, err := forge.OpenPullRequests(context.Background(), "o/r")

	if err != nil || len(got) != 1 || got[0].Branch != "e2e-item" || !got[0].Open {
		t.Fatalf("pull requests %+v, error %v, want the open one on e2e-item", got, err)
	}
}
