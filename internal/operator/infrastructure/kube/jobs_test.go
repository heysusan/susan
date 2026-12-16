package kube_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apiresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.Executor = (*kube.JobExecutor)(nil)

type recordingTokens struct {
	issued  []string
	revoked []string
	err     error
}

func (r *recordingTokens) Issue(_ context.Context, project domain.ProjectID, run domain.RunID) error {
	if r.err != nil {
		return r.err
	}
	r.issued = append(r.issued, string(project)+"/"+string(run))
	return nil
}

func (r *recordingTokens) Revoke(_ context.Context, project domain.ProjectID, run domain.RunID) error {
	r.revoked = append(r.revoked, string(project)+"/"+string(run))
	return nil
}

func jobConfig() kube.JobConfig {
	return kube.JobConfig{
		Image: "registry.example.test/nexus-collector:1", QueueName: "runs", Endpoint: "plan.example.test:7443", TLSSecret: "nexus-collector-tls",
		Retries: 2, TTLSecondsAfterFinished: 86400, Heartbeat: 10 * time.Second,
		Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: apiresource.MustParse("500m")}},
	}
}

func jobsOn(funcs interceptor.Funcs, tokens *recordingTokens) (*kube.JobExecutor, client.Client) {
	c := fake.NewClientBuilder().WithInterceptorFuncs(funcs).WithObjects(runResource("proj-a", "run-1"), runResource("proj-b", "run-2")).Build()
	return kube.NewJobExecutor(c, c, jobConfig(), tokens), c
}

// runResource is the WorkflowRun of a run, as the API server holds it: the journal volume names it as its owner.
func runResource(project, run string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(workflowRunKind)
	obj.SetNamespace(project)
	obj.SetName(run)
	obj.SetUID(types.UID("uid-of-" + run))
	return obj
}

func journalOf(c client.Client, project, run string) (corev1.PersistentVolumeClaim, error) {
	var claim corev1.PersistentVolumeClaim
	err := c.Get(context.Background(), client.ObjectKey{Namespace: project, Name: kube.JournalClaimName(domain.RunID(run))}, &claim)
	return claim, err
}

func TestStartCreatesTheJournalVolumeOfTheRunOwnedByItsWorkflowRun(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})

	mustDo(t, exec.Start(context.Background(), startSpec()))

	claim, err := journalOf(c, "proj-a", "run-1")
	mustDo(t, err)
	if claim.Name != "nexus-journal-run-1" || !slices.Equal(claim.Spec.AccessModes, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOncePod}) {
		t.Errorf("got %q with access modes %v", claim.Name, claim.Spec.AccessModes)
	}
	if size := claim.Spec.Resources.Requests[corev1.ResourceStorage]; size.Cmp(apiresource.MustParse("500Mi")) != 0 {
		t.Errorf("got size %s", size.String())
	}
	owners := claim.OwnerReferences
	if len(owners) != 1 || owners[0].Kind != "WorkflowRun" || owners[0].APIVersion != "nexus.dashboard/v1alpha1" || owners[0].Name != "run-1" || owners[0].UID != "uid-of-run-1" {
		t.Errorf("got owners %+v", owners)
	}
	if claim.Labels["nexus.dashboard/run"] != "run-1" {
		t.Errorf("got labels %v", claim.Labels)
	}
}

func TestStartOfARunWhoseVolumeExistsStillCreatesItsJob(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), startSpec()))
	mustDo(t, c.Delete(context.Background(), &batchv1.Job{ObjectMeta: jobOf(t, c, "proj-a", "run-1").ObjectMeta}))

	mustDo(t, exec.Start(context.Background(), startSpec()))

	jobOf(t, c, "proj-a", "run-1")
}

func TestStartOfARunWithoutItsResourceCreatesNoJob(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	orphan := startSpec()
	orphan.Run = "run-9"

	err := exec.Start(context.Background(), orphan)

	var failed *kube.ExecutorError
	if !errors.As(err, &failed) || failed.Op != "start" {
		t.Fatalf("got %v", err)
	}
	var jobs batchv1.JobList
	mustDo(t, c.List(context.Background(), &jobs))
	if len(jobs.Items) != 0 {
		t.Errorf("got %d Jobs", len(jobs.Items))
	}
}

func TestDiscardDeletesTheJournalVolumeOfTheRun(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), startSpec()))

	mustDo(t, exec.Discard(context.Background(), "proj-a", "run-1"))

	if _, err := journalOf(c, "proj-a", "run-1"); !apierrors.IsNotFound(err) {
		t.Errorf("got %v, want the volume gone", err)
	}
	jobOf(t, c, "proj-a", "run-1") // the Job stays: its TTL removes it
}

func TestDiscardOfARunWithoutAVolumeSucceeds(t *testing.T) {
	exec, _ := jobsOn(interceptor.Funcs{}, &recordingTokens{})

	mustDo(t, exec.Discard(context.Background(), "proj-a", "run-1"))
}

func TestDiscardOnAClusterThatCannotAnswerGivesAnExecutorErrorWithItsCause(t *testing.T) {
	down := errors.New("connection refused")
	exec, _ := jobsOn(interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return down },
	}, &recordingTokens{})

	err := exec.Discard(context.Background(), "proj-a", "run-1")

	var failed *kube.ExecutorError
	if !errors.As(err, &failed) || failed.Op != "discard" || !errors.Is(err, down) {
		t.Errorf("got %v", err)
	}
}

func startSpec() application.StartSpec {
	return application.StartSpec{
		Run: "run-1", Project: "proj-a", Workflow: "factory/apply-change",
		Inputs: domain.NewInputs(map[string]string{"change": "valeur-tres-secrete"}),
	}
}

func jobOf(t *testing.T, c client.Client, project, run string) batchv1.Job {
	t.Helper()
	var job batchv1.Job
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: project, Name: kube.JobName(domain.RunID(run))}, &job))
	return job
}

func agentContainer(t *testing.T, job batchv1.Job) corev1.Container {
	t.Helper()
	containers := job.Spec.Template.Spec.Containers
	if len(containers) != 1 || containers[0].Name != "agent" {
		t.Fatalf("got containers %+v", containers)
	}
	return containers[0]
}

// collectorSidecar is the native sidecar of the pod: an init container that restarts always.
func collectorSidecar(t *testing.T, job batchv1.Job) corev1.Container {
	t.Helper()
	inits := job.Spec.Template.Spec.InitContainers
	if len(inits) != 1 || inits[0].Name != "collector" || inits[0].RestartPolicy == nil || *inits[0].RestartPolicy != corev1.ContainerRestartPolicyAlways {
		t.Fatalf("got init containers %+v", inits)
	}
	return inits[0]
}

func envOf(c corev1.Container) map[string]corev1.EnvVar {
	out := map[string]corev1.EnvVar{}
	for _, e := range c.Env {
		out[e.Name] = e
	}
	return out
}

func mountsOf(c corev1.Container) map[string]corev1.VolumeMount {
	out := map[string]corev1.VolumeMount{}
	for _, m := range c.VolumeMounts {
		out[m.MountPath] = m
	}
	return out
}

func started(t *testing.T, spec application.StartSpec) batchv1.Job {
	t.Helper()
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), spec))
	return jobOf(t, c, "proj-a", "run-1")
}

func TestStartCreatesAJobInTheNamespaceOfTheProjectForTheQueue(t *testing.T) {
	job := started(t, startSpec())
	if job.Name != "nexus-run-run-1" || job.Labels["kueue.x-k8s.io/queue-name"] != "runs" || job.Labels["nexus.dashboard/run"] != "run-1" {
		t.Errorf("got %q with labels %v", job.Name, job.Labels)
	}
	agent, collector := agentContainer(t, job), collectorSidecar(t, job)
	if agent.Image != "registry.example.test/nexus-collector:1" || collector.Image != agent.Image {
		t.Errorf("got images %q and %q, want the one image for both", agent.Image, collector.Image)
	}
	if !slices.Equal(agent.Command, []string{"/usr/local/bin/nexus-agent"}) || !slices.Equal(collector.Command, []string{"/usr/local/bin/nexus-collector"}) {
		t.Errorf("got commands %v and %v", agent.Command, collector.Command)
	}
}

func TestTheAgentIsConfiguredByItsEnvironmentAndNeverByTheInputValues(t *testing.T) {
	job := started(t, startSpec())
	container := agentContainer(t, job)
	env := envOf(container)
	for name, want := range map[string]string{
		"NEXUS_AGENT_RUN_ID": "run-1", "NEXUS_AGENT_WORKFLOW": "factory/apply-change", "NEXUS_AGENT_SOCKET": "/run/nexus/socket/collector.sock",
		"NEXUS_AGENT_INPUTS_DIR": "/run/nexus/inputs", "NEXUS_AGENT_HEARTBEAT": "10s", "NEXUS_AGENT_PLUGIN_MARKER": "/state/tmp/plugin.started",
	} {
		if env[name].Value != want {
			t.Errorf("%s: got %q, want %q", name, env[name].Value, want)
		}
	}
	if len(container.Args) != 0 || strings.Contains(job.String(), "valeur-tres-secrete") {
		t.Errorf("an input value reached the pod specification: args %v", container.Args)
	}
}

func TestTheCollectorIsConfiguredToRelayTheRunToTheOperator(t *testing.T) {
	env := envOf(collectorSidecar(t, started(t, startSpec())))
	for name, want := range map[string]string{
		"NEXUS_COLLECTOR_RUN_ID": "run-1", "NEXUS_COLLECTOR_ENDPOINT": "plan.example.test:7443",
		"NEXUS_COLLECTOR_TLS_CERT": "/run/nexus/tls/tls.crt", "NEXUS_COLLECTOR_TLS_KEY": "/run/nexus/tls/tls.key", "NEXUS_COLLECTOR_TLS_CA": "/run/nexus/tls/ca.crt",
		"NEXUS_COLLECTOR_SOCKET": "/run/nexus/socket/collector.sock", "NEXUS_COLLECTOR_JOURNAL_DIR": "/var/lib/nexus/journal",
		"NEXUS_COLLECTOR_STATES_DIR": "/state/awf/states", "NEXUS_COLLECTOR_HEARTBEAT": "10s",
	} {
		if env[name].Value != want {
			t.Errorf("%s: got %q, want %q", name, env[name].Value, want)
		}
	}
	token := env["NEXUS_COLLECTOR_TOKEN"]
	if token.Value != "" || token.ValueFrom == nil || token.ValueFrom.SecretKeyRef == nil || token.ValueFrom.SecretKeyRef.Name != kube.TokenSecretName("run-1") {
		t.Errorf("the token must come from a Secret reference, got %+v", token)
	}
}

// Spec run-agent, « Étape qui lit son environnement » : the container where the steps run holds neither the client
// certificate, nor its key, nor the token of the run, nor the journal, in its environment or in its mounted files.
func TestTheContainerOfTheStepsHoldsNoSecretOfTheControlPlane(t *testing.T) {
	for name, spec := range map[string]application.StartSpec{
		"run": startSpec(),
		"resume": func() application.StartSpec {
			s := startSpec()
			s.Resume = &domain.Resume{Predecessor: "run-0", From: "decide"}
			return s
		}(),
	} {
		job := started(t, spec)
		agent := agentContainer(t, job)
		for _, e := range agent.Env {
			if e.ValueFrom != nil || strings.Contains(e.Name, "TOKEN") || strings.Contains(e.Name, "TLS") || strings.Contains(e.Name, "ENDPOINT") || strings.Contains(e.Name, "DASHBOARD") {
				t.Errorf("%s: the agent has %s in its environment", name, e.Name)
			}
		}
		volumes := map[string]corev1.Volume{}
		for _, v := range job.Spec.Template.Spec.Volumes {
			volumes[v.Name] = v
		}
		for _, m := range agent.VolumeMounts {
			v := volumes[m.Name]
			if v.PersistentVolumeClaim != nil || (v.Secret != nil && v.Secret.SecretName != "nexus-inputs-run-1") {
				t.Errorf("%s: the agent mounts %s at %s", name, m.Name, m.MountPath)
			}
		}
		if _, has := mountsOf(agent)["/run/nexus/tls"]; has {
			t.Errorf("%s: the agent mounts the client certificate", name)
		}
	}
}

func TestEachContainerMountsOnlyWhatItNeeds(t *testing.T) {
	job := started(t, startSpec())
	volumes := map[string]corev1.Volume{}
	for _, v := range job.Spec.Template.Spec.Volumes {
		volumes[v.Name] = v
	}
	agent, collector := mountsOf(agentContainer(t, job)), mountsOf(collectorSidecar(t, job))

	if m := agent["/run/nexus/inputs"]; !m.ReadOnly || volumes[m.Name].Secret == nil || volumes[m.Name].Secret.SecretName != "nexus-inputs-run-1" {
		t.Errorf("inputs of the agent: %+v", m)
	}
	if m := collector["/run/nexus/tls"]; !m.ReadOnly || volumes[m.Name].Secret == nil || volumes[m.Name].Secret.SecretName != "nexus-collector-tls" {
		t.Errorf("certificate of the collector: %+v", m)
	}
	if m := collector["/var/lib/nexus/journal"]; m.ReadOnly || volumes[m.Name].PersistentVolumeClaim == nil || volumes[m.Name].PersistentVolumeClaim.ClaimName != string(kube.JournalClaimName("run-1")) {
		t.Errorf("journal of the collector: %+v", m)
	}
	// The socket is shared; the state of awf is written by the agent and only read by the collector.
	for path, readOnlyInCollector := range map[string]bool{"/run/nexus/socket": false, "/state": true} {
		a, c := agent[path], collector[path]
		if a.Name == "" || a.Name != c.Name || volumes[a.Name].EmptyDir == nil || a.ReadOnly || c.ReadOnly != readOnlyInCollector {
			t.Errorf("%s: agent %+v, collector %+v", path, a, c)
		}
	}
	if _, has := collector["/run/nexus/inputs"]; has {
		t.Error("the collector mounts the inputs of the workflow")
	}
}

func TestThePodRunsWithoutPrivilegesAndWithoutTheClusterToken(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})

	mustDo(t, exec.Start(context.Background(), startSpec()))

	pod := jobOf(t, c, "proj-a", "run-1").Spec.Template.Spec
	sc := agentContainer(t, jobOf(t, c, "proj-a", "run-1")).SecurityContext
	if side := collectorSidecar(t, jobOf(t, c, "proj-a", "run-1")).SecurityContext; !reflect.DeepEqual(side, sc) {
		t.Errorf("the sidecar runs with %+v, the agent with %+v", side, sc)
	}
	if pod.RestartPolicy != corev1.RestartPolicyNever || pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Errorf("got restart %q, automount %v", pod.RestartPolicy, pod.AutomountServiceAccountToken)
	}
	if sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
		sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) ||
		sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("got security context %+v", sc)
	}
}

// A run that fails costs tokens: the Job retries only when the infrastructure loses the pod.
func TestTheJobRetriesTheLossOfAPodAndNeverAFailedRun(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})

	mustDo(t, exec.Start(context.Background(), startSpec()))

	spec := jobOf(t, c, "proj-a", "run-1").Spec
	if spec.BackoffLimit == nil || *spec.BackoffLimit != 2 || spec.TTLSecondsAfterFinished == nil || *spec.TTLSecondsAfterFinished != 86400 {
		t.Errorf("got backoff %v ttl %v", spec.BackoffLimit, spec.TTLSecondsAfterFinished)
	}
	if spec.PodFailurePolicy == nil || len(spec.PodFailurePolicy.Rules) != 2 {
		t.Fatalf("got policy %+v", spec.PodFailurePolicy)
	}
	fail, ignore := spec.PodFailurePolicy.Rules[0], spec.PodFailurePolicy.Rules[1]
	if fail.Action != batchv1.PodFailurePolicyActionFailJob || fail.OnExitCodes == nil || fail.OnExitCodes.ContainerName == nil ||
		*fail.OnExitCodes.ContainerName != "agent" || fail.OnExitCodes.Operator != batchv1.PodFailurePolicyOnExitCodesOpNotIn ||
		!slices.Equal(fail.OnExitCodes.Values, []int32{0}) {
		t.Errorf("the first rule must fail the Job on any exit code of the agent but 0: %+v", fail)
	}
	if ignore.Action != batchv1.PodFailurePolicyActionIgnore || len(ignore.OnPodConditions) != 1 || ignore.OnPodConditions[0].Type != corev1.DisruptionTarget {
		t.Errorf("the second rule must ignore a disruption of the pod: %+v", ignore)
	}
}

func TestStartIssuesTheTokenBeforeTheJobAndStopsWhenItFails(t *testing.T) {
	tokens := &recordingTokens{}
	exec, _ := jobsOn(interceptor.Funcs{}, tokens)
	mustDo(t, exec.Start(context.Background(), startSpec()))
	if !slices.Equal(tokens.issued, []string{"proj-a/run-1"}) {
		t.Errorf("got %v", tokens.issued)
	}

	denied := errors.New("denied")
	failing, c := jobsOn(interceptor.Funcs{}, &recordingTokens{err: denied})
	err := failing.Start(context.Background(), startSpec())

	var failed *kube.ExecutorError
	if !errors.As(err, &failed) || failed.Op != "start" || !errors.Is(err, denied) {
		t.Errorf("got %v", err)
	}
	var jobs batchv1.JobList
	mustDo(t, c.List(context.Background(), &jobs))
	if len(jobs.Items) != 0 {
		t.Error("a Job exists without its token")
	}
}

func TestStartingARunTwiceCreatesOneJob(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})

	mustDo(t, exec.Start(context.Background(), startSpec()))
	mustDo(t, exec.Start(context.Background(), startSpec()))

	var jobs batchv1.JobList
	mustDo(t, c.List(context.Background(), &jobs))
	if len(jobs.Items) != 1 {
		t.Errorf("got %d Jobs", len(jobs.Items))
	}
}

func TestStopDeletesTheJobOfTheRunWhateverItsProject(t *testing.T) {
	tokens := &recordingTokens{}
	exec, c := jobsOn(interceptor.Funcs{}, tokens)
	mustDo(t, exec.Start(context.Background(), startSpec()))
	other := startSpec()
	other.Run, other.Project = "run-2", "proj-b"
	mustDo(t, exec.Start(context.Background(), other))

	mustDo(t, exec.Stop(context.Background(), "run-1"))

	var jobs batchv1.JobList
	mustDo(t, c.List(context.Background(), &jobs))
	if len(jobs.Items) != 1 || jobs.Items[0].Name != "nexus-run-run-2" {
		t.Errorf("got %d Jobs left", len(jobs.Items))
	}
	if !slices.Equal(tokens.revoked, []string{"proj-a/run-1"}) {
		t.Errorf("got revoked %v", tokens.revoked)
	}
}

func TestStopOfARunWithoutAJobSucceeds(t *testing.T) {
	exec, _ := jobsOn(interceptor.Funcs{}, &recordingTokens{})

	mustDo(t, exec.Stop(context.Background(), "run-1"))
}

func TestAClusterThatCannotAnswerGivesAnExecutorErrorWithItsCause(t *testing.T) {
	down := errors.New("connection refused")
	exec, _ := jobsOn(interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error { return down },
		List:   func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return down },
	}, &recordingTokens{})

	startErr := exec.Start(context.Background(), startSpec())
	stopErr := exec.Stop(context.Background(), "run-1")

	for op, err := range map[string]error{"start": startErr, "stop": stopErr} {
		var failed *kube.ExecutorError
		if !errors.As(err, &failed) || failed.Op != op || !errors.Is(err, down) || strings.Contains(err.Error(), "valeur-tres-secrete") {
			t.Errorf("%s: got %v", op, err)
		}
	}
}

func TestAResumeJobAsksToResumeFromAStepInsteadOfRunningAWorkflow(t *testing.T) {
	spec := startSpec()
	spec.Resume = &domain.Resume{Predecessor: "run-0", From: "decide"}
	env := envOf(agentContainer(t, started(t, spec)))
	// The workflow is named too: nexus-agent finds the pack of a resumed pack workflow by it.
	if env["NEXUS_AGENT_WORKFLOW"].Value != spec.Workflow || env["NEXUS_AGENT_RESUME_FROM"].Value != "decide" || env["NEXUS_AGENT_RUN_ID"].Value != "run-1" {
		t.Errorf("environnement : %v", env)
	}
}

func catchUpOf(t *testing.T, c client.Client, project, run string) batchv1.Job {
	t.Helper()
	var job batchv1.Job
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: project, Name: kube.CatchUpJobName(domain.RunID(run))}, &job))
	return job
}

func TestCatchUpStartsAJobWithTheCollectorAloneOnTheJournalOfTheRun(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})

	mustDo(t, exec.CatchUp(context.Background(), "proj-a", "run-1"))

	job := catchUpOf(t, c, "proj-a", "run-1")
	if job.Name != "nexus-catchup-run-1" || job.Labels["nexus.dashboard/run"] != "run-1" {
		t.Errorf("got %q with labels %v", job.Name, job.Labels)
	}
	if _, queued := job.Labels["kueue.x-k8s.io/queue-name"]; queued {
		t.Error("the catch-up goes through the queue: it would wait behind the runs")
	}
	if job.Spec.ActiveDeadlineSeconds == nil || *job.Spec.ActiveDeadlineSeconds != 24*3600 {
		t.Errorf("got deadline %v, want 24 h", job.Spec.ActiveDeadlineSeconds)
	}
	pod := job.Spec.Template.Spec
	if len(pod.Containers) != 1 || pod.Containers[0].Name != "collector" || !slices.Equal(pod.Containers[0].Args, []string{"--drain"}) || !slices.Equal(pod.Containers[0].Command, []string{"/usr/local/bin/nexus-collector"}) {
		t.Fatalf("got containers %+v", pod.Containers)
	}
	container := pod.Containers[0]
	if container.Image != "registry.example.test/nexus-collector:1" || container.SecurityContext == nil || !*container.SecurityContext.RunAsNonRoot {
		t.Errorf("got image %q, security context %+v", container.Image, container.SecurityContext)
	}
	claims, mounts := map[string]string{}, map[string]string{}
	for _, v := range pod.Volumes {
		if v.PersistentVolumeClaim != nil {
			claims[v.Name] = v.PersistentVolumeClaim.ClaimName
		}
	}
	for _, m := range container.VolumeMounts {
		mounts[m.Name] = m.MountPath
	}
	if claims["journal"] != "nexus-journal-run-1" || mounts["journal"] == "" || mounts["tls"] == "" {
		t.Errorf("got claims %v, mounts %v", claims, mounts)
	}
	env := map[string]corev1.EnvVar{}
	for _, e := range container.Env {
		env[e.Name] = e
	}
	if env["NEXUS_COLLECTOR_RUN_ID"].Value != "run-1" || env["NEXUS_COLLECTOR_ENDPOINT"].Value != "plan.example.test:7443" ||
		env["NEXUS_COLLECTOR_JOURNAL_DIR"].Value != mounts["journal"] || env["NEXUS_COLLECTOR_TOKEN"].ValueFrom == nil {
		t.Errorf("got env %v", env)
	}
	if _, has := env["NEXUS_COLLECTOR_WORKFLOW"]; has {
		t.Error("the catch-up knows a workflow: it must never run awf")
	}
}

func TestCatchUpTwiceIsNotAnError(t *testing.T) {
	exec, _ := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.CatchUp(context.Background(), "proj-a", "run-1"))

	mustDo(t, exec.CatchUp(context.Background(), "proj-a", "run-1"))
}

func TestCatchUpOnAClusterThatCannotAnswerGivesAnExecutorErrorWithItsCause(t *testing.T) {
	down := errors.New("connection refused")
	exec, _ := jobsOn(interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error { return down },
	}, &recordingTokens{})

	err := exec.CatchUp(context.Background(), "proj-a", "run-1")

	var failed *kube.ExecutorError
	if !errors.As(err, &failed) || failed.Op != "catch-up" || !errors.Is(err, down) {
		t.Errorf("got %v", err)
	}
}

func TestStopDeletesTheCatchUpOfTheRunToo(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.CatchUp(context.Background(), "proj-a", "run-1"))

	mustDo(t, exec.Stop(context.Background(), "run-1"))

	var jobs batchv1.JobList
	mustDo(t, c.List(context.Background(), &jobs))
	if len(jobs.Items) != 0 {
		t.Errorf("got %d Jobs left", len(jobs.Items))
	}
}

func TestJournalsListsTheJournalVolumesOfEveryProject(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), startSpec()))
	other := startSpec()
	other.Run, other.Project = "run-2", "proj-b"
	mustDo(t, exec.Start(context.Background(), other))
	mustDo(t, c.Create(context.Background(), &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: "data-of-someone-else"}}))

	journals, err := exec.Journals(context.Background())

	mustDo(t, err)
	got := map[string]bool{}
	for _, j := range journals {
		got[string(j.Project)+"/"+string(j.Run)] = true
	}
	if len(journals) != 2 || !got["proj-a/run-1"] || !got["proj-b/run-2"] {
		t.Errorf("got %+v", journals)
	}
}

func TestJournalsOnAClusterThatCannotAnswerGivesAnExecutorErrorWithItsCause(t *testing.T) {
	down := errors.New("connection refused")
	exec, _ := jobsOn(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return down },
	}, &recordingTokens{})

	_, err := exec.Journals(context.Background())

	var failed *kube.ExecutorError
	if !errors.As(err, &failed) || failed.Op != "journals" || !errors.Is(err, down) {
		t.Errorf("got %v", err)
	}
}

// Spec branch-merge, « Environment of the verification »: the agent container of a merge-change run holds no model
// variable, and the workspace containers keep the forge account of the project. Any other run keeps both model variables.
func TestMergeRunCredentials(t *testing.T) {
	modelVariables := func(job batchv1.Job) []string {
		var names []string
		for _, e := range agentContainer(t, job).Env {
			if e.Name == "ANTHROPIC_API_KEY" || e.Name == "CLAUDE_CODE_OAUTH_TOKEN" {
				names = append(names, e.Name)
			}
		}
		return names
	}
	forgeKeys := func(job batchv1.Job, container string) map[string]string {
		keys := map[string]string{}
		for _, c := range job.Spec.Template.Spec.InitContainers {
			if c.Name != container {
				continue
			}
			for _, e := range c.Env {
				if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == kube.CredentialsSecret {
					keys[e.Name] = e.ValueFrom.SecretKeyRef.Key
				}
			}
		}
		return keys
	}

	t.Run("a merge-change run has no model variable in its agent container and keeps forge-token in the push container", func(t *testing.T) {
		spec := stackSpec(environment())
		spec.Workflow = "merge-change"
		job := started(t, spec)
		if got := modelVariables(job); len(got) != 0 {
			t.Errorf("the agent of merge-change has %v in its environment", got)
		}
		for _, container := range []string{"workspace-clone", "workspace-push"} {
			if keys := forgeKeys(job, container); keys["FORGE_USER"] != "forge-user" || keys["FORGE_TOKEN"] != "forge-token" {
				t.Errorf("%s reads %v from the credentials, want forge-user and forge-token", container, keys)
			}
		}
	})

	t.Run("a flow-apply run keeps both model variables", func(t *testing.T) {
		spec := stackSpec(environment())
		spec.Workflow = "flow-apply"
		if got := modelVariables(started(t, spec)); !slices.Equal(got, []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}) {
			t.Errorf("the agent of flow-apply has %v, want both model variables", got)
		}
	})
}

// Spec branch-merge, « Hostile workspace » and « Push report forged in the workspace »: the push container of a
// merge-change run pushes in isolation the inputs of the verification and writes its report to the termination message of
// the container, never into the workspace; the one of any other run pushes as before.
func TestIsolatedPush(t *testing.T) {
	isolated := []string{"PUSH_ISOLATED", "PUSH_BRANCH", "PUSH_EXPECTED_HEAD", "PUSH_BASE", "PUSH_REPORT_FILE"}
	pushOf := func(t *testing.T, workflow string) corev1.Container {
		t.Helper()
		spec := stackSpec(environment())
		spec.Workflow = workflow
		spec.Inputs = domain.NewInputs(map[string]string{"branch": "change/export-csv", "expected_head": "m1", "base": "b1"})
		for _, c := range started(t, spec).Spec.Template.Spec.InitContainers {
			if c.Name == "workspace-push" {
				return c
			}
		}
		t.Fatal("no workspace-push container")
		return corev1.Container{}
	}

	t.Run("the push container of a merge-change run has the isolated push, its three inputs and the termination log as report file", func(t *testing.T) {
		env := envOf(pushOf(t, "merge-change"))
		want := map[string]string{
			"PUSH_ISOLATED": "1", "PUSH_BRANCH": "change/export-csv", "PUSH_EXPECTED_HEAD": "m1", "PUSH_BASE": "b1",
			"PUSH_REPORT_FILE": "/dev/termination-log",
		}
		for name, value := range want {
			if e, ok := env[name]; !ok || e.Value != value || e.ValueFrom != nil {
				t.Errorf("%s = %+v, want %q", name, e, value)
			}
		}
	})

	t.Run("the push container of a flow-apply run has none of the variables of the isolated push", func(t *testing.T) {
		env := envOf(pushOf(t, "flow-apply"))
		for _, name := range isolated {
			if e, ok := env[name]; ok {
				t.Errorf("the push of flow-apply has %+v", e)
			}
		}
	})
}
