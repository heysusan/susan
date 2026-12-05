package application

import (
	"context"
	"sort"

	"github.com/gplanchat/susan/internal/runs/domain"
)

type RunQuery struct {
	Status   *domain.RunStatus
	Workflow string
	Project  string // exact match; a run whose source does not know its project never matches
	Limit    int    // 0 means no limit
	Offset   int
}

type RunPage struct {
	Runs  []*domain.Run
	Total int
}

type ListRuns struct{ repo RunRepository }

func NewListRuns(repo RunRepository) *ListRuns { return &ListRuns{repo: repo} }

func (l *ListRuns) Execute(ctx context.Context, q RunQuery) (RunPage, error) {
	all, err := l.repo.All(ctx)
	if err != nil {
		return RunPage{}, err
	}
	var kept []*domain.Run
	for _, r := range all {
		if q.Status != nil && r.Status() != *q.Status {
			continue
		}
		if q.Workflow != "" && r.Workflow() != q.Workflow {
			continue
		}
		if q.Project != "" && r.Project() != q.Project {
			continue
		}
		kept = append(kept, r)
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].StartedAt().After(kept[j].StartedAt()) })

	page := RunPage{Total: len(kept)}
	if q.Offset >= len(kept) {
		return page, nil
	}
	kept = kept[q.Offset:]
	if q.Limit > 0 && q.Limit < len(kept) {
		kept = kept[:q.Limit]
	}
	page.Runs = kept
	return page, nil
}

type GetRun struct{ repo RunRepository }

func NewGetRun(repo RunRepository) *GetRun { return &GetRun{repo: repo} }

func (g *GetRun) Execute(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	run, found, err := g.repo.Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &RunNotFoundError{RunID: id}
	}
	return run, nil
}

// ResumedBy is the run that takes up the suspended run id, nil when no known run does. The latest asked wins when there are
// several, the resumption of a resumption failed and retried.
func (g *GetRun) ResumedBy(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	all, err := g.repo.All(ctx)
	if err != nil {
		return nil, err
	}
	var found *domain.Run
	for _, r := range all {
		if res := r.Resumes(); res != nil && res.Run == id && (found == nil || r.RequestedAt().After(found.RequestedAt())) {
			found = r
		}
	}
	return found, nil
}
