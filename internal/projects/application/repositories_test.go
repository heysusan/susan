package application_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

// listerStub is a RepositoryLister whose answer a test sets.
type listerStub struct {
	repos []application.ForgeRepository
	err   error
	calls int
}

func (l *listerStub) Repositories(context.Context) ([]application.ForgeRepository, error) {
	l.calls++
	return l.repos, l.err
}

func fr(full string) application.ForgeRepository {
	owner, name, _ := strings.Cut(full, "/")
	return application.ForgeRepository{Owner: owner, Name: name, FullName: full, DefaultBranch: "main"}
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newCatalog(l *listerStub, d *application.ProjectDirectory, c *clock) *application.RepositoryCatalog {
	return &application.RepositoryCatalog{Lister: l, Directory: d, Now: c.Now, StaleAfter: 5 * time.Minute, Log: slog.New(slog.DiscardHandler)}
}

func names(l application.RepositoryList) []string {
	var out []string
	for _, r := range l.Repositories {
		out = append(out, r.FullName)
	}
	return out
}

func TestRepositoryCatalog(t *testing.T) {
	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	t.Run("never read, the list is empty and unavailable", func(t *testing.T) {
		got := newCatalog(&listerStub{}, nil, &clock{start}).List(application.RepositoryFilter{})
		if got.State != application.RepositoriesUnavailable || got.Total != 0 || !got.RefreshedAt.IsZero() {
			t.Errorf("%+v", got)
		}
	})

	t.Run("without a lister, the list stays unavailable and a refresh does nothing", func(t *testing.T) {
		c := &application.RepositoryCatalog{Now: time.Now}
		if err := c.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		if got := c.List(application.RepositoryFilter{}); got.State != application.RepositoriesUnavailable {
			t.Errorf("%+v", got)
		}
	})

	t.Run("a read lists every repository sorted by full name, with the registered project", func(t *testing.T) {
		source := &memorySource{projects: []application.ProjectRepository{{Project: "susan", Repository: "heysusan/susan-dev"}}}
		dir := newDirectory(source, nil)
		_ = dir.Refresh(ctx)
		c := newCatalog(&listerStub{repos: []application.ForgeRepository{fr("zed/b"), fr("heysusan/susan-dev"), fr("acme/a")}}, dir, &clock{start})
		if err := c.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		got := c.List(application.RepositoryFilter{})
		if want := []string{"acme/a", "heysusan/susan-dev", "zed/b"}; !slices.Equal(names(got), want) {
			t.Fatalf("%v, want %v", names(got), want)
		}
		if got.Repositories[1].Project != "susan" || got.Repositories[0].Project != "" {
			t.Errorf("projects: %+v", got.Repositories)
		}
		if got.State != application.RepositoriesFresh || !got.RefreshedAt.Equal(start) || got.Total != 3 {
			t.Errorf("%+v", got)
		}
	})

	t.Run("q filters on the full name without case, owner on the owner, and pages are stable", func(t *testing.T) {
		repos := []application.ForgeRepository{fr("acme/api"), fr("acme/web"), fr("beta/API-tools"), fr("beta/docs"), fr("acme/apidoc")}
		c := newCatalog(&listerStub{repos: repos}, nil, &clock{start})
		_ = c.Refresh(ctx)
		if got := c.List(application.RepositoryFilter{Query: "Api"}); !slices.Equal(names(got), []string{"acme/api", "acme/apidoc", "beta/API-tools"}) {
			t.Errorf("q: %v", names(got))
		}
		if got := c.List(application.RepositoryFilter{Owner: "Acme"}); !slices.Equal(names(got), []string{"acme/api", "acme/apidoc", "acme/web"}) {
			t.Errorf("owner: %v", names(got))
		}
		got := c.List(application.RepositoryFilter{Limit: 2, Page: 2})
		if !slices.Equal(names(got), []string{"acme/web", "beta/API-tools"}) || got.Total != 5 || got.Page != 2 || got.Limit != 2 {
			t.Errorf("page 2: %v %+v", names(got), got)
		}
		if got := c.List(application.RepositoryFilter{Limit: 2, Page: 9}); len(got.Repositories) != 0 || got.Total != 5 {
			t.Errorf("page past the end: %+v", got)
		}
		if got := c.List(application.RepositoryFilter{}); got.Limit != application.DefaultRepositoryLimit || got.Page != 1 {
			t.Errorf("defaults: %+v", got)
		}
		if got := c.List(application.RepositoryFilter{Limit: 10_000}); got.Limit != application.MaxRepositoryLimit {
			t.Errorf("limit cap: %+v", got)
		}
	})

	t.Run("a failed read keeps the last list and marks it stale with its cause", func(t *testing.T) {
		l := &listerStub{repos: []application.ForgeRepository{fr("acme/api")}}
		clk := &clock{start}
		c := newCatalog(l, nil, clk)
		_ = c.Refresh(ctx)
		cause := errors.New("connection refused")
		l.repos, l.err = nil, cause
		clk.now = start.Add(time.Minute)
		err := c.Refresh(ctx)
		var unavailable *application.RepositoriesUnavailableError
		if !errors.As(err, &unavailable) || !errors.Is(err, cause) {
			t.Fatalf("error %v, want a RepositoriesUnavailableError with its cause", err)
		}
		got := c.List(application.RepositoryFilter{})
		if !slices.Equal(names(got), []string{"acme/api"}) || got.State != application.RepositoriesStale || !got.RefreshedAt.Equal(start) {
			t.Errorf("%+v", got)
		}
	})

	t.Run("a list older than StaleAfter is stale", func(t *testing.T) {
		clk := &clock{start}
		c := newCatalog(&listerStub{repos: []application.ForgeRepository{fr("acme/api")}}, nil, clk)
		_ = c.Refresh(ctx)
		clk.now = start.Add(6 * time.Minute)
		if got := c.List(application.RepositoryFilter{}); got.State != application.RepositoriesStale {
			t.Errorf("%+v", got)
		}
	})

	t.Run("a first read that fails stays unavailable", func(t *testing.T) {
		c := newCatalog(&listerStub{err: errors.New("down")}, nil, &clock{start})
		_ = c.Refresh(ctx)
		if got := c.List(application.RepositoryFilter{}); got.State != application.RepositoriesUnavailable {
			t.Errorf("%+v", got)
		}
	})
}

func TestForgeSyncRefreshAllRefreshesTheRepositoryCatalog(t *testing.T) {
	l := &listerStub{repos: []application.ForgeRepository{fr("acme/api")}}
	c := newCatalog(l, nil, &clock{time.Now()})
	s := &application.ForgeSync{Catalog: c, Now: time.Now}
	if err := s.RefreshAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l.calls != 1 || c.List(application.RepositoryFilter{}).Total != 1 {
		t.Errorf("calls %d, list %+v", l.calls, c.List(application.RepositoryFilter{}))
	}
	l.err = errors.New("down")
	var unavailable *application.RepositoriesUnavailableError
	if err := s.RefreshAll(context.Background()); !errors.As(err, &unavailable) {
		t.Errorf("error %v, want the failure of the catalog joined", err)
	}
}

func TestProjectDirectoryResolvesARepositoryToItsProject(t *testing.T) {
	source := &memorySource{projects: []application.ProjectRepository{
		{Project: "susan", Repository: "heysusan/susan-dev"},
		{Project: "b-copy", Repository: "acme/shared"},
		{Project: "a-main", Repository: "Acme/Shared"},
		{Project: "ext", Repository: "github.com:acme/tool"},
		{Project: "local"},
	}}
	d := newDirectory(source, nil)
	if _, ok := d.ProjectOf("heysusan/susan-dev"); ok {
		t.Error("a project is found before the directory is loaded")
	}
	_ = d.Refresh(context.Background())

	for _, c := range []struct{ repository, want string }{
		{"heysusan/susan-dev", "susan"},
		{"HeySusan/Susan-Dev", "susan"},
		{"acme/shared", "a-main"}, // two projects hold it: the smallest name, every time
	} {
		if got, ok := d.ProjectOf(c.repository); !ok || got != c.want {
			t.Errorf("ProjectOf(%q) = %q, %v; want %q", c.repository, got, ok, c.want)
		}
	}
	for _, r := range []string{"acme/other", "github.com:acme/tool", ""} {
		if got, ok := d.ProjectOf(r); ok {
			t.Errorf("ProjectOf(%q) = %q, want none", r, got)
		}
	}

	for _, c := range []struct {
		ref        string
		want       application.ProjectRef
		resolvable bool
	}{
		{"susan", application.ProjectRef{Project: "susan", Repository: "heysusan/susan-dev"}, true},
		{"heysusan/susan-dev", application.ProjectRef{Project: "susan", Repository: "heysusan/susan-dev"}, true},
		// A repository of the forge that no cluster project holds yet: it has a repository and no project.
		{"acme/new-repo", application.ProjectRef{Repository: "acme/new-repo"}, true},
		{"local", application.ProjectRef{}, false},
		{"unknown", application.ProjectRef{}, false},
		{"a/b/c", application.ProjectRef{}, false},
	} {
		got, ok := d.Resolve(c.ref)
		if got != c.want || ok != c.resolvable {
			t.Errorf("Resolve(%q) = %+v, %v; want %+v, %v", c.ref, got, ok, c.want, c.resolvable)
		}
	}
}
