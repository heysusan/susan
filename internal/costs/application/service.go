// Package application serves the costs of a run, an item and a month.
package application

import (
	"context"
	"slices"
	"time"

	"github.com/gplanchat/susan/internal/costs/domain"
)

// Runs lists the runs the dashboard holds.
type Runs interface {
	All(ctx context.Context) ([]domain.RunFacts, error)
}

// Items lists the items of the backlog with their change and their runs.
type Items interface {
	All(ctx context.Context) ([]domain.ItemRuns, error)
}

// Service prices runs, items and months. Now is the clock of the reads.
type Service struct {
	Runs   Runs
	Items  Items
	Prices domain.PriceTable
	Rates  *domain.Rates
	Now    func() time.Time
}

// Run gives the cost of a run.
func (s *Service) Run(ctx context.Context, id string) (domain.Cost, error) {
	runs, err := s.runs(ctx)
	if err != nil {
		return domain.Cost{}, err
	}
	for _, r := range runs {
		if r.ID == id {
			return domain.RunCost(r, s.Prices, s.Rates, s.Now()), nil
		}
	}
	return domain.Cost{}, &RunNotFoundError{Run: id}
}

// Item gives the cost of an item, the sum of its runs.
func (s *Service) Item(ctx context.Context, id string) (domain.Cost, error) {
	items, err := s.items(ctx)
	if err != nil {
		return domain.Cost{}, err
	}
	i := slices.IndexFunc(items, func(it domain.ItemRuns) bool { return it.ID == id })
	if i < 0 {
		return domain.Cost{}, &ItemNotFoundError{Item: id}
	}
	runs, err := s.runs(ctx)
	if err != nil {
		return domain.Cost{}, err
	}
	now := s.Now()
	costs := make(map[string]domain.Cost, len(runs))
	for _, r := range runs {
		costs[r.ID] = domain.RunCost(r, s.Prices, s.Rates, now)
	}
	return domain.ItemCost(items[i], costs), nil
}

// Month gives the costs of the runs started in a calendar month in UTC.
func (s *Service) Month(ctx context.Context, month time.Time) (domain.MonthCosts, error) {
	runs, err := s.runs(ctx)
	if err != nil {
		return domain.MonthCosts{}, err
	}
	items, err := s.items(ctx)
	if err != nil {
		return domain.MonthCosts{}, err
	}
	return domain.Month(month, runs, items, s.Prices, s.Rates, s.Now()), nil
}

func (s *Service) runs(ctx context.Context) ([]domain.RunFacts, error) {
	runs, err := s.Runs.All(ctx)
	if err != nil {
		return nil, &StorageError{Op: "runs", Err: err}
	}
	return runs, nil
}

func (s *Service) items(ctx context.Context) ([]domain.ItemRuns, error) {
	items, err := s.Items.All(ctx)
	if err != nil {
		return nil, &StorageError{Op: "items", Err: err}
	}
	return items, nil
}
