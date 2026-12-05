package kube

import (
	"context"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// JobWorkloads reads how the Job of a run ended, for the run whose agent no longer speaks. The reader should read from
// the API server: a Job read from a stale cache would be wrongly missing.
type JobWorkloads struct{ r client.Reader }

func NewJobWorkloads(r client.Reader) *JobWorkloads { return &JobWorkloads{r: r} }

// Observe reads the Job of the run and, beside it, its catch-up Job when it has one.
func (w *JobWorkloads) Observe(ctx context.Context, project domain.ProjectID, id domain.RunID) (application.Workload, error) {
	workload, err := w.run(ctx, project, id)
	if err != nil {
		return application.Workload{}, err
	}
	var job batchv1.Job
	err = w.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: CatchUpJobName(id)}, &job)
	if apierrors.IsNotFound(err) {
		return workload, nil
	}
	if err != nil {
		return application.Workload{}, &ExecutorError{Op: "observe", Err: err}
	}
	workload.CatchUp = application.WorkloadActive
	for _, c := range job.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobComplete:
			workload.CatchUp = application.WorkloadSucceeded
		case batchv1.JobFailed:
			workload.CatchUp = application.WorkloadFailed
		}
	}
	return workload, nil
}

func (w *JobWorkloads) run(ctx context.Context, project domain.ProjectID, id domain.RunID) (application.Workload, error) {
	var job batchv1.Job
	err := w.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: JobName(id)}, &job)
	if apierrors.IsNotFound(err) {
		return application.Workload{Phase: application.WorkloadGone}, nil
	}
	if err != nil {
		return application.Workload{}, &ExecutorError{Op: "observe", Err: err}
	}
	for _, c := range job.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobComplete:
			return application.Workload{Phase: application.WorkloadSucceeded}, nil
		case batchv1.JobFailed:
			return w.failed(ctx, project, id)
		}
	}
	return application.Workload{Phase: application.WorkloadActive}, nil
}

// failed reads the exit code in the status of the agent container. The agent exits with the code of awf, so a plain code
// is the outcome of the run. A code above 128 is a process killed by a signal, as a shell reports it: the agent died and
// nobody knows how far the workflow went, so the run is lost. Without a pod, the Job says that the run failed and not
// how: the run is lost too, and no code is guessed.
func (w *JobWorkloads) failed(ctx context.Context, project domain.ProjectID, id domain.RunID) (application.Workload, error) {
	var pods corev1.PodList
	if err := w.r.List(ctx, &pods, client.InNamespace(string(project)), client.MatchingLabels{runLabel: string(id)}); err != nil {
		return application.Workload{}, &ExecutorError{Op: "observe", Err: err}
	}
	for _, pod := range pods.Items {
		for _, status := range pod.Status.InitContainerStatuses {
			if status.Name != cloneName || status.State.Terminated == nil || status.State.Terminated.ExitCode == 0 {
				continue
			}
			// The repository refused the clone: awf never ran. The message is the line the clone wrote, which names the
			// repository and the commit.
			cause := &domain.Cause{Reason: domain.ReasonWorkspaceClone, Message: strings.TrimSpace(status.State.Terminated.Message)}
			return application.Workload{Phase: application.WorkloadFailed, ExitCode: int(status.State.Terminated.ExitCode), Cause: cause}, nil
		}
		for _, status := range pod.Status.ContainerStatuses {
			if status.Name != agentName || status.State.Terminated == nil {
				continue
			}
			code := int(status.State.Terminated.ExitCode)
			if code > 128 {
				return application.Workload{Phase: application.WorkloadGone}, nil
			}
			return application.Workload{Phase: application.WorkloadFailed, ExitCode: code}, nil
		}
	}
	return application.Workload{Phase: application.WorkloadGone}, nil
}
