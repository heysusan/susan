package application_test

import (
	"context"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

func TestTheClientsSummarizeWhatWaitsOnEachOwner(t *testing.T) {
	r := newBoardRig(t)
	ctx := context.Background()
	r.svc.Favorites = r.store.Favorites()
	r.add(t, "s1", "acme/site", "Prête", domain.P1, 0, true)      // ready: a run to launch
	r.add(t, "s2", "acme/site", "Idée", domain.P1, 0, false)      // an idea: waits on nobody
	r.add(t, "s3", "acme/api", "Échouée", domain.P1, 0, false)    // last run failed
	r.add(t, "s4", "acme/api", "Lancée", domain.P1, 0, true)      // ready but its run is active
	r.run(t, "s3", "run-old", "failed", now.Add(-30*time.Hour))   // failed before the last 24 hours
	r.run(t, "s3", "run-new", "failed", now.Add(-2*time.Hour))    //
	r.run(t, "s4", "run-4", "running", time.Time{})               //
	r.add(t, "n1", "gregory/notes", "Notes", domain.P1, 0, false) //
	r.run(t, "n1", "run-n", "lost", now.Add(-time.Hour))          // a lost run counts as a failed one
	if err := r.svc.AddFavorite(ctx, "gregory"); err != nil {
		t.Fatal(err)
	}

	page, err := r.svc.Clients(ctx, application.ClientQuery{Show: application.ShowAll})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || page.Limit != 10 || page.Page != 1 {
		t.Fatalf("page %+v", page)
	}
	acme, gregory := page.Clients[0], page.Clients[1]
	if acme.Name != "acme" || acme.Repositories != 2 || acme.OpenCards != 4 || acme.AwaitingYou != 2 || acme.FailedRuns24h != 1 || acme.Favorite {
		t.Errorf("acme %+v", acme)
	}
	if acme.NextMilestone == nil || acme.NextMilestone.Milestone.Title != "Tôt" || acme.NextMilestone.Repository != "acme/site" {
		t.Errorf("next milestone of acme %+v", acme.NextMilestone)
	}
	if !acme.LastActivity.Equal(now.Add(-3 * time.Hour)) {
		t.Errorf("last activity of acme %v, want the start of run-new", acme.LastActivity)
	}
	if gregory.Name != "gregory" || !gregory.Favorite || gregory.OpenCards != 1 || gregory.NextMilestone != nil || gregory.FailedRuns24h != 1 || gregory.AwaitingYou != 1 {
		t.Errorf("gregory %+v", gregory)
	}

	for _, c := range []struct {
		show application.ClientShow
		q    string
		want []string
	}{
		{application.ShowActive, "", []string{"acme", "gregory"}},
		{application.ShowFavorites, "", []string{"gregory"}},
		{application.ShowFailed, "", []string{"acme", "gregory"}},
		{application.ShowAll, "GRE", []string{"gregory"}},
	} {
		got, err := r.svc.Clients(ctx, application.ClientQuery{Show: c.show, Q: c.q})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range got.Clients {
			names = append(names, s.Name)
		}
		if len(names) != len(c.want) || (len(names) > 0 && names[0] != c.want[0]) {
			t.Errorf("show %s q %q: %v, want %v", c.show, c.q, names, c.want)
		}
	}

	if err := r.svc.RemoveFavorite(ctx, "gregory"); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.svc.Clients(ctx, application.ClientQuery{Show: application.ShowFavorites}); got.Total != 0 {
		t.Errorf("favorites after removal: %+v", got.Clients)
	}
}

func TestTheClientsArePagedTenAtATime(t *testing.T) {
	r := newBoardRig(t)
	for _, owner := range []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "b1", "b2"} {
		r.add(t, owner, owner+"/repo", owner, domain.P1, 0, false)
	}
	page, err := r.svc.Clients(context.Background(), application.ClientQuery{Show: application.ShowActive, Page: 2})
	if err != nil {
		t.Fatal(err)
	}
	// 11 owners of items, plus acme and gregory of the catalog, which have no open card.
	if page.Total != 11 || len(page.Clients) != 1 || page.Clients[0].Name != "b2" {
		t.Errorf("page 2: total %d, %+v", page.Total, page.Clients)
	}
}
