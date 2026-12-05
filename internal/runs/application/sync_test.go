package application_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/domain"
)

func newSync(src *fakeSource, repo *memoryRepo, pub *recordingPublisher) *application.SyncRuns {
	return application.NewSyncRuns(src, repo, pub, func() time.Time { return t0.Add(time.Hour) })
}

func TestSyncRegistersNewRunsAndPublishesTheirEvents(t *testing.T) {
	src := &fakeSource{snapshots: []domain.Snapshot{snap("a", domain.RunRunning, t0)}}
	repo, pub := newRepo(), &recordingPublisher{}

	if err := newSync(src, repo, pub).Execute(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := repo.Find(context.Background(), "a"); !ok {
		t.Fatal("run not stored")
	}
	if _, ok := pub.events[0].(domain.RunStarted); len(pub.events) != 1 || !ok {
		t.Fatalf("events = %+v", pub.events)
	}
}

func TestSyncIsIdempotent(t *testing.T) {
	src := &fakeSource{snapshots: []domain.Snapshot{snap("a", domain.RunRunning, t0)}}
	repo, pub := newRepo(), &recordingPublisher{}
	s := newSync(src, repo, pub)
	_ = s.Execute(context.Background())
	_ = s.Execute(context.Background())
	if len(pub.events) != 1 || len(repo.runs) != 1 {
		t.Fatalf("events=%d runs=%d", len(pub.events), len(repo.runs))
	}
}

func TestSyncPublishesChangesOfKnownRuns(t *testing.T) {
	src := &fakeSource{snapshots: []domain.Snapshot{snap("a", domain.RunRunning, t0)}}
	repo, pub := newRepo(), &recordingPublisher{}
	s := newSync(src, repo, pub)
	_ = s.Execute(context.Background())

	done := snap("a", domain.RunCompleted, t0)
	done.FinishedAt = t0.Add(time.Minute)
	src.snapshots = []domain.Snapshot{done}
	_ = s.Execute(context.Background())

	if _, ok := pub.events[len(pub.events)-1].(domain.RunFinished); !ok {
		t.Fatalf("events = %+v", pub.events)
	}
}

func TestSyncReportsSourceUnavailableWithItsCause(t *testing.T) {
	cause := errors.New("connection refused")
	src := &fakeSource{err: cause}
	s := newSync(src, newRepo(), &recordingPublisher{})

	err := s.Execute(context.Background())

	var unavailable *application.SourceUnavailableError
	if !errors.As(err, &unavailable) || !errors.Is(err, cause) {
		t.Fatalf("err = %v", err)
	}
	if st := s.Status(); st.Available {
		t.Fatalf("status = %+v", st)
	}
}

func TestSyncKeepsLastSuccessAndRecoversWithoutDuplicates(t *testing.T) {
	src := &fakeSource{snapshots: []domain.Snapshot{snap("a", domain.RunRunning, t0)}}
	repo, pub := newRepo(), &recordingPublisher{}
	s := newSync(src, repo, pub)
	_ = s.Execute(context.Background())
	first := s.Status().LastSyncAt

	src.err = errors.New("down")
	_ = s.Execute(context.Background())
	if st := s.Status(); st.Available || !st.LastSyncAt.Equal(first) || first.IsZero() {
		t.Fatalf("status = %+v", st)
	}

	src.err = nil
	_ = s.Execute(context.Background())
	if st := s.Status(); !st.Available || len(repo.runs) != 1 || len(pub.events) != 1 {
		t.Fatalf("status=%+v runs=%d events=%d", st, len(repo.runs), len(pub.events))
	}
}

func TestSyncContinuesPastARunItCannotApply(t *testing.T) {
	src := &fakeSource{snapshots: []domain.Snapshot{{ID: "", Status: domain.RunRunning}, snap("ok", domain.RunRunning, t0)}}
	repo := newRepo()
	err := newSync(src, repo, &recordingPublisher{}).Execute(context.Background())

	var failed *application.RunSyncError
	var badID *domain.InvalidRunIDError
	if !errors.As(err, &failed) || !errors.As(err, &badID) {
		t.Fatalf("err = %v", err)
	}
	if _, ok, _ := repo.Find(context.Background(), "ok"); !ok {
		t.Fatal("the valid run must still be stored")
	}
}

func TestSyncReportsAPublishFailureWithItsCause(t *testing.T) {
	cause := errors.New("hub down")
	src := &fakeSource{snapshots: []domain.Snapshot{snap("a", domain.RunRunning, t0)}}
	err := newSync(src, newRepo(), &recordingPublisher{err: cause}).Execute(context.Background())

	var pubErr *application.PublishError
	if !errors.As(err, &pubErr) || !errors.Is(err, cause) {
		t.Fatalf("err = %v", err)
	}
}

func TestBootstrapLoadsExistingRunsWithoutPublishing(t *testing.T) {
	src := &fakeSource{snapshots: []domain.Snapshot{snap("a", domain.RunRunning, t0), snap("b", domain.RunCompleted, t0)}}
	src.snapshots[1].FinishedAt = t0.Add(time.Second)
	repo, pub := newRepo(), &recordingPublisher{}
	s := newSync(src, repo, pub)

	if err := s.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.runs) != 2 || len(pub.events) != 0 {
		t.Fatalf("runs=%d events=%d", len(repo.runs), len(pub.events))
	}
	if !s.Status().Available {
		t.Fatal("the source was read")
	}

	// what happens after the bootstrap is published, and the history is not published again
	src.snapshots = append(src.snapshots, snap("c", domain.RunRunning, t0))
	_ = s.Execute(context.Background())
	if len(pub.events) != 1 {
		t.Fatalf("events = %+v", pub.events)
	}
}

func TestBootstrapReportsAnUnavailableSource(t *testing.T) {
	s := newSync(&fakeSource{err: errors.New("down")}, newRepo(), &recordingPublisher{})
	var unavailable *application.SourceUnavailableError
	if err := s.Bootstrap(context.Background()); !errors.As(err, &unavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestSyncOfAMergedSourceWithOneSourceBehavesAsThatSource(t *testing.T) {
	snaps := []domain.Snapshot{snap("a", domain.RunRunning, t0), snap("b", domain.RunCompleted, t0)}
	direct, merged := &recordingPublisher{}, &recordingPublisher{}
	_ = newSync(&fakeSource{snapshots: snaps}, newRepo(), direct).Execute(context.Background())
	_ = application.NewSyncRuns(application.NewMergedSource(&fakeSource{snapshots: snaps}), newRepo(), merged, func() time.Time { return t0.Add(time.Hour) }).Execute(context.Background())
	if !reflect.DeepEqual(direct.events, merged.events) || len(direct.events) == 0 {
		t.Fatalf("direct = %+v, merged = %+v", direct.events, merged.events)
	}
}

func TestSyncShowsARunSeenByTheTraceAloneThenTakesItsRealOutcomeAndExactTimes(t *testing.T) {
	trace := &fakeSource{snapshots: []domain.Snapshot{{
		ID: "a", Workflow: "wf", Project: "park", ExactTimes: true, Status: domain.RunUnknown, StartedAt: t0, FinishedAt: t3,
		Steps: []domain.Step{step("build", domain.StepUnknown, t0, t1)},
	}}}
	states := &fakeSource{}
	repo, pub := newRepo(), &recordingPublisher{}
	s := application.NewSyncRuns(application.NewMergedSource(states, trace), repo, pub, func() time.Time { return t0.Add(time.Hour) })

	if err := s.Execute(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(pub.events) < 2 {
		t.Fatalf("events = %+v", pub.events)
	}
	if _, ok := pub.events[0].(domain.RunStarted); !ok {
		t.Fatalf("first event = %+v", pub.events[0])
	}
	if f, ok := pub.events[len(pub.events)-1].(domain.RunFinished); !ok || f.Status != domain.RunUnknown {
		t.Fatalf("last event = %+v", pub.events[len(pub.events)-1])
	}

	states.snapshots = []domain.Snapshot{{
		ID: "a", Workflow: "wf", Status: domain.RunCompleted, StartedAt: t0.Add(5 * time.Millisecond), FinishedAt: t3.Add(9 * time.Millisecond),
		Steps: []domain.Step{step("build", domain.StepCompleted, t0.Add(5*time.Millisecond), t1.Add(9*time.Millisecond))},
	}}
	if err := s.Execute(context.Background()); err != nil {
		t.Fatal(err)
	}
	run, _, _ := repo.Find(context.Background(), "a")
	steps := run.Steps()
	if run.Status() != domain.RunCompleted || run.Project() != "park" || steps[0].Status != domain.StepCompleted {
		t.Fatalf("run = %v %q %+v", run.Status(), run.Project(), steps)
	}
	if !steps[0].StartedAt.Equal(t0) || !steps[0].FinishedAt.Equal(t1) {
		t.Fatalf("the exact times of the trace were not kept: %+v", steps[0])
	}
}

func TestSyncStatusCarriesTheStateOfEachSourceOfAMergedSource(t *testing.T) {
	m := application.NewMergedSource(application.Named("states", &fakeSource{})).WithDisabled("otlp")
	s := application.NewSyncRuns(m, newRepo(), &recordingPublisher{}, func() time.Time { return t0 })
	_ = s.Execute(context.Background())
	if got := s.Status().Sources; len(got) != 2 || got[0].State != application.SourceAvailable || got[1].State != application.SourceDisabled {
		t.Fatalf("sources = %+v", got)
	}
	plain := application.NewSyncRuns(&fakeSource{}, newRepo(), &recordingPublisher{}, func() time.Time { return t0 })
	_ = plain.Execute(context.Background())
	if got := plain.Status().Sources; len(got) != 0 {
		t.Fatalf("a source that is not merged has no list: %+v", got)
	}
}
