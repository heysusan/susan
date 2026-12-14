package portcontract_test

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/portcontract"
)

// empty is an engine whose adapters keep nothing and answer that all is well.
type empty struct{}

func (empty) Find(context.Context, domain.RunID) (*domain.Run, bool, error) { return nil, false, nil }
func (empty) Save(context.Context, *domain.Run) error                       { return nil }
func (empty) Open(context.Context) ([]*domain.Run, error)                   { return nil, nil }
func (empty) All(context.Context) ([]*domain.Run, error)                    { return nil, nil }
func (empty) OfProject(context.Context, domain.ProjectID) ([]*domain.Run, error) {
	return nil, nil
}
func (empty) Put(context.Context, domain.ProjectID, domain.RunID, domain.Inputs) error {
	return nil
}
func (empty) Get(context.Context, domain.ProjectID, domain.RunID) (domain.Inputs, error) {
	return domain.Inputs{}, nil
}
func (empty) Delete(context.Context, domain.ProjectID, domain.RunID) error { return nil }
func (empty) Known(context.Context, domain.ProjectID) (bool, error)        { return false, nil }
func (empty) Start(context.Context, application.StartSpec) error           { return nil }
func (empty) Stop(context.Context, domain.RunID) error                     { return nil }
func (empty) CatchUp(context.Context, domain.ProjectID, domain.RunID) error {
	return nil
}
func (empty) Discard(context.Context, domain.ProjectID, domain.RunID) error { return nil }
func (empty) Journals(context.Context) ([]application.Journal, error)       { return nil, nil }

// emptyBudgets and emptyUsage keep nothing either; their methods All and Save would collide with those of the runs.
type emptyBudgets struct{}

func (emptyBudgets) Get(_ context.Context, project domain.ProjectID) (*domain.Budget, error) {
	return domain.NewBudget(project), nil
}
func (emptyBudgets) Save(context.Context, *domain.Budget) error    { return nil }
func (emptyBudgets) All(context.Context) ([]*domain.Budget, error) { return nil, nil }

type emptyUsage struct{}

func (emptyUsage) Append(context.Context, domain.Consumption) error  { return nil }
func (emptyUsage) All(context.Context) ([]domain.Consumption, error) { return nil, nil }
func (emptyUsage) Between(context.Context, domain.ProjectID, []domain.RunID, time.Time, time.Time) ([]domain.Consumption, error) {
	return nil, nil
}

// recorder notes the failures of a case. Fatalf ends the goroutine of the case, as testing.T does.
type recorder struct {
	mu       sync.Mutex
	failures []string
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}
func (r *recorder) Fatalf(format string, args ...any) {
	r.Errorf(format, args...)
	runtime.Goexit()
}

// The contract is worth something only if it fails against an engine that keeps nothing: every case but the ones that
// check an absence must fail.
func TestTheContractFailsAgainstAnEngineThatKeepsNothing(t *testing.T) {
	e := empty{}
	subject := portcontract.Subject{
		Runs: e, Vault: e, Projects: e, Executor: e, Budgets: emptyBudgets{}, Usage: emptyUsage{}, Served: "proj-a", Unserved: "proj-off",
		Workload: func(portcontract.Reporter, domain.ProjectID, domain.RunID) bool { return false },
	}
	for _, c := range portcontract.Cases() {
		rec := &recorder{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.Run(rec, subject)
		}()
		<-done
		if failed := len(rec.failures) > 0; failed == c.Negative {
			t.Errorf("%q against an empty engine: failures %q", c.Name, rec.failures)
		}
	}
}
