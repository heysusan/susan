package main

import (
	"context"
	"slices"
	"testing"
	"time"

	costsdomain "github.com/gplanchat/susan/internal/costs/domain"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// memRuns is a RunRepository in memory; ofProject counts the calls of OfProject.
type memRuns struct {
	runs      []*domain.Run
	ofProject int
}

func (m *memRuns) Find(_ context.Context, id domain.RunID) (*domain.Run, bool, error) {
	for _, r := range m.runs {
		if r.ID() == id {
			return r, true, nil
		}
	}
	return nil, false, nil
}

func (m *memRuns) Save(_ context.Context, run *domain.Run) error {
	m.runs = append(m.runs, run)
	return nil
}

func (m *memRuns) Open(_ context.Context) ([]*domain.Run, error) {
	var out []*domain.Run
	for _, r := range m.runs {
		if !r.State().IsTerminal() {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memRuns) All(_ context.Context) ([]*domain.Run, error) { return m.runs, nil }

func (m *memRuns) OfProject(_ context.Context, project domain.ProjectID) ([]*domain.Run, error) {
	m.ofProject++
	var out []*domain.Run
	for _, r := range m.runs {
		if r.Project() == project {
			out = append(out, r)
		}
	}
	return out, nil
}

// memUsage is a UsageRepository in memory; asked records the list of runs of each call of Between.
type memUsage struct {
	rows  []domain.Consumption
	asked [][]domain.RunID
}

func (m *memUsage) Append(_ context.Context, c domain.Consumption) error {
	m.rows = append(m.rows, c)
	return nil
}

func (m *memUsage) All(_ context.Context) ([]domain.Consumption, error) { return m.rows, nil }

func (m *memUsage) Between(_ context.Context, project domain.ProjectID, runs []domain.RunID, from, to time.Time) ([]domain.Consumption, error) {
	m.asked = append(m.asked, slices.Clone(runs))
	var out []domain.Consumption
	for _, c := range m.rows {
		if c.Project == project && slices.Contains(runs, c.Run) && !c.At.Before(from) && c.At.Before(to) {
			out = append(out, c)
		}
	}
	return out, nil
}

const (
	projectA = domain.ProjectID("acme")
	projectB = domain.ProjectID("beta")
	sonnet   = "claude-sonnet"
)

var (
	november = domain.MonthOf(utc(2026, time.November, 1, 0, 0))
	december = domain.MonthOf(utc(2026, time.December, 1, 0, 0))
	oneCore  = &domain.Reservation{CPUMilli: 1000}
	rates    = &costsdomain.Rates{CoreHour: 40_000}
)

func utc(y int, mo time.Month, d, h, mi int) time.Time {
	return time.Date(y, mo, d, h, mi, 0, 0, time.UTC)
}

// prices is the table of the tests: 3 € input, 15 € output, 0,30 € cache per million tokens.
func prices(t *testing.T) costsdomain.PriceTable {
	t.Helper()
	table, err := costsdomain.NewPriceTable([]costsdomain.Price{{
		Model: sonnet, Label: "Claude Sonnet", Since: utc(2026, time.January, 1, 0, 0),
		Input: 3_000_000, Output: 15_000_000, Cache: 300_000,
	}})
	if err != nil {
		t.Fatalf("price table: %v", err)
	}
	return table
}

func restored(t *testing.T, s domain.Snapshot) *domain.Run {
	t.Helper()
	s.Workflow = "implement"
	if s.Project == "" {
		s.Project = projectA
	}
	r, err := domain.Restore(s)
	if err != nil {
		t.Fatalf("restore %s: %v", s.ID, err)
	}
	return r
}

func runningRun(t *testing.T, id domain.RunID, started time.Time, reserved *domain.Reservation) *domain.Run {
	return restored(t, domain.Snapshot{ID: id, State: domain.Running, StartedAt: started, LastBeat: started, Reserved: reserved})
}

func finishedRun(t *testing.T, id domain.RunID, state domain.State, started, finished time.Time, reserved *domain.Reservation) *domain.Run {
	return restored(t, domain.Snapshot{ID: id, State: state, StartedAt: started, FinishedAt: finished, Reserved: reserved})
}

// call is one consumption of a run of projectA with a known breakdown.
func call(run domain.RunID, model string, at time.Time, input, output, cache uint64) domain.Consumption {
	return domain.Consumption{
		Run: run, Project: projectA, Model: model, Provider: "anthropic", At: at,
		Total: input + output + cache, Input: input, Output: output, Cache: cache, BreakdownKnown: true,
	}
}

func monthSpend(t *testing.T, s *spending, project domain.ProjectID, month domain.Month, now time.Time) domain.Spend {
	t.Helper()
	spend, err := s.MonthSpend(context.Background(), project, month, now)
	if err != nil {
		t.Fatalf("MonthSpend: %v", err)
	}
	return spend
}

func TestSpendingCountsACancelledRun(t *testing.T) {
	runs := &memRuns{runs: []*domain.Run{
		finishedRun(t, "r1", domain.Cancelled, utc(2026, time.November, 10, 9, 0), utc(2026, time.November, 10, 10, 0), nil),
	}}
	usage := &memUsage{rows: []domain.Consumption{call("r1", sonnet, utc(2026, time.November, 10, 9, 30), 40_000, 0, 0)}}

	got := monthSpend(t, newSpending(usage, runs, prices(t), rates), projectA, november, utc(2026, time.November, 20, 0, 0))

	if got.Tokens != 40_000 || got.Model != 120_000 {
		t.Errorf("spend = %+v, want 40 000 tokens and 120 000 micros of model cost", got)
	}
}

func TestSpendingMixedConsumption(t *testing.T) {
	runs := &memRuns{runs: []*domain.Run{runningRun(t, "r1", utc(2026, time.November, 10, 9, 0), nil)}}
	usage := &memUsage{rows: []domain.Consumption{call("r1", sonnet, utc(2026, time.November, 10, 9, 30), 60_000, 5_000, 35_000)}}

	got := monthSpend(t, newSpending(usage, runs, prices(t), rates), projectA, november, utc(2026, time.November, 10, 10, 0))

	if got.Tokens != 100_000 {
		t.Errorf("Tokens = %d, want 100 000", got.Tokens)
	}
	if got.Model != 265_500 {
		t.Errorf("Model = %d, want 265 500", got.Model)
	}
}

func TestSpendingCountsUnpricedTokens(t *testing.T) {
	runs := &memRuns{runs: []*domain.Run{runningRun(t, "r1", utc(2026, time.November, 10, 9, 0), nil)}}
	usage := &memUsage{rows: []domain.Consumption{call("r1", "mystery-model", utc(2026, time.November, 10, 9, 30), 40_000, 0, 0)}}

	got := monthSpend(t, newSpending(usage, runs, prices(t), rates), projectA, november, utc(2026, time.November, 10, 10, 0))

	if got.Unpriced != 40_000 {
		t.Errorf("Unpriced = %d, want 40 000", got.Unpriced)
	}
	if got.Model != 0 {
		t.Errorf("Model = %d, want no amount", got.Model)
	}
}

func TestSpendingTokensAcrossTheMonthBoundary(t *testing.T) {
	runs := &memRuns{runs: []*domain.Run{runningRun(t, "r1", utc(2026, time.November, 30, 10, 0), nil)}}
	usage := &memUsage{rows: []domain.Consumption{
		call("r1", sonnet, utc(2026, time.November, 30, 12, 0), 10_000, 0, 0),
		call("r1", sonnet, utc(2026, time.December, 1, 9, 0), 5_000, 0, 0),
	}}

	got := monthSpend(t, newSpending(usage, runs, prices(t), rates), projectA, december, utc(2026, time.December, 1, 10, 0))

	if got.Tokens != 5_000 {
		t.Errorf("Tokens of December = %d, want 5 000", got.Tokens)
	}
}

func TestSpendingClusterCostAcrossTheMonthBoundary(t *testing.T) {
	runs := &memRuns{runs: []*domain.Run{
		finishedRun(t, "r1", domain.Completed, utc(2026, time.November, 30, 23, 0), utc(2026, time.December, 1, 2, 0), oneCore),
	}}
	now := utc(2026, time.December, 1, 3, 0)

	nov := monthSpend(t, newSpending(&memUsage{}, runs, prices(t), rates), projectA, november, now)
	dec := monthSpend(t, newSpending(&memUsage{}, runs, prices(t), rates), projectA, december, now)

	if nov.Cluster != 40_000 {
		t.Errorf("Cluster of November = %d, want 40 000", nov.Cluster)
	}
	if dec.Cluster != 80_000 {
		t.Errorf("Cluster of December = %d, want 80 000", dec.Cluster)
	}
}

func TestSpendingCountsTheClusterCostOfARunningRunUpToNow(t *testing.T) {
	now := utc(2026, time.November, 15, 12, 0)
	runs := &memRuns{runs: []*domain.Run{runningRun(t, "r1", now.Add(-30*time.Minute), oneCore)}}

	got := monthSpend(t, newSpending(&memUsage{}, runs, prices(t), rates), projectA, november, now)

	if got.Cluster != 20_000 {
		t.Errorf("Cluster = %d, want 20 000", got.Cluster)
	}
}

func TestSpendingIgnoresOtherProjects(t *testing.T) {
	started := utc(2026, time.November, 10, 9, 0)
	other := restored(t, domain.Snapshot{ID: "b1", Project: projectB, State: domain.Running, StartedAt: started, LastBeat: started})
	runs := &memRuns{runs: []*domain.Run{runningRun(t, "a1", started, nil), other}}
	theirs := call("b1", sonnet, started.Add(time.Minute), 50_000, 0, 0)
	theirs.Project = projectB
	usage := &memUsage{rows: []domain.Consumption{call("a1", sonnet, started.Add(time.Minute), 10_000, 0, 0), theirs}}

	got := monthSpend(t, newSpending(usage, runs, prices(t), rates), projectA, november, started.Add(time.Hour))

	if got.Tokens != 10_000 || got.Model != 30_000 {
		t.Errorf("spend of %s = %+v, want 10 000 tokens and 30 000 micros", projectA, got)
	}
}

func TestSpendingPricesARunOnce(t *testing.T) {
	at := utc(2026, time.November, 10, 9, 30)
	tests := []struct {
		name  string
		calls []domain.Consumption
		want  domain.Micros
	}{
		{
			name: "two calls with a breakdown give the price of their sum",
			calls: []domain.Consumption{
				call("r1", sonnet, at, 60_000, 5_000, 0),
				call("r1", sonnet, at.Add(time.Minute), 40_000, 5_000, 0),
			},
			want: 450_000,
		},
		{
			name: "two calls of one cache token round once on their sum",
			calls: []domain.Consumption{
				call("r1", sonnet, at, 0, 0, 1),
				call("r1", sonnet, at.Add(time.Minute), 0, 0, 1),
			},
			want: 1, // 2 × 0,3 micros rounds to 1; each call rounded alone gives 0
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs := &memRuns{runs: []*domain.Run{runningRun(t, "r1", utc(2026, time.November, 10, 9, 0), nil)}}
			usage := &memUsage{rows: tt.calls}

			got := monthSpend(t, newSpending(usage, runs, prices(t), rates), projectA, november, utc(2026, time.November, 10, 10, 0))

			if got.Model != tt.want {
				t.Errorf("Model = %d, want %d", got.Model, tt.want)
			}
		})
	}
}

func TestSpendingRunWithoutStartIsPricedAtItsFirstConsumption(t *testing.T) {
	table, err := costsdomain.NewPriceTable([]costsdomain.Price{
		{Model: sonnet, Label: "Claude Sonnet", Since: utc(2026, time.November, 1, 0, 0), Input: 3_000_000},
		{Model: sonnet, Label: "Claude Sonnet", Since: utc(2026, time.November, 10, 0, 0), Input: 6_000_000},
	})
	if err != nil {
		t.Fatalf("price table: %v", err)
	}
	runs := &memRuns{runs: []*domain.Run{
		restored(t, domain.Snapshot{ID: "r1", State: domain.Cancelled, FinishedAt: utc(2026, time.November, 20, 0, 0)}),
	}}
	// The later consumption comes first: the first consumption is the earliest At, not the first row.
	usage := &memUsage{rows: []domain.Consumption{
		call("r1", sonnet, utc(2026, time.November, 15, 0, 0), 10_000, 0, 0),
		call("r1", sonnet, utc(2026, time.November, 5, 0, 0), 10_000, 0, 0),
	}}

	got := monthSpend(t, newSpending(usage, runs, table, rates), projectA, november, utc(2026, time.November, 21, 0, 0))

	if got.Model != 60_000 {
		t.Errorf("Model = %d, want 60 000, the price in force on 5 November", got.Model)
	}
}

func sortedIDs(ids []domain.RunID) []domain.RunID {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

func TestSpendingReadsTheRunsOnceAndOnlyThoseOfTheMonth(t *testing.T) {
	runs := &memRuns{runs: []*domain.Run{
		finishedRun(t, "october", domain.Completed, utc(2026, time.October, 1, 9, 0), utc(2026, time.October, 20, 9, 0), nil),
		finishedRun(t, "done", domain.Completed, utc(2026, time.October, 31, 22, 0), utc(2026, time.November, 1, 2, 0), nil),
		runningRun(t, "open", utc(2026, time.November, 12, 9, 0), nil),
	}}
	usage := &memUsage{}

	monthSpend(t, newSpending(usage, runs, prices(t), rates), projectA, november, utc(2026, time.November, 12, 10, 0))

	if runs.ofProject != 1 {
		t.Errorf("OfProject read %d times, want 1", runs.ofProject)
	}
	if len(usage.asked) != 1 {
		t.Fatalf("Between called %d times, want 1", len(usage.asked))
	}
	if got, want := sortedIDs(usage.asked[0]), []domain.RunID{"done", "open"}; !slices.Equal(got, want) {
		t.Errorf("runs read = %v, want %v", got, want)
	}
}

func TestSpendingReadsAFinishedRunOnce(t *testing.T) {
	runs := &memRuns{runs: []*domain.Run{
		finishedRun(t, "done", domain.Completed, utc(2026, time.November, 30, 22, 0), utc(2026, time.December, 1, 1, 0), nil),
		runningRun(t, "open", utc(2026, time.November, 30, 20, 0), nil),
	}}
	usage := &memUsage{rows: []domain.Consumption{
		call("done", sonnet, utc(2026, time.November, 30, 23, 0), 5_000, 0, 0),
		call("done", sonnet, utc(2026, time.December, 1, 0, 30), 3_000, 0, 0),
		call("open", sonnet, utc(2026, time.November, 30, 21, 0), 1_000, 0, 0),
		call("open", sonnet, utc(2026, time.December, 1, 2, 0), 2_000, 0, 0),
	}}
	s := newSpending(usage, runs, prices(t), rates)
	now := utc(2026, time.December, 1, 3, 0)

	first := monthSpend(t, s, projectA, november, now)
	second := monthSpend(t, s, projectA, november, now)
	dec := monthSpend(t, s, projectA, december, now)

	if first.Tokens != 6_000 {
		t.Errorf("Tokens of November = %d, want 6 000", first.Tokens)
	}
	if second != first {
		t.Errorf("second reading of November = %+v, want %+v", second, first)
	}
	if dec.Tokens != 5_000 {
		t.Errorf("Tokens of December = %d, want 5 000", dec.Tokens)
	}
	want := [][]domain.RunID{{"done", "open"}, {"open"}, {"done", "open"}}
	if len(usage.asked) != len(want) {
		t.Fatalf("Between called %d times, want %d", len(usage.asked), len(want))
	}
	for i := range want {
		if got := sortedIDs(usage.asked[i]); !slices.Equal(got, want[i]) {
			t.Errorf("call %d read the runs %v, want %v", i+1, got, want[i])
		}
	}
}
