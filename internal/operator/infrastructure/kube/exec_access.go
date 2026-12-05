package kube

import (
	"context"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

const (
	// ExecLabel marks the pods whose agent may run commands in the other containers of its pod (nexus-exec).
	ExecLabel = "nexus.dashboard/exec"
	// CommandsLabel marks the ConfigMap of a run that lists, by container, the programs the admission policy admits.
	CommandsLabel = "nexus.dashboard/exec-commands"

	// tokenDir is where client-go looks for the token, the CA and the namespace of the pod it runs in.
	tokenDir      = "/var/run/secrets/kubernetes.io/serviceaccount"
	tokenVolume   = "exec-token"
	tokenLifetime = int64(3600) // the kubelet renews the projected token before it expires
)

// ExecAccountName is the name of the ServiceAccount, the Role and the RoleBinding of a run with services.
func ExecAccountName(id domain.RunID) string { return "nexus-exec-" + string(id) }

// ownerRef names the WorkflowRun of the run as the owner of what the run creates: deleting the run deletes them.
func (e *JobExecutor) ownerRef(ctx context.Context, project domain.ProjectID, run domain.RunID) (metav1.OwnerReference, error) {
	owner := &unstructured.Unstructured{}
	owner.SetGroupVersionKind(gvk)
	if err := e.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: string(run)}, owner); err != nil {
		return metav1.OwnerReference{}, err
	}
	return metav1.OwnerReference{APIVersion: gvk.GroupVersion().String(), Kind: gvk.Kind, Name: owner.GetName(), UID: owner.GetUID()}, nil
}

// execObjects are the account of a run with services and its binding. The Role has no rule: the name of the pod, which
// Kubernetes gives, is not known before the pod exists, and a rule without resourceNames would cover every pod.
// GrantExec adds the rule.
func (e *JobExecutor) execObjects(spec application.StartSpec, owner metav1.OwnerReference) []client.Object {
	meta := func() metav1.ObjectMeta {
		return metav1.ObjectMeta{
			Namespace: string(spec.Project), Name: ExecAccountName(spec.Run),
			Labels: map[string]string{runLabel: string(spec.Run)}, OwnerReferences: []metav1.OwnerReference{owner},
		}
	}
	commands := meta()
	commands.Labels = map[string]string{runLabel: string(spec.Run), CommandsLabel: "true"}
	data := map[string]string{}
	for _, c := range spec.Environment.Containers {
		if len(c.Exec) > 0 {
			data[c.Name] = strings.Join(c.Exec, "\n")
		}
	}
	return []client.Object{
		// The commands come first: the policy denies what it finds no list for, so the list exists before any right does.
		&corev1.ConfigMap{ObjectMeta: commands, Data: data},
		&corev1.ServiceAccount{ObjectMeta: meta()},
		&rbacv1.Role{ObjectMeta: meta()},
		&rbacv1.RoleBinding{
			ObjectMeta: meta(),
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: ExecAccountName(spec.Run)},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Namespace: string(spec.Project), Name: ExecAccountName(spec.Run)}},
		},
	}
}

// withExecAccess gives the pod the account of its run and the token of that account in the agent container only. The pod
// itself mounts no token: a service container, which runs the code of the project, never holds a right on the API.
func withExecAccess(pod *corev1.PodSpec, labels map[string]string, run domain.RunID) {
	pod.ServiceAccountName = ExecAccountName(run)
	labels[ExecLabel] = "true"
	lifetime := tokenLifetime
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: tokenVolume, VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
		Sources: []corev1.VolumeProjection{
			{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token", ExpirationSeconds: &lifetime}},
			{ConfigMap: &corev1.ConfigMapProjection{
				LocalObjectReference: corev1.LocalObjectReference{Name: "kube-root-ca.crt"},
				Items:                []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}},
			}},
			{DownwardAPI: &corev1.DownwardAPIProjection{Items: []corev1.DownwardAPIVolumeFile{
				{Path: "namespace", FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.namespace"}},
			}}},
		},
	}}})
	for i := range pod.Containers {
		if pod.Containers[i].Name != agentName {
			continue
		}
		field := func(path string) *corev1.EnvVarSource {
			return &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: path}}
		}
		pod.Containers[i].VolumeMounts = append(pod.Containers[i].VolumeMounts, corev1.VolumeMount{Name: tokenVolume, MountPath: tokenDir, ReadOnly: true})
		pod.Containers[i].Env = append(pod.Containers[i].Env,
			corev1.EnvVar{Name: "NEXUS_POD_NAME", ValueFrom: field("metadata.name")},
			corev1.EnvVar{Name: "NEXUS_POD_NAMESPACE", ValueFrom: field("metadata.namespace")},
			corev1.EnvVar{Name: "NEXUS_EXEC_ACCOUNT", Value: ExecAccountName(run)}, // named in the trace of each execution
		)
	}
}

// GrantExec limits the Role of each run with services to the live pods of that run: pods/exec, create, by resourceNames.
// A pass that finds the Role right changes nothing; a pod without a Role (a run without services) is left alone.
// ponytail: a timer pass (the sweep) and not a watch of the pods: nexus-exec retries for as long as the sweep takes.
func (e *JobExecutor) GrantExec(ctx context.Context) error {
	var pods corev1.PodList
	if err := e.r.List(ctx, &pods, client.HasLabels{ExecLabel}); err != nil {
		return &ExecutorError{Op: "grant-exec", Err: err}
	}
	live := map[client.ObjectKey][]string{}
	for _, pod := range pods.Items {
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed || pod.DeletionTimestamp != nil {
			continue
		}
		key := client.ObjectKey{Namespace: pod.Namespace, Name: ExecAccountName(domain.RunID(pod.Labels[runLabel]))}
		live[key] = append(live[key], pod.Name)
	}
	for key, names := range live {
		slices.Sort(names)
		var role rbacv1.Role
		if err := e.r.Get(ctx, key, &role); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return &ExecutorError{Op: "grant-exec", Err: err}
		}
		want := []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods/exec"}, Verbs: []string{"create"}, ResourceNames: names}}
		if rulesEqual(role.Rules, want) {
			continue
		}
		role.Rules = want
		if err := e.c.Update(ctx, &role); err != nil && !apierrors.IsNotFound(err) {
			return &ExecutorError{Op: "grant-exec", Err: err}
		}
	}
	return nil
}

func rulesEqual(a, b []rbacv1.PolicyRule) bool {
	return slices.EqualFunc(a, b, func(x, y rbacv1.PolicyRule) bool {
		return slices.Equal(x.APIGroups, y.APIGroups) && slices.Equal(x.Resources, y.Resources) &&
			slices.Equal(x.Verbs, y.Verbs) && slices.Equal(x.ResourceNames, y.ResourceNames)
	})
}

// dropExecAccess deletes the account, the Role and the binding of a run. What is already gone is not an error.
func (e *JobExecutor) dropExecAccess(ctx context.Context, project domain.ProjectID, run domain.RunID) error {
	meta := metav1.ObjectMeta{Namespace: string(project), Name: ExecAccountName(run)}
	for _, obj := range []client.Object{&corev1.ConfigMap{ObjectMeta: meta}, &corev1.ServiceAccount{ObjectMeta: meta}, &rbacv1.Role{ObjectMeta: meta}, &rbacv1.RoleBinding{ObjectMeta: meta}} {
		if err := e.c.Delete(ctx, obj); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}
