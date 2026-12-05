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

func step(name string, status domain.StepStatus, start, end time.Time) domain.Step {
	return domain.Step{Name: name, Status: status, StartedAt: start, FinishedAt: end}
}

var (
	t1 = t0.Add(time.Second)
	t2 = t0.Add(2 * time.Second)
	t3 = t0.Add(3 * time.Second)
)

// states describes a run as the states folder does: exact times, no project.
var states = domain.Snapshot{
	ID: "r1", Workflow: "deploy", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t3,
	Steps: []domain.Step{step("build", domain.StepCompleted, t0, t1), step("ship", domain.StepCompleted, t1, t3)},
}

// serve describes the same run as an awf serve does: the project, the steps, no times for them.
var serve = domain.Snapshot{
	ID: "r1", Workflow: "deploy", Project: "park", Status: domain.RunRunning, StartedAt: t0.Add(5 * time.Millisecond),
	Steps: []domain.Step{step("build", domain.StepCompleted, time.Time{}, time.Time{}), step("ship", domain.StepRunning, time.Time{}, time.Time{})},
}

func TestMergeTakesTheProjectFromTheSourceThatKnowsItAndTheRestFromTheMostAdvanced(t *testing.T) {
	got := application.MergeSnapshots(states, serve)
	if got.Project != "park" || got.Status != domain.RunCompleted || !got.StartedAt.Equal(t0) || !got.FinishedAt.Equal(t3) {
		t.Fatalf("merged = %+v", got)
	}
	if len(got.Steps) != 2 || got.Steps[0].Name != "build" || got.Steps[1].Status != domain.StepCompleted {
		t.Fatalf("steps = %+v", got.Steps)
	}
	if !got.Steps[1].StartedAt.Equal(t1) || !got.Steps[1].FinishedAt.Equal(t3) {
		t.Fatalf("the exact times of the states folder were lost: %+v", got.Steps[1])
	}
}

func TestMergeFillsTheTimesOfAStepFromTheSourceThatHasThem(t *testing.T) {
	// The furthest source (serve: completed) has no time ; the other (states: running) has the start.
	a := domain.Snapshot{ID: "r", Status: domain.RunRunning, StartedAt: t0, Steps: []domain.Step{step("s", domain.StepRunning, t1, time.Time{})}}
	b := domain.Snapshot{ID: "r", Status: domain.RunRunning, StartedAt: t0, Steps: []domain.Step{step("s", domain.StepCompleted, time.Time{}, time.Time{})}}
	got := application.MergeSnapshots(a, b).Steps[0]
	if got.Status != domain.StepCompleted || !got.StartedAt.Equal(t1) {
		t.Fatalf("step = %+v", got)
	}
}

func TestMergeKeepsTheMostTrustedSourceWhenTwoDisagreeAtTheSameDistance(t *testing.T) {
	failed := domain.Snapshot{ID: "r", Status: domain.RunFailed, StartedAt: t0, FinishedAt: t2}
	completed := domain.Snapshot{ID: "r", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t3}
	if got := application.MergeSnapshots(failed, completed); got.Status != domain.RunFailed || !got.FinishedAt.Equal(t2) {
		t.Fatalf("merged = %+v", got)
	}
	if got := application.MergeSnapshots(completed, failed); got.Status != domain.RunCompleted || !got.FinishedAt.Equal(t3) {
		t.Fatalf("merged = %+v", got)
	}
}

func TestAStillRunningRunHasNoEndTime(t *testing.T) {
	a := domain.Snapshot{ID: "r", Status: domain.RunRunning, StartedAt: t0}
	b := domain.Snapshot{ID: "r", Status: domain.RunPending, StartedAt: t0, FinishedAt: t3}
	if got := application.MergeSnapshots(a, b); got.Status != domain.RunRunning || !got.FinishedAt.IsZero() {
		t.Fatalf("merged = %+v", got)
	}
}

func TestMergeOfOneSnapshotIsThatSnapshot(t *testing.T) {
	if got := application.MergeSnapshots(states); !reflect.DeepEqual(got, states) {
		t.Fatalf("merged = %+v", got)
	}
	if got := application.MergeSnapshots(); got.ID != "" {
		t.Fatalf("merged = %+v", got)
	}
}

func TestMergedSourceMergesTheRunsOfSeveralSourcesById(t *testing.T) {
	other := domain.Snapshot{ID: "r2", Workflow: "build", Status: domain.RunRunning, StartedAt: t1}
	merged := application.NewMergedSource(&fakeSource{snapshots: []domain.Snapshot{states}}, &fakeSource{snapshots: []domain.Snapshot{serve, other}})
	got, err := merged.Snapshots(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if got[0].ID != "r1" || got[0].Project != "park" || got[0].Status != domain.RunCompleted || got[1].ID != "r2" {
		t.Fatalf("got = %+v", got)
	}
}

func TestMergedSourceKeepsServingWhenOnlySomeSourcesFail(t *testing.T) {
	merged := application.NewMergedSource(&fakeSource{snapshots: []domain.Snapshot{states}}, &fakeSource{err: errors.New("server stopped")})
	got, err := merged.Snapshots(context.Background())
	if err != nil || len(got) != 1 || got[0].ID != "r1" {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestMergedSourceFailsWhenEverySourceFailsAndKeepsEveryCause(t *testing.T) {
	a, b := errors.New("folder missing"), errors.New("server stopped")
	_, err := application.NewMergedSource(&fakeSource{err: a}, &fakeSource{err: b}).Snapshots(context.Background())
	if !errors.Is(err, a) || !errors.Is(err, b) {
		t.Fatalf("err = %v", err)
	}
}

func TestMergedSourceWithNoSourceIsEmptyAndNotAnError(t *testing.T) {
	got, err := application.NewMergedSource().Snapshots(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestMergeTakesLostOverRunning(t *testing.T) {
	running := domain.Snapshot{ID: "r", Status: domain.RunRunning, StartedAt: t0}
	lost := domain.Snapshot{ID: "r", Status: domain.RunLost, StartedAt: t0, FinishedAt: t2}
	for _, got := range []domain.Snapshot{application.MergeSnapshots(running, lost), application.MergeSnapshots(lost, running)} {
		if got.Status != domain.RunLost || !got.FinishedAt.Equal(t2) {
			t.Fatalf("merged = %+v", got)
		}
	}
}

func TestMergePrefersARealOutcomeToAnUnknownOneAndAnUnknownOneToARunningRun(t *testing.T) {
	running := domain.Snapshot{ID: "r", Status: domain.RunRunning, StartedAt: t0}
	unknown := domain.Snapshot{ID: "r", Status: domain.RunUnknown, StartedAt: t0, FinishedAt: t2}
	failed := domain.Snapshot{ID: "r", Status: domain.RunFailed, StartedAt: t0, FinishedAt: t2}
	cases := map[string][]domain.Snapshot{
		"unknown over running": {running, unknown},
		"failed over unknown":  {unknown, failed},
	}
	want := map[string]domain.RunStatus{"unknown over running": domain.RunUnknown, "failed over unknown": domain.RunFailed}
	for name, snaps := range cases {
		reversed := []domain.Snapshot{snaps[1], snaps[0]}
		for _, in := range [][]domain.Snapshot{snaps, reversed} {
			if got := application.MergeSnapshots(in...); got.Status != want[name] {
				t.Errorf("%s: merged status = %v, want %v", name, got.Status, want[name])
			}
		}
	}
}

func TestMergePrefersARealStepOutcomeToAnUnknownOne(t *testing.T) {
	unknown := domain.Snapshot{ID: "r", Status: domain.RunRunning, Steps: []domain.Step{{Name: "build", Status: domain.StepUnknown, StartedAt: t0, FinishedAt: t1}}}
	done := domain.Snapshot{ID: "r", Status: domain.RunRunning, Steps: []domain.Step{{Name: "build", Status: domain.StepCompleted, StartedAt: t0, FinishedAt: t1}}}
	for _, got := range []domain.Snapshot{application.MergeSnapshots(unknown, done), application.MergeSnapshots(done, unknown)} {
		if got.Steps[0].Status != domain.StepCompleted {
			t.Fatalf("merged step = %v", got.Steps[0].Status)
		}
	}
}

func TestMergeKeepsTheOperatorOriginWhateverTheOrder(t *testing.T) {
	op := domain.Snapshot{ID: "r", Status: domain.RunRunning, Project: "park", FromOperator: true}
	other := domain.Snapshot{ID: "r", Status: domain.RunRunning}
	if !application.MergeSnapshots(op, other).FromOperator || !application.MergeSnapshots(other, op).FromOperator {
		t.Fatal("origin lost in the merge")
	}
}

// otel describes the same run as a trace does: exact times for the steps, the project, the parent, no outcome.
var otel = domain.Snapshot{
	ID: "r1", Workflow: "deploy", Project: "park", ParentID: "r0", ExactTimes: true, Status: domain.RunUnknown, StartedAt: t0, FinishedAt: t3,
	Steps: []domain.Step{step("build", domain.StepUnknown, t0, t1), step("ship", domain.StepUnknown, t1, t3)},
}

func TestMergePrefersTheExactTimesOfAStepToTheDeducedOnes(t *testing.T) {
	deduced := domain.Snapshot{ID: "r1", Status: domain.RunRunning, StartedAt: t0, Steps: []domain.Step{step("build", domain.StepCompleted, t0.Add(40*time.Millisecond), t1.Add(90*time.Millisecond))}}
	exact := domain.Snapshot{ID: "r1", Status: domain.RunUnknown, ExactTimes: true, Steps: []domain.Step{step("build", domain.StepUnknown, t0, t1)}}
	for _, got := range []domain.Snapshot{application.MergeSnapshots(deduced, exact), application.MergeSnapshots(exact, deduced)} {
		b := got.Steps[0]
		if b.Status != domain.StepCompleted || !b.StartedAt.Equal(t0) || !b.FinishedAt.Equal(t1) {
			t.Fatalf("step = %+v", b)
		}
	}
}

func TestMergeKeepsTheParentOfASubWorkflow(t *testing.T) {
	if got := application.MergeSnapshots(states, otel); got.ParentID != "r0" {
		t.Fatalf("parent = %q", got.ParentID)
	}
	if got := application.MergeSnapshots(otel, states); got.ParentID != "r0" {
		t.Fatalf("parent = %q", got.ParentID)
	}
}

func TestARunSeenByTheTraceAloneIsFinishedWithAnUnknownOutcome(t *testing.T) {
	got := application.MergeSnapshots(otel)
	if got.Status != domain.RunUnknown || !got.FinishedAt.Equal(t3) || len(got.Steps) != 2 || got.Steps[1].Status != domain.StepUnknown {
		t.Fatalf("merged = %+v", got)
	}
}

func TestMergeOfThreeSourcesDoesNotDependOnTheOrderTheyArriveIn(t *testing.T) {
	sources := []domain.Snapshot{states, serve, otel}
	want := application.MergeSnapshots(states, serve, otel)
	if want.Status != domain.RunCompleted || want.Project != "park" || want.ParentID != "r0" || !want.Steps[0].StartedAt.Equal(t0) {
		t.Fatalf("merged = %+v", want)
	}
	for _, p := range [][3]int{{0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		if got := application.MergeSnapshots(sources[p[0]], sources[p[1]], sources[p[2]]); !reflect.DeepEqual(got, want) {
			t.Errorf("order %v: merged = %+v, want %+v", p, got, want)
		}
	}
}

func TestMergedSourceReportsTheStateOfEachNamedSourceAndTheDisabledOnes(t *testing.T) {
	up := application.Named("states", &fakeSource{snapshots: []domain.Snapshot{snap("a", domain.RunRunning, t0)}})
	down := application.Named("serve", &fakeSource{err: errors.New("refused")})
	m := application.NewMergedSource(up, down).WithDisabled("otlp")

	before := m.Sources()
	if len(before) != 3 || before[0].State != application.SourceUnavailable || !before[0].LastSyncAt.IsZero() {
		t.Fatalf("before any read = %+v", before)
	}
	if _, err := m.Snapshots(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := m.Sources()
	if len(got) != 3 || got[0].Name != "states" || got[1].Name != "serve" || got[2].Name != "otlp" {
		t.Fatalf("sources = %+v", got)
	}
	if got[0].State != application.SourceAvailable || got[0].LastSyncAt.IsZero() {
		t.Fatalf("states = %+v", got[0])
	}
	if got[1].State != application.SourceUnavailable || !got[1].LastSyncAt.IsZero() {
		t.Fatalf("serve = %+v", got[1])
	}
	if got[2].State != application.SourceDisabled {
		t.Fatalf("otlp = %+v", got[2])
	}
}

func TestAServerThatAnsweredKeepsItsLastSyncWhileItIsDown(t *testing.T) {
	flaky := &fakeSource{}
	m := application.NewMergedSource(application.Named("serve", flaky))
	_, _ = m.Snapshots(context.Background())
	first := m.Sources()[0].LastSyncAt
	flaky.err = errors.New("refused")
	_, _ = m.Snapshots(context.Background())
	if s := m.Sources()[0]; s.State != application.SourceUnavailable || !s.LastSyncAt.Equal(first) || first.IsZero() {
		t.Fatalf("serve = %+v, first %v", s, first)
	}
}

func TestTheWarningsAndTheFailureComeFromTheSourceThatHasThem(t *testing.T) {
	failure := &domain.Failure{Reason: "WorkspaceCloneFailed", Message: "m"}
	warnings := []domain.StackWarning{{Service: "db", Feature: "published_port", Reason: "r"}}
	got := application.MergeSnapshots(domain.Snapshot{ID: "r1", Status: domain.RunFailed}, domain.Snapshot{ID: "r1", Status: domain.RunFailed, Warnings: warnings, Failure: failure})
	if len(got.Warnings) != 1 || got.Failure != failure {
		t.Errorf("got %+v, %+v", got.Warnings, got.Failure)
	}
}

func TestTheReportOfARunComesFromTheSourceThatHasIt(t *testing.T) {
	code := 0
	usage := &domain.Usage{Total: 5}
	got := application.MergeSnapshots(domain.Snapshot{ID: "r1", Status: domain.RunCompleted},
		domain.Snapshot{ID: "r1", Status: domain.RunCompleted, ExitCode: &code, Usage: usage, LostMessages: map[string]int{"plugin": 1}})
	if got.ExitCode != &code || got.Usage != usage || got.LostMessages["plugin"] != 1 {
		t.Errorf("got %v, %+v, %+v", got.ExitCode, got.Usage, got.LostMessages)
	}
}

func TestTheRequestAndTheResumeOfARunComeFromTheSourceThatHasThem(t *testing.T) {
	resume := &domain.Resume{Run: "r0", From: "check"}
	got := application.MergeSnapshots(domain.Snapshot{ID: "r1", Status: domain.RunRunning},
		domain.Snapshot{ID: "r1", Status: domain.RunRunning, RequestedAt: t0, Resumes: resume})
	if !got.RequestedAt.Equal(t0) || got.Resumes != resume {
		t.Errorf("got %v, %+v", got.RequestedAt, got.Resumes)
	}
}

func TestThePushComesFromTheSourceThatHasIt(t *testing.T) {
	push := &domain.Push{Status: "pushed", Branch: "feature/x"}
	got := application.MergeSnapshots(domain.Snapshot{ID: "r1", Status: domain.RunCompleted}, domain.Snapshot{ID: "r1", Status: domain.RunCompleted, Push: push})
	if got.Push != push {
		t.Errorf("got %+v", got.Push)
	}
}

// The output of a failed step stays when another source reports the same step without it.
func TestTheOutputOfAStepComesFromTheSourceThatHasIt(t *testing.T) {
	got := application.MergeSnapshots(
		domain.Snapshot{ID: "r1", Status: domain.RunFailed, Steps: []domain.Step{{Name: "init", Status: domain.StepFailed}}},
		domain.Snapshot{ID: "r1", Status: domain.RunFailed, Steps: []domain.Step{{Name: "init", Status: domain.StepFailed, Output: "boom"}}})
	if len(got.Steps) != 1 || got.Steps[0].Output != "boom" {
		t.Errorf("got %+v", got.Steps)
	}
}
