package main

import (
	"context"
	"sync"
	"time"

	costsdomain "github.com/gplanchat/susan/internal/costs/domain"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// spending reads the spend of a project in a month from the runs, their consumption and the costs package. It keeps,
// per project, the total of the finished runs of the month it has already priced.
type spending struct {
	usage    application.UsageRepository
	runs     application.RunRepository
	prices   costsdomain.PriceTable
	rates    *costsdomain.Rates
	mu       sync.Mutex
	finished map[domain.ProjectID]*monthTotal
}

// monthTotal is the spend of the finished runs of one month that the adapter has already priced.
type monthTotal struct {
	month  domain.Month
	priced map[domain.RunID]struct{}
	spend  domain.Spend
}

var _ application.Spending = (*spending)(nil)

func newSpending(usage application.UsageRepository, runs application.RunRepository, prices costsdomain.PriceTable, rates *costsdomain.Rates) *spending {
	return &spending{usage: usage, runs: runs, prices: prices, rates: rates, finished: map[domain.ProjectID]*monthTotal{}}
}

// MonthSpend reads the runs of the project once, then the consumption of its open runs of the month and of its finished
// runs not priced yet, and adds the total of the finished runs already priced.
func (s *spending) MonthSpend(ctx context.Context, project domain.ProjectID, month domain.Month, now time.Time) (domain.Spend, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.runs.OfProject(ctx, project)
	if err != nil {
		return domain.Spend{}, err
	}
	from, to := month.Start(), month.Next().Start()
	done := s.finished[project]
	switch {
	case done == nil || done.month.Start().Before(from):
		done = &monthTotal{month: month, priced: map[domain.RunID]struct{}{}}
		s.finished[project] = done
	case done.month.Start().After(from):
		// ponytail: an older month is read without keeping its total; the cache holds the newest month only.
		done = &monthTotal{month: month, priced: map[domain.RunID]struct{}{}}
	}
	var read []*domain.Run
	var ids []domain.RunID
	for _, r := range all {
		if !activeIn(r, from, to) {
			continue
		}
		if _, ok := done.priced[r.ID()]; ok && r.State().IsTerminal() {
			continue
		}
		read = append(read, r)
		ids = append(ids, r.ID())
	}
	var rows []domain.Consumption
	if len(ids) > 0 {
		if rows, err = s.usage.Between(ctx, project, ids, from, to); err != nil {
			return domain.Spend{}, err
		}
	}
	byRun := map[domain.RunID][]domain.Consumption{}
	for _, c := range rows {
		byRun[c.Run] = append(byRun[c.Run], c)
	}
	total := done.spend
	for _, r := range read {
		sp := s.runSpend(r, byRun[r.ID()], from, to, now)
		total = add(total, sp)
		if r.State().IsTerminal() {
			done.priced[r.ID()] = struct{}{}
			done.spend = add(done.spend, sp)
		}
	}
	return total, nil
}

// activeIn tells whether the run runs at some point between from (included) and to (excluded).
func activeIn(r *domain.Run, from, to time.Time) bool {
	return (r.FinishedAt().IsZero() || !r.FinishedAt().Before(from)) && (r.StartedAt().IsZero() || r.StartedAt().Before(to))
}

// runSpend prices the consumption of one run in the month at its start, or at its first consumption without a start,
// and its reserved resources over its running time inside the month.
func (s *spending) runSpend(r *domain.Run, rows []domain.Consumption, from, to, now time.Time) domain.Spend {
	at := r.StartedAt()
	if at.IsZero() {
		for _, c := range rows {
			if at.IsZero() || c.At.Before(at) {
				at = c.At
			}
		}
	}
	m := costsdomain.PriceModels(toCostUsage(domain.UsageByModel(rows)[r.ID()]), s.prices, at)
	sp := domain.Spend{Tokens: uint64(m.Tokens), Model: domain.Micros(m.Amount), Unpriced: uint64(m.Unpriced)}
	if r.StartedAt().IsZero() {
		return sp
	}
	start, end := r.StartedAt(), r.FinishedAt()
	if !r.State().IsTerminal() {
		end = now
	}
	if start.Before(from) {
		start = from
	}
	if end.After(to) {
		end = to
	}
	if end.After(start) {
		sp.Cluster = domain.Micros(costsdomain.PriceCluster(toCostReservation(r.Reserved()), s.rates, int64(end.Sub(start)/time.Second)).Amount)
	}
	return sp
}

func add(a, b domain.Spend) domain.Spend {
	return domain.Spend{Tokens: a.Tokens + b.Tokens, Model: a.Model + b.Model, Cluster: a.Cluster + b.Cluster, Unpriced: a.Unpriced + b.Unpriced}
}

// toCostUsage converts the token use of a run into the type of the costs package.
func toCostUsage(usage []domain.ModelUsage) []costsdomain.ModelUsage {
	out := make([]costsdomain.ModelUsage, 0, len(usage))
	for _, u := range usage {
		out = append(out, costsdomain.ModelUsage{
			Model: u.Model, Total: int64(u.Total), Input: int64(u.Input), Output: int64(u.Output), Cache: int64(u.Cache),
			BreakdownKnown: u.BreakdownKnown,
		})
	}
	return out
}

// toCostReservation converts the reservation of a run into the type of the costs package; nil stays nil.
func toCostReservation(r *domain.Reservation) *costsdomain.Reservation {
	if r == nil {
		return nil
	}
	return &costsdomain.Reservation{CPUMilli: r.CPUMilli, MemoryBytes: r.MemoryBytes}
}
