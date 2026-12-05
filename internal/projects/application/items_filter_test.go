package application_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// filterRig holds open tasks of three clients: a legacy project "park" registered on gplanchat/park-app, repositories named
// directly, an external repository and a project the directory does not know.
func filterRig(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	ctx := context.Background()
	source := &memorySource{projects: []application.ProjectRepository{
		{Project: "park", Repository: "gplanchat/park-app"},
		{Project: "mirror", Repository: "github.com:someone/tool"},
	}}
	e.svc.Directory = &application.ProjectDirectory{Source: source, Log: slog.New(slog.DiscardHandler)}
	if err := e.svc.Directory.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	_ = e.store.Items().Save(ctx, mustItem(t, "a", "", domain.P2, 0)) // the item of newEnv, without project, replaced
	for _, i := range []*domain.Item{
		mustItem(t, "b", "park", domain.P1, 0),
		mustItem(t, "c", "Acme/site", domain.P0, 5),
		mustItem(t, "d", "acme/api", domain.P3, 0),
		mustItem(t, "e", "mirror", domain.P1, 0),
		mustItem(t, "f", "unknown-project", domain.P2, 0),
		mustItem(t, "g", "gplanchat/park-app", domain.P2, 6),
	} {
		_ = e.store.Items().Save(ctx, i)
	}
	return e
}

func mustItem(t *testing.T, id, project string, p domain.Priority, m domain.MilestoneID) *domain.Item {
	t.Helper()
	i, err := domain.NewItem(domain.ItemSpec{
		ID: domain.ItemID(id), Type: domain.Task, Title: id, Priority: p, Project: project, Milestone: m,
		Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func ids(views []application.ItemView) []string {
	out := make([]string, len(views))
	for k, v := range views {
		out[k] = string(v.Item.ID())
	}
	return out
}

func TestAnItemShowsTheClientAndTheRepositoryOfItsProject(t *testing.T) {
	e := filterRig(t)
	views, err := e.svc.ListItems(context.Background(), application.ItemFilter{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, v := range views {
		got[string(v.Item.ID())] = [2]string{v.Client, v.Repository}
	}
	want := map[string][2]string{
		"a": {"", ""},                            // no project
		"b": {"gplanchat", "gplanchat/park-app"}, // registered project, through the directory
		"c": {"Acme", "Acme/site"},               // a repository of the forge, as written
		"d": {"acme", "acme/api"},                //
		"e": {"", ""},                            // an external repository has no client on the forge
		"f": {"", ""},                            // a project the directory does not know
		"g": {"gplanchat", "gplanchat/park-app"}, //
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: client and repository %q, want %q", id, got[id], w)
		}
	}
}

func TestTheItemsAreFilteredByClientsRepositoriesPrioritiesAndMilestone(t *testing.T) {
	e := filterRig(t)
	ctx := context.Background()
	cases := []struct {
		name   string
		filter application.ItemFilter
		want   []string
	}{
		{"several clients, without case", application.ItemFilter{Clients: []string{"ACME", "gplanchat"}}, []string{"c", "b", "g", "d"}},
		{"one repository", application.ItemFilter{Repositories: []string{"gplanchat/PARK-app"}}, []string{"b", "g"}},
		{"priorities", application.ItemFilter{Priorities: []domain.Priority{domain.P0, domain.P3}}, []string{"c", "d"}},
		{"a milestone", application.ItemFilter{Milestone: application.MilestoneIs(5)}, []string{"c"}},
		{"no milestone", application.ItemFilter{Milestone: application.WithoutMilestone(), Clients: []string{"acme"}}, []string{"d"}},
		{"client and priority combined", application.ItemFilter{Clients: []string{"gplanchat"}, Priorities: []domain.Priority{domain.P2}}, []string{"g"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			views, err := e.svc.ListItems(ctx, c.filter)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(views); !slices.Equal(got, c.want) {
				t.Errorf("items %v, want %v", got, c.want)
			}
		})
	}
}

func TestAPageOfItemsGivesTheCursorOfTheNextOne(t *testing.T) {
	e := filterRig(t)
	ctx := context.Background()
	var seen []string
	cursor := ""
	for range 10 {
		page, err := e.svc.ListItemsPage(ctx, application.ItemFilter{}, application.PageRequest{Limit: 3, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, ids(page.Items)...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if want := []string{"c", "b", "e", "a", "f", "g", "d"}; !slices.Equal(seen, want) {
		t.Fatalf("pages %v, want %v", seen, want)
	}
}

func TestAMalformedCursorIsRefused(t *testing.T) {
	e := filterRig(t)
	_, err := e.svc.ListItemsPage(context.Background(), application.ItemFilter{}, application.PageRequest{Limit: 3, Cursor: "!!"})
	var invalid *application.InvalidCursorError
	if !errors.As(err, &invalid) {
		t.Fatalf("error %v, want InvalidCursorError", err)
	}
}
