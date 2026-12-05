// Package memory is the driven adapter that keeps the current state of runs in memory.
package memory

import (
	"context"
	"sync"

	"github.com/gplanchat/susan/internal/runs/domain"
)

// Repository stores copies, so a reader never sees a run that a synchronization is changing.
// ponytail: lost at restart and unbounded; the states folder rebuilds it, add eviction if it grows too much.
type Repository struct {
	mu   sync.RWMutex
	runs map[domain.RunID]*domain.Run
}

func NewRepository() *Repository {
	return &Repository{runs: map[domain.RunID]*domain.Run{}}
}

func (r *Repository) Find(_ context.Context, id domain.RunID) (*domain.Run, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	run, ok := r.runs[id]
	if !ok {
		return nil, false, nil
	}
	return run.Clone(), true, nil
}

func (r *Repository) Save(_ context.Context, run *domain.Run) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[run.ID()] = run.Clone()
	return nil
}

func (r *Repository) All(_ context.Context) ([]*domain.Run, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.Run, 0, len(r.runs))
	for _, run := range r.runs {
		out = append(out, run.Clone())
	}
	return out, nil
}
