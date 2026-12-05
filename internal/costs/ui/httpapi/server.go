// Package httpapi is the driving adapter that serves the costs operations of api/openapi.yaml.
// api.gen.go is generated from that contract (see generate.go); this file only translates.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gplanchat/susan/internal/costs/application"
	"github.com/gplanchat/susan/internal/costs/domain"
)

const problemBase = "https://nexus-dashboard.example/problems/"

// Server serves the costs routes.
type Server struct {
	svc *application.Service
	log *slog.Logger
}

func NewServer(svc *application.Service, log *slog.Logger) *Server {
	return &Server{svc: svc, log: log}
}

// Handler serves the routes of the contract, at the root.
func (s *Server) Handler() http.Handler {
	strict := NewStrictHandlerWithOptions(s, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  func(w http.ResponseWriter, _ *http.Request, _ error) { writeProblem(w, invalidRequest()) },
		ResponseErrorHandlerFunc: s.internalError,
	})
	return HandlerWithOptions(strict, StdHTTPServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, _ error) { writeProblem(w, invalidRequest()) },
	})
}

func (s *Server) GetRunCost(ctx context.Context, req GetRunCostRequestObject) (GetRunCostResponseObject, error) {
	c, err := s.svc.Run(ctx, req.Id)
	if _, ok := errors.AsType[*application.RunNotFoundError](err); ok {
		return GetRunCost404ApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, "run-not-found", "Run not found", ProblemCodeRunNotFound,
			"No run has this identifier. List the available runs with GET /runs.")), nil
	}
	if err != nil {
		return nil, err
	}
	b := cost(c)
	return GetRunCost200JSONResponse(RunCost{
		ModelMicros: b.ModelMicros, TotalMicros: b.TotalMicros, Tokens: b.Tokens, UnpricedTokens: b.UnpricedTokens,
		Estimated: b.Estimated, Models: b.Models, Runs: b.Runs,
		Cluster: RunClusterCost{
			Status: b.Cluster.Status, AmountMicros: b.Cluster.AmountMicros, Ongoing: b.Cluster.Ongoing,
			CpuMillicores: c.Cluster.CPUMilli, MemoryBytes: c.Cluster.MemoryBytes, Seconds: c.Cluster.Seconds,
		},
	}), nil
}

func (s *Server) GetItemCost(ctx context.Context, req GetItemCostRequestObject) (GetItemCostResponseObject, error) {
	c, err := s.svc.Item(ctx, req.Id)
	if _, ok := errors.AsType[*application.ItemNotFoundError](err); ok {
		return GetItemCost404ApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, "item-not-found", "Item not found", ProblemCodeItemNotFound,
			"No item has this identifier. List the items of the backlog with GET /items.")), nil
	}
	if err != nil {
		return nil, err
	}
	return GetItemCost200JSONResponse(cost(c)), nil
}

func (s *Server) GetMonthCosts(ctx context.Context, req GetMonthCostsRequestObject) (GetMonthCostsResponseObject, error) {
	// "2006-01" takes exactly four digits then two, 01 to 12: the pattern of the contract.
	month, err := time.Parse("2006-01", req.Month)
	if err != nil {
		return GetMonthCosts400ApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, "invalid-month", "Invalid month", ProblemCodeInvalidMonth,
			"The month must be written as YYYY-MM, for example 2026-11.")), nil
	}
	m, err := s.svc.Month(ctx, month)
	if err != nil {
		return nil, err
	}
	out := MonthCosts{
		Month: m.Month.Format("2006-01"), Total: cost(m.Total), Models: models(m.Models),
		Projects: make([]ProjectCost, 0, len(m.Projects)), Changes: make([]ChangeCost, 0, len(m.Changes)),
	}
	for _, p := range m.Projects {
		out.Projects = append(out.Projects, ProjectCost{Project: p.Project, Cost: cost(p.Cost)})
	}
	for _, c := range m.Changes {
		out.Changes = append(out.Changes, ChangeCost{Change: c.Change, Cost: cost(c.Cost)})
	}
	return GetMonthCosts200JSONResponse(out), nil
}

// Failures that no handler expected end here, the one place they are logged and turned into a response.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err, "cause", rootCause(err))
	writeProblem(w, problem(http.StatusInternalServerError, "internal-error", "Internal error", ProblemCodeInternalError,
		"The costs could not be read. Reload the page in a moment."))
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

func cost(c domain.Cost) Cost {
	return Cost{
		ModelMicros: int64(c.ModelAmount), TotalMicros: int64(c.Total), Tokens: c.Tokens, UnpricedTokens: c.UnpricedTokens,
		Estimated: c.Estimated, Models: models(c.Models), Runs: c.Runs,
		Cluster: ClusterCost{Status: ClusterStatus(c.Cluster.Status), AmountMicros: int64(c.Cluster.Amount), Ongoing: c.Cluster.Ongoing},
	}
}

func models(lines []domain.ModelLine) []ModelCost {
	out := make([]ModelCost, 0, len(lines))
	for _, l := range lines {
		m := ModelCost{Model: l.Model, Label: l.Label, Tokens: l.Tokens, Estimated: l.Estimated}
		if l.Priced {
			amount := int64(l.Amount)
			m.AmountMicros = &amount
		}
		out = append(out, m)
	}
	return out
}

func invalidRequest() Problem {
	return problem(http.StatusBadRequest, "invalid-request", "Invalid request", ProblemCodeInvalidRequest,
		"The request does not match the contract of the costs routes.")
}

func problem(status int, slug, title string, code ProblemCode, detail string) Problem {
	return Problem{Type: problemBase + slug, Title: title, Status: status, Code: code, Detail: &detail}
}

func writeProblem(w http.ResponseWriter, p Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	// The client may have gone; there is nothing left to tell it.
	_ = json.NewEncoder(w).Encode(p)
}
