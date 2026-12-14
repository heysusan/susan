package application_test

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/portcontract"
)

// memBudgets is the memory BudgetStore of the application tests. It keeps snapshots, so that a caller never shares a
// budget with the store. When fail is set, every method returns it.
type memBudgets struct {
	mu    sync.Mutex
	saved map[domain.ProjectID]domain.BudgetSnapshot
	fail  error
}

var _ application.BudgetStore = (*memBudgets)(nil)

func newBudgets() *memBudgets {
	return &memBudgets{saved: map[domain.ProjectID]domain.BudgetSnapshot{}}
}

func (m *memBudgets) Get(_ context.Context, project domain.ProjectID) (*domain.Budget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	s, ok := m.saved[project]
	if !ok {
		return domain.NewBudget(project), nil
	}
	return domain.RestoreBudget(s)
}

func (m *memBudgets) Save(_ context.Context, b *domain.Budget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.saved[b.Project()] = b.Snapshot()
	return nil
}

func (m *memBudgets) All(context.Context) ([]*domain.Budget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	projects := make([]domain.ProjectID, 0, len(m.saved))
	for p := range m.saved {
		projects = append(projects, p)
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i] < projects[j] })
	out := make([]*domain.Budget, 0, len(projects))
	for _, p := range projects {
		b, err := domain.RestoreBudget(m.saved[p])
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func TestTheMemoryBudgetStoreHonoursTheContract(t *testing.T) {
	for _, c := range portcontract.CasesFor(portcontract.Budgets) {
		t.Run(c.Name, func(t *testing.T) {
			c.Run(t, portcontract.Subject{Budgets: newBudgets(), Served: "proj-a", Unserved: "proj-off"})
		})
	}
}

// fakeSpending gives a set spend, or a set error, per project, and counts its calls.
type fakeSpending struct {
	mu     sync.Mutex
	spends map[domain.ProjectID]domain.Spend
	fails  map[domain.ProjectID]error
	calls  int
}

var _ application.Spending = (*fakeSpending)(nil)

func newSpending() *fakeSpending {
	return &fakeSpending{spends: map[domain.ProjectID]domain.Spend{}, fails: map[domain.ProjectID]error{}}
}

func (f *fakeSpending) MonthSpend(_ context.Context, project domain.ProjectID, _ domain.Month, _ time.Time) (domain.Spend, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if err := f.fails[project]; err != nil {
		return domain.Spend{}, err
	}
	return f.spends[project], nil
}

func (f *fakeSpending) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}
