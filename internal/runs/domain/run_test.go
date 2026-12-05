package domain_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

var t0 = time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)

func open(t *testing.T, status domain.RunStatus) *domain.Run {
	t.Helper()
	run, err := domain.Open(domain.Snapshot{ID: "r1", Workflow: "apply-task", Status: status, StartedAt: t0})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return run
}

func TestRunningRunDurationIsMeasuredUpToNow(t *testing.T) {
	run := open(t, domain.RunRunning)
	if got := run.Duration(t0.Add(90 * time.Second)); got != 90*time.Second {
		t.Fatalf("duration = %v", got)
	}
}

func TestFinishedRunDurationIsFixed(t *testing.T) {
	run := open(t, domain.RunRunning)
	if err := run.Finish(domain.RunCompleted, t0.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := run.Duration(t0.Add(time.Hour)); got != 10*time.Second {
		t.Fatalf("duration = %v", got)
	}
}

func TestTerminalRunRefusesAnotherStatusAndStaysUnchanged(t *testing.T) {
	run := open(t, domain.RunRunning)
	if err := run.Finish(domain.RunCompleted, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	err := run.Finish(domain.RunFailed, t0.Add(2*time.Second))

	var invalid *domain.InvalidTransitionError
	if !errors.As(err, &invalid) {
		t.Fatalf("err = %v, want InvalidTransitionError", err)
	}
	if invalid.RunID != "r1" || invalid.From != domain.RunCompleted || invalid.To != domain.RunFailed {
		t.Fatalf("context = %+v", invalid)
	}
	if run.Status() != domain.RunCompleted {
		t.Fatalf("status = %v", run.Status())
	}
}

func TestFinishingTwiceWithSameStatusIsANoOp(t *testing.T) {
	run := open(t, domain.RunRunning)
	_ = run.Finish(domain.RunCompleted, t0.Add(time.Second))
	run.PullEvents()
	if err := run.Finish(domain.RunCompleted, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if n := len(run.PullEvents()); n != 0 {
		t.Fatalf("events = %d", n)
	}
}

func TestFinishRefusesANonTerminalStatus(t *testing.T) {
	run := open(t, domain.RunRunning)
	var invalid *domain.InvalidTransitionError
	if err := run.Finish(domain.RunPending, t0); !errors.As(err, &invalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestStepsKeepExecutionOrder(t *testing.T) {
	run := open(t, domain.RunRunning)
	for _, name := range []string{"init", "build", "test"} {
		if err := run.ChangeStep(domain.Step{Name: name, Status: domain.StepRunning, StartedAt: t0}); err != nil {
			t.Fatal(err)
		}
	}
	steps := run.Steps()
	if len(steps) != 3 || steps[0].Name != "init" || steps[2].Name != "test" {
		t.Fatalf("steps = %+v", steps)
	}
}

func TestFailedStepIsIdentifiableAndDoesNotFailTheRun(t *testing.T) {
	run := open(t, domain.RunRunning)
	_ = run.ChangeStep(domain.Step{Name: "build", Status: domain.StepRunning, StartedAt: t0})
	err := run.ChangeStep(domain.Step{Name: "build", Status: domain.StepFailed, StartedAt: t0, FinishedAt: t0.Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status() != domain.RunRunning {
		t.Fatalf("status = %v: the workflow may route a failure to another step", run.Status())
	}
	failed, ok := run.FailedStep()
	if !ok || failed.Name != "build" {
		t.Fatalf("failed step = %+v, %v", failed, ok)
	}
}

func TestTerminalStepRefusesAnotherStatus(t *testing.T) {
	run := open(t, domain.RunRunning)
	_ = run.ChangeStep(domain.Step{Name: "build", Status: domain.StepCompleted, StartedAt: t0, FinishedAt: t0})
	var invalid *domain.InvalidStepTransitionError
	err := run.ChangeStep(domain.Step{Name: "build", Status: domain.StepRunning, StartedAt: t0})
	if !errors.As(err, &invalid) || invalid.Step != "build" {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenRefusesAnEmptyIdentifierAndAnUnknownStatus(t *testing.T) {
	var badID *domain.InvalidRunIDError
	if _, err := domain.Open(domain.Snapshot{Status: domain.RunRunning}); !errors.As(err, &badID) {
		t.Fatalf("err = %v", err)
	}
	var unknown *domain.UnknownStatusError
	if _, err := domain.Open(domain.Snapshot{ID: "r", Status: "weird"}); !errors.As(err, &unknown) || unknown.Value != "weird" {
		t.Fatalf("err = %v", err)
	}
}

func TestSyncAppliesRunAndStepChanges(t *testing.T) {
	run := open(t, domain.RunRunning)
	err := run.Sync(domain.Snapshot{
		ID: "r1", Workflow: "apply-task", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0.Add(5 * time.Second),
		Steps: []domain.Step{{Name: "init", Status: domain.StepCompleted, StartedAt: t0, FinishedAt: t0.Add(5 * time.Second)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status() != domain.RunCompleted || len(run.Steps()) != 1 {
		t.Fatalf("run = %v %+v", run.Status(), run.Steps())
	}
}

func TestCloneIsIndependentAndHasNoPendingEvents(t *testing.T) {
	run := open(t, domain.RunRunning)
	_ = run.ChangeStep(domain.Step{Name: "a", Status: domain.StepRunning, StartedAt: t0})

	clone := run.Clone()
	_ = run.ChangeStep(domain.Step{Name: "b", Status: domain.StepRunning, StartedAt: t0})
	_ = run.Finish(domain.RunCompleted, t0)

	if clone.Status() != domain.RunRunning || len(clone.Steps()) != 1 || len(clone.PullEvents()) != 0 {
		t.Fatalf("clone = %v %+v", clone.Status(), clone.Steps())
	}
}

func TestARunKeepsTheProjectOfTheFirstSourceThatKnowsIt(t *testing.T) {
	run, err := domain.Open(domain.Snapshot{ID: "r1", Workflow: "deploy", Status: domain.RunRunning, StartedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	if run.Project() != "" {
		t.Fatalf("project = %q, want none", run.Project())
	}
	if err := run.Sync(domain.Snapshot{ID: "r1", Project: "park", Status: domain.RunRunning}); err != nil {
		t.Fatal(err)
	}
	if run.Project() != "park" {
		t.Fatalf("project = %q", run.Project())
	}
	if err := run.Sync(domain.Snapshot{ID: "r1", Project: "other", Status: domain.RunRunning}); err != nil {
		t.Fatal(err)
	}
	if run.Project() != "park" {
		t.Fatalf("a later source renamed the project: %q", run.Project())
	}
}

func TestTheStartedEventCarriesTheProject(t *testing.T) {
	run, _ := domain.Open(domain.Snapshot{ID: "r1", Workflow: "deploy", Project: "park", Status: domain.RunRunning, StartedAt: t0})
	started, ok := run.PullEvents()[0].(domain.RunStarted)
	if !ok || started.Project != "park" {
		t.Fatalf("event = %+v", started)
	}
}

func TestALostRunIsTerminalAndDoesNotComeBack(t *testing.T) {
	run := open(t, domain.RunRunning)
	if err := run.Finish(domain.RunLost, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if !run.Status().IsTerminal() {
		t.Fatal("lost must be terminal")
	}
	err := run.Sync(domain.Snapshot{ID: "r1", Status: domain.RunRunning, StartedAt: t0})
	var invalid *domain.InvalidTransitionError
	if !errors.As(err, &invalid) || run.Status() != domain.RunLost {
		t.Fatalf("err = %v, status = %v", err, run.Status())
	}
}

// A trace says that a run ended, never how: the run is finished with an unknown outcome, until a source that knows says
// better. A source that knows is never overruled by one that does not.
func TestAnUnknownOutcomeIsFinishedAndTheRealOneReplacesIt(t *testing.T) {
	run := open(t, domain.RunRunning)
	mustNil(t, run.Sync(domain.Snapshot{ID: "r1", Status: domain.RunUnknown, StartedAt: t0, FinishedAt: t0.Add(time.Minute)}))
	if run.Status() != domain.RunUnknown || !run.Status().IsTerminal() {
		t.Fatalf("status = %v, want a finished run with an unknown outcome", run.Status())
	}
	run.PullEvents()

	mustNil(t, run.Sync(domain.Snapshot{ID: "r1", Status: domain.RunFailed, StartedAt: t0, FinishedAt: t0.Add(time.Minute)}))
	events := run.PullEvents()
	if run.Status() != domain.RunFailed || len(events) != 1 {
		t.Fatalf("status = %v, events = %v", run.Status(), events)
	}
	if finished, ok := events[0].(domain.RunFinished); !ok || finished.Status != domain.RunFailed {
		t.Fatalf("event = %#v, want run.finished with the real outcome", events[0])
	}
}

func TestARealOutcomeIsNotReplacedByAnUnknownOne(t *testing.T) {
	run := open(t, domain.RunRunning)
	mustNil(t, run.Finish(domain.RunCompleted, t0.Add(time.Minute)))
	run.PullEvents()

	mustNil(t, run.Sync(domain.Snapshot{ID: "r1", Status: domain.RunUnknown, StartedAt: t0, FinishedAt: t0.Add(time.Minute)}))
	if run.Status() != domain.RunCompleted || len(run.PullEvents()) != 0 {
		t.Fatalf("status = %v, want completed and no event", run.Status())
	}
}

func TestAnUnknownStepOutcomeIsReplacedByTheRealOneButNotTheOtherWay(t *testing.T) {
	run := open(t, domain.RunRunning)
	step := func(status domain.StepStatus) domain.Step {
		return domain.Step{Name: "build", Status: status, StartedAt: t0, FinishedAt: t0.Add(time.Second)}
	}
	mustNil(t, run.ChangeStep(step(domain.StepUnknown)))
	mustNil(t, run.ChangeStep(step(domain.StepFailed)))
	mustNil(t, run.ChangeStep(step(domain.StepUnknown)))
	if got := run.Steps()[0].Status; got != domain.StepFailed {
		t.Fatalf("step status = %v, want failed", got)
	}
}

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestTheWorkflowOfARunIsReadableWhenAServerProducedItOrTheOperatorRunIsKnown(t *testing.T) {
	cases := map[string]struct {
		snap domain.Snapshot
		want bool
	}{
		"awf serve":                    {domain.Snapshot{ID: "r", Project: "park", Status: domain.RunRunning}, true},
		"states folder":                {domain.Snapshot{ID: "r", Status: domain.RunRunning}, false},
		"operator":                     {domain.Snapshot{ID: "r", Project: "park", FromOperator: true, Status: domain.RunRunning}, false},
		"operator, workflow known":     {domain.Snapshot{ID: "r", Project: "park", FromOperator: true, WorkflowKnown: true, Status: domain.RunRunning}, true},
		"states folder, known ignored": {domain.Snapshot{ID: "r", WorkflowKnown: true, Status: domain.RunRunning}, false},
	}
	for name, c := range cases {
		run, err := domain.Open(c.snap)
		if err != nil || run.WorkflowReadable() != c.want {
			t.Errorf("%s: readable %v, err %v", name, run != nil && run.WorkflowReadable(), err)
		}
	}
}

func TestTheKnowledgeOfAnOperatorWorkflowFollowsTheLatestSnapshot(t *testing.T) {
	snap := domain.Snapshot{ID: "r", Project: "park", FromOperator: true, WorkflowKnown: true, Status: domain.RunRunning}
	run, err := domain.Open(snap)
	if err != nil || !run.WorkflowReadable() {
		t.Fatalf("readable %v, err %v", run != nil && run.WorkflowReadable(), err)
	}

	// The file of the workflow is gone at the next synchronization.
	snap.WorkflowKnown = false
	if err := run.Sync(snap); err != nil {
		t.Fatal(err)
	}
	if run.WorkflowReadable() {
		t.Error("the workflow is still readable after the file disappeared")
	}

	// And back.
	snap.WorkflowKnown = true
	if err := run.Sync(snap); err != nil {
		t.Fatal(err)
	}
	if !run.WorkflowReadable() {
		t.Error("the workflow is not readable again once the file is back")
	}
}

// The operator drops the stack of a run when it ends, and its warnings with it: the run keeps the last ones it was given.
func TestARunKeepsTheWarningsOfItsStackOnceTheOperatorNoLongerSendsThem(t *testing.T) {
	warning := domain.StackWarning{Service: "db", Feature: "published_port", Reason: "r"}
	r, err := domain.Open(domain.Snapshot{ID: "r1", Status: domain.RunPending, FromOperator: true, Warnings: []domain.StackWarning{warning}})
	if err != nil {
		t.Fatal(err)
	}
	failure := &domain.Failure{Reason: "WorkspaceCloneFailed", Message: "m"}
	if err := r.Sync(domain.Snapshot{ID: "r1", Status: domain.RunFailed, FromOperator: true, Failure: failure}); err != nil {
		t.Fatal(err)
	}
	if got := r.Warnings(); len(got) != 1 || got[0] != warning {
		t.Errorf("warnings = %+v", got)
	}
	if got := r.Failure(); got == nil || *got != *failure {
		t.Errorf("failure = %+v", got)
	}
}

// The operator reports how awf ended, what the run spent and what its emitters lost: the run keeps the latest report.
func TestARunKeepsTheReportOfTheOperator(t *testing.T) {
	r, err := domain.Open(domain.Snapshot{ID: "r1", Status: domain.RunRunning, FromOperator: true, Usage: &domain.Usage{Total: 10}})
	if err != nil {
		t.Fatal(err)
	}
	code := 1
	usage := &domain.Usage{Total: 1200, Input: 800, Output: 300, Cache: 100, BreakdownKnown: true}
	if err := r.Sync(domain.Snapshot{ID: "r1", Status: domain.RunFailed, FromOperator: true, ExitCode: &code, Usage: usage, LostMessages: map[string]int{"agent": 2}}); err != nil {
		t.Fatal(err)
	}
	if got := r.ExitCode(); got == nil || *got != 1 {
		t.Errorf("exit code = %v", got)
	}
	if got := r.Usage(); got == nil || *got != *usage {
		t.Errorf("usage = %+v", got)
	}
	if got := r.LostMessages(); got["agent"] != 2 {
		t.Errorf("lost = %+v", got)
	}
}

// Spec usage-collection, « Reservation kept after the end »: a later snapshot without reservation nor tokens by model
// leaves the ones the run already holds, and the accessors give copies.
func TestReservedAndUsageByModelSurviveAnUpdate(t *testing.T) {
	models := []domain.ModelUsage{
		{Model: "claude-haiku-5-5", Usage: domain.Usage{Total: 40}},
		{Model: "claude-sonnet-5-5", Usage: domain.Usage{Total: 300, Input: 200, Output: 80, Cache: 20, BreakdownKnown: true}},
	}
	reserved := domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}
	r, err := domain.Open(domain.Snapshot{ID: "r1", Status: domain.RunRunning, FromOperator: true, UsageByModel: models, Reserved: &reserved})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.UsageByModel(); !slices.Equal(got, models) {
		t.Errorf("usage by model at open = %+v", got)
	}
	if got := r.Reserved(); got == nil || *got != reserved {
		t.Errorf("reserved at open = %+v", got)
	}
	if err := r.Sync(domain.Snapshot{ID: "r1", Status: domain.RunCompleted, FromOperator: true, FinishedAt: t0}); err != nil {
		t.Fatal(err)
	}
	got := r.UsageByModel()
	if !slices.Equal(got, models) {
		t.Fatalf("usage by model after the update = %+v", got)
	}
	res := r.Reserved()
	if res == nil || *res != reserved {
		t.Fatalf("reserved after the update = %+v", res)
	}
	got[0].Model, res.CPUMilli = "changed", 1
	if r.UsageByModel()[0].Model != "claude-haiku-5-5" || r.Reserved().CPUMilli != 1000 {
		t.Error("the accessors give the state of the run, not a copy")
	}
}
