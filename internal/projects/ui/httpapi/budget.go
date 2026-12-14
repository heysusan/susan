package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gplanchat/susan/internal/projects/application"
)

// ListBudgets returns the budget of every project, each entry as the operator gave it.
func (s *Server) ListBudgets(ctx context.Context, _ ListBudgetsRequestObject) (ListBudgetsResponseObject, error) {
	entries, err := s.svc.ListBudgets(ctx)
	if err != nil {
		return nil, err
	}
	out := BudgetList{Budgets: make([]BudgetEntry, 0, len(entries))}
	for _, e := range entries {
		entry := BudgetEntry{Project: e.Project}
		if e.Reading != nil {
			r := budgetOf(*e.Reading)
			entry.Reading = &r
		}
		if e.Refusal != nil {
			entry.Error = &struct {
				Code  string `json:"code"`
				Hint  string `json:"hint"`
				Title string `json:"title"`
			}{Code: e.Refusal.Code, Hint: e.Refusal.Hint, Title: e.Refusal.Title}
		}
		out.Budgets = append(out.Budgets, entry)
	}
	return ListBudgets200JSONResponse(out), nil
}

func (s *Server) GetBudget(ctx context.Context, req GetBudgetRequestObject) (GetBudgetResponseObject, error) {
	r, err := s.svc.Budget(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	return GetBudget200JSONResponse(budgetOf(r)), nil
}

// budgetAuthor is the author of a budget write when Author names nobody (design D8): Solo, the sign-in off, or no
// identity in its headers. An author sent in the body is always ignored.
const budgetAuthor = "local"

// SetBudget sends the new caps to the operator with the author that Author names, the signed-in person, or budgetAuthor.
func (s *Server) SetBudget(ctx context.Context, req SetBudgetRequestObject) (SetBudgetResponseObject, error) {
	if req.Body == nil || negative(req.Body.Tokens) || negative(req.Body.EurosMicros) {
		return nil, &invalidBodyError{}
	}
	u := application.CapsUpdate{Tokens: unsigned(req.Body.Tokens), EurosMicros: unsigned(req.Body.EurosMicros)}
	author := budgetAuthor
	if r, _ := ctx.Value(requestKey{}).(*http.Request); r != nil && s.Author != nil {
		if a := s.Author(r); a != nil && a.Name != "" {
			author = a.Name
		}
	}
	r, err := s.svc.SetCaps(ctx, req.Name, u, author)
	if err != nil {
		return nil, err
	}
	return SetBudget200JSONResponse(budgetOf(r)), nil
}

func budgetOf(r application.BudgetReading) BudgetReading {
	out := BudgetReading{
		Project: r.Project, MonthEnd: r.MonthEnd, Tokens: capOf(r.Tokens), Euros: capOf(r.Euros),
		CancelledRuns: append([]string{}, r.CancelledRuns...), History: make([]CapChange, len(r.History)),
	}
	for k, c := range r.History {
		out.History[k] = CapChange{At: c.At, Author: c.Author, Kind: CapChangeKind(c.Kind), Old: signed(c.Old), New: signed(c.New)}
	}
	return out
}

func capOf(c application.CapReading) CapReading {
	return CapReading{Spent: int64(c.Spent), Cap: signed(c.Cap), Remaining: c.Remaining, Share: c.Share, State: CapReadingState(c.State)}
}

func negative(n *int64) bool { return n != nil && *n < 0 }

func unsigned(n *int64) *uint64 {
	if n == nil {
		return nil
	}
	v := uint64(*n)
	return &v
}

func signed(n *uint64) *int64 {
	if n == nil {
		return nil
	}
	v := int64(*n)
	return &v
}

// budgetProblem maps a refusal of the operator on a budget route: the codes the contract names keep the status of the
// operator, any other code answers 502 operator_refused. Every case carries the refusal.
func budgetProblem(refused *application.BudgetRefusedError) Problem {
	var (
		code string
		r    application.OperatorRefusal
	)
	if errors.As(refused, &r) {
		code, _, _ = r.Refusal()
	}
	var p Problem
	switch code {
	case "project_unknown":
		p = problem(refused.Status, "project-unknown", "Unknown project", ProblemCodeProjectUnknown,
			"The operator serves no project of this name. Check the name in the address.")
	case "budget_invalid":
		p = problem(refused.Status, "budget-invalid", "Cap refused", ProblemCodeBudgetInvalid,
			"The operator answered budget_invalid for this budget. The refusal gives the reason and the next step.")
	case "budget_unreadable":
		p = problem(refused.Status, "budget-unreadable", "Spend unreadable", ProblemCodeBudgetUnreadable,
			"The operator cannot read the spend of this project. The refusal gives the reason and the next step.")
	default:
		p = problem(http.StatusBadGateway, "operator-refused", "Operator refused", ProblemCodeOperatorRefused,
			"The operator answered this budget request with an error. The refusal gives its code and the next step.")
	}
	withRefusal(&p, refused)
	return p
}
