package application

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// ClientShow selects the clients of the list.
type ClientShow string

const (
	ShowActive    ClientShow = "active"    // at least one open card
	ShowFavorites ClientShow = "favorites" // a favorite of this dashboard
	ShowFailed    ClientShow = "failed"    // a run of its items failed or was lost over the last 24 hours
	ShowAll       ClientShow = "all"
)

// Bounds of a page of the clients.
const (
	DefaultClientLimit = 10
	MaxClientLimit     = 100
	failedWindow       = 24 * time.Hour
)

// ClientQuery selects a page of the clients. Q matches a part of the name without case; Page starts at 1. Zero values take
// the defaults: ShowActive, page 1, DefaultClientLimit.
type ClientQuery struct {
	Q           string
	Show        ClientShow
	Page, Limit int
}

// ClientMilestone is the next milestone of a client and the repository that holds it.
type ClientMilestone struct {
	Repository string
	Milestone  ForgeMilestone
	Late       bool
}

// ClientSummary is what waits on a client. AwaitingYou counts the open cards whose last run failed or was lost, or whose column
// is awaiting-answer (a question), in-review (a pull request to review) or ready (a run to launch). FailedRuns24h counts the
// runs of its items, open or closed, listed failed or lost and finished over the last 24 hours. LastActivity is zero when nothing is
// known.
type ClientSummary struct {
	Name          string
	Kind          OwnerKind
	Favorite      bool
	Repositories  int
	OpenCards     int
	AwaitingYou   int
	FailedRuns24h int
	NextMilestone *ClientMilestone
	LastActivity  time.Time
}

// ClientPage is a page of the clients, sorted by name without case.
type ClientPage struct {
	Clients     []ClientSummary
	Total       int
	Page, Limit int
}

// Clients summarizes every client: the owners of the repositories of the forge and the owners named by the items.
func (s *Service) Clients(ctx context.Context, q ClientQuery) (ClientPage, error) {
	limit, page := q.Limit, max(q.Page, 1)
	if limit <= 0 {
		limit = DefaultClientLimit
	}
	limit = min(limit, MaxClientLimit)
	show := cmp.Or(q.Show, ShowActive)
	summaries, err := s.summaries(ctx)
	if err != nil {
		return ClientPage{}, err
	}
	query := strings.ToLower(q.Q)
	matching := slices.DeleteFunc(summaries, func(c ClientSummary) bool {
		if !strings.Contains(strings.ToLower(c.Name), query) {
			return true
		}
		switch show {
		case ShowActive:
			return c.OpenCards == 0
		case ShowFavorites:
			return !c.Favorite
		case ShowFailed:
			return c.FailedRuns24h == 0
		}
		return false
	})
	out := ClientPage{Clients: []ClientSummary{}, Total: len(matching), Page: page, Limit: limit}
	from := min((page-1)*limit, len(matching))
	out.Clients = append(out.Clients, matching[from:min(from+limit, len(matching))]...)
	return out, nil
}

// summaries builds the summary of every client, sorted by name without case.
func (s *Service) summaries(ctx context.Context) ([]ClientSummary, error) {
	byKey := map[string]*ClientSummary{}
	get := func(name string) *ClientSummary {
		key := strings.ToLower(name)
		c, ok := byKey[key]
		if !ok {
			c = &ClientSummary{Name: name}
			byKey[key] = c
		}
		return c
	}
	if s.Catalog != nil {
		for _, o := range s.Catalog.Owners() {
			c := get(o.Name)
			c.Kind, c.Repositories, c.LastActivity = o.Kind, o.Repositories, o.UpdatedAt
		}
	}
	if err := s.addItems(ctx, get); err != nil {
		return nil, err
	}
	if s.Favorites != nil {
		favorites, err := s.Favorites.All(ctx)
		if err != nil {
			return nil, &StorageError{Op: "list the favorite clients", Err: err}
		}
		for _, f := range favorites {
			get(f).Favorite = true
		}
	}
	out := make([]ClientSummary, 0, len(byKey))
	for _, c := range byKey {
		c.NextMilestone = s.nextMilestone(c.Name)
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b ClientSummary) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

// addItems counts the cards, the cards that wait for you, the failed runs and the last activity of each client of an item.
func (s *Service) addItems(ctx context.Context, get func(string) *ClientSummary) error {
	views, err := s.matching(ctx, ItemFilter{IncludeClosed: true})
	if err != nil {
		return err
	}
	since := s.Now().Add(-failedWindow)
	for _, v := range views {
		if v.Client == "" {
			continue
		}
		c := get(v.Client)
		for _, run := range v.Runs {
			fact, found, err := s.runFact(ctx, run)
			if err != nil {
				return err
			}
			if !found {
				continue
			}
			if (LastRun{Kind: LastRunListed, Status: fact.Status}).Failed() && fact.FinishedAt.After(since) {
				c.FailedRuns24h++
			}
			if fact.StartedAt.After(c.LastActivity) {
				c.LastActivity = fact.StartedAt
			}
		}
		if v.Item.Closed() || v.Item.Type() != domain.Task {
			continue
		}
		c.OpenCards++
		last, err := s.lastRunOf(ctx, v)
		if err != nil {
			return err
		}
		if awaitsYou(ColumnOf(v.Status, nil, len(v.Runs), last), last) {
			c.AwaitingYou++
		}
	}
	return nil
}

// awaitsYou says whether a card waits for a person: its last run failed, it holds a question or a pull request to review, or
// it is ready to launch. The column of a backlog card does not matter here, so it is computed without progress.
func awaitsYou(column Column, last LastRun) bool {
	return last.Failed() || column == ColumnAwaitingAnswer || column == ColumnInReview || column == ColumnReady
}

func (s *Service) runFact(ctx context.Context, run domain.RunID) (RunFact, bool, error) {
	if s.RunFacts == nil {
		return RunFact{}, false, nil
	}
	fact, found, err := s.RunFacts.Run(ctx, run)
	if err != nil {
		return RunFact{}, false, &StorageError{Op: "read a run of a client", Err: err}
	}
	return fact, found, nil
}

// nextMilestone gives the open milestone with the earliest due date among the repositories of an owner; nil when none has one.
func (s *Service) nextMilestone(owner string) *ClientMilestone {
	if s.Catalog == nil {
		return nil
	}
	var next *ClientMilestone
	for repository, milestones := range s.Catalog.OwnerMilestones(owner) {
		for _, m := range milestones {
			if m.Closed || m.DueOn.IsZero() {
				continue
			}
			if next == nil || m.DueOn.Before(next.Milestone.DueOn) || (m.DueOn.Equal(next.Milestone.DueOn) && repository < next.Repository) {
				next = &ClientMilestone{Repository: repository, Milestone: m, Late: m.Late(s.Now())}
			}
		}
	}
	return next
}

// AddFavorite marks a client as a favorite of this dashboard.
func (s *Service) AddFavorite(ctx context.Context, owner string) error {
	if s.Favorites == nil {
		return &NotConfiguredError{Port: "Favorites"}
	}
	if err := s.Favorites.Add(ctx, owner, s.Now()); err != nil {
		return &StorageError{Op: "add a favorite client", Err: err}
	}
	return nil
}

// RemoveFavorite removes a client from the favorites of this dashboard.
func (s *Service) RemoveFavorite(ctx context.Context, owner string) error {
	if s.Favorites == nil {
		return &NotConfiguredError{Port: "Favorites"}
	}
	if err := s.Favorites.Remove(ctx, owner); err != nil {
		return &StorageError{Op: "remove a favorite client", Err: err}
	}
	return nil
}
