package wiring_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	runsapp "github.com/gplanchat/susan/internal/runs/application"
	rundomain "github.com/gplanchat/susan/internal/runs/domain"
	runmemory "github.com/gplanchat/susan/internal/runs/infrastructure/memory"
)

func TestRunFactsReadsARunTheDashboardLists(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	repo := runmemory.NewRepository()
	run, err := rundomain.Open(rundomain.Snapshot{
		ID: "run-1", Project: "susan", Workflow: "openspec-tdd/flow-apply", Status: rundomain.RunFailed,
		StartedAt: start, FinishedAt: start.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, run); err != nil {
		t.Fatal(err)
	}
	facts := wiring.RunFacts{Repo: repo}

	got, found, err := facts.Run(ctx, "run-1")
	if err != nil || !found {
		t.Fatalf("found %v, error %v", found, err)
	}
	if want := (projapp.RunFact{Status: "failed", StartedAt: start, FinishedAt: start.Add(time.Hour), Workflow: "openspec-tdd/flow-apply"}); got != want {
		t.Errorf("fact %+v, want %+v", got, want)
	}
	if _, found, err := facts.Run(ctx, "run-x"); found || err != nil {
		t.Errorf("unknown run: found %v, error %v", found, err)
	}
}

func TestRunFactsCarryTheFailedStepAndTheFailureOfARun(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	repo := runmemory.NewRepository()
	run, err := rundomain.Open(rundomain.Snapshot{
		ID: "run-2", Project: "susan", Workflow: "openspec-tdd/flow-apply", Status: rundomain.RunFailed, StartedAt: start, FinishedAt: start.Add(time.Hour),
		Steps: []rundomain.Step{
			{Name: "init", Status: rundomain.StepCompleted, StartedAt: start, FinishedAt: start},
			{Name: "apply", Status: rundomain.StepFailed, StartedAt: start, FinishedAt: start, Output: "boom"},
		},
		Failure: &rundomain.Failure{Reason: "BranchPushRejected", Message: "the push of change/x was rejected"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, run); err != nil {
		t.Fatal(err)
	}

	got, _, err := wiring.RunFacts{Repo: repo}.Run(ctx, "run-2")
	if err != nil {
		t.Fatal(err)
	}
	want := projapp.RunFact{
		Status: "failed", StartedAt: start, FinishedAt: start.Add(time.Hour), Workflow: "openspec-tdd/flow-apply", FailedStep: "apply", FailedOutput: "boom",
		FailureReason: "BranchPushRejected", FailureMessage: "the push of change/x was rejected",
	}
	if got != want {
		t.Errorf("fact %+v, want %+v", got, want)
	}
}

// definitions is a WorkflowSource that holds the steps of each workflow; another workflow is not found.
type definitions map[string][]map[string]any

func (d definitions) Definition(_ context.Context, _, workflow string) (runsapp.WorkflowDefinition, error) {
	steps, ok := d[workflow]
	if !ok {
		return runsapp.WorkflowDefinition{}, &runsapp.WorkflowNotFoundError{Workflow: workflow}
	}
	return runsapp.WorkflowDefinition{Name: workflow, Steps: steps}, nil
}

func activeRun(t *testing.T, repo *runmemory.Repository, id, workflow string, steps []rundomain.Step) {
	t.Helper()
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	run, err := rundomain.Open(rundomain.Snapshot{
		ID: rundomain.RunID(id), Project: "susan", FromOperator: true, WorkflowKnown: true, Workflow: workflow,
		Status: rundomain.RunRunning, StartedAt: start, Steps: steps,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), run); err != nil {
		t.Fatal(err)
	}
}

func TestRunFactsGiveTheStepOfAnActiveRunAndItsTotalFromTheDefinition(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	repo := runmemory.NewRepository()
	steps := []rundomain.Step{
		{Name: "init", Status: rundomain.StepCompleted, StartedAt: at, FinishedAt: at},
		{Name: "plan", Status: rundomain.StepCompleted, StartedAt: at, FinishedAt: at},
		{Name: "test", Status: rundomain.StepRunning, StartedAt: at},
	}
	activeRun(t, repo, "run-1", "openspec-tdd/flow-apply", steps)
	activeRun(t, repo, "run-2", "openspec-tdd/gone", steps)
	facts := wiring.RunFacts{Repo: repo, Workflows: definitions{"openspec-tdd/flow-apply": {
		{"name": "init", "type": "step"}, {"name": "plan", "type": "step"}, {"name": "test", "type": "step"},
		{"name": "review", "type": "step"}, {"name": "done", "type": "terminal"}, {"name": "error", "type": "terminal"},
	}}}

	got, _, err := facts.Run(ctx, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Workflow != "openspec-tdd/flow-apply" || got.CurrentStep != "test" || got.StepsDone != 2 || got.StepsTotal != 4 {
		t.Errorf("fact %+v, want step test, 2 done of 4 (terminal steps not counted)", got)
	}
	got, _, err = facts.Run(ctx, "run-2")
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentStep != "test" || got.StepsDone != 2 || got.StepsTotal != 0 {
		t.Errorf("fact %+v, want step test, 2 done, total unknown (0)", got)
	}
}

// Right after a restart, before the runs of the operator are read once, an unlisted run is not « introuvable »: the read
// fails with RunsNotReadError, and the card shows the failure instead of a run that does not exist.
func TestRunFactsBeforeTheRunsAreReadOnce(t *testing.T) {
	ctx := context.Background()
	read := false
	facts := wiring.RunFacts{Repo: runmemory.NewRepository(), Read: func() bool { return read }}

	_, found, err := facts.Run(ctx, "run-1")
	var notRead *wiring.RunsNotReadError
	if found || !errors.As(err, &notRead) {
		t.Errorf("before the first read: found %v, error %v, want a RunsNotReadError", found, err)
	}

	read = true
	if _, found, err := facts.Run(ctx, "run-1"); found || err != nil {
		t.Errorf("after the first read: found %v, error %v, want not found", found, err)
	}
}
