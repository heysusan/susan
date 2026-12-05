package application

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

type SourceStatus struct {
	Available  bool
	LastSyncAt time.Time
	// Sources is the state of each source when the source is a MergedSource of named sources, empty otherwise.
	Sources []SourceEntry
}

// SyncRuns reads the source and brings the repository up to date, publishing what changed.
type SyncRuns struct {
	source RunSource
	repo   RunRepository
	pub    EventPublisher
	now    func() time.Time

	mu     sync.Mutex
	status SourceStatus
}

func NewSyncRuns(source RunSource, repo RunRepository, pub EventPublisher, now func() time.Time) *SyncRuns {
	return &SyncRuns{source: source, repo: repo, pub: pub, now: now}
}

func (s *SyncRuns) Status() SourceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	if m, ok := s.source.(interface{ Sources() []SourceEntry }); ok {
		st.Sources = m.Sources()
	}
	return st
}

// Bootstrap loads what the source already holds without publishing it: that history is not news.
func (s *SyncRuns) Bootstrap(ctx context.Context) error { return s.run(ctx, false) }

func (s *SyncRuns) Execute(ctx context.Context) error { return s.run(ctx, true) }

func (s *SyncRuns) run(ctx context.Context, publish bool) error {
	snapshots, err := s.source.Snapshots(ctx)
	if err != nil {
		s.record(false)
		return &SourceUnavailableError{Cause: err}
	}
	s.record(true)

	// ponytail: a run that fails is reported and skipped; the others still sync.
	var failures []error
	for _, snap := range snapshots {
		if err := s.apply(ctx, snap, publish); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *SyncRuns) apply(ctx context.Context, snap domain.Snapshot, publish bool) error {
	run, found, err := s.repo.Find(ctx, snap.ID)
	if err != nil {
		return &RunSyncError{RunID: snap.ID, Cause: err}
	}
	if found {
		err = run.Sync(snap)
	} else {
		run, err = domain.Open(snap)
	}
	if err != nil {
		return &RunSyncError{RunID: snap.ID, Cause: err}
	}
	if err := s.repo.Save(ctx, run); err != nil {
		return &RunSyncError{RunID: snap.ID, Cause: err}
	}
	events := run.PullEvents()
	if publish && len(events) > 0 {
		// ponytail: events pulled before publishing are lost if the hub is down; add an outbox if that matters.
		if err := s.pub.Publish(ctx, events); err != nil {
			return &PublishError{Cause: err}
		}
	}
	return nil
}

func (s *SyncRuns) record(available bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Available = available
	if available {
		s.status.LastSyncAt = s.now()
	}
}
