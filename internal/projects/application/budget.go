package application

import (
	"context"
	"errors"
	"time"
)

// CapReading is the reading of one cap of a project for the current month, as the operator gives it.
type CapReading struct {
	Spent     uint64
	Cap       *uint64
	Remaining int64
	Share     int
	State     string
}

// CapChange is one entry of the history of the cap changes of a project.
type CapChange struct {
	At           time.Time
	Author, Kind string
	Old, New     *uint64
}

// BudgetReading is the budget of a project for the current month, as the dashboard serves it.
type BudgetReading struct {
	Project       string
	MonthEnd      time.Time
	Tokens, Euros CapReading
	CancelledRuns []string
	History       []CapChange
}

// CapsUpdate is a change of the monthly caps: nil unsets a cap; euros are micros.
type CapsUpdate struct {
	Tokens, EurosMicros *uint64
}

// Refusal is what the operator said of the error of a budget: its code, and a title and a hint for the person.
type Refusal struct {
	Code, Title, Hint string
}

// BudgetEntry is one project of the list of the budgets: exactly one of Reading and Refusal is set.
type BudgetEntry struct {
	Project string
	Reading *BudgetReading
	Refusal *Refusal
}

// Budgets is the driven port to the budgets the operator keeps.
type Budgets interface {
	List(ctx context.Context) ([]BudgetEntry, error)
	Get(ctx context.Context, project string) (BudgetReading, error)
	SetCaps(ctx context.Context, project string, u CapsUpdate, author string) (BudgetReading, error)
}

// BudgetRefusedError means the operator refused a budget request. Status is the HTTP status it answered; the refusal is
// chained, so errors.As finds its OperatorRefusal.
type BudgetRefusedError struct {
	Status int
	Err    error
}

func (*BudgetRefusedError) Error() string {
	return "The operator refused the budget request: see the cause."
}
func (e *BudgetRefusedError) Unwrap() error { return e.Err }

// budgetFailure turns a failure of the Budgets port into *BudgetRefusedError for a refusal of the operator, and into
// *StorageError otherwise.
func budgetFailure(op string, err error) error {
	var refusal interface {
		OperatorRefusal
		Status() int
	} // ponytail: Status stays out of OperatorRefusal while the httpapi fakes lack it
	if errors.As(err, &refusal) {
		return &BudgetRefusedError{Status: refusal.Status(), Err: err}
	}
	return &StorageError{Op: op, Err: err}
}

// ListBudgets reads the budgets of every project the operator serves. An entry the operator could not read keeps its
// Refusal.
func (s *Service) ListBudgets(ctx context.Context) ([]BudgetEntry, error) {
	if s.Budgets == nil {
		return nil, &NotConfiguredError{Port: "Budgets"}
	}
	entries, err := s.Budgets.List(ctx)
	if err != nil {
		return nil, budgetFailure("ListBudgets", err)
	}
	return entries, nil
}

// Budget reads the budget of one project.
func (s *Service) Budget(ctx context.Context, project string) (BudgetReading, error) {
	if s.Budgets == nil {
		return BudgetReading{}, &NotConfiguredError{Port: "Budgets"}
	}
	r, err := s.Budgets.Get(ctx, project)
	if err != nil {
		return BudgetReading{}, budgetFailure("Budget", err)
	}
	return r, nil
}

// SetCaps changes the monthly caps of a project in the name of author.
func (s *Service) SetCaps(ctx context.Context, project string, u CapsUpdate, author string) (BudgetReading, error) {
	if s.Budgets == nil {
		return BudgetReading{}, &NotConfiguredError{Port: "Budgets"}
	}
	r, err := s.Budgets.SetCaps(ctx, project, u, author)
	if err != nil {
		return BudgetReading{}, budgetFailure("SetCaps", err)
	}
	return r, nil
}
