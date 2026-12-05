package application

import (
	"context"
	"slices"
)

// Estimate is the number of past runs read and their median cost, nil without run.
type Estimate struct {
	Runs   int
	Median *PastCost
}

const estimateWindow = 20

// Estimate returns the median cost of the last runs of a workflow on a project.
// The totals and the tokens are sorted apart, so the median of each is taken on its own.
func (s *Service) Estimate(ctx context.Context, project, workflow string) (Estimate, error) {
	if s.Costs == nil {
		return Estimate{}, nil
	}
	costs, err := s.Costs.Recent(ctx, project, workflow, estimateWindow)
	if err != nil {
		return Estimate{}, &CostSourceError{Err: err}
	}
	if len(costs) == 0 {
		return Estimate{}, nil
	}
	totals := make([]int64, len(costs))
	tokens := make([]int64, len(costs))
	for i, c := range costs {
		totals[i], tokens[i] = c.TotalMicros, c.Tokens
	}
	return Estimate{Runs: len(costs), Median: &PastCost{TotalMicros: median(totals), Tokens: median(tokens)}}, nil
}

// median sorts the values in place; an even count gives the mean of the two middle values.
func median(values []int64) int64 {
	slices.Sort(values)
	n := len(values)
	if n%2 == 1 {
		return values[n/2]
	}
	return (values[n/2-1] + values[n/2]) / 2
}
