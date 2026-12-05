package application

import (
	"context"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

// WorkflowDefinition is the workflow of a run, in the shape of the YAML its author writes: the fields have the names
// and the values an editor shows (`on_success`, `type: step`, durations as text). It is what the source says the
// workflow is now, which may differ from what ran.
type WorkflowDefinition struct {
	Name        string
	Version     string
	Description string
	Inputs      []map[string]any
	Initial     string
	// Steps follow the flow from the initial step, then the steps no link reaches, by name. Each has at least a
	// `name` and a `type`.
	Steps []map[string]any
	// OmittedFields names the advanced fields (hooks, capture…) that the definition has and this one leaves out.
	OmittedFields []string
	RetrievedAt   time.Time
}

// WorkflowSource is the driven port that reads the definition of a workflow from the server that ran it.
// It returns *ServerNotRegisteredError, *WorkflowNotFoundError or *WorkflowSourceUnavailableError. It never returns
// what the server must keep to itself (paths, environment, secrets).
type WorkflowSource interface {
	Definition(ctx context.Context, project, workflow string) (WorkflowDefinition, error)
}

// Messages are stable; the context lives in typed fields.

// RunHasNoServerError means the run was not produced by a registered server: it was read from the states folder only,
// so there is no server to ask for its workflow.
// FromOperator is true when the run has a project but belongs to the operator, which no awf serve server serves.
type RunHasNoServerError struct {
	RunID        domain.RunID
	FromOperator bool
}

func (*RunHasNoServerError) Error() string { return "The run does not come from a registered server." }

// ServerNotRegisteredError means the server that produced the run is not registered any more.
type ServerNotRegisteredError struct{ Project string }

func (*ServerNotRegisteredError) Error() string { return "The server of the run is not registered." }

// WorkflowNotFoundError means the server does not know this workflow now (it was renamed or deleted).
type WorkflowNotFoundError struct{ Project, Workflow string }

func (*WorkflowNotFoundError) Error() string { return "The server does not know this workflow." }

// WorkflowSourceUnavailableError means the server did not answer, or not like an awf serve.
type WorkflowSourceUnavailableError struct {
	Project string
	Cause   error
}

func (*WorkflowSourceUnavailableError) Error() string {
	return "The server of the run could not be read."
}
func (e *WorkflowSourceUnavailableError) Unwrap() error { return e.Cause }

// RunWorkflow is the workflow of a run with the state of the steps the run went through.
type RunWorkflow struct {
	Run        *domain.Run
	Definition WorkflowDefinition
}

// GetRunWorkflow reads the workflow of a run from the server that produced it.
type GetRunWorkflow struct {
	repo   RunRepository
	source WorkflowSource
}

func NewGetRunWorkflow(repo RunRepository, source WorkflowSource) *GetRunWorkflow {
	return &GetRunWorkflow{repo: repo, source: source}
}

// Execute returns *RunNotFoundError, *RunHasNoServerError, or what the source returns.
func (g *GetRunWorkflow) Execute(ctx context.Context, id domain.RunID) (RunWorkflow, error) {
	run, found, err := g.repo.Find(ctx, id)
	if err != nil {
		return RunWorkflow{}, err
	}
	if !found {
		return RunWorkflow{}, &RunNotFoundError{RunID: id}
	}
	if !run.WorkflowReadable() {
		return RunWorkflow{}, &RunHasNoServerError{RunID: id, FromOperator: run.FromOperator()}
	}
	definition, err := g.source.Definition(ctx, run.Project(), run.Workflow())
	if err != nil {
		return RunWorkflow{}, err
	}
	return RunWorkflow{Run: run, Definition: definition}, nil
}
