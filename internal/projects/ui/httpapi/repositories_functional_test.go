package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

type repositoryLister []application.ForgeRepository

func (l repositoryLister) Repositories(context.Context) ([]application.ForgeRepository, error) {
	return l, nil
}

type projectSource []application.ProjectRepository

func (s projectSource) Projects(context.Context) ([]application.ProjectRepository, error) {
	return s, nil
}

// repositoriesServer serves the contract with a catalog of the given repositories, susan holding heysusan/susan-dev. A nil
// catalog stands for a dashboard without forge.
func repositoriesServer(t *testing.T, catalog *application.RepositoryCatalog) *httptest.Server {
	t.Helper()
	r := newRig(t)
	server := httpapi.NewServer(r.svc, tokens{}, r.relay, slog.New(slog.DiscardHandler))
	if catalog != nil {
		server.Repositories = catalog
	}
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	return srv
}

func newRepositoryCatalog(t *testing.T, repos ...string) *application.RepositoryCatalog {
	t.Helper()
	dir := &application.ProjectDirectory{Source: projectSource{{Project: "susan", Repository: "heysusan/susan-dev"}}, Log: slog.New(slog.DiscardHandler)}
	if err := dir.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	var list repositoryLister
	for _, full := range repos {
		owner, name, _ := strings.Cut(full, "/")
		list = append(list, application.ForgeRepository{Owner: owner, Name: name, FullName: full, Private: owner == "zed", DefaultBranch: "main"})
	}
	c := &application.RepositoryCatalog{Lister: list, Directory: dir, Now: func() time.Time { return now }, StaleAfter: time.Hour}
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return c
}

type repositoryListJSON struct {
	Repositories []struct {
		FullName      string  `json:"fullName"`
		Owner         string  `json:"owner"`
		Name          string  `json:"name"`
		Private       bool    `json:"private"`
		DefaultBranch string  `json:"defaultBranch"`
		Project       *string `json:"project"`
	} `json:"repositories"`
	Total       int     `json:"total"`
	Page        int     `json:"page"`
	Limit       int     `json:"limit"`
	State       string  `json:"state"`
	RefreshedAt *string `json:"refreshedAt"`
}

func getRepositories(t *testing.T, srv *httptest.Server, query string) (int, repositoryListJSON, []byte) {
	t.Helper()
	resp, err := http.Get(srv.URL + "/repositories" + query)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out repositoryListJSON
	_ = json.Unmarshal(body, &out)
	return resp.StatusCode, out, body
}

func TestListRepositories(t *testing.T) {
	t.Run("lists every repository with its registered project or null", func(t *testing.T) {
		srv := repositoriesServer(t, newRepositoryCatalog(t, "zed/secret", "heysusan/susan-dev", "acme/api"))
		status, got, body := getRepositories(t, srv, "")
		if status != 200 || got.State != "fresh" || got.Total != 3 || got.RefreshedAt == nil {
			t.Fatalf("%d %s", status, body)
		}
		var full []string
		for _, r := range got.Repositories {
			full = append(full, r.FullName)
		}
		if !slices.Equal(full, []string{"acme/api", "heysusan/susan-dev", "zed/secret"}) {
			t.Errorf("order: %v", full)
		}
		if p := got.Repositories[1].Project; p == nil || *p != "susan" {
			t.Errorf("project of heysusan/susan-dev: %v", p)
		}
		if got.Repositories[0].Project != nil || !strings.Contains(string(body), `"project":null`) {
			t.Errorf("a repository without cluster project carries project null: %s", body)
		}
		if r := got.Repositories[2]; !r.Private || r.Owner != "zed" || r.Name != "secret" || r.DefaultBranch != "main" {
			t.Errorf("fields: %+v", r)
		}
	})

	t.Run("filters by q and owner and pages", func(t *testing.T) {
		srv := repositoriesServer(t, newRepositoryCatalog(t, "acme/api", "acme/web", "beta/api-tools"))
		if _, got, body := getRepositories(t, srv, "?q=API"); got.Total != 2 {
			t.Errorf("q: %s", body)
		}
		if _, got, body := getRepositories(t, srv, "?owner=acme&limit=1&page=2"); got.Total != 2 || len(got.Repositories) != 1 || got.Repositories[0].FullName != "acme/web" || got.Page != 2 || got.Limit != 1 {
			t.Errorf("owner and page: %s", body)
		}
	})

	t.Run("a limit that is not a number is an invalid request", func(t *testing.T) {
		srv := repositoriesServer(t, newRepositoryCatalog(t, "acme/api"))
		if status, _, body := getRepositories(t, srv, "?limit=many"); status != 400 {
			t.Errorf("%d %s, want 400", status, body)
		}
	})

	t.Run("without forge the list is empty and unavailable", func(t *testing.T) {
		srv := repositoriesServer(t, nil)
		status, got, body := getRepositories(t, srv, "")
		if status != 200 || got.State != "unavailable" || got.Total != 0 || got.RefreshedAt != nil || !strings.Contains(string(body), `"repositories":[]`) {
			t.Errorf("%d %s", status, body)
		}
	})
}
