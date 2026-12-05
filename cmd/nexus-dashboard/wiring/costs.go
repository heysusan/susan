package wiring

import (
	"context"
	"sort"
	"time"

	costsdomain "github.com/gplanchat/susan/internal/costs/domain"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	runsapp "github.com/gplanchat/susan/internal/runs/application"
	rundomain "github.com/gplanchat/susan/internal/runs/domain"
)

// CostRuns gives the costs context the runs the dashboard holds.
type CostRuns struct{ Repo runsapp.RunRepository }

// All maps every run to the facts the costs need.
func (c CostRuns) All(ctx context.Context) ([]costsdomain.RunFacts, error) {
	runs, err := c.Repo.All(ctx)
	if err != nil {
		return nil, err
	}
	facts := make([]costsdomain.RunFacts, 0, len(runs))
	for _, r := range runs {
		facts = append(facts, runFacts(r))
	}
	return facts, nil
}

// runFacts maps a run to the facts the costs need.
func runFacts(r *rundomain.Run) costsdomain.RunFacts {
	f := costsdomain.RunFacts{
		ID: string(r.ID()), Project: r.Project(), StartedAt: r.StartedAt(), FinishedAt: r.FinishedAt(),
		Active: !r.Status().IsTerminal(),
	}
	for _, m := range r.UsageByModel() {
		u := m.Usage
		f.Usage = append(f.Usage, costsdomain.ModelUsage{
			Model: m.Model, Total: int64(u.Total), Input: int64(u.Input), Output: int64(u.Output), Cache: int64(u.Cache),
			BreakdownKnown: u.BreakdownKnown,
		})
	}
	if res := r.Reserved(); res != nil {
		f.Reserved = &costsdomain.Reservation{CPUMilli: res.CPUMilli, MemoryBytes: res.MemoryBytes}
	}
	return f
}

// EstimateCosts prices the last completed runs of a workflow on a project, for the estimate of the projects context.
type EstimateCosts struct {
	Repo   runsapp.RunRepository
	Prices costsdomain.PriceTable
	Rates  *costsdomain.Rates
	Now    func() time.Time
}

// Recent returns the costs of the last completed runs with tokens, newest first.
func (e EstimateCosts) Recent(ctx context.Context, project, workflow string, limit int) ([]projapp.PastCost, error) {
	runs, err := e.Repo.All(ctx)
	if err != nil {
		return nil, err
	}
	var done []*rundomain.Run
	for _, r := range runs {
		if r.Project() == project && r.Workflow() == workflow && r.Status() == rundomain.RunCompleted && len(r.UsageByModel()) > 0 {
			done = append(done, r)
		}
	}
	sort.SliceStable(done, func(i, j int) bool { return done[i].FinishedAt().After(done[j].FinishedAt()) })
	if limit >= 0 && len(done) > limit { // a negative limit would panic on the slice
		done = done[:limit]
	}
	now := e.Now()
	out := make([]projapp.PastCost, len(done))
	for i, r := range done {
		c := costsdomain.RunCost(runFacts(r), e.Prices, e.Rates, now)
		out[i] = projapp.PastCost{TotalMicros: int64(c.Total), Tokens: c.Tokens}
	}
	return out, nil
}

// CostItems gives the costs context the items of the backlog, their change and their runs.
type CostItems struct {
	Items interface {
		All(context.Context) ([]*projdomain.Item, error)
	}
	Links projapp.RunLinks
}

// All lists every item with its change and the runs linked to it.
func (c CostItems) All(ctx context.Context) ([]costsdomain.ItemRuns, error) {
	items, err := c.Items.All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]costsdomain.ItemRuns, 0, len(items))
	for _, it := range items {
		links, err := c.Links.LinksOf(ctx, it.ID())
		if err != nil {
			return nil, err
		}
		runs := make([]string, len(links))
		for i, l := range links {
			runs[i] = string(l.Run)
		}
		out = append(out, costsdomain.ItemRuns{ID: string(it.ID()), Change: it.Change(), Runs: runs})
	}
	return out, nil
}
