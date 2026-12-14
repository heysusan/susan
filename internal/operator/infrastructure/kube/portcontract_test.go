package kube_test

import (
	"context"
	"log/slog"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
	"github.com/gplanchat/susan/internal/operator/infrastructure/portcontract"
)

// kubeEngine is the kubernetes engine on a fake API server: a served namespace, one that is not, and WorkflowRun with its
// status subresource.
func kubeEngine(t *testing.T) portcontract.Subject {
	t.Helper()
	status := &unstructured.Unstructured{}
	status.SetGroupVersionKind(workflowRunKind)
	c := fake.NewClientBuilder().WithStatusSubresource(status).WithObjects(
		namespace("proj-a", map[string]string{kube.ProjectLabel: "true"}),
		namespace("proj-off", nil),
	).Build()
	namespaces := kube.NewNamespaces(c)
	log := slog.New(slog.DiscardHandler)
	return portcontract.Subject{
		Runs:     kube.NewServedRuns(kube.NewRunRepository(c, nil), namespaces),
		Vault:    kube.NewVault(kube.NewSecrets(c, c)),
		Projects: namespaces,
		Executor: kube.NewJobExecutor(c, c, jobConfig(), &recordingTokens{}),
		Budgets:  kube.NewBudgetConfigMaps(c, c, log),
		Usage:    kube.NewUsageConfigMaps(c, c, log),
		Served:   "proj-a", Unserved: "proj-off",
		Workload: func(r portcontract.Reporter, project domain.ProjectID, id domain.RunID) bool {
			r.Helper()
			err := c.Get(context.Background(), client.ObjectKey{Namespace: string(project), Name: kube.JobName(id)}, &batchv1.Job{})
			if err != nil && !apierrors.IsNotFound(err) {
				r.Fatalf("the Job of %s cannot be read: %v", id, err)
			}
			return err == nil
		},
	}
}

func TestTheKubernetesEngineHonoursTheContractOfThePorts(t *testing.T) {
	for _, c := range portcontract.Cases() {
		t.Run(c.Name, func(t *testing.T) { c.Run(t, kubeEngine(t)) })
	}
}
