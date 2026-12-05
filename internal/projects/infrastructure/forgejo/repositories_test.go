package forgejo_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// searchFake serves GET /api/v1/repos/search in the shape of Forgejo: {"ok":true,"data":[...]}, paged by limit and page.
func searchFake(t *testing.T, repos []map[string]any, status int) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/search" {
			http.NotFound(w, r)
			return
		}
		seen = append(seen, r.URL.RawQuery+" "+r.Header.Get("Authorization"))
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		from, to := (page-1)*limit, page*limit
		if from > len(repos) {
			from = len(repos)
		}
		if to > len(repos) {
			to = len(repos)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": repos[from:to]})
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func repoJSON(owner, name string) map[string]any {
	return map[string]any{
		"name": name, "full_name": owner + "/" + name, "owner": map[string]any{"login": owner},
		"private": false, "archived": false, "mirror": false, "empty": false, "default_branch": "main",
	}
}

func TestRepositoriesListsEveryPageUntilAnEmptyOne(t *testing.T) {
	var repos []map[string]any
	for i := range 120 {
		repos = append(repos, repoJSON("acme", "repo-"+strconv.Itoa(i)))
	}
	repos[3]["private"], repos[4]["archived"], repos[5]["mirror"], repos[6]["empty"], repos[7]["default_branch"] = true, true, true, true, "trunk"
	srv, seen := searchFake(t, repos, 0)
	forge := &forgejo.Forge{BaseURL: srv.URL, Token: "read-token"}

	got, err := forge.Repositories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 120 {
		t.Fatalf("%d repositories, want 120", len(got))
	}
	want := application.ForgeRepository{Owner: "acme", Name: "repo-3", FullName: "acme/repo-3", Private: true, DefaultBranch: "main"}
	if got[3] != want {
		t.Errorf("repository 3: %+v, want %+v", got[3], want)
	}
	if !got[4].Archived || !got[5].Mirror || !got[6].Empty || got[7].DefaultBranch != "trunk" {
		t.Errorf("flags not mapped: %+v %+v %+v %+v", got[4], got[5], got[6], got[7])
	}
	// 50 + 50 + 20, then an empty page ends the listing.
	if len(*seen) != 4 {
		t.Fatalf("%d requests, want 4: %v", len(*seen), *seen)
	}
	if (*seen)[0] != "limit=50&page=1 token read-token" {
		t.Errorf("first request: %q", (*seen)[0])
	}
}

func TestRepositoriesTakesTheOwnerFromTheFullNameWhenTheOwnerIsMissing(t *testing.T) {
	r := repoJSON("acme", "api")
	delete(r, "owner")
	srv, _ := searchFake(t, []map[string]any{r}, 0)
	got, err := (&forgejo.Forge{BaseURL: srv.URL}).Repositories(context.Background())
	if err != nil || len(got) != 1 || got[0].Owner != "acme" || got[0].Name != "api" {
		t.Fatalf("%+v (%v)", got, err)
	}
}

func TestRepositoriesReportsAForgeThatAnswersAnError(t *testing.T) {
	srv, _ := searchFake(t, nil, http.StatusUnauthorized)
	_, err := (&forgejo.Forge{BaseURL: srv.URL}).Repositories(context.Background())
	var status *forgejo.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusUnauthorized {
		t.Fatalf("error %v, want a StatusError 401", err)
	}
}

func TestDefaultBranchReadsTheRepository(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/acme/shop" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"full_name":"acme/shop","default_branch":"trunk"}`))
	}))
	defer srv.Close()
	forge := &forgejo.Forge{BaseURL: srv.URL}
	branch, found, err := forge.DefaultBranch(context.Background(), "acme/shop")
	if err != nil || !found || branch != "trunk" {
		t.Fatalf("got %q %v %v", branch, found, err)
	}
	if _, found, err := forge.DefaultBranch(context.Background(), "acme/other"); err != nil || found {
		t.Fatalf("an unknown repository: %v %v", found, err)
	}
}
