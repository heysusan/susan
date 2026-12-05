package forgejo_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
)

var _ application.Forge = (*forgejo.Admin)(nil)

// fakeForgejo follows the rules of the API v1 that matter here: the admin routes need the admin token, and a token of a
// user is issued only with the basic authentication of that user (POST /users/{u}/tokens).
type fakeForgejo struct {
	mu            sync.Mutex
	passwords     map[string]string
	collaborators map[string]string // repository → user:permission
	created       int
	tokens        map[string][]string // user → names of its tokens
	next          int
}

func (f *fakeForgejo) basic(r *http.Request, user string) bool {
	u, p, ok := r.BasicAuth()
	return ok && u == user && f.passwords[user] != "" && p == f.passwords[user]
}

func (f *fakeForgejo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	admin := r.Header.Get("Authorization") == "token admin-token"
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/users/") && admin:
		if _, ok := f.passwords[strings.TrimPrefix(path, "/users/")]; !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{}`))
	case r.Method == http.MethodPost && path == "/admin/users" && admin:
		f.passwords[body["username"].(string)] = body["password"].(string)
		f.created++
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{}`))
	case r.Method == http.MethodPatch && strings.HasPrefix(path, "/admin/users/") && admin:
		f.passwords[strings.TrimPrefix(path, "/admin/users/")] = body["password"].(string)
		w.Write([]byte(`{}`))
	case r.Method == http.MethodPut && strings.Contains(path, "/collaborators/") && admin:
		repo, user, _ := strings.Cut(strings.TrimPrefix(path, "/repos/"), "/collaborators/")
		f.collaborators[repo] = user + ":" + body["permission"].(string)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/tokens"):
		user := strings.TrimSuffix(strings.TrimPrefix(path, "/users/"), "/tokens")
		if !f.basic(r, user) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var list []map[string]any
		for _, name := range f.tokens[user] {
			list = append(list, map[string]any{"id": len(list) + 1, "name": name})
		}
		_ = json.NewEncoder(w).Encode(list)
	case r.Method == http.MethodDelete && strings.Contains(path, "/tokens/"):
		userPath, name, _ := strings.Cut(strings.TrimPrefix(path, "/users/"), "/tokens/")
		if !f.basic(r, userPath) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var kept []string
		for _, n := range f.tokens[userPath] {
			if n != name {
				kept = append(kept, n)
			}
		}
		f.tokens[userPath] = kept
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/tokens"):
		user := strings.TrimSuffix(strings.TrimPrefix(path, "/users/"), "/tokens")
		if !f.basic(r, user) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if scopes, _ := body["scopes"].([]any); len(scopes) != 1 || scopes[0] != "write:repository" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		f.next++
		f.tokens[user] = append(f.tokens[user], fmt.Sprintf("%v-%d", body["name"], f.next))
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"sha1":"issued-token","name":%q}`, f.tokens[user][len(f.tokens[user])-1])
	default:
		w.WriteHeader(http.StatusForbidden)
	}
}

func forge(t *testing.T) (*forgejo.Admin, *fakeForgejo) {
	t.Helper()
	fake := &fakeForgejo{passwords: map[string]string{}, collaborators: map[string]string{}, tokens: map[string][]string{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return &forgejo.Admin{BaseURL: server.URL, Token: "admin-token"}, fake
}

// Scenario « Premier projet », forge side: the service account, collaborator in writing, and its token.
func TestTheAdminCreatesTheAccountMakesItACollaboratorAndIssuesItsToken(t *testing.T) {
	a, fake := forge(t)
	ctx := context.Background()
	if err := a.EnsureAccount(ctx, "nexus-park"); err != nil {
		t.Fatal(err)
	}
	if err := a.EnsureAccount(ctx, "nexus-park"); err != nil {
		t.Fatal(err)
	}
	if fake.created != 1 {
		t.Errorf("accounts created = %d, want 1: an existing account is kept", fake.created)
	}
	if err := a.AddCollaborator(ctx, "gplanchat/park", "nexus-park"); err != nil {
		t.Fatal(err)
	}
	if got := fake.collaborators["gplanchat/park"]; got != "nexus-park:write" {
		t.Errorf("collaborator = %q, want nexus-park:write", got)
	}
	token, err := a.IssueToken(ctx, "nexus-park")
	if err != nil || token != "issued-token" {
		t.Fatalf("IssueToken = %q, %v", token, err)
	}
}

// A refusal of the forge is a typed error that names no value.
func TestARefusalOfTheForgeIsAForgeStatusError(t *testing.T) {
	a, _ := forge(t)
	a.Token = "wrong"
	err := a.EnsureAccount(context.Background(), "nexus-park")
	var status *application.ForgeStatusError
	if !errors.As(err, &status) || status.Status != http.StatusForbidden || status.Call != application.ForgeCallAccount {
		t.Fatalf("err = %v, want *ForgeStatusError 403 on the account call", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Error("the error names the token")
	}
}

// Scenario « Rotation pendant un run », côté forge : un nouveau jeton fait tomber les anciens du compte.
func TestANewTokenDropsTheFormerOnesOfTheAccount(t *testing.T) {
	a, fake := forge(t)
	ctx := context.Background()
	if err := a.EnsureAccount(ctx, "nexus-park"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := a.IssueToken(ctx, "nexus-park"); err != nil {
			t.Fatal(err)
		}
	}
	if got := fake.tokens["nexus-park"]; len(got) != 1 {
		t.Errorf("tokens of the account = %v, want only the last one", got)
	}
}

// Repository reads GET /repos/{owner}/{repo} with the admin token and returns the full name the forge writes; 404 is a
// repository the forge does not hold, any other status a refusal of the repository call.
func TestRepositoryReadsTheFullNameOfARepositoryOfTheForge(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		if r.Header.Get("Authorization") != "token admin-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/repos/gplanchat/park":
			w.Write([]byte(`{"full_name":"GPlanchat/Park"}`))
		case "/api/v1/repos/gplanchat/broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	admin := &forgejo.Admin{BaseURL: server.URL, Token: "admin-token"}

	full, found, err := admin.Repository(context.Background(), "gplanchat/park")
	if err != nil || !found || full != "GPlanchat/Park" {
		t.Errorf("park: got %q, %v, %v", full, found, err)
	}
	if _, found, err := admin.Repository(context.Background(), "gplanchat/nowhere"); err != nil || found {
		t.Errorf("nowhere: got found %v, %v", found, err)
	}
	_, _, err = admin.Repository(context.Background(), "gplanchat/broken")
	var refused *application.ForgeStatusError
	if !errors.As(err, &refused) || refused.Call != application.ForgeCallRepository || refused.Status != 500 {
		t.Errorf("broken: err = %v", err)
	}
	if _, _, err := admin.Repository(context.Background(), "gplanchat/park?x"); err == nil {
		t.Error("a malformed repository was sent to the forge")
	}
	for _, p := range paths {
		if strings.Contains(p, "?") || strings.Count(p, "/") != 5 {
			t.Errorf("path %q is not /api/v1/repos/{owner}/{repo}", p)
		}
	}
}
