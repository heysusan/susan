package application

import (
	"context"

	"github.com/gplanchat/susan/internal/runs/domain"
)

// RunSource is the driven port to the workflow engine: the state of every run it knows.
type RunSource interface {
	Snapshots(ctx context.Context) ([]domain.Snapshot, error)
}

// RunRepository is the driven port holding the current state of runs.
type RunRepository interface {
	Find(ctx context.Context, id domain.RunID) (*domain.Run, bool, error)
	Save(ctx context.Context, run *domain.Run) error
	All(ctx context.Context) ([]*domain.Run, error)
}

// EventPublisher is the driven port that tells the outside world what changed.
type EventPublisher interface {
	Publish(ctx context.Context, events []domain.Event) error
}

// ServeTarget is an awf serve to follow: the project it serves and its address.
type ServeTarget struct {
	Project string
	Address string
}

// ServeDirectory is the driven port that lists the awf serve servers to follow. The list changes while the
// dashboard runs, so it is asked again at each synchronization.
type ServeDirectory interface {
	Targets(ctx context.Context) ([]ServeTarget, error)
}
