package domain_test

import (
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

func TestOpenRecordsRunStarted(t *testing.T) {
	run := open(t, domain.RunRunning)
	events := run.PullEvents()
	started, ok := events[0].(domain.RunStarted)
	if len(events) != 1 || !ok || started.RunID != "r1" || started.Workflow != "apply-task" || !started.At.Equal(t0) {
		t.Fatalf("events = %+v", events)
	}
}

func TestStepChangeRecordsStepChanged(t *testing.T) {
	run := open(t, domain.RunRunning)
	run.PullEvents()
	_ = run.ChangeStep(domain.Step{Name: "build", Status: domain.StepRunning, StartedAt: t0.Add(time.Second)})
	events := run.PullEvents()
	changed, ok := events[0].(domain.StepChanged)
	if len(events) != 1 || !ok || changed.Step != "build" || changed.Status != domain.StepRunning {
		t.Fatalf("events = %+v", events)
	}
}

func TestSameStepStatusRecordsNothing(t *testing.T) {
	run := open(t, domain.RunRunning)
	_ = run.ChangeStep(domain.Step{Name: "build", Status: domain.StepRunning, StartedAt: t0})
	run.PullEvents()
	_ = run.ChangeStep(domain.Step{Name: "build", Status: domain.StepRunning, StartedAt: t0})
	if n := len(run.PullEvents()); n != 0 {
		t.Fatalf("events = %d", n)
	}
}

func TestFinishRecordsRunFinishedOnce(t *testing.T) {
	run := open(t, domain.RunRunning)
	run.PullEvents()
	_ = run.Finish(domain.RunFailed, t0.Add(time.Second))
	events := run.PullEvents()
	finished, ok := events[0].(domain.RunFinished)
	if len(events) != 1 || !ok || finished.Status != domain.RunFailed {
		t.Fatalf("events = %+v", events)
	}
	if len(run.PullEvents()) != 0 {
		t.Fatal("events must be cleared once pulled")
	}
}

func TestFailedStepRecordsOnlyStepChanged(t *testing.T) {
	run := open(t, domain.RunRunning)
	run.PullEvents()
	_ = run.ChangeStep(domain.Step{Name: "b", Status: domain.StepFailed, StartedAt: t0, FinishedAt: t0.Add(time.Second)})
	events := run.PullEvents()
	if _, ok := events[0].(domain.StepChanged); len(events) != 1 || !ok {
		t.Fatalf("events = %+v", events)
	}
}

func TestASnapshotRecordsStepsBeforeTheEndOfTheRun(t *testing.T) {
	run, err := domain.Open(domain.Snapshot{
		ID: "r1", Workflow: "wf", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Minute),
		Steps: []domain.Step{{Name: "build", Status: domain.StepCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Minute)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	events := run.PullEvents()
	if len(events) != 3 {
		t.Fatalf("events = %+v", events)
	}
	if _, ok := events[0].(domain.RunStarted); !ok {
		t.Fatalf("first = %T", events[0])
	}
	if _, ok := events[1].(domain.StepChanged); !ok {
		t.Fatalf("second = %T: a client must see the step before the end of the run", events[1])
	}
	if _, ok := events[2].(domain.RunFinished); !ok {
		t.Fatalf("third = %T", events[2])
	}
}
