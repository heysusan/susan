package kube_test

import (
	"context"
	"errors"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.Workloads = (*kube.JobWorkloads)(nil)

func job(conditions ...batchv1.JobCondition) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: kube.JobName("run-1"), Labels: map[string]string{"nexus.dashboard/run": "run-1"}},
		Status:     batchv1.JobStatus{Conditions: conditions},
	}
}

func agentPod(exitCode int32, extra ...corev1.ContainerStatus) *corev1.Pod {
	statuses := append([]corev1.ContainerStatus{{
		Name: "agent", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exitCode}},
	}}, extra...)
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: "nexus-run-run-1-abc", Labels: map[string]string{"nexus.dashboard/run": "run-1"}},
		Status:     corev1.PodStatus{ContainerStatuses: statuses},
	}
}

func observe(t *testing.T, funcs interceptor.Funcs, held ...client.Object) (application.Workload, error) {
	t.Helper()
	c := fake.NewClientBuilder().WithObjects(held...).WithInterceptorFuncs(funcs).Build()
	return kube.NewJobWorkloads(c).Observe(context.Background(), "proj-a", "run-1")
}

func done(kind batchv1.JobConditionType) batchv1.JobCondition {
	return batchv1.JobCondition{Type: kind, Status: corev1.ConditionTrue}
}

func TestAJobWithoutAnEndedConditionIsActive(t *testing.T) {
	got, err := observe(t, interceptor.Funcs{}, job())

	mustDo(t, err)
	if got.Phase != application.WorkloadActive {
		t.Errorf("got %+v", got)
	}
}

func TestAMissingJobIsGone(t *testing.T) {
	got, err := observe(t, interceptor.Funcs{})

	mustDo(t, err)
	if got.Phase != application.WorkloadGone {
		t.Errorf("got %+v", got)
	}
}

func TestACompleteJobSucceeded(t *testing.T) {
	got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobComplete)))

	mustDo(t, err)
	if got.Phase != application.WorkloadSucceeded {
		t.Errorf("got %+v", got)
	}
}

func TestAFailedJobGivesTheExitCodeOfTheAgentContainer(t *testing.T) {
	other := corev1.ContainerStatus{Name: "sidecar", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 9}}}

	got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobFailed)), agentPod(2, other))

	mustDo(t, err)
	if got.Phase != application.WorkloadFailed || got.ExitCode != 2 {
		t.Errorf("got %+v", got)
	}
}

// A code above 128 is how the container runtime reports a process killed by a signal: the agent died, and nobody knows
// how far the workflow went. The run is lost, as the spec says of a vanished agent.
func TestAnAgentKilledByASignalTellsNothingAboutTheEnd(t *testing.T) {
	for _, code := range []int32{137, 143, 139, 130} {
		got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobFailed)), agentPod(code))

		mustDo(t, err)
		if got.Phase != application.WorkloadGone {
			t.Errorf("exit %d: got %+v", code, got)
		}
	}
}

func TestAFailedJobWhosePodIsGoneTellsNothingAboutTheEnd(t *testing.T) {
	got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobFailed)))

	mustDo(t, err)
	if got.Phase != application.WorkloadGone {
		t.Errorf("got %+v: without the exit code, the run is lost and not failed with a guess", got)
	}
}

func TestAClusterThatCannotAnswerIsAnErrorAndNeverAGoneJob(t *testing.T) {
	down := errors.New("connection refused")

	_, err := observe(t, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return down
		},
	})

	var failed *kube.ExecutorError
	if !errors.As(err, &failed) || failed.Op != "observe" || !errors.Is(err, down) {
		t.Errorf("got %v", err)
	}
}

func catchUp(conditions ...batchv1.JobCondition) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: kube.CatchUpJobName("run-1"), Labels: map[string]string{"nexus.dashboard/run": "run-1"}},
		Status:     batchv1.JobStatus{Conditions: conditions},
	}
}

func TestTheCatchUpOfARunIsObservedBesideItsJob(t *testing.T) {
	for want, held := range map[application.WorkloadPhase][]client.Object{
		"":                            {job(done(batchv1.JobComplete))},
		application.WorkloadActive:    {job(done(batchv1.JobComplete)), catchUp()},
		application.WorkloadSucceeded: {catchUp(done(batchv1.JobComplete))},
		application.WorkloadFailed:    {catchUp(done(batchv1.JobFailed))},
	} {
		got, err := observe(t, interceptor.Funcs{}, held...)

		mustDo(t, err)
		if got.CatchUp != want {
			t.Errorf("got catch-up %q, want %q", got.CatchUp, want)
		}
	}
}

func TestACatchUpDoesNotHideHowTheJobOfTheRunEnded(t *testing.T) {
	got, err := observe(t, interceptor.Funcs{}, catchUp())

	mustDo(t, err)
	if got.Phase != application.WorkloadGone || got.CatchUp != application.WorkloadActive {
		t.Errorf("got %+v", got)
	}
}

func clonePod(exitCode int32, message string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: "nexus-run-run-1-abc", Labels: map[string]string{"nexus.dashboard/run": "run-1"}},
		Status: corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{{
			Name: "workspace-clone", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exitCode, Message: message}},
		}}},
	}
}

func TestAFailedCloneFailsTheRunWithACauseThatNamesTheRepository(t *testing.T) {
	message := "The clone of https://forge.test/p.git at ab12cd3 failed: fatal: unable to access: 403\n"
	got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobFailed)), clonePod(1, message))

	mustDo(t, err)
	if got.Phase != application.WorkloadFailed || got.Cause == nil || got.Cause.Reason != domain.ReasonWorkspaceClone ||
		got.Cause.Message != "The clone of https://forge.test/p.git at ab12cd3 failed: fatal: unable to access: 403" {
		t.Errorf("got %+v, cause %+v", got, got.Cause)
	}
}

func TestASuccessfulCloneLeavesTheOutcomeToTheAgent(t *testing.T) {
	pod := agentPod(2)
	pod.Status.InitContainerStatuses = clonePod(0, "").Status.InitContainerStatuses
	got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobFailed)), pod)

	mustDo(t, err)
	if got.Phase != application.WorkloadFailed || got.ExitCode != 2 || got.Cause != nil {
		t.Errorf("got %+v", got)
	}
}

// startingPod is the pod of a run that is still preparing: its init containers (collector, clone, services of the stack)
// carry the given states, and the agent container waits.
func startingPod(agent corev1.ContainerState, init ...corev1.ContainerStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: "nexus-run-run-1-abc", Labels: map[string]string{"nexus.dashboard/run": "run-1"}},
		Status: corev1.PodStatus{
			Phase:                 corev1.PodPending,
			InitContainerStatuses: init,
			ContainerStatuses:     []corev1.ContainerStatus{{Name: "agent", State: agent}},
		},
	}
}

func waiting(reason string) corev1.ContainerState {
	return corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}
}

func TestARunWhoseAgentWaitsForTheServicesOfItsStackIsStarting(t *testing.T) {
	pod := startingPod(waiting("PodInitializing"),
		corev1.ContainerStatus{Name: "collector", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
		corev1.ContainerStatus{Name: "postgres", State: waiting("ContainerCreating")})
	got, err := observe(t, interceptor.Funcs{}, job(), pod)

	mustDo(t, err)
	if got.Phase != application.WorkloadStarting {
		t.Errorf("got %+v", got)
	}
}

func TestARunWhosePodHasNoContainerStatusYetIsStarting(t *testing.T) {
	pod := startingPod(corev1.ContainerState{})
	pod.Status.ContainerStatuses = nil
	got, err := observe(t, interceptor.Funcs{}, job(), pod)

	mustDo(t, err)
	if got.Phase != application.WorkloadStarting {
		t.Errorf("got %+v", got)
	}
}

func TestARunWhoseAgentRunsIsActive(t *testing.T) {
	pod := startingPod(corev1.ContainerState{Running: &corev1.ContainerStateRunning{}})
	pod.Status.Phase = corev1.PodRunning
	got, err := observe(t, interceptor.Funcs{}, job(), pod)

	mustDo(t, err)
	if got.Phase != application.WorkloadActive {
		t.Errorf("got %+v", got)
	}
}

func TestAnActiveRunCarriesTheStartOfItsAgent(t *testing.T) {
	started := metav1.NewTime(time.Date(2026, 12, 16, 17, 20, 33, 0, time.UTC))
	pod := startingPod(corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}})
	pod.Status.Phase = corev1.PodRunning
	got, err := observe(t, interceptor.Funcs{}, job(), pod)

	mustDo(t, err)
	if got.Phase != application.WorkloadActive || !got.Since.Equal(started.Time) {
		t.Errorf("got %+v", got)
	}
}

func TestARunStuckBeforeItsAgentStartsIsActiveSoThatItsSilenceMakesItLost(t *testing.T) {
	for _, reason := range []string{"ErrImagePull", "ImagePullBackOff", "CrashLoopBackOff", "CreateContainerConfigError", "InvalidImageName"} {
		t.Run(reason, func(t *testing.T) {
			pod := startingPod(waiting("PodInitializing"), corev1.ContainerStatus{Name: "api-tools", State: waiting(reason)})
			got, err := observe(t, interceptor.Funcs{}, job(), pod)

			mustDo(t, err)
			if got.Phase != application.WorkloadActive {
				t.Errorf("got %+v", got)
			}
		})
	}
}

func TestAnUnschedulableRunIsActiveSoThatItsSilenceMakesItLost(t *testing.T) {
	pod := startingPod(corev1.ContainerState{})
	pod.Status.ContainerStatuses = nil
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable}}
	got, err := observe(t, interceptor.Funcs{}, job(), pod)

	mustDo(t, err)
	if got.Phase != application.WorkloadActive {
		t.Errorf("got %+v", got)
	}
}

// pushPod is a pod of the run whose push container, a native sidecar, ended with the given termination message.
func pushPod(name string, created time.Time, message string) *corev1.Pod {
	pod := agentPod(0)
	pod.Name = name
	pod.CreationTimestamp = metav1.NewTime(created)
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name: "workspace-push", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: message}},
	}}
	return pod
}

// Spec branch-merge, « Integrity of the verified commit »: the push report of a merge-change run is the termination
// message of its push container, read once the workload has ended.
func TestObservePushReport(t *testing.T) {
	at := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	want := domain.Push{Status: domain.PushPushed, Branch: "change/export-csv", Commit: "m1"}

	t.Run("a terminated workspace-push with a report gives that push", func(t *testing.T) {
		pod := pushPod("nexus-run-run-1-abc", at, "pushed\tchange/export-csv\tm1\t")
		pod.Status.ContainerStatuses[0].State.Terminated.ExitCode = 2
		got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobFailed)), pod)

		mustDo(t, err)
		if got.Phase != application.WorkloadFailed || got.ExitCode != 2 || got.Push == nil || *got.Push != want {
			t.Errorf("got %+v, push %+v", got, got.Push)
		}
	})

	t.Run("a push container without a message gives no push", func(t *testing.T) {
		got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobComplete)), pushPod("nexus-run-run-1-abc", at, ""))

		mustDo(t, err)
		if got.Push != nil {
			t.Errorf("got push %+v, want nil", got.Push)
		}
	})

	t.Run("a complete Job gives the push of its workspace-push", func(t *testing.T) {
		got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobComplete)), pushPod("nexus-run-run-1-abc", at, "pushed\tchange/export-csv\tm1\t"))

		mustDo(t, err)
		if got.Phase != application.WorkloadSucceeded || got.Push == nil || *got.Push != want {
			t.Errorf("got %+v, push %+v", got, got.Push)
		}
	})

	t.Run("with two pods of the run the report of the newest pod is read", func(t *testing.T) {
		// Both name orders, so that neither the first nor the last pod of the list passes by chance.
		for _, names := range [][2]string{{"nexus-run-run-1-aaa", "nexus-run-run-1-zzz"}, {"nexus-run-run-1-zzz", "nexus-run-run-1-aaa"}} {
			old := pushPod(names[0], at, "failed\tchange/export-csv\t\tthe push was interrupted")
			newest := pushPod(names[1], at.Add(time.Minute), "pushed\tchange/export-csv\tm1\t")
			got, err := observe(t, interceptor.Funcs{}, job(done(batchv1.JobComplete)), old, newest)

			mustDo(t, err)
			if got.Push == nil || *got.Push != want {
				t.Errorf("newest %s: got push %+v, want %+v", names[1], got.Push, want)
			}
		}
	})
}
