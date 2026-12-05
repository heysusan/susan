package application_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// milestoneStub is a MilestoneLister and an OrganizationLister whose answers a test sets, per repository.
type milestoneStub struct {
	mu         sync.Mutex
	milestones map[string][]application.ForgeMilestone
	failing    map[string]bool
	orgs       []string
	orgErr     error
	calls      []string
}

func (m *milestoneStub) Milestones(_ context.Context, repository string) ([]application.ForgeMilestone, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, repository)
	if m.failing[repository] {
		return nil, errors.New("forge down")
	}
	return m.milestones[repository], nil
}

func (m *milestoneStub) Organizations(context.Context) ([]string, error) { return m.orgs, m.orgErr }

var due = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

func milestoneCatalog(t *testing.T, m *milestoneStub, c *clock) *application.RepositoryCatalog {
	t.Helper()
	l := &listerStub{repos: []application.ForgeRepository{fr("acme/site"), fr("acme/api"), fr("gregory/notes")}}
	catalog := newCatalog(l, nil, c)
	catalog.Milestones, catalog.Organizations = m, m
	if err := catalog.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestTheCatalogKeepsTheMilestonesOfEveryRepository(t *testing.T) {
	c := &clock{time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	m := &milestoneStub{milestones: map[string][]application.ForgeMilestone{
		"acme/site": {
			{ID: 2, Title: "Sans date"},
			{ID: 1, Title: "Lancement", DueOn: due},
			{ID: 3, Title: "Passé", DueOn: c.now.Add(-time.Hour)},
			{ID: 4, Title: "Clos", DueOn: c.now.Add(-time.Hour), Closed: true},
		},
	}}
	catalog := milestoneCatalog(t, m, c)

	list, found := catalog.MilestonesOf("ACME/site")
	if !found || list.State != application.RepositoriesFresh {
		t.Fatalf("found %v, state %s", found, list.State)
	}
	var titles []string
	for _, ms := range list.Milestones {
		titles = append(titles, ms.Title)
	}
	if want := []string{"Clos", "Passé", "Lancement", "Sans date"}; !slices.Equal(titles, want) {
		t.Errorf("order %v, want %v", titles, want)
	}
	if ms, ok := catalog.Milestone("acme/site", 3); !ok || !ms.Late(c.now) {
		t.Errorf("milestone 3 should be late: %+v %v", ms, ok)
	}
	if ms, _ := catalog.Milestone("acme/site", 4); ms.Late(c.now) {
		t.Error("a closed milestone is never late")
	}
	if _, ok := catalog.Milestone("acme/api", 1); ok {
		t.Error("milestone 1 belongs to acme/site, not acme/api")
	}
	if _, found := catalog.MilestonesOf("acme/unknown"); found {
		t.Error("a repository the forge does not list was found")
	}
}

func TestAFailedReadOfMilestonesKeepsTheLastOnesOfThatRepository(t *testing.T) {
	c := &clock{time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	m := &milestoneStub{milestones: map[string][]application.ForgeMilestone{"acme/site": {{ID: 1, Title: "Lancement"}}}}
	catalog := milestoneCatalog(t, m, c)

	m.failing = map[string]bool{"acme/site": true}
	m.milestones = map[string][]application.ForgeMilestone{}
	if err := catalog.Refresh(context.Background()); err != nil {
		t.Fatalf("a failed read of milestones fails the refresh: %v", err)
	}
	if _, ok := catalog.Milestone("acme/site", 1); !ok {
		t.Error("the last milestones read were dropped")
	}
}

func TestTheCatalogTellsTheKindOfAnOwner(t *testing.T) {
	c := &clock{time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	catalog := milestoneCatalog(t, &milestoneStub{orgs: []string{"Acme"}}, c)
	owners := map[string]application.OwnerKind{}
	for _, o := range catalog.Owners() {
		owners[o.Name] = o.Kind
	}
	if owners["acme"] != application.Organization || owners["gregory"] != application.User {
		t.Errorf("kinds %v", owners)
	}

	unknown := milestoneCatalog(t, &milestoneStub{orgErr: errors.New("403")}, c)
	for _, o := range unknown.Owners() {
		if o.Kind != application.KindUnknown {
			t.Errorf("%s: kind %q without the list of the organisations", o.Name, o.Kind)
		}
	}
}

// milestoneRig is an item rig whose catalog lists acme/site with two milestones.
func milestoneRig(t *testing.T) *itemRig {
	t.Helper()
	r := newItemRig(t)
	m := &milestoneStub{milestones: map[string][]application.ForgeMilestone{
		"acme/site": {{ID: 1, Title: "Lancement", DueOn: due}, {ID: 2, Title: "Clos", Closed: true}},
	}}
	r.svc.Catalog = milestoneCatalog(t, m, &clock{now})
	return r
}

func TestAnItemIsCreatedWithAMilestoneOfItsRepository(t *testing.T) {
	r := milestoneRig(t)
	n := task("t")
	n.Project, n.Milestone = "acme/site", 1
	v, err := r.svc.CreateItem(context.Background(), n, you)
	if err != nil {
		t.Fatal(err)
	}
	if v.Milestone == nil || v.Milestone.ID != 1 || v.Milestone.Title != "Lancement" || v.Milestone.State != application.MilestoneOpen || !v.Milestone.DueOn.Equal(due) {
		t.Fatalf("milestone %+v", v.Milestone)
	}
}

func TestAMilestoneOfAnotherRepositoryOrOfNoneIsRefused(t *testing.T) {
	r := milestoneRig(t)
	for _, c := range []struct{ project string }{{"acme/api"}, {""}, {"acme/site-unknown"}} {
		n := task("t")
		n.Project, n.Milestone = c.project, 1
		if c.project == "acme/site-unknown" {
			n.Project, n.Milestone = "acme/site", 9
		}
		_, err := r.svc.CreateItem(context.Background(), n, you)
		var unknown *application.MilestoneUnknownError
		if !errors.As(err, &unknown) {
			t.Errorf("project %q: error %v, want MilestoneUnknownError", c.project, err)
		}
	}
}

func TestAnItemChangesItsPriorityAndItsMilestone(t *testing.T) {
	r := milestoneRig(t)
	ctx := context.Background()
	v, err := r.svc.CreateItem(ctx, task("t"), you)
	if err != nil {
		t.Fatal(err)
	}
	project, p0, m1, none := "acme/site", domain.P0, domain.MilestoneID(1), domain.NoMilestone

	v, err = r.svc.UpdateItem(ctx, v.Item.ID(), application.ItemChanges{Project: &project, Priority: &p0, Milestone: &m1})
	if err != nil {
		t.Fatal(err)
	}
	if v.Item.Priority() != domain.P0 || v.Item.Project() != "acme/site" || v.Milestone == nil || v.Milestone.ID != 1 {
		t.Fatalf("item %+v, milestone %+v", v.Item, v.Milestone)
	}

	v, err = r.svc.UpdateItem(ctx, v.Item.ID(), application.ItemChanges{Milestone: &none})
	if err != nil || v.Milestone != nil {
		t.Fatalf("detach: milestone %+v, error %v", v.Milestone, err)
	}

	bad := domain.Priority("P7")
	_, err = r.svc.UpdateItem(ctx, v.Item.ID(), application.ItemChanges{Priority: &bad})
	var unknown *domain.UnknownPriorityError
	if !errors.As(err, &unknown) {
		t.Fatalf("error %v, want UnknownPriorityError", err)
	}
	if got, _, _ := r.svc.GetItem(ctx, v.Item.ID()); got.Item.Priority() != domain.P0 {
		t.Errorf("priority %s after a refused change, want P0", got.Item.Priority())
	}
}

func TestAMilestoneTheForgeNoLongerListsReadsAsUnknown(t *testing.T) {
	r := milestoneRig(t)
	ctx := context.Background()
	i := mustItem(t, "x", "acme/site", domain.P1, 77)
	_ = r.store.Items().Save(ctx, i)
	v, _, err := r.svc.GetItem(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	if v.Milestone == nil || v.Milestone.ID != 77 || v.Milestone.State != application.MilestoneUnknown {
		t.Fatalf("milestone %+v", v.Milestone)
	}
}
