package domain_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

func span(name string, status domain.StepState, start, end time.Time) domain.StepSpan {
	return domain.StepSpan{Name: name, Status: status, StartedAt: start, FinishedAt: end}
}

func assertSteps(t *testing.T, run *domain.Run, want ...domain.StepSpan) {
	t.Helper()
	if got := run.Steps(); !reflect.DeepEqual(got, want) {
		t.Fatalf("steps:\n got %+v\nwant %+v", got, want)
	}
}

func TestAFinishedStepWithoutAStartEventIsRecordedWithBothTimes(t *testing.T) {
	run := running(t)
	run.RecordStep("build", domain.StepCompleted, at(3), at(15))
	assertSteps(t, run, span("build", domain.StepCompleted, at(3), at(15)))
}

func TestTheEndOfAStepReplacesItsEstimatedStart(t *testing.T) {
	run := running(t)
	run.RecordStep("build", domain.StepRunning, at(2), time.Time{})
	run.RecordStep("build", domain.StepRunning, at(2), time.Time{}) // the same change from another emitter
	run.RecordStep("build", domain.StepFailed, at(3), at(15))
	assertSteps(t, run, span("build", domain.StepFailed, at(3), at(15)))
}

func TestTheSameEndReportedTwiceIsRecordedOnce(t *testing.T) {
	run := running(t)
	run.RecordStep("build", domain.StepCompleted, at(3), at(15))
	run.RecordStep("build", domain.StepCompleted, at(3), at(15))
	assertSteps(t, run, span("build", domain.StepCompleted, at(3), at(15)))
}

func TestAStepThatRunsAgainGetsAnotherEntry(t *testing.T) {
	run := running(t)
	run.RecordStep("retry", domain.StepFailed, at(3), at(4))
	run.RecordStep("retry", domain.StepRunning, at(5), time.Time{})
	assertSteps(t, run, span("retry", domain.StepFailed, at(3), at(4)), span("retry", domain.StepRunning, at(5), time.Time{}))
}

func TestTheHistoryStopsAtItsBound(t *testing.T) {
	run := running(t)
	for i := range domain.MaxSteps + 3 {
		run.RecordStep("s", domain.StepCompleted, at(i), at(i+1))
	}
	if n := len(run.Steps()); n != domain.MaxSteps {
		t.Fatalf("got %d steps, want %d", n, domain.MaxSteps)
	}
}

func TestARunThatIsOverRecordsNoStep(t *testing.T) {
	run := running(t)
	if err := run.Finish(domain.Outcome{}, at(9)); err != nil {
		t.Fatal(err)
	}
	run.RecordStep("late", domain.StepCompleted, at(3), at(4))
	assertSteps(t, run)
}

func TestTheStepsGoThroughASnapshot(t *testing.T) {
	run := running(t)
	run.RecordStep("build", domain.StepCompleted, at(3), at(15))
	restored, err := domain.Restore(run.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	assertSteps(t, restored, span("build", domain.StepCompleted, at(3), at(15)))
}
