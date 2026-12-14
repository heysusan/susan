package kube

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// Passes are the use cases the controller runs.
type Passes interface {
	RejectInvalid(ctx context.Context) ([]application.Rejection, error)
	Schedule(ctx context.Context) error
	DetectLost(ctx context.Context) ([]domain.RunID, error)
	DiscardOrphans(ctx context.Context) ([]domain.RunID, error)
	EnforceBudgets(ctx context.Context) error
}

// Reconciler runs a full pass at each change of a WorkflowRun: the passes read the whole cluster state and are safe to
// repeat, so the request names no run.
type Reconciler struct {
	op Passes
	// grants limits the right of each run with services to its pod; nil when the executor has none.
	grants ExecGranter
}

// ExecGranter gives each run with services the right to execute in its own pod, once the pod exists.
type ExecGranter interface {
	GrantExec(ctx context.Context) error
}

func NewReconciler(op Passes) *Reconciler { return &Reconciler{op: op} }

// Reconcile marks the invalid resources failed, then starts the queued runs a free slot allows. Both passes run; their
// errors join, and controller-runtime tries again with a back-off.
func (r *Reconciler) Reconcile(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
	_, rejectErr := r.op.RejectInvalid(ctx)
	scheduleErr := r.op.Schedule(ctx)
	return reconcile.Result{}, errors.Join(rejectErr, scheduleErr)
}

// Sweep marks lost the runs whose agent fell silent, removes the journal volumes that no run claims any more, then
// cancels the open runs of the projects over their budget. A
// timer runs it: silence and age raise no event.
// ponytail: the volumes are listed at every sweep; a slower timer of their own if the list weighs on the API server.
func (r *Reconciler) Sweep(ctx context.Context) error {
	_, lostErr := r.op.DetectLost(ctx)
	_, orphansErr := r.op.DiscardOrphans(ctx)
	budgetsErr := r.op.EnforceBudgets(ctx)
	var grantErr error
	if r.grants != nil {
		grantErr = r.grants.GrantExec(ctx)
	}
	return errors.Join(lostErr, orphansErr, budgetsErr, grantErr)
}

// Cluster is the access to the API server. The Reader reads from the server itself and serves what a stale answer
// would break: the Secrets and the namespaces. The Client is the manager's, which reads from a cache.
type Cluster struct {
	Reader client.Reader
	Client client.Client
}

// Parts are what the operator needs besides the cluster.
type Parts struct {
	Config   application.Config
	Executor application.Executor
	// Reserver tells what the pod of a run reserves; nil: the runs record no reservation.
	Reserver application.Reserver
	// Access, when set, is called at each sweep to give the runs with services the right on their pod.
	Access ExecGranter
	// Converter turns the stack of a run into an environment; nil refuses the requests that carry a stack.
	Converter application.StackConverter
	Channel   application.AgentChannel
	Usage     application.UsageRepository
	// Requests, States and Reports reach the control plane of the requests; each may be nil.
	Requests application.Requests
	States   application.StateFiles
	Reports  application.Reports
	IDs      application.IDs
	Clock    func() time.Time
	Log      *slog.Logger
	// Images checks the image a project declares for its agent; nil: it is not checked.
	Images application.Images
	// ModelNamespace is the namespace of ModelCredentialSecret, the key of the model of the cluster that a project without
	// a key of its own receives before a run; empty: the projects are not brought up to date.
	ModelNamespace string
	// Budgets keeps the caps of each project; Spending, given the runs the operator serves, reads their spend. With
	// either nil, the operator checks no budget.
	Budgets  application.BudgetStore
	Spending func(runs application.RunRepository) application.Spending
}

// Wire builds the operator on the cluster adapters.
func Wire(c Cluster, p Parts) (*application.Operator, *Reconciler) {
	log := p.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	namespaces := NewNamespaces(c.Reader)
	runs := NewServedRuns(NewRunRepository(c.Client, log), namespaces)
	cfg := p.Config
	// Every run of this engine has a journal volume that outlives its pod: a run whose pod is over without its result is
	// caught up from it before it is marked lost.
	cfg.CatchUp = true
	if cfg.Logger == nil {
		cfg.Logger = log
	}
	deps := application.Deps{
		Runs: runs, Projects: namespaces, Executor: p.Executor, Reserver: p.Reserver, Vault: NewVault(NewSecrets(c.Reader, c.Client)), Stacks: NewStackVault(NewSecrets(c.Reader, c.Client)), Converter: p.Converter, Credentials: NewSecretCredentials(c.Reader), Images: p.Images,
		Usage: p.Usage, Channel: p.Channel, Requests: p.Requests, States: p.States, Reports: p.Reports, Rejections: runs, Workloads: NewJobWorkloads(c.Reader), IDs: p.IDs, Clock: p.Clock,
		Budgets: p.Budgets,
	}
	if p.Spending != nil {
		deps.Spending = p.Spending(runs)
	}
	if p.ModelNamespace != "" {
		deps.ClusterKey = NewClusterModelCredential(c.Reader, c.Client, p.ModelNamespace)
		deps.ProjectModels = NewProjectModels(c.Reader, c.Client)
	}
	op := application.New(cfg, deps)
	reconciler := NewReconciler(op)
	reconciler.grants = p.Access
	return op, reconciler
}

// Setup registers the reconciler on the manager: one pass at each change of a WorkflowRun, and a sweep every interval.
func Setup(mgr manager.Manager, r *Reconciler, sweepEvery time.Duration) error {
	watched := &unstructured.Unstructured{}
	watched.SetGroupVersionKind(gvk)
	if err := ctrl.NewControllerManagedBy(mgr).Named("workflowrun").For(watched).Complete(r); err != nil {
		return err
	}
	return mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
		ticker := time.NewTicker(sweepEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				if err := r.Sweep(ctx); err != nil {
					mgr.GetLogger().Error(err, "the sweep for lost runs failed")
				}
			}
		}
	}))
}
