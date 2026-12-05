package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

type fakeRunCosts struct {
	costs    []application.PastCost
	err      error
	calls    int
	project  string
	workflow string
	limit    int
}

func (f *fakeRunCosts) Recent(_ context.Context, project, workflow string, limit int) ([]application.PastCost, error) {
	f.calls++
	f.project, f.workflow, f.limit = project, workflow, limit
	return f.costs, f.err
}

func TestEstimateMedian(t *testing.T) {
	ctx := context.Background()
	medians := []struct {
		name  string
		costs []application.PastCost
		want  application.PastCost
	}{
		{"three past runs give the middle total", []application.PastCost{{TotalMicros: 300_000}, {TotalMicros: 500_000}, {TotalMicros: 1_100_000}}, application.PastCost{TotalMicros: 500_000}},
		{"an even number of runs gives the mean of the two middle totals", []application.PastCost{{TotalMicros: 200_000}, {TotalMicros: 400_000}}, application.PastCost{TotalMicros: 300_000}},
		{"the tokens are taken apart from the totals", []application.PastCost{{TotalMicros: 300_000, Tokens: 100}, {TotalMicros: 1_100_000, Tokens: 300}, {TotalMicros: 500_000, Tokens: 200}}, application.PastCost{TotalMicros: 500_000, Tokens: 200}},
	}
	for _, c := range medians {
		t.Run(c.name, func(t *testing.T) {
			costs := &fakeRunCosts{costs: c.costs}
			s := &application.Service{Costs: costs}
			got, err := s.Estimate(ctx, "susan", "openspec-tdd/flow-apply")
			if err != nil {
				t.Fatalf("Estimate: %v", err)
			}
			if got.Runs != len(c.costs) {
				t.Errorf("Runs = %d, want %d", got.Runs, len(c.costs))
			}
			if got.Median == nil || *got.Median != c.want {
				t.Errorf("Median = %v, want %+v", got.Median, c.want)
			}
		})
	}

	t.Run("no history gives no run and no median", func(t *testing.T) {
		s := &application.Service{Costs: &fakeRunCosts{}}
		got, err := s.Estimate(ctx, "susan", "openspec-tdd/flow-apply")
		if err != nil || got.Runs != 0 || got.Median != nil {
			t.Errorf("Estimate = %+v, %v; want 0 runs, nil median, no error", got, err)
		}
	})

	t.Run("no cost source gives no run and no median", func(t *testing.T) {
		s := &application.Service{}
		got, err := s.Estimate(ctx, "susan", "openspec-tdd/flow-apply")
		if err != nil || got.Runs != 0 || got.Median != nil {
			t.Errorf("Estimate = %+v, %v; want 0 runs, nil median, no error", got, err)
		}
	})

	t.Run("the cost source is asked for the last 20 runs of the workflow", func(t *testing.T) {
		costs := &fakeRunCosts{costs: []application.PastCost{{TotalMicros: 500_000, Tokens: 200}}}
		s := &application.Service{Costs: costs}
		if _, err := s.Estimate(ctx, "susan", "openspec-tdd/flow-apply"); err != nil {
			t.Fatalf("Estimate: %v", err)
		}
		if costs.calls != 1 || costs.project != "susan" || costs.workflow != "openspec-tdd/flow-apply" || costs.limit != 20 {
			t.Errorf("Recent called %d times with (%q, %q, %d), want once with (susan, openspec-tdd/flow-apply, 20)", costs.calls, costs.project, costs.workflow, costs.limit)
		}
	})

	t.Run("a failing cost source gives a CostSourceError with its cause", func(t *testing.T) {
		cause := errors.New("runs repository unreachable")
		s := &application.Service{Costs: &fakeRunCosts{err: cause}}
		_, err := s.Estimate(ctx, "susan", "openspec-tdd/flow-apply")
		failure, ok := errors.AsType[*application.CostSourceError](err)
		if !ok {
			t.Fatalf("Estimate error = %v, want *CostSourceError", err)
		}
		if failure.Unwrap() != cause {
			t.Errorf("Unwrap = %v, want the cause of the fake", failure.Unwrap())
		}
	})
}
