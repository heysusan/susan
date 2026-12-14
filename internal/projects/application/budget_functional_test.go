package application_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

// fakeBudgets is a Budgets with a set list of entries, a set reading per project and a set error per method.
type fakeBudgets struct {
	entries  []application.BudgetEntry
	readings map[string]application.BudgetReading
	listErr  error
	getErr   error
	setErr   error
}

func (f *fakeBudgets) List(context.Context) ([]application.BudgetEntry, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.entries, nil
}

func (f *fakeBudgets) Get(_ context.Context, project string) (application.BudgetReading, error) {
	if f.getErr != nil {
		return application.BudgetReading{}, f.getErr
	}
	return f.readings[project], nil
}

func (f *fakeBudgets) SetCaps(_ context.Context, project string, _ application.CapsUpdate, _ string) (application.BudgetReading, error) {
	if f.setErr != nil {
		return application.BudgetReading{}, f.setErr
	}
	return f.readings[project], nil
}

func TestBudgetServiceKeepsTheRefusal(t *testing.T) {
	zero := uint64(0)
	calls := map[string]func(*application.Service) error{
		"read": func(s *application.Service) error {
			_, err := s.Budget(context.Background(), "acme")
			return err
		},
		"list": func(s *application.Service) error {
			_, err := s.ListBudgets(context.Background())
			return err
		},
		"write": func(s *application.Service) error {
			_, err := s.SetCaps(context.Background(), "acme", application.CapsUpdate{EurosMicros: &zero}, "")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			refusal := &fakeRefusal{code: "budget_invalid", status: 422}
			svc := &application.Service{Budgets: &fakeBudgets{listErr: refusal, getErr: refusal, setErr: refusal}}

			err := call(svc)

			var refused *application.BudgetRefusedError
			if !errors.As(err, &refused) {
				t.Fatalf("err = %v, want a *BudgetRefusedError", err)
			}
			if refused.Status != 422 {
				t.Errorf("status = %d, want 422", refused.Status)
			}
			var op application.OperatorRefusal
			if !errors.As(err, &op) {
				t.Fatalf("err = %v, want the refusal of the operator chained", err)
			}
			if code, _, _ := op.Refusal(); code != "budget_invalid" {
				t.Errorf("code = %q, want budget_invalid", code)
			}
		})
	}
}

func TestBudgetServiceListKeepsTheUnreadableEntry(t *testing.T) {
	tokens := uint64(1000)
	entries := []application.BudgetEntry{
		{Project: "acme", Refusal: &application.Refusal{Code: "budget_unreadable", Title: "Dépense illisible", Hint: "Réessayez dans un moment."}},
		{Project: "beta", Reading: &application.BudgetReading{Project: "beta", Tokens: application.CapReading{Spent: 10, Cap: &tokens, Remaining: 990, Share: 1, State: "ok"}}},
	}
	svc := &application.Service{Budgets: &fakeBudgets{entries: entries}}

	got, err := svc.ListBudgets(context.Background())

	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !reflect.DeepEqual(got, entries) {
		t.Errorf("entries = %+v, want %+v", got, entries)
	}
}
