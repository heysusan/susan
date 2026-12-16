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
		var workload application.Workload
		switch c.Type {
		case batchv1.JobComplete:
			workload = application.Workload{Phase: application.WorkloadSucceeded}
		case batchv1.JobFailed:
			workload, err = w.failed(ctx, project, id)
		default:
			continue
		}
		if err != nil {
			return application.Workload{}, err
		}
		workload.Push, err = w.push(ctx, project, id)
		if err != nil {
			return application.Workload{}, err
		}
		return workload, nil
	}
	return w.active(ctx, project, id)
}

// push reads the report of the push container in the newest pod of the run: a Job that retried a pod leaves the older
// ones, whose report is stale. It is nil when that pod has no push container or the container wrote no report.
func (w *JobWorkloads) push(ctx context.Context, project domain.ProjectID, id domain.RunID) (*domain.Push, error) {
	var pods corev1.PodList
	if err := w.r.List(ctx, &pods, client.InNamespace(string(project)), client.MatchingLabels{runLabel: string(id)}); err != nil {
		return nil, &ExecutorError{Op: "observe", Err: err}
	}
	var newest *corev1.Pod
	for i := range pods.Items {
		if newest == nil || newest.CreationTimestamp.Before(&pods.Items[i].CreationTimestamp) {
			newest = &pods.Items[i]
		}
	}
	if newest == nil {
		return nil, nil
	}
	for _, status := range newest.Status.InitContainerStatuses {
		if status.Name == pushName && status.State.Terminated != nil {
			return application.ParsePushReport(status.State.Terminated.Message), nil
		}
	}
	return nil, nil
}

// deadEnds are the waiting reasons from which a container does not start without a person: the run stays active, and
// its silence makes it lost.
var deadEnds = map[string]bool{
	"ErrImagePull": true, "ImagePullBackOff": true, "InvalidImageName": true,
	"CrashLoopBackOff": true, "CreateContainerConfigError": true, "CreateContainerError": true,
}

// active tells a run whose pod still prepares (images, clone, services of the stack) from one whose agent runs. Until the
// agent container starts, no heartbeat is due: the run is starting. A pod in a dead end (an image that cannot be pulled,
// a container that crashes in a loop, no node to schedule it on) is active, so that its silence makes the run lost.
func (w *JobWorkloads) active(ctx context.Context, project domain.ProjectID, id domain.RunID) (application.Workload, error) {
	var pods corev1.PodList
	if err := w.r.List(ctx, &pods, client.InNamespace(string(project)), client.MatchingLabels{runLabel: string(id)}); err != nil {
		return application.Workload{}, &ExecutorError{Op: "observe", Err: err}
	}
	activeOnly := application.Workload{Phase: application.WorkloadActive}
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		for _, c := range pod.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable {
				return activeOnly, nil
			}
		}
		for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
			for _, status := range statuses {
				if status.State.Waiting != nil && deadEnds[status.State.Waiting.Reason] {
					return activeOnly, nil
				}
			}
		}
		for _, status := range pod.Status.ContainerStatuses {
			if status.Name == agentName && status.State.Running != nil {
				return application.Workload{Phase: application.WorkloadActive, Since: status.State.Running.StartedAt.Time}, nil
			}
			if status.Name == agentName && status.State.Terminated != nil {
				return activeOnly, nil
			}
		}
		return application.Workload{Phase: application.WorkloadStarting}, nil
	}
	return activeOnly, nil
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
