package kube

import (
	"context"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apiresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

const (
	queueLabel = "kueue.x-k8s.io/queue-name"
	runLabel   = "nexus.dashboard/run"
	agentName  = "agent"
	inputsDir  = "/run/nexus/inputs"
	tlsDir     = "/run/nexus/tls"
	journalDir = "/var/lib/nexus/journal"

	collectorName = "collector"
	// ponytail: fixed, the maximum of the design (24 h). A setting when a cluster needs another.
	catchUpDeadline = 24 * time.Hour
)

// JobName is the name of the Job of a run.
func JobName(id domain.RunID) string { return "nexus-run-" + string(id) }

// CatchUpJobName is the name of the Job that delivers the journal of a run whose pod is over.
func CatchUpJobName(id domain.RunID) string { return "nexus-catchup-" + string(id) }

// TokenSecretName is the name of the Secret that holds the token of a run, which the agent presents to the control plane.
func TokenSecretName(id domain.RunID) string { return "nexus-token-" + string(id) }

// JournalClaimName is the name of the PersistentVolumeClaim that holds the journal of a run.
func JournalClaimName(id domain.RunID) string { return "nexus-journal-" + string(id) }

// ponytail: fixed size, the disk limit of the journal (500 Mo in the design). A setting when a project needs another.
var journalSize = apiresource.MustParse("500Mi")

// TokenIssuer makes the token of a run before its pod starts and removes it when the run is stopped. The security
// change defines how a token is made; the executor only needs it to exist under TokenSecretName.
type TokenIssuer interface {
	Issue(ctx context.Context, project domain.ProjectID, run domain.RunID) error
	Revoke(ctx context.Context, project domain.ProjectID, run domain.RunID) error
}

// JobConfig sets the Jobs. Retries is the Job's backoff limit: it counts the loss of a pod, never a failed run.
type JobConfig struct {
	Image                   string
	QueueName               string // the LocalQueue of the project namespace, whose ClusterQueue holds the global ceiling
	ServiceAccount          string
	Endpoint                string // address of the control plane
	TLSSecret               string // the Secret with tls.crt, tls.key and ca.crt, in the project namespace
	Retries                 int32
	TTLSecondsAfterFinished int32
	Heartbeat               time.Duration // how often the agent beats: the operator counts the silence in these intervals
	Resources               corev1.ResourceRequirements
}

// JobExecutor runs each run as a Job that Kueue admits from the queue of its project.
type JobExecutor struct {
	r      client.Reader
	c      client.Client
	cfg    JobConfig
	tokens TokenIssuer
}

// NewJobExecutor reads Jobs through r, which should read from the API server: a stop that does not see a Job just
// created would leave its pod running.
func NewJobExecutor(r client.Reader, c client.Client, cfg JobConfig, tokens TokenIssuer) *JobExecutor {
	return &JobExecutor{r: r, c: c, cfg: cfg, tokens: tokens}
}

func (e *JobExecutor) Start(ctx context.Context, spec application.StartSpec) error {
	// The Job is built first: a run the stack refuses leaves no token and no volume behind.
	job, err := e.job(spec)
	if err != nil {
		return &ExecutorError{Op: "start", Err: err}
	}
	if err := e.tokens.Issue(ctx, spec.Project, spec.Run); err != nil {
		return &ExecutorError{Op: "start", Err: err}
	}
	// The volume comes before the Job: a pod must never start without the journal that outlives it.
	claim, err := e.journal(ctx, spec)
	if err != nil {
		return &ExecutorError{Op: "start", Err: err}
	}
	objects := []client.Object{claim}
	if spec.Environment != nil {
		// The account of the run comes before its pod: the pod names it.
		owner, err := e.ownerRef(ctx, spec.Project, spec.Run)
		if err != nil {
			return &ExecutorError{Op: "start", Err: err}
		}
		objects = append(objects, e.execObjects(spec, owner)...)
	}
	for _, obj := range append(objects, job) {
		if err := e.c.Create(ctx, obj); err != nil && !apierrors.IsAlreadyExists(err) {
			return &ExecutorError{Op: "start", Err: err}
		}
	}
	return nil
}

// journal is the volume of the journal of a run. Its owner is the WorkflowRun: deleting the run deletes the volume.
func (e *JobExecutor) journal(ctx context.Context, spec application.StartSpec) (*corev1.PersistentVolumeClaim, error) {
	owner, err := e.ownerRef(ctx, spec.Project, spec.Run)
	if err != nil {
		return nil, err
	}
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: string(spec.Project), Name: JournalClaimName(spec.Run), Labels: map[string]string{runLabel: string(spec.Run)},
			OwnerReferences: []metav1.OwnerReference{owner},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOncePod},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: journalSize}},
		},
	}, nil
}

// Discard deletes the journal volume of a run whose result is acknowledged. A run without a volume is not an error.
func (e *JobExecutor) Discard(ctx context.Context, project domain.ProjectID, id domain.RunID) error {
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: string(project), Name: JournalClaimName(id)}}
	if err := e.c.Delete(ctx, claim); err != nil && !apierrors.IsNotFound(err) {
		return &ExecutorError{Op: "discard", Err: err}
	}
	if err := e.dropExecAccess(ctx, project, id); err != nil {
		return &ExecutorError{Op: "discard", Err: err}
	}
	return nil
}

// Stop deletes the Job of the run, in whichever project it lives, and its pods with it.
func (e *JobExecutor) Stop(ctx context.Context, id domain.RunID) error {
	var jobs batchv1.JobList
	if err := e.r.List(ctx, &jobs, client.MatchingLabels{runLabel: string(id)}); err != nil {
		return &ExecutorError{Op: "stop", Err: err}
	}
	for i := range jobs.Items {
		job := &jobs.Items[i]
		if err := e.c.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil && !apierrors.IsNotFound(err) {
			return &ExecutorError{Op: "stop", Err: err}
		}
		if err := e.tokens.Revoke(ctx, domain.ProjectID(job.Namespace), id); err != nil {
			return &ExecutorError{Op: "stop", Err: err}
		}
		if err := e.dropExecAccess(ctx, domain.ProjectID(job.Namespace), id); err != nil {
			return &ExecutorError{Op: "stop", Err: err}
		}
	}
	return nil
}

func secretVolume(name, secret string) corev1.Volume {
	return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: secret}}}
}

func restricted() *corev1.SecurityContext {
	no, yes := false, true
	return &corev1.SecurityContext{
		RunAsNonRoot:             &yes,
		AllowPrivilegeEscalation: &no,
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

// CatchUp creates the Job that delivers the journal of a run whose pod is over: nexus-collector alone, in drain mode, on
// the journal volume. It does not go through Kueue: it uses next to nothing and must not wait behind the runs. The Job
// fails by itself after catchUpDeadline.
func (e *JobExecutor) CatchUp(ctx context.Context, project domain.ProjectID, id domain.RunID) error {
	no := false
	retries, deadline := e.cfg.Retries, int64(catchUpDeadline.Seconds())
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: string(project), Name: CatchUpJobName(id), Labels: map[string]string{runLabel: string(id)}},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &retries,
			ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{runLabel: string(id)}},
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyNever,
					ServiceAccountName:           e.cfg.ServiceAccount,
					AutomountServiceAccountToken: &no,
					Volumes: []corev1.Volume{
						secretVolume("tls", e.cfg.TLSSecret),
						{Name: "journal", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: JournalClaimName(id)}}},
					},
					Containers: []corev1.Container{{
						Name: collectorName, Image: e.cfg.Image, Command: []string{collectorCommand}, Args: []string{"--drain"}, Resources: e.cfg.Resources,
						Env: []corev1.EnvVar{
							{Name: "NEXUS_COLLECTOR_RUN_ID", Value: string(id)},
							{Name: "NEXUS_COLLECTOR_ENDPOINT", Value: e.cfg.Endpoint},
							{Name: "NEXUS_COLLECTOR_TLS_CERT", Value: tlsDir + "/tls.crt"},
							{Name: "NEXUS_COLLECTOR_TLS_KEY", Value: tlsDir + "/tls.key"},
							{Name: "NEXUS_COLLECTOR_TLS_CA", Value: tlsDir + "/ca.crt"},
							{Name: "NEXUS_COLLECTOR_JOURNAL_DIR", Value: journalDir},
							{Name: "NEXUS_COLLECTOR_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: TokenSecretName(id)}, Key: "token",
							}}},
						},
						VolumeMounts: []corev1.VolumeMount{
							{Name: "tls", MountPath: tlsDir, ReadOnly: true},
							{Name: "journal", MountPath: journalDir},
						},
						SecurityContext: restricted(),
					}},
				},
			},
		},
	}
	if ttl := e.cfg.TTLSecondsAfterFinished; ttl > 0 {
		job.Spec.TTLSecondsAfterFinished = &ttl
	}
	if err := e.c.Create(ctx, job); err != nil && !apierrors.IsAlreadyExists(err) {
		return &ExecutorError{Op: "catch-up", Err: err}
	}
	return nil
}

// Journals lists the journal volumes of every project: the claims that carry the label of a run and its journal name.
func (e *JobExecutor) Journals(ctx context.Context) ([]application.Journal, error) {
	var claims corev1.PersistentVolumeClaimList
	if err := e.r.List(ctx, &claims, client.HasLabels{runLabel}); err != nil {
		return nil, &ExecutorError{Op: "journals", Err: err}
	}
	var out []application.Journal
	for _, claim := range claims.Items {
		id := domain.RunID(claim.Labels[runLabel])
		if claim.Name != JournalClaimName(id) {
			continue
		}
		out = append(out, application.Journal{Project: domain.ProjectID(claim.Namespace), Run: id, CreatedAt: claim.CreationTimestamp.Time})
	}
	return out, nil
}

// pluginMarker is the file the plugin creates when it starts, in the writable TMPDIR of the image.
const pluginMarker = stateDir + "/tmp/plugin.started"

const (
	// socketDir is shared by the two containers: nexus-collector listens on the socket, nexus-agent and the plugin speak
	// to it.
	socketDir  = "/run/nexus/socket"
	socketPath = socketDir + "/collector.sock"
	// stateDir is the home of awf in the image (XDG_DATA_HOME): its state files live under stateDir/awf/states.
	stateDir = "/state"
	// The image has nexus-agent for entrypoint: each container names its command.
	agentCommand     = "/usr/local/bin/nexus-agent"
	collectorCommand = "/usr/local/bin/nexus-collector"
)

// job is the pod of a run: nexus-agent, the main container, runs awf and the steps of the workflow; nexus-collector, a
// native sidecar started before it and stopped after it, is the only way out of the pod towards the operator. The
// client certificate, the token of the run and the journal are mounted in the sidecar only: a step that lists its
// environment and its files finds none of them.
func (e *JobExecutor) job(spec application.StartSpec) (*batchv1.Job, error) {
	labels := map[string]string{runLabel: string(spec.Run)}
	jobLabels := map[string]string{runLabel: string(spec.Run), queueLabel: e.cfg.QueueName}
	retries := e.cfg.Retries
	ttl := e.cfg.TTLSecondsAfterFinished
	no := false
	agent := agentName
	always := corev1.ContainerRestartPolicyAlways
	collector := corev1.Container{
		Name: collectorName, Image: e.cfg.Image, Command: []string{collectorCommand}, Resources: e.cfg.Resources,
		RestartPolicy: &always, // a native sidecar: an init container that keeps running beside the main one
		Env: []corev1.EnvVar{
			{Name: "NEXUS_COLLECTOR_RUN_ID", Value: string(spec.Run)},
			{Name: "NEXUS_COLLECTOR_ENDPOINT", Value: e.cfg.Endpoint},
			{Name: "NEXUS_COLLECTOR_TLS_CERT", Value: tlsDir + "/tls.crt"},
			{Name: "NEXUS_COLLECTOR_TLS_KEY", Value: tlsDir + "/tls.key"},
			{Name: "NEXUS_COLLECTOR_TLS_CA", Value: tlsDir + "/ca.crt"},
			{Name: "NEXUS_COLLECTOR_SOCKET", Value: socketPath},
			{Name: "NEXUS_COLLECTOR_JOURNAL_DIR", Value: journalDir},
			{Name: "NEXUS_COLLECTOR_STATES_DIR", Value: stateDir + "/awf/states"},
			{Name: "NEXUS_COLLECTOR_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: TokenSecretName(spec.Run)}, Key: "token",
			}}},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: "tls", MountPath: tlsDir, ReadOnly: true},
			{Name: "journal", MountPath: journalDir},
			{Name: "socket", MountPath: socketDir},
			{Name: "state", MountPath: stateDir, ReadOnly: true}, // the state file of a suspended run is read when it is sent
		},
		SecurityContext: restricted(),
	}
	main := corev1.Container{
		Name: agentName, Image: e.cfg.Image, Command: []string{agentCommand}, Resources: e.cfg.Resources,
		Env: []corev1.EnvVar{
			{Name: "NEXUS_AGENT_RUN_ID", Value: string(spec.Run)},
			{Name: "NEXUS_AGENT_SOCKET", Value: socketPath},
			{Name: "NEXUS_AGENT_INPUTS_DIR", Value: inputsDir},
			{Name: "NEXUS_AGENT_PLUGIN_MARKER", Value: pluginMarker},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: "inputs", MountPath: inputsDir, ReadOnly: true},
			{Name: "socket", MountPath: socketDir},
			{Name: "state", MountPath: stateDir},
		},
		SecurityContext: restricted(),
	}
	main.Env = append(main.Env, corev1.EnvVar{Name: "NEXUS_AGENT_WORKFLOW", Value: spec.Workflow})
	if spec.Resume != nil {
		// nexus-agent asks the collector for the state file of the predecessor, then runs `awf resume --from`; it finds the
		// pack of a resumed pack workflow by the name of the workflow.
		main.Env = append(main.Env, corev1.EnvVar{Name: "NEXUS_AGENT_RESUME_FROM", Value: spec.Resume.From})
	}
	if e.cfg.Heartbeat > 0 {
		beat := e.cfg.Heartbeat.String()
		main.Env = append(main.Env, corev1.EnvVar{Name: "NEXUS_AGENT_HEARTBEAT", Value: beat})
		collector.Env = append(collector.Env, corev1.EnvVar{Name: "NEXUS_COLLECTOR_HEARTBEAT", Value: beat})
	}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: string(spec.Project), Name: JobName(spec.Run), Labels: jobLabels},
		Spec: batchv1.JobSpec{
			BackoffLimit: &retries,
			// A run that exits with a code other than 0 is over: awf already used the tokens, and a retry would spend
			// them again. A pod the infrastructure takes away does not count and is replaced.
			PodFailurePolicy: &batchv1.PodFailurePolicy{Rules: []batchv1.PodFailurePolicyRule{
				{Action: batchv1.PodFailurePolicyActionFailJob, OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{
					ContainerName: &agent, Operator: batchv1.PodFailurePolicyOnExitCodesOpNotIn, Values: []int32{0},
				}},
				{Action: batchv1.PodFailurePolicyActionIgnore, OnPodConditions: []batchv1.PodFailurePolicyOnPodConditionsPattern{
					{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue},
				}},
			}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyNever,
					ServiceAccountName:           e.cfg.ServiceAccount,
					AutomountServiceAccountToken: &no,
					Volumes: []corev1.Volume{
						secretVolume("inputs", SecretName(spec.Run)), secretVolume("tls", e.cfg.TLSSecret),
						{Name: "journal", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: JournalClaimName(spec.Run)}}},
						{Name: "socket", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
						{Name: "state", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
					},
					InitContainers: []corev1.Container{collector},
					Containers:     []corev1.Container{main},
				},
			},
		},
	}
	if ttl > 0 {
		job.Spec.TTLSecondsAfterFinished = &ttl
	}
	if spec.Environment != nil {
		if spec.Repository == nil {
			return nil, &MissingRepositoryError{Run: spec.Run}
		}
		opts := PodOptions{RepoURL: spec.Repository.URL, RepoRef: spec.Repository.Ref, CredentialsSecret: CredentialsSecret, CloneImage: e.cfg.Image, Push: true,
			Author: application.ForgeUser(spec.Project)}
		if spec.Workflow == mergeWorkflow {
			opts.PushEnv = isolatedPushEnv(spec.Inputs)
		}
		if err := AddEnvironment(&job.Spec.Template.Spec, agentName, *spec.Environment, opts); err != nil {
			return nil, err
		}
		withExecAccess(&job.Spec.Template.Spec, labels, spec.Run)
		if spec.Workflow != mergeWorkflow { // the merge runs no model: its agent holds no model credential
			withModelKey(&job.Spec.Template.Spec)
		}
		if spec.Image != "" { // the image the project derives from nexus-runner with its tools; the other containers keep the base
			job.Spec.Template.Spec.Containers[0].Image = spec.Image
		}
		// The push runs once the agent is over, within the grace of the pod, which the services share.
		job.Spec.Template.Spec.TerminationGracePeriodSeconds = ptr.To(int64(pushGrace))
		// A repository that refuses the clone refuses it again: the Job fails at once, and the run with it.
		clone := cloneName
		job.Spec.PodFailurePolicy.Rules = append([]batchv1.PodFailurePolicyRule{{Action: batchv1.PodFailurePolicyActionFailJob,
			OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{ContainerName: &clone, Operator: batchv1.PodFailurePolicyOnExitCodesOpNotIn, Values: []int32{0}},
		}}, job.Spec.PodFailurePolicy.Rules...)
	}
	return job, nil
}

// pushGrace is the time, in seconds, the push container has to hand the commits of the run to the forge.
const pushGrace = 120

// mergeWorkflow is the workflow that merges a change into main without a model.
const mergeWorkflow = "merge-change"

// isolatedPushEnv turns on the isolated push of a merge-change run (see workspace.PushFunctions) with the inputs of the
// verification. The report goes to the termination message of the push container, outside the workspace the agent writes.
func isolatedPushEnv(in domain.Inputs) []corev1.EnvVar {
	value := func(k string) string { v, _ := in.Value(k); return v }
	return []corev1.EnvVar{
		{Name: "PUSH_ISOLATED", Value: "1"}, {Name: "PUSH_BRANCH", Value: value("branch")},
		{Name: "PUSH_EXPECTED_HEAD", Value: value("expected_head")}, {Name: "PUSH_BASE", Value: value("base")},
		{Name: "PUSH_REPORT_FILE", Value: "/dev/termination-log"},
	}
}

// withModelKey gives the agent, which runs awf and the model, the credential of the model from the credentials of the
// project: the key of the API or the OAuth token of Claude Code, each optional since the project holds one of the two. No
// other container reads them.
func withModelKey(pod *corev1.PodSpec) {
	for i := range pod.Containers {
		if pod.Containers[i].Name != agentName {
			continue
		}
		for _, v := range [][2]string{{"ANTHROPIC_API_KEY", "anthropic-api-key"}, {"CLAUDE_CODE_OAUTH_TOKEN", "claude-code-oauth-token"}} {
			pod.Containers[i].Env = append(pod.Containers[i].Env, corev1.EnvVar{Name: v[0], ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: CredentialsSecret}, Key: v[1], Optional: ptr.To(true)},
			}})
		}
	}
}

// Reservation is what the pod of the run requests on the cluster, from the Job that Start would create.
func (e *JobExecutor) Reservation(spec application.StartSpec) (domain.Reservation, error) {
	job, err := e.job(spec)
	if err != nil {
		return domain.Reservation{}, &ExecutorError{Op: "reserve", Err: err}
	}
	return podReservation(job.Spec.Template.Spec), nil
}

// podReservation sums the CPU and memory requests, or the limit when the request is absent, of the containers and the
// sidecars of a pod. A plain init container runs before the others and is not summed.
func podReservation(pod corev1.PodSpec) domain.Reservation {
	var res domain.Reservation
	add := func(c corev1.Container) {
		res.CPUMilli += reserved(c.Resources, corev1.ResourceCPU).MilliValue()
		res.MemoryBytes += reserved(c.Resources, corev1.ResourceMemory).Value()
	}
	for _, c := range pod.Containers {
		add(c)
	}
	for _, c := range pod.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			add(c)
		}
	}
	return res
}

// reserved is the request of a resource, or its limit when the request is absent.
func reserved(r corev1.ResourceRequirements, name corev1.ResourceName) *apiresource.Quantity {
	if q, ok := r.Requests[name]; ok {
		return &q
	}
	q := r.Limits[name]
	return &q
}
