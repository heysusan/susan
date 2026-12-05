package forgejo_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// fakeForgejo serves the routes that the adapter reads, in the shape of the API v1, and counts the requests by method.
type fakeForgejo struct {
	mu       sync.Mutex
	pulls    map[string][]map[string]any // repository -> pull requests
	statuses map[string][]map[string]any // sha -> statuses, newest first
	methods  map[string]int
	auth     string
}

func (f *fakeForgejo) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.methods[r.Method]++
	f.auth = r.Header.Get("Authorization")
	page, limit := atoi(r.URL.Query().Get("page"), 1), atoi(r.URL.Query().Get("limit"), 30)
	paged := func(all []map[string]any) []map[string]any {
		from := (page - 1) * limit
		if from >= len(all) {
			return []map[string]any{}
		}
		to := from + limit
		if to > len(all) {
			to = len(all)
		}
		return all[from:to]
	}
	var repo, rest string
	if _, err := fmt.Sscanf(r.URL.Path, "/api/v1/repos/%s", &repo); err != nil {
		http.NotFound(w, r)
		return
	}
	// repo is "owner/name/<rest>"
	parts := splitN(repo, 3)
	if len(parts) < 3 {
		_ = json.NewEncoder(w).Encode(map[string]any{"full_name": repo, "default_branch": "main"})
		return
	}
	repo, rest = parts[0]+"/"+parts[1], parts[2]
	switch {
	case rest == "branches":
		_, _ = w.Write([]byte("[]"))
	case rest == "pulls":
		var open []map[string]any
		for _, p := range f.pulls[repo] {
			if p["state"] == "open" {
				open = append(open, p)
			}
		}
		_ = json.NewEncoder(w).Encode(paged(open))
	case len(rest) > 6 && rest[:6] == "pulls/":
		n := atoi(rest[6:], 0)
		for _, p := range f.pulls[repo] {
			if int(p["number"].(float64)) == n {
				_ = json.NewEncoder(w).Encode(p)
				return
			}
		}
		http.NotFound(w, r)
	case len(rest) > 8 && rest[:8] == "commits/":
		sha := rest[8 : len(rest)-len("/statuses")]
		_ = json.NewEncoder(w).Encode(paged(f.statuses[sha]))
	default:
		http.NotFound(w, r)
	}
}

func atoi(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return d
}

func splitN(s string, n int) []string {
	out := make([]string, 0, n)
	start := 0
	for i := 0; i < len(s) && len(out) < n-1; i++ {
		if s[i] == '/' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func pull(number int, state string, merged bool, branch, sha string) map[string]any {
	return map[string]any{"number": float64(number), "state": state, "merged": merged, "head": map[string]any{"ref": branch, "sha": sha}}
}

func status(id int, context, state string) map[string]any {
	return map[string]any{"id": float64(id), "context": context, "status": state}
}

func newFake(t *testing.T) (*forgejo.Forge, *fakeForgejo) {
	t.Helper()
	f := &fakeForgejo{pulls: map[string][]map[string]any{}, statuses: map[string][]map[string]any{}, methods: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	return &forgejo.Forge{BaseURL: srv.URL, Token: "tk"}, f
}

func TestAnOpenPullRequestWithPassingChecksIsReadWithItsBranch(t *testing.T) {
	forge, f := newFake(t)
	f.pulls["o/r"] = []map[string]any{pull(7, "open", false, "feature/add-auth", "abc")}
	f.statuses["abc"] = []map[string]any{status(1, "ci/build", "success"), status(2, "ci/lint", "success")}

	pr, err := forge.PullRequest(context.Background(), "o/r", 7)

	want := application.PullRequest{Repository: "o/r", Number: 7, Branch: "feature/add-auth", Open: true, Merged: false, CI: application.CIPassed}
	if err != nil || pr != want {
		t.Fatalf("PR %+v, erreur %v", pr, err)
	}
	if f.auth != "token tk" {
		t.Errorf("autorisation : %q", f.auth)
	}
}

func TestAMergedAndAClosedPullRequestAreTold(t *testing.T) {
	forge, f := newFake(t)
	f.pulls["o/r"] = []map[string]any{pull(1, "closed", true, "a", "s1"), pull(2, "closed", false, "b", "s2")}

	merged, _ := forge.PullRequest(context.Background(), "o/r", 1)
	closed, _ := forge.PullRequest(context.Background(), "o/r", 2)

	if merged.Open || !merged.Merged || closed.Open || closed.Merged {
		t.Fatalf("fusionnée %+v, fermée %+v", merged, closed)
	}
}

func TestTheStateOfTheChecksFollowsTheLatestStatusOfEachContextWhateverTheOrder(t *testing.T) {
	for name, c := range map[string]struct {
		statuses []map[string]any
		want     application.CIState
	}{
		"aucun statut":                   {nil, application.CIPending},
		"tout passe":                     {[]map[string]any{status(1, "a", "success"), status(2, "b", "warning")}, application.CIPassed},
		"un échec":                       {[]map[string]any{status(1, "a", "success"), status(2, "b", "failure")}, application.CIFailed},
		"une erreur":                     {[]map[string]any{status(1, "a", "error")}, application.CIFailed},
		"un en cours":                    {[]map[string]any{status(1, "a", "success"), status(2, "b", "pending")}, application.CIPending},
		"le plus ancien en premier":      {[]map[string]any{status(1, "a", "pending"), status(2, "a", "success")}, application.CIPassed},
		"le plus récent en premier":      {[]map[string]any{status(2, "a", "success"), status(1, "a", "pending")}, application.CIPassed},
		"l'ancien échec est remplacé":    {[]map[string]any{status(2, "a", "success"), status(1, "a", "failure")}, application.CIPassed},
		"le nouvel échec l'emporte":      {[]map[string]any{status(1, "a", "success"), status(2, "a", "failure")}, application.CIFailed},
		"un statut inconnu reste ouvert": {[]map[string]any{status(1, "a", "success"), status(2, "b", "queued")}, application.CIPending},
	} {
		forge, f := newFake(t)
		f.pulls["o/r"] = []map[string]any{pull(1, "open", false, "a", "sha")}
		f.statuses["sha"] = c.statuses

		pr, err := forge.PullRequest(context.Background(), "o/r", 1)

		if err != nil || pr.CI != c.want {
			t.Errorf("%s : %q au lieu de %q (%v)", name, pr.CI, c.want, err)
		}
	}
}

func TestEveryOpenPullRequestIsListedAcrossPagesAndNothingIsWritten(t *testing.T) {
	forge, f := newFake(t)
	for i := 1; i <= 120; i++ {
		f.pulls["o/r"] = append(f.pulls["o/r"], pull(i, "open", false, "b"+strconv.Itoa(i), "s"+strconv.Itoa(i)))
	}
	f.pulls["o/r"] = append(f.pulls["o/r"], pull(500, "closed", true, "old", "old"))

	prs, err := forge.OpenPullRequests(context.Background(), "o/r")

	if err != nil || len(prs) != 120 {
		t.Fatalf("PR lues : %d, erreur %v", len(prs), err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for method := range f.methods {
		if method != http.MethodGet {
			t.Errorf("le port a émis un %s", method)
		}
	}
}

func TestARefusalAndAnUnknownPullRequestAreTypedErrors(t *testing.T) {
	forge, _ := newFake(t)

	_, err := forge.PullRequest(context.Background(), "o/r", 99)

	var status *forgejo.StatusError
	if !errors.As(err, &status) || status.Status != 404 {
		t.Fatalf("erreur : %v", err)
	}
}

func TestAnUnreachableForgeIsARequestErrorWithItsCause(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	_, err := (&forgejo.Forge{BaseURL: srv.URL}).OpenPullRequests(context.Background(), "o/r")

	var request *forgejo.RequestError
	if !errors.As(err, &request) || request.Unwrap() == nil {
		t.Fatalf("erreur : %v", err)
	}
}
