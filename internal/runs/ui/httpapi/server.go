// Package httpapi is the driving adapter that serves api/openapi.yaml.
// api.gen.go is generated from that contract (see generate.go); this file only translates.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/domain"
)

const (
	defaultLimit = 50
	maxLimit     = 200
	problemBase  = "https://nexus-dashboard.example/problems/"
)

// SourceReader tells whether the workflow source can be read.
type SourceReader interface {
	Status() application.SourceStatus
}

type Server struct {
	list     *application.ListRuns
	get      *application.GetRun
	workflow *application.GetRunWorkflow
	source   SourceReader
	now      func() time.Time
	log      *slog.Logger
}

func NewServer(list *application.ListRuns, get *application.GetRun, workflow *application.GetRunWorkflow, source SourceReader, now func() time.Time, log *slog.Logger) *Server {
	return &Server{list: list, get: get, workflow: workflow, source: source, now: now, log: log}
}

// Handler serves the routes of the contract, at the root.
func (s *Server) Handler() http.Handler {
	strict := NewStrictHandlerWithOptions(s, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  func(w http.ResponseWriter, _ *http.Request, _ error) { writeProblem(w, invalidRequest()) },
		ResponseErrorHandlerFunc: s.internalError,
	})
	return HandlerWithOptions(strict, StdHTTPServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, _ error) {
			writeProblem(w, invalidRequest())
		},
	})
}

func (s *Server) ListRuns(ctx context.Context, req ListRunsRequestObject) (ListRunsResponseObject, error) {
	q := application.RunQuery{Limit: defaultLimit}
	{
		p := req.Params
		if p.Status != nil {
			if !p.Status.Valid() {
				return ListRuns400ApplicationProblemPlusJSONResponse{InvalidRequestApplicationProblemPlusJSONResponse(invalidRequest())}, nil
			}
			status := domain.RunStatus(*p.Status)
			q.Status = &status
		}
		if p.Workflow != nil {
			q.Workflow = *p.Workflow
		}
		if p.Project != nil {
			q.Project = *p.Project
		}
		if p.Limit != nil {
			if *p.Limit < 1 || *p.Limit > maxLimit {
				return ListRuns400ApplicationProblemPlusJSONResponse{InvalidRequestApplicationProblemPlusJSONResponse(invalidRequest())}, nil
			}
			q.Limit = *p.Limit
		}
		if p.Offset != nil {
			if *p.Offset < 0 {
				return ListRuns400ApplicationProblemPlusJSONResponse{InvalidRequestApplicationProblemPlusJSONResponse(invalidRequest())}, nil
			}
			q.Offset = *p.Offset
		}
	}

	page, err := s.list.Execute(ctx, q)
	if err != nil {
		return nil, err
	}
	now := s.now()
	items := make([]RunSummary, 0, len(page.Runs))
	for _, r := range page.Runs {
		items = append(items, summary(r, now))
	}
	return ListRuns200JSONResponse(RunPage{Items: items, Total: page.Total, Limit: q.Limit, Offset: q.Offset}), nil
}

func (s *Server) GetRun(ctx context.Context, req GetRunRequestObject) (GetRunResponseObject, error) {
	run, err := s.get.Execute(ctx, domain.RunID(req.Id))
	var notFound *application.RunNotFoundError
	if errors.As(err, &notFound) {
		return GetRun404ApplicationProblemPlusJSONResponse(Problem{
			Type: problemBase + "run-not-found", Title: "Run not found", Status: http.StatusNotFound,
			Code: ProblemCodeRunNotFound, Detail: ptr("No run has this identifier. List the available runs with GET /runs."),
		}), nil
	}
	if err != nil {
		return nil, err
	}
	sum := summary(run, s.now())
	steps := make([]Step, 0, len(run.Steps()))
	for _, st := range run.Steps() {
		steps = append(steps, Step{Name: st.Name, Status: StepStatus(st.Status), StartedAt: optional(st.StartedAt), FinishedAt: optional(st.FinishedAt), Output: optionalText(st.Output)})
	}
	detail := RunDetail{
		Id: sum.Id, Workflow: sum.Workflow, Project: sum.Project, WorkflowReadable: sum.WorkflowReadable, Status: sum.Status, StartedAt: sum.StartedAt,
		FinishedAt: sum.FinishedAt, DurationMs: sum.DurationMs, CancellationCause: sum.CancellationCause, Steps: steps,
	}
	if ws := run.Warnings(); len(ws) > 0 {
		list := make([]StackWarning, 0, len(ws))
		for _, w := range ws {
			list = append(list, StackWarning{Service: w.Service, Feature: w.Feature, Reason: w.Reason, Detail: optionalText(w.Detail)})
		}
		detail.Warnings = &list
	}
	if f := run.Failure(); f != nil {
		detail.Failure = &RunFailure{Reason: f.Reason, Message: f.Message}
	}
	if p := run.Push(); p != nil {
		detail.Push = &RunPush{Status: RunPushStatus(p.Status), Branch: optionalText(p.Branch), Commit: optionalText(p.Commit), Message: optionalText(p.Message)}
	}
	detail.ExitCode = run.ExitCode()
	if u := run.Usage(); u != nil {
		detail.Usage = &RunUsage{Total: u.Total}
		if u.BreakdownKnown {
			detail.Usage.Input, detail.Usage.Output, detail.Usage.Cache = &u.Input, &u.Output, &u.Cache
		}
	}
	if lost := run.LostMessages(); len(lost) > 0 {
		detail.LostMessages = &lost
	}
	detail.RequestedAt = optional(run.RequestedAt())
	if res := run.Resumes(); res != nil {
		detail.Resumes = &struct {
			From string `json:"from"`
			Run  string `json:"run"`
		}{From: res.From, Run: string(res.Run)}
	}
	next, err := s.get.ResumedBy(ctx, run.ID())
	if err != nil {
		return nil, err
	}
	if next != nil {
		detail.ResumedBy = &struct {
			RequestedAt *time.Time `json:"requestedAt,omitempty"`
			Run         string     `json:"run"`
		}{RequestedAt: optional(next.RequestedAt()), Run: string(next.ID())}
	}
	return GetRun200JSONResponse(detail), nil
}

func (s *Server) GetRunWorkflow(ctx context.Context, req GetRunWorkflowRequestObject) (GetRunWorkflowResponseObject, error) {
	result, err := s.workflow.Execute(ctx, domain.RunID(req.Id))
	var (
		noRun      *application.RunNotFoundError
		noWorkflow *application.WorkflowNotFoundError
		noServer   *application.RunHasNoServerError
		unknown    *application.ServerNotRegisteredError
		down       *application.WorkflowSourceUnavailableError
	)
	switch {
	case errors.As(err, &noRun):
		return GetRunWorkflow404ApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, "run-not-found", "Run not found", ProblemCodeRunNotFound,
			"No run has this identifier. List the available runs with GET /runs.")), nil
	case errors.As(err, &noWorkflow):
		return GetRunWorkflow404ApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, "workflow-not-found", "Workflow not found", ProblemCodeWorkflowNotFound,
			"The server of the run does not know this workflow now: it was renamed or deleted since the run.")), nil
	case errors.As(err, &noServer):
		if noServer.FromOperator {
			return GetRunWorkflow409ApplicationProblemPlusJSONResponse(problem(http.StatusConflict, "run-has-no-server", "Run without a server", ProblemCodeRunHasNoServer,
				"The run comes from the workflow operator, which keeps no workflow definition, and the dashboard does not hold the file of this workflow: add the folder that holds it to the workflow folders of the dashboard (NEXUS_DASHBOARD_WORKFLOW_DIRS).")), nil
		}
		return GetRunWorkflow409ApplicationProblemPlusJSONResponse(problem(http.StatusConflict, "run-has-no-server", "Run without a server", ProblemCodeRunHasNoServer,
			"The run does not come from a registered awf serve server: it was read from the states folder only, so there is no server to ask for its workflow.")), nil
	case errors.As(err, &unknown):
		return GetRunWorkflow409ApplicationProblemPlusJSONResponse(problem(http.StatusConflict, "server-not-registered", "Server not registered", ProblemCodeServerNotRegistered,
			"The server that produced the run is not registered any more. Register it again to read the workflow.")), nil
	case errors.As(err, &down):
		s.log.WarnContext(ctx, "the server of a run could not be read", "run", req.Id, "project", down.Project, "error", err, "cause", rootCause(err))
		return GetRunWorkflow502ApplicationProblemPlusJSONResponse(problem(http.StatusBadGateway, "server-unreachable", "Server unreachable", ProblemCodeServerUnreachable,
			"The server of the run did not answer, or did not answer like awf serve. Check that it is running, then retry.")), nil
	case err != nil:
		return nil, err
	}

	steps := make([]WorkflowDefinition_Steps_Item, 0, len(result.Definition.Steps))
	for _, step := range result.Definition.Steps {
		item := WorkflowDefinition_Steps_Item{Name: fmt.Sprint(step["name"]), Type: fmt.Sprint(step["type"]), AdditionalProperties: map[string]interface{}{}}
		for k, v := range step {
			if k != "name" && k != "type" {
				item.AdditionalProperties[k] = v
			}
		}
		steps = append(steps, item)
	}
	inputs := result.Definition.Inputs
	if inputs == nil {
		inputs = []map[string]any{}
	}
	omitted := result.Definition.OmittedFields
	if omitted == nil {
		omitted = []string{}
	}
	states := make([]WorkflowStepState, 0, len(result.Run.Steps()))
	for _, st := range result.Run.Steps() {
		states = append(states, WorkflowStepState{Name: st.Name, Status: StepStatus(st.Status)})
	}
	return GetRunWorkflow200JSONResponse(RunWorkflow{
		Project: result.Run.Project(), Workflow: result.Run.Workflow(), RetrievedAt: result.Definition.RetrievedAt,
		Definition: WorkflowDefinition{
			Name: result.Definition.Name, Version: result.Definition.Version, Description: result.Definition.Description,
			Inputs: inputs, Initial: result.Definition.Initial, Steps: steps,
		},
		OmittedFields: omitted, StepStates: states,
	}), nil
}

func (s *Server) GetSource(_ context.Context, _ GetSourceRequestObject) (GetSourceResponseObject, error) {
	st := s.source.Status()
	state := SourceStateUnavailable
	if st.Available {
		state = SourceStateAvailable
	}
	sources := make([]SourceEntry, 0, len(st.Sources))
	for _, e := range st.Sources {
		sources = append(sources, SourceEntry{Name: SourceEntryName(e.Name), State: SourceEntryState(e.State), LastSyncAt: optional(e.LastSyncAt)})
	}
	return GetSource200JSONResponse(Source{State: state, LastSyncAt: optional(st.LastSyncAt), Sources: sources}), nil
}

// Failures that no handler expected end here, the one place they are logged and turned into a response.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	writeProblem(w, Problem{
		Type: problemBase + "internal-error", Title: "Internal error", Status: http.StatusInternalServerError,
		Code: ProblemCodeInternalError, Detail: ptr("The server could not process the request. Retry in a few moments; if it keeps failing, check the server logs."),
	})
}

func summary(r *domain.Run, now time.Time) RunSummary {
	return RunSummary{
		Id: string(r.ID()), Workflow: r.Workflow(), Project: optionalString(r.Project()), Status: RunStatus(r.Status()), WorkflowReadable: r.WorkflowReadable(),
		StartedAt: r.StartedAt(), FinishedAt: optional(r.FinishedAt()), DurationMs: int(r.Duration(now).Milliseconds()),
		CancellationCause: cancellationCause(r.CancelCause()),
	}
}

func cancellationCause(c string) *CancellationCause {
	if c == "" {
		return nil
	}
	v := CancellationCause(c)
	return &v
}

func invalidRequest() Problem {
	return Problem{
		Type: problemBase + "invalid-request", Title: "Invalid request", Status: http.StatusBadRequest,
		Code:   ProblemCodeInvalidRequest,
		Detail: ptr("A query parameter is not valid. status must be pending, running, completed, failed, cancelled, lost or unknown; limit must be between 1 and 200; offset must be 0 or more."),
	}
}

func writeProblem(w http.ResponseWriter, p Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	// The client may have gone; there is nothing left to tell it.
	_ = json.NewEncoder(w).Encode(p)
}

func optional(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func ptr(s string) *string { return &s }

func problem(status int, slug, title string, code ProblemCode, detail string) Problem {
	return Problem{Type: problemBase + slug, Title: title, Status: status, Code: code, Detail: &detail}
}

// rootCause is the deepest error of a chain: the stable messages of the layers say what failed, the root says why.
func rootCause(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
