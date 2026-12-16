package kube_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

const tokenDir = "/var/run/secrets/kubernetes.io/serviceaccount"

func execRole(t *testing.T, c client.Client) (rbacv1.Role, error) {
	t.Helper()
	var role rbacv1.Role
	err := c.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: kube.ExecAccountName("run-1")}, &role)
	return role, err
}

func TestARunWithAStackGetsItsOwnAccountWithoutAnyRightYet(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), stackSpec(environment())))

	key := client.ObjectKey{Namespace: "proj-a", Name: kube.ExecAccountName("run-1")}
	var account corev1.ServiceAccount
	var binding rbacv1.RoleBinding
	mustDo(t, c.Get(context.Background(), key, &account))
	mustDo(t, c.Get(context.Background(), key, &binding))
	role, err := execRole(t, c)
	mustDo(t, err)
	// An empty resourceNames list would mean every pod: the Role holds no rule until the pod of the run exists.
	if len(role.Rules) != 0 {
		t.Errorf("rules = %+v, want none before the pod exists", role.Rules)
	}
	if len(binding.Subjects) != 1 || binding.Subjects[0].Name != account.Name || binding.RoleRef.Name != role.Name {
		t.Errorf("binding = %+v", binding)
	}
	for _, owner := range [][]metav1.OwnerReference{account.OwnerReferences, role.OwnerReferences, binding.OwnerReferences} {
		if len(owner) != 1 || owner[0].Kind != "WorkflowRun" || owner[0].Name != "run-1" {
			t.Errorf("owner = %+v, want the WorkflowRun, so the objects go with the run", owner)
		}
	}
}

func TestARunWithoutAStackGetsNoAccount(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), startSpec()))
	if _, err := execRole(t, c); !apierrors.IsNotFound(err) {
		t.Errorf("err = %v, want no Role for a run without services", err)
	}
	if got := jobOf(t, c, "proj-a", "run-1").Spec.Template.Spec.ServiceAccountName; got != "" {
		t.Errorf("service account = %q, want the configured one", got)
	}
}

func TestTheTokenOfTheRunIsMountedInTheAgentOnly(t *testing.T) {
	job := started(t, stackSpec(environment()))
	pod := job.Spec.Template.Spec
	if pod.ServiceAccountName != kube.ExecAccountName("run-1") {
		t.Errorf("service account = %q", pod.ServiceAccountName)
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Error("the pod must not mount a token by itself: it goes to the agent only")
	}
	if _, ok := mountsOf(agentContainer(t, job))[tokenDir]; !ok {
		t.Error("the agent does not get the token")
	}
	env := envOf(agentContainer(t, job))
	if env["NEXUS_POD_NAME"].ValueFrom == nil || env["NEXUS_POD_NAMESPACE"].ValueFrom == nil {
		t.Error("the agent does not know its pod")
	}
	others := append(slices.Clone(pod.InitContainers), pod.Containers[1:]...)
	for _, c := range others {
		if _, ok := mountsOf(c)[tokenDir]; ok {
			t.Errorf("%s mounts the token of the run", c.Name)
		}
		for _, name := range []string{"NEXUS_POD_NAME", "NEXUS_POD_NAMESPACE"} {
			if _, ok := envOf(c)[name]; ok {
				t.Errorf("%s has %s", c.Name, name)
			}
		}
	}
}

func execPod(name string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: name, Labels: map[string]string{"nexus.dashboard/run": "run-1", kube.ExecLabel: "true"}},
		Status:     corev1.PodStatus{Phase: phase},
	}
}

func TestTheRightIsLimitedToThePodOfTheRun(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), stackSpec(environment())))
	mustDo(t, c.Create(context.Background(), execPod("nexus-run-run-1-abcde", corev1.PodRunning)))

	mustDo(t, exec.GrantExec(context.Background()))
	mustDo(t, exec.GrantExec(context.Background())) // a second pass changes nothing

	role, err := execRole(t, c)
	mustDo(t, err)
	if len(role.Rules) != 1 {
		t.Fatalf("rules = %+v", role.Rules)
	}
	rule := role.Rules[0]
	if !slices.Equal(rule.Resources, []string{"pods/exec"}) || !slices.Equal(rule.Verbs, []string{"create"}) ||
		!slices.Equal(rule.ResourceNames, []string{"nexus-run-run-1-abcde"}) || !slices.Equal(rule.APIGroups, []string{""}) {
		t.Errorf("rule = %+v, want pods/exec on that pod alone", rule)
	}
}

func TestAReplacementPodTakesTheRightOfTheLostOne(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), stackSpec(environment())))
	mustDo(t, c.Create(context.Background(), execPod("nexus-run-run-1-old", corev1.PodFailed)))
	mustDo(t, c.Create(context.Background(), execPod("nexus-run-run-1-new", corev1.PodPending)))

	mustDo(t, exec.GrantExec(context.Background()))

	role, err := execRole(t, c)
	mustDo(t, err)
	if len(role.Rules) != 1 || !slices.Equal(role.Rules[0].ResourceNames, []string{"nexus-run-run-1-new"}) {
		t.Errorf("rules = %+v, want the live pod only", role.Rules)
	}
}

func TestAPodWhoseRunHasNoAccountIsLeftAlone(t *testing.T) {
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, c.Create(context.Background(), execPod("nexus-run-run-1-abcde", corev1.PodRunning)))
	mustDo(t, exec.GrantExec(context.Background()))
	if _, err := execRole(t, c); !apierrors.IsNotFound(err) {
		t.Errorf("err = %v, want no Role created for a pod", err)
	}
}

func TestTheAccountIsRemovedWithTheRun(t *testing.T) {
	for name, end := range map[string]func(*kube.JobExecutor) error{
		"stop":    func(e *kube.JobExecutor) error { return e.Stop(context.Background(), "run-1") },
		"discard": func(e *kube.JobExecutor) error { return e.Discard(context.Background(), "proj-a", "run-1") },
	} {
		t.Run(name, func(t *testing.T) {
			exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
			mustDo(t, exec.Start(context.Background(), stackSpec(environment())))
			mustDo(t, end(exec))
			key := client.ObjectKey{Namespace: "proj-a", Name: kube.ExecAccountName("run-1")}
			for _, obj := range []client.Object{&corev1.ConfigMap{}, &corev1.ServiceAccount{}, &rbacv1.Role{}, &rbacv1.RoleBinding{}} {
				if err := c.Get(context.Background(), key, obj); !apierrors.IsNotFound(err) {
					t.Errorf("%T: err = %v, want it gone", obj, err)
				}
			}
		})
	}
}

func TestTheProgramsDeclaredByTheServicesAreListedForThePolicy(t *testing.T) {
	env := environment()
	env.Containers[0].Exec = []string{"composer", "vendor/bin/phpunit"}
	exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
	mustDo(t, exec.Start(context.Background(), stackSpec(env)))

	var list corev1.ConfigMap
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: kube.ExecAccountName("run-1")}, &list))
	if list.Labels[kube.CommandsLabel] != "true" {
		t.Errorf("labels = %v, the policy selects the list by its label", list.Labels)
	}
	if got := list.Data[env.Containers[0].Name]; got != "composer\nvendor/bin/phpunit" {
		t.Errorf("data = %v", list.Data)
	}
	if len(list.Data) != 1 {
		t.Errorf("data = %v, a container without programs must have no entry", list.Data)
	}
}

// Spec branch-merge, « Integrity of the verified commit »: the agent cannot exec into the container that reports the push.
func TestNoExecIntoThePush(t *testing.T) {
	t.Run("the commands listed for the policy name only the containers of the stack", func(t *testing.T) {
		env := environment()
		for i := range env.Containers {
			env.Containers[i].Exec = []string{"true"}
		}
		spec := stackSpec(env)
		spec.Workflow = "merge-change"
		exec, c := jobsOn(interceptor.Funcs{}, &recordingTokens{})
		mustDo(t, exec.Start(context.Background(), spec))

		var list corev1.ConfigMap
		mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: kube.ExecAccountName("run-1")}, &list))
		stack := map[string]bool{}
		for _, s := range env.Containers {
			stack[s.Name] = true
		}
		for name := range list.Data {
			if !stack[name] {
				t.Errorf("commands listed for %q, which is not a container of the stack", name)
			}
		}
		if _, ok := list.Data["workspace-push"]; ok {
			t.Error("commands listed for workspace-push")
		}
	})

	t.Run("a stack service named workspace-push is refused", func(t *testing.T) {
		env := environment()
		env.Containers = append(env.Containers, domain.Container{Name: "workspace-push", Image: "x", Exec: []string{"sh"}})
		spec := stackSpec(env)
		spec.Workflow = "merge-change"
		exec, _ := jobsOn(interceptor.Funcs{}, &recordingTokens{})
		err := exec.Start(context.Background(), spec)

		var reserved *kube.ReservedNameError
		if !errors.As(err, &reserved) || reserved.Service != "workspace-push" {
			t.Errorf("err = %v, want ReservedNameError for workspace-push", err)
		}
	})
}
