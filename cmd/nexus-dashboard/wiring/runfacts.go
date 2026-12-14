package wiring

import (
	"context"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	runsapp "github.com/gplanchat/susan/internal/runs/application"
	rundomain "github.com/gplanchat/susan/internal/runs/domain"
)

// RunFacts gives the projects context the runs the dashboard lists, from the runs read from the operator at each poll: the
// board and the clients read them without calling the operator for each item. A failed run carries its failed step and
// its failure outside awf, from which the board builds the cause shown on a card. An active run carries the step it runs
// and how many ended; Workflows, when set, gives the total of steps from the definition of its workflow.
type RunFacts struct {
	Repo      runsapp.RunRepository
	Workflows runsapp.WorkflowSource
	// Read says whether the runs of the operator were read once; nil counts as read. Before that read, an unlisted run is
	// unknown, not missing.
	Read func() bool
}

// RunsNotReadError means the runs of the operator have not been read once since the dashboard started: a run cannot be
// told missing yet.
type RunsNotReadError struct{}

func (*RunsNotReadError) Error() string {
	return "The runs of the operator have not been read yet since the dashboard started."
}

func (r RunFacts) Run(ctx context.Context, id projdomain.RunID) (projapp.RunFact, bool, error) {
	run, found, err := r.Repo.Find(ctx, rundomain.RunID(id))
	if err != nil {
		return projapp.RunFact{}, false, err
	}
	if !found {
		if r.Read != nil && !r.Read() {
			return projapp.RunFact{}, false, &RunsNotReadError{}
		}
		return projapp.RunFact{}, false, nil
	}
	fact := projapp.RunFact{Status: string(run.Status()), StartedAt: run.StartedAt(), FinishedAt: run.FinishedAt(), Workflow: run.Workflow()}
	if step, failed := run.FailedStep(); failed {
		fact.FailedStep, fact.FailedOutput = step.Name, step.Output
	}
	if f := run.Failure(); f != nil {
		fact.FailureReason, fact.FailureMessage = f.Reason, f.Message
	}
	if !run.Status().IsTerminal() {
		r.progress(ctx, run, &fact)
	}
	return fact, true, nil
}

// progress writes the step an active run runs, the steps that ended, and the total of steps of its workflow, counted like
// the steps that ended: the steps of the definition that are not terminal. The total stays 0 when the definition is not held.
func (r RunFacts) progress(ctx context.Context, run *rundomain.Run, fact *projapp.RunFact) {
	var counted map[string]bool
	if r.Workflows != nil && run.WorkflowReadable() {
		// ponytail: a definition that cannot be read leaves the total unknown; the run page says why when it is opened.
		if def, err := r.Workflows.Definition(ctx, run.Project(), run.Workflow()); err == nil {
			counted = map[string]bool{}
			for _, step := range def.Steps {
				if name, _ := step["name"].(string); name != "" && step["type"] != "terminal" {
					counted[name] = true
				}
			}
			fact.StepsTotal = len(counted)
		}
	}
	for _, step := range run.Steps() {
		if counted != nil && !counted[step.Name] {
			continue
		}
		switch {
		case step.Status == rundomain.StepRunning:
			fact.CurrentStep = step.Name
		case step.Status.IsTerminal():
			fact.StepsDone++
		}
	}
	if fact.StepsTotal > 0 {
		fact.StepsDone = min(fact.StepsDone, fact.StepsTotal)
	}
}

var _ projapp.RunStatuses = RunFacts{}
