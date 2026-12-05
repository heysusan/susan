package application_test

import (
	"context"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

type fakeSource struct {
	snapshots []domain.Snapshot
	err       error
}

func (f *fakeSource) Snapshots(context.Context) ([]domain.Snapshot, error) {
	return f.snapshots, f.err
}

type memoryRepo struct {
	mu   sync.Mutex
	runs map[domain.RunID]*domain.Run
}

func newRepo() *memoryRepo { return &memoryRepo{runs: map[domain.RunID]*domain.Run{}} }

func (m *memoryRepo) Find(_ context.Context, id domain.RunID) (*domain.Run, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	return r, ok, nil
}

func (m *memoryRepo) Save(_ context.Context, r *domain.Run) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs[r.ID()] = r
	return nil
}

func (m *memoryRepo) All(context.Context) ([]*domain.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*domain.Run, 0, len(m.runs))
	for _, r := range m.runs {
		out = append(out, r)
	}
	return out, nil
}

type recordingPublisher struct {
	events []domain.Event
	err    error
}

func (p *recordingPublisher) Publish(_ context.Context, events []domain.Event) error {
	p.events = append(p.events, events...)
	return p.err
}

var t0 = time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)

func snap(id string, status domain.RunStatus, start time.Time) domain.Snapshot {
	return domain.Snapshot{ID: domain.RunID(id), Workflow: "wf", Status: status, StartedAt: start}
}
