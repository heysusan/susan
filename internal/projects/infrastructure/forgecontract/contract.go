// Package forgecontract holds the suite that every adapter of the Forge port must pass, and the check that the status of an
// item does not depend on which forge answers. An adapter's own test calls Run with a fixture.
package forgecontract

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// Fixture is one adapter and the means to feed it.
type Fixture struct {
	Forge application.Forge
	// Seed makes the forge report this pull request, checks included.
	Seed func(pr application.PullRequest)
	// Delivery is an authentic delivery that announces the pull request (without its checks).
	Delivery func(pr application.PullRequest) application.Webhook
	// Tamper changes a delivery after it was signed.
	Tamper func(w application.Webhook) application.Webhook
	// Items and Requests are empty repositories for RunStatuses; an adapter's test passes the in-memory ones (an infrastructure
	// package does not import another).
	Items    application.ItemRepository
	Requests application.RequestRepository
}

const repo = "o/r"

func pr(number int, branch string, open, merged bool, ci application.CIState) application.PullRequest {
	return application.PullRequest{Repository: repo, Number: number, Branch: branch, Open: open, Merged: merged, CI: ci}
}

// Run plays the suite against the adapter that fresh builds.
func Run(t *testing.T, fresh func(t *testing.T) Fixture) {
	ctx := context.Background()

	t.Run("the port offers reads and a decoder, and no write", func(t *testing.T) {
		got := map[string]bool{}
		typ := reflect.TypeOf((*application.Forge)(nil)).Elem()
		for i := 0; i < typ.NumMethod(); i++ {
			got[typ.Method(i).Name] = true
		}
		want := map[string]bool{"PullRequest": true, "OpenPullRequests": true, "Decode": true}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("méthodes du port : %v", got)
		}
	})

	t.Run("a pull request is read with its state, its branch and its checks", func(t *testing.T) {
		f := fresh(t)
		for _, want := range []application.PullRequest{
			pr(1, "feature/a", true, false, application.CIPassed),
			pr(2, "feature/b", true, false, application.CIFailed),
			pr(3, "feature/c", true, false, application.CIPending),
			pr(4, "feature/d", false, true, application.CIPassed),
			pr(5, "feature/e", false, false, application.CIPassed),
		} {
			f.Seed(want)

			got, err := f.Forge.PullRequest(ctx, repo, want.Number)

			if err != nil || got != want {
				t.Errorf("PR %d : %+v au lieu de %+v (%v)", want.Number, got, want, err)
			}
		}
	})

	t.Run("only the open pull requests are listed", func(t *testing.T) {
		f := fresh(t)
		f.Seed(pr(1, "a", true, false, application.CIPassed))
		f.Seed(pr(2, "b", false, true, application.CIPassed))
		f.Seed(pr(3, "c", true, false, application.CIPending))

		open, err := f.Forge.OpenPullRequests(ctx, repo)

		var numbers []int
		for _, p := range open {
			numbers = append(numbers, p.Number)
		}
		sort.Ints(numbers)
		if err != nil || !reflect.DeepEqual(numbers, []int{1, 3}) {
			t.Fatalf("PR ouvertes : %v (%v)", numbers, err)
		}
	})

	t.Run("an authentic delivery reports the pull request and a tampered one is refused", func(t *testing.T) {
		f := fresh(t)
		merged := pr(7, "feature/a", false, true, application.CIPassed)
		w := f.Delivery(merged)

		notice, ok, err := f.Forge.Decode(w)

		if err != nil || !ok || notice.PullRequest == nil || notice.PullRequest.Number != 7 || !notice.PullRequest.Merged || notice.PullRequest.Open {
			t.Fatalf("avis %+v, ok %v, erreur %v", notice, ok, err)
		}
		_, ok, err = f.Forge.Decode(f.Tamper(w))
		var invalid *application.InvalidWebhookError
		if ok || !errors.As(err, &invalid) {
			t.Fatalf("livraison modifiée : ok %v, erreur %v", ok, err)
		}
	})
}

// RunStatuses checks that the status of an item follows the pull request of its branch the same way whichever forge answers:
// the computation of the statuses depends on the Forge port alone.
func RunStatuses(t *testing.T, fresh func(t *testing.T) Fixture) {
	type step struct {
		name string
		do   func(f Fixture, s *application.ForgeSync)
		want domain.Status
	}
	read := func(f Fixture, s *application.ForgeSync) { _ = s.Refresh(context.Background(), repo) }
	steps := []step{
		{"no pull request yet", func(f Fixture, s *application.ForgeSync) {}, domain.Ready},
		{"a pull request is open", func(f Fixture, s *application.ForgeSync) {
			f.Seed(pr(1, "add-auth", true, false, application.CIPassed))
			read(f, s)
		}, domain.InReview},
		{"its merge arrives by webhook", func(f Fixture, s *application.ForgeSync) {
			_ = s.HandleWebhook(context.Background(), f.Delivery(pr(1, "add-auth", false, true, application.CIPassed)))
		}, domain.Done},
	}

	f := fresh(t)
	now := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	sync := &application.ForgeSync{Forge: f.Forge, Directory: &application.ProjectDirectory{Source: oneProject{repo}, Log: slog.New(slog.DiscardHandler)}, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler)}
	svc := &application.Service{
		Items: f.Items, Requests: f.Requests, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler),
		Facts: application.CombineFacts{confirmed{}, application.ForgeFacts{Sync: sync}},
	}
	item, err := domain.NewItem(domain.ItemSpec{ID: "a", Type: domain.Task, Title: "a", Priority: domain.P2, Change: "add-auth", Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Items.Save(context.Background(), item)
	for _, s := range steps {
		s.do(f, sync)

		got, err := svc.Status(context.Background(), "a")

		if err != nil || got.Status != s.want {
			t.Fatalf("%s : statut %s au lieu de %s (%v)", s.name, got.Status, s.want, err)
		}
	}
}

// confirmed says the item was confirmed by a person: the starting point of the scenario.
type confirmed struct{}

func (confirmed) Facts(context.Context, *domain.Item) (domain.Evidence, error) {
	return domain.Evidence{Confirmed: true}, nil
}

// oneProject is a ProjectSource in memory that lists one project holding the given repository.
type oneProject struct{ repository string }

func (p oneProject) Projects(context.Context) ([]application.ProjectRepository, error) {
	return []application.ProjectRepository{{Project: "p", Repository: p.repository}}, nil
}
