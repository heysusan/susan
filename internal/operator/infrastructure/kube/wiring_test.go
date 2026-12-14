package kube_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

type recordingExecutor struct {
	mu       sync.Mutex
	started  []application.StartSpec
	caughtUp []domain.RunID
}

func (e *recordingExecutor) Start(_ context.Context, spec application.StartSpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.started = append(e.started, spec)
	return nil
}
func (*recordingExecutor) Stop(context.Context, domain.RunID) error { return nil }
func (e *recordingExecutor) CatchUp(_ context.Context, _ domain.ProjectID, id domain.RunID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.caughtUp = append(e.caughtUp, id)
	return nil
}
func (*recordingExecutor) Journals(context.Context) ([]application.Journal, error) {
	return nil, nil
}
func (*recordingExecutor) Discard(context.Context, domain.ProjectID, domain.RunID) error {
	return nil
}

type noChannel struct{}

func (noChannel) Cancel(context.Context, domain.RunID) error { return nil }

type noUsage struct{}

func (noUsage) Append(context.Context, domain.Consumption) error  { return nil }
func (noUsage) All(context.Context) ([]domain.Consumption, error) { return nil, nil }
func (noUsage) Between(context.Context, domain.ProjectID, []domain.RunID, time.Time, time.Time) ([]domain.Consumption, error) {
	return nil, nil
}

type fixedIDs struct{ next []domain.RunID }

func (f *fixedIDs) New() domain.RunID { id := f.next[0]; f.next = f.next[1:]; return id }

// operatorOn wires the operator the way the controller does: the Secrets and the namespaces are read through the API
// reader, never through the client of the manager, which reads from a cache.
func operatorOn(t *testing.T, objects ...client.Object) (*kube.Reconciler, *application.Operator, *recordingExecutor, client.Client) {
	t.Helper()
	api := fake.NewClientBuilder().WithObjects(objects...).WithStatusSubresource(statusOf()).Build()
	// Secrets and namespaces decide whether a run starts: a stale answer would fail it or serve the wrong project.
	writer := interceptor.NewClient(api.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			switch obj.(type) {
			case *corev1.Secret, *corev1.Namespace:
				t.Errorf("a read of %s went through the client of the manager", key)
				return errors.New("read through the client of the manager")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	exec := &recordingExecutor{}
	op, rec := kube.Wire(kube.Cluster{Reader: api, Client: writer}, kube.Parts{
		Config:   application.Config{Limits: domain.Limits{Global: 5, DefaultPerProject: 5}},
		Executor: exec, Channel: noChannel{}, Usage: noUsage{}, IDs: &fixedIDs{next: []domain.RunID{"run-1"}},
		Clock: func() time.Time { return t0 }, Log: nil,
	})
	return rec, op, exec, api
}

func statusOf() client.Object {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(workflowRunKind)
	return obj
}

func projectNamespace(name string) *corev1.Namespace {
	return namespace(name, map[string]string{kube.ProjectLabel: "true"})
}

func TestARunRequestedThroughTheOperatorReachesTheExecutorWithItsInputs(t *testing.T) {
	_, op, exec, api := operatorOn(t, projectNamespace("proj-a"))

	view, err := op.Request(context.Background(), application.RequestRun{
		Project: "proj-a", Workflow: "factory/apply-change", Inputs: domain.NewInputs(map[string]string{"change": "add-login"}),
	})

	mustDo(t, err)
	if view.Run.State() != domain.Starting || len(exec.started) != 1 {
		t.Fatalf("got state %s, %d started", view.Run.State(), len(exec.started))
	}
	if value, _ := exec.started[0].Inputs.Value("change"); value != "add-login" || exec.started[0].Project != "proj-a" {
		t.Errorf("got %+v", exec.started[0])
	}
	var secret corev1.Secret
	mustDo(t, api.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: kube.SecretName("run-1")}, &secret))
	if string(secret.Data["change"]) != "add-login" {
		t.Errorf("the Secret holds %v", secret.Data)
	}
}

func TestAReconcileStartsARunCreatedByKubectl(t *testing.T) {
	secret := &corev1.Secret{}
	secret.Namespace, secret.Name = "proj-a", kube.SecretName("run-1")
	secret.Data = map[string][]byte{"change": []byte("add-login")}
	rec, _, exec, api := operatorOn(t, projectNamespace("proj-a"), secret, stored(t, resource("factory/apply-change", "change")))

	_, err := rec.Reconcile(context.Background(), reconcile.Request{})

	mustDo(t, err)
	if len(exec.started) != 1 || exec.started[0].Run != "run-1" {
		t.Fatalf("got %+v", exec.started)
	}
	run, found, err := newRepo(api).Find(context.Background(), "run-1")
	mustDo(t, err)
	if !found || run.State() != domain.Starting {
		t.Errorf("got found=%v %v", found, run)
	}
}

func TestAReconcileLeavesTheRunsOfOtherNamespacesAlone(t *testing.T) {
	rec, _, exec, _ := operatorOn(t, projectNamespace("proj-a"), stored(t, named(resource("w"), "kube-system", "run-x")))

	_, err := rec.Reconcile(context.Background(), reconcile.Request{})

	mustDo(t, err)
	if len(exec.started) != 0 {
		t.Errorf("started %+v", exec.started)
	}
}

func TestAReconcileMarksAnInvalidResourceFailed(t *testing.T) {
	rec, _, exec, api := operatorOn(t, projectNamespace("proj-a"), stored(t, brokenResource()))

	_, err := rec.Reconcile(context.Background(), reconcile.Request{})

	mustDo(t, err)
	run, _, findErr := newRepo(api).Find(context.Background(), "run-broken")
	mustDo(t, findErr)
	if run == nil || run.State() != domain.Failed || len(exec.started) != 0 {
		t.Errorf("got %v, started %+v", run, exec.started)
	}
}

type failingOperator struct{ calls []string }

func (f *failingOperator) RejectInvalid(context.Context) ([]application.Rejection, error) {
	f.calls = append(f.calls, "reject")
	return nil, errors.New("reject failed")
}
func (f *failingOperator) Schedule(context.Context) error {
	f.calls = append(f.calls, "schedule")
	return errors.New("schedule failed")
}
func (f *failingOperator) DetectLost(context.Context) ([]domain.RunID, error) {
	f.calls = append(f.calls, "lost")
	return nil, nil
}

func (f *failingOperator) DiscardOrphans(context.Context) ([]domain.RunID, error) {
	f.calls = append(f.calls, "orphans")
	return nil, errOrphans
}

func TestAReconcileRunsBothPassesAndReturnsTheirErrors(t *testing.T) {
	op := &failingOperator{}

	_, err := kube.NewReconciler(op).Reconcile(context.Background(), reconcile.Request{})

	if err == nil || len(op.calls) != 2 || op.calls[0] != "reject" || op.calls[1] != "schedule" {
		t.Errorf("got %v after %v", err, op.calls)
	}
}

var (
	errOrphans = errors.New("orphans failed")
	errBudgets = errors.New("budgets failed")
)

func (f *failingOperator) EnforceBudgets(context.Context) error {
	f.calls = append(f.calls, "budgets")
	return errBudgets
}

func TestASweepEnforcesTheBudgets(t *testing.T) {
	op := &failingOperator{}
	rec := kube.NewReconciler(op)

	result, reconcileErr := rec.Reconcile(context.Background(), reconcile.Request{})
	afterReconcile := append([]string(nil), op.calls...)
	sweepErr := rec.Sweep(context.Background())

	if result != (reconcile.Result{}) || reconcileErr == nil {
		t.Errorf("the reconcile returned %+v, %v", result, reconcileErr)
	}
	for _, call := range afterReconcile {
		if call == "budgets" {
			t.Errorf("the reconcile enforced the budgets: %v", afterReconcile)
		}
	}
	sweep := op.calls[len(afterReconcile):]
	if len(sweep) != 3 || sweep[0] != "lost" || sweep[1] != "orphans" || sweep[2] != "budgets" {
		t.Errorf("the sweep ran %v, want lost, orphans, budgets", sweep)
	}
	if !errors.Is(sweepErr, errBudgets) || !errors.Is(sweepErr, errOrphans) {
		t.Errorf("the sweep returned %v, want the errors of the orphans and of the budgets joined", sweepErr)
	}
}

func TestWireGivesTheServedRunsToSpending(t *testing.T) {
	api := fake.NewClientBuilder().WithObjects(projectNamespace("proj-a")).WithStatusSubresource(statusOf()).Build()
	var given []application.RunRepository
	kube.Wire(kube.Cluster{Reader: api, Client: api}, kube.Parts{
		Config:   application.Config{Limits: domain.Limits{Global: 5, DefaultPerProject: 5}},
		Executor: &recordingExecutor{}, Channel: noChannel{}, Usage: noUsage{}, IDs: &fixedIDs{next: []domain.RunID{"run-1"}},
		Clock: func() time.Time { return t0 }, Budgets: &oneBudget{},
		Spending: func(runs application.RunRepository) application.Spending {
			given = append(given, runs)
			return zeroSpend{}
		},
	})

	if len(given) != 1 || given[0] == nil {
		t.Errorf("Spending received %v, want one non-nil repository", given)
	}
}

func TestWireWithoutSpendingChecksNoBudget(t *testing.T) {
	api := fake.NewClientBuilder().WithObjects(projectNamespace("proj-a")).WithStatusSubresource(statusOf()).Build()
	one := uint64(1)
	capped, err := domain.RestoreBudget(domain.BudgetSnapshot{Project: "proj-a", Caps: domain.Caps{Tokens: &one}})
	mustDo(t, err)
	usage := spentUsage{domain.Consumption{Run: "run-0", Project: "proj-a", Total: 2, At: t0}}
	exec := &recordingExecutor{}
	op, _ := kube.Wire(kube.Cluster{Reader: api, Client: api}, kube.Parts{
		Config:   application.Config{Limits: domain.Limits{Global: 5, DefaultPerProject: 5}},
		Executor: exec, Channel: noChannel{}, Usage: usage, IDs: &fixedIDs{next: []domain.RunID{"run-1"}},
		Clock: func() time.Time { return t0 }, Budgets: &oneBudget{budget: capped}, Spending: nil,
	})

	view, err := op.Request(context.Background(), application.RequestRun{Project: "proj-a", Workflow: "factory/apply-change"})

	mustDo(t, err)
	if view.Run.State() != domain.Starting || len(exec.started) != 1 {
		t.Errorf("got state %s, %d started", view.Run.State(), len(exec.started))
	}
}

// oneBudget is a BudgetStore holding at most one budget.
type oneBudget struct{ budget *domain.Budget }

func (b *oneBudget) Get(_ context.Context, project domain.ProjectID) (*domain.Budget, error) {
	if b.budget != nil && b.budget.Project() == project {
		return b.budget, nil
	}
	return domain.NewBudget(project), nil
}
func (b *oneBudget) Save(_ context.Context, budget *domain.Budget) error {
	b.budget = budget
	return nil
}
func (b *oneBudget) All(context.Context) ([]*domain.Budget, error) {
	if b.budget == nil {
		return nil, nil
	}
	return []*domain.Budget{b.budget}, nil
}

type zeroSpend struct{}

func (zeroSpend) MonthSpend(context.Context, domain.ProjectID, domain.Month, time.Time) (domain.Spend, error) {
	return domain.Spend{}, nil
}

// spentUsage holds the consumptions of the month.
type spentUsage []domain.Consumption

func (spentUsage) Append(context.Context, domain.Consumption) error    { return nil }
func (u spentUsage) All(context.Context) ([]domain.Consumption, error) { return u, nil }
func (u spentUsage) Between(context.Context, domain.ProjectID, []domain.RunID, time.Time, time.Time) ([]domain.Consumption, error) {
	return u, nil
}

// With the Kubernetes engine every run has a journal that outlives its pod: a run whose pod is gone without its result
// is caught up from the journal instead of being marked lost at once.
func TestARunWhosePodIsGoneIsCaughtUpFromItsJournalBeforeItIsLost(t *testing.T) {
	api := fake.NewClientBuilder().WithObjects(projectNamespace("proj-a")).WithStatusSubresource(statusOf()).Build()
	now := t0
	exec := &recordingExecutor{}
	op, rec := kube.Wire(kube.Cluster{Reader: api, Client: api}, kube.Parts{
		Config:   application.Config{Limits: domain.Limits{Global: 5, DefaultPerProject: 5}, HeartbeatInterval: 10 * time.Second},
		Executor: exec, Channel: noChannel{}, Usage: noUsage{}, IDs: &fixedIDs{next: []domain.RunID{"run-1"}},
		Clock: func() time.Time { return now },
	})
	view, err := op.Request(context.Background(), application.RequestRun{Project: "proj-a", Workflow: "factory/apply-change"})
	mustDo(t, err)

	now = now.Add(5 * time.Minute) // the agent never spoke, and the cluster holds no Job for the run
	mustDo(t, rec.Sweep(context.Background()))

	if len(exec.caughtUp) != 1 || exec.caughtUp[0] != view.Run.ID() {
		t.Fatalf("caught up %v, want the run %s", exec.caughtUp, view.Run.ID())
	}
	got, err := op.Get(context.Background(), view.Run.ID())
	mustDo(t, err)
	if got.Run.State() == domain.Lost {
		t.Errorf("the run is lost before its journal was delivered")
	}
}
