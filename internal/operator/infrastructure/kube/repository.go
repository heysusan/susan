package kube

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

var gvk = schema.GroupVersionKind{Group: "nexus.dashboard", Version: "v1alpha1", Kind: Kind}

// RunRepository keeps the runs in WorkflowRun resources. The resources are read and written as unstructured
// objects, converted through the JSON of WorkflowRun.
type RunRepository struct {
	c   client.Client
	log *slog.Logger
}

func NewRunRepository(c client.Client, log *slog.Logger) *RunRepository {
	return &RunRepository{c: c, log: log}
}

// scan reads every resource: the runs the model accepts, and the rejections for the others.
func (r *RunRepository) scan(ctx context.Context, opts ...client.ListOption) ([]*domain.Run, []application.Rejection, error) {
	items := &unstructured.UnstructuredList{}
	items.SetGroupVersionKind(gvk.GroupVersion().WithKind(Kind + "List"))
	if err := r.c.List(ctx, items, opts...); err != nil {
		return nil, nil, err
	}
	runs := make([]*domain.Run, 0, len(items.Items))
	var rejected []application.Rejection
	for i := range items.Items {
		obj := &items.Items[i]
		run, err := runOf(obj)
		if err != nil {
			rejected = append(rejected, r.skip(obj, err))
			continue
		}
		runs = append(runs, run)
	}
	return runs, rejected, nil
}

func (r *RunRepository) list(ctx context.Context) ([]*domain.Run, error) {
	runs, _, err := r.scan(ctx)
	return runs, err
}

// Pending lists the resources the model refuses, which Fail marks.
func (r *RunRepository) Pending(ctx context.Context) ([]application.Rejection, error) {
	_, rejected, err := r.scan(ctx)
	if err != nil {
		return nil, wrap("pending", err)
	}
	return rejected, nil
}

// Fail replaces the status of a refused resource by a failed one with its reason. The spec stays as it is.
func (r *RunRepository) Fail(ctx context.Context, rej application.Rejection, at time.Time) error {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	err := r.c.Get(ctx, client.ObjectKey{Namespace: string(rej.Project), Name: string(rej.Run)}, obj)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return wrap("fail", err)
	}
	status, err := toMap(Status{State: string(domain.Failed), FinishedAt: at, Reason: ReasonInvalidResource, Field: rej.Field})
	if err != nil {
		return wrap("fail", err)
	}
	obj.Object["status"] = status
	return wrapNil("fail", r.c.Status().Update(ctx, obj))
}

// skip leaves a resource the model refuses out of the runs, so that it does not stop the others. The log names it
// and the field at fault, never a value.
func (r *RunRepository) skip(obj *unstructured.Unstructured, err error) application.Rejection {
	attrs := []any{"project", obj.GetNamespace(), "run", obj.GetName()}
	field := ""
	var snapshot *domain.InvalidSnapshotError
	var request *domain.InvalidRequestError
	switch {
	case errors.As(err, &snapshot):
		field = snapshot.Field
	case errors.As(err, &request):
		field = request.Field
	}
	r.log.Warn("A WorkflowRun resource is left out because it contradicts the run model.", append(attrs, "field", field)...)
	return application.Rejection{Project: domain.ProjectID(obj.GetNamespace()), Run: domain.RunID(obj.GetName()), Field: field}
}

// Find looks in every project: run ids are generated, so a name identifies one resource. The list is linear.
func (r *RunRepository) Find(ctx context.Context, id domain.RunID) (*domain.Run, bool, error) {
	runs, err := r.list(ctx)
	if err != nil {
		return nil, false, wrap("find", err)
	}
	for _, run := range runs {
		if run.ID() == id {
			return run, true, nil
		}
	}
	return nil, false, nil
}

func (r *RunRepository) All(ctx context.Context) ([]*domain.Run, error) {
	runs, err := r.list(ctx)
	if err != nil {
		return nil, wrap("all", err)
	}
	return runs, nil
}

// OfProject lists the resources of the namespace of the project only.
func (r *RunRepository) OfProject(ctx context.Context, project domain.ProjectID) ([]*domain.Run, error) {
	runs, _, err := r.scan(ctx, client.InNamespace(string(project)))
	if err != nil {
		return nil, wrap("of project", err)
	}
	return runs, nil
}

func (r *RunRepository) Open(ctx context.Context) ([]*domain.Run, error) {
	runs, err := r.list(ctx)
	if err != nil {
		return nil, wrap("open", err)
	}
	open := runs[:0]
	for _, run := range runs {
		if !run.State().IsTerminal() {
			open = append(open, run)
		}
	}
	return open, nil
}

// Save creates the resource when the run is new, then writes the status. The spec of a stored resource never changes.
func (r *RunRepository) Save(ctx context.Context, run *domain.Run) error {
	res := ResourceFor(run)
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	key := client.ObjectKey{Namespace: res.Metadata.Namespace, Name: res.Metadata.Name}

	err := r.c.Get(ctx, key, obj)
	if apierrors.IsNotFound(err) {
		spec, convErr := toMap(res.Spec)
		if convErr != nil {
			return wrap("save", convErr)
		}
		obj.SetName(key.Name)
		obj.SetNamespace(key.Namespace)
		obj.SetCreationTimestamp(metav1.NewTime(res.Metadata.CreationTimestamp))
		obj.Object["spec"] = spec
		err = r.c.Create(ctx, obj)
	}
	if err != nil {
		return wrap("save", err)
	}
	status, err := toMap(res.Status)
	if err != nil {
		return wrap("save", err)
	}
	obj.Object["status"] = status
	return wrapNil("save", r.c.Status().Update(ctx, obj))
}

func runOf(obj *unstructured.Unstructured) (*domain.Run, error) {
	data, err := obj.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var res WorkflowRun
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, err
	}
	return RunFromResource(res)
}

func toMap(v any) (map[string]any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(data, &m)
}

func wrap(op string, err error) error { return &RepositoryError{Op: op, Err: err} }

func wrapNil(op string, err error) error {
	if err == nil {
		return nil
	}
	return wrap(op, err)
}
