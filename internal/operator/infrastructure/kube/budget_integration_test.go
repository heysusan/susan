//go:build integration

package kube_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.BudgetStore = (*kube.BudgetConfigMaps)(nil)

func TestKubeBudgetWrittenInTheProjectNamespace(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	budgets := kube.NewBudgetConfigMaps(c, c, slog.New(slog.DiscardHandler))
	tokens := uint64(1000)
	b := domain.NewBudget("acme")
	mustDo(t, b.SetMonthly(domain.Caps{Tokens: &tokens}, "alice", t0))

	mustDo(t, budgets.Save(context.Background(), b))

	var cm corev1.ConfigMap
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: "acme", Name: "nexus-budget"}, &cm))
	if cm.Labels[kube.BudgetLabel] != "true" || cm.Data["budget.json"] == "" {
		t.Errorf("ConfigMap nexus-budget: labels %v, data %v ; want the label and budget.json", cm.Labels, cm.Data)
	}
}

func TestKubeBetweenListsNoConfigMap(t *testing.T) {
	usage, _ := usageOn(interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*corev1.ConfigMapList); ok {
				return errors.New("list of ConfigMaps")
			}
			return c.List(ctx, list, opts...)
		},
	})
	mustDo(t, usage.Append(context.Background(), consumption("proj-a", "run-1", 1, 100)))

	got, err := usage.Between(context.Background(), "proj-a", []domain.RunID{"run-1", "run-absent"}, t0, t0.Add(1))

	if err != nil || len(got) != 1 || got[0].Run != "run-1" {
		t.Errorf("Between = %+v, %v ; want the row of run-1", got, err)
	}
}

func TestKubeOfProjectOfAnUnservedProjectIsEmpty(t *testing.T) {
	status := &unstructured.Unstructured{}
	status.SetGroupVersionKind(workflowRunKind)
	c := fake.NewClientBuilder().WithStatusSubresource(status).WithObjects(namespace("proj-off", nil)).Build()
	inner := kube.NewRunRepository(c, nil)
	run, err := domain.Restore(domain.Snapshot{ID: "run-1", Project: "proj-off", Workflow: "factory/ask", State: domain.Queued, RequestedAt: t0})
	mustDo(t, err)
	mustDo(t, inner.Save(context.Background(), run))

	runs, err := kube.NewServedRuns(inner, kube.NewNamespaces(c)).OfProject(context.Background(), "proj-off")

	if err != nil || runs != nil {
		t.Errorf("OfProject(proj-off) = %v, %v ; want nil", runs, err)
	}
}
