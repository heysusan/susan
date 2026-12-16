package kube_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

func environment() domain.Environment {
	uid := int64(1000)
	return domain.Environment{
		Containers: []domain.Container{
			{Name: "api", Image: "app", After: []domain.Ordering{{Service: "db", Condition: domain.WaitHealthy}, {Service: "migrate", Condition: domain.WaitCompleted}},
				Ports: []int{8000}, User: &uid, MemoryBytes: 1 << 30, CPUMilli: 1500,
				Mounts: []domain.Mount{{Volume: "repo", Path: "/app", SubPath: "docker", ReadOnly: true}}},
			{Name: "db", Image: "postgres", Health: &domain.Health{Command: []string{"pg_isready"}, Interval: 5 * time.Second, StartPeriod: 20 * time.Second, Retries: 10},
				Mounts: []domain.Mount{{Volume: "data-db", Path: "/var/lib/postgresql"}}},
			{Name: "migrate", Image: "app", After: []domain.Ordering{{Service: "db", Condition: domain.WaitHealthy}}},
			{Name: "web", Image: "web", After: []domain.Ordering{{Service: "api", Condition: domain.WaitStarted}}},
		},
		Volumes: []domain.Volume{{Name: "repo", Kind: domain.RepoVolume}, {Name: "data-db", Kind: domain.ScratchVolume}, {Name: "cache", Kind: domain.MemoryVolume}},
		Hosts:   []domain.Host{{IP: "127.0.0.1", Names: []string{"api", "db"}}},
	}
}

func render(t *testing.T) *corev1.Pod {
	t.Helper()
	pod, err := kube.EnvironmentPod(environment(), kube.PodOptions{Name: "run-1", Namespace: "p", RepoURL: "https://forge.test/r.git", RepoRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	return pod
}

func names(cs []corev1.Container) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestRolesAndOrder(t *testing.T) {
	pod := render(t)
	// clone first; db is a sidecar (waited healthy), migrate an init (waited completed) after db, api a sidecar (waited started) after both.
	if got, want := names(pod.Spec.InitContainers), []string{"workspace-clone", "db", "migrate", "api"}; !equal(got, want) {
		t.Fatalf("init containers = %v, want %v", got, want)
	}
	if got, want := names(pod.Spec.Containers), []string{"web"}; !equal(got, want) {
		t.Fatalf("containers = %v, want %v", got, want)
	}
	restart := map[string]bool{}
	for _, c := range pod.Spec.InitContainers {
		restart[c.Name] = c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways
	}
	if !restart["db"] || !restart["api"] || restart["migrate"] || restart["workspace-clone"] {
		t.Fatalf("sidecars = %v, want db and api only", restart)
	}
}

func TestStartupProbeFollowsTheHealthcheck(t *testing.T) {
	var db corev1.Container
	for _, c := range render(t).Spec.InitContainers {
		if c.Name == "db" {
			db = c
		}
	}
	p := db.StartupProbe
	if p == nil || p.Exec.Command[0] != "pg_isready" || p.PeriodSeconds != 5 || p.FailureThreshold != 14 {
		t.Fatalf("probe = %+v, want period 5s and 10 retries + 4 periods of start period", p)
	}
}

func TestVolumesHostsAndSecurity(t *testing.T) {
	pod := render(t)
	media := map[string]corev1.StorageMedium{}
	for _, v := range pod.Spec.Volumes {
		media[v.Name] = v.EmptyDir.Medium
	}
	if len(media) != 4 || media["cache"] != corev1.StorageMediumMemory || media["repo"] != "" {
		t.Fatalf("volumes = %v, want repo, data-db, cache (memory) and tmp", media)
	}
	if len(pod.Spec.HostAliases) != 1 || pod.Spec.HostAliases[0].IP != "127.0.0.1" {
		t.Fatalf("host aliases = %v", pod.Spec.HostAliases)
	}
	if *pod.Spec.AutomountServiceAccountToken || pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Fatal("the pod must not mount a token and must not restart")
	}
	for _, c := range append(append([]corev1.Container{}, pod.Spec.InitContainers...), pod.Spec.Containers...) {
		if *c.SecurityContext.AllowPrivilegeEscalation || c.SecurityContext.Capabilities.Drop[0] != "ALL" {
			t.Fatalf("container %s is not hardened", c.Name)
		}
	}
}

func TestContainerFields(t *testing.T) {
	var api corev1.Container
	for _, c := range render(t).Spec.InitContainers {
		if c.Name == "api" {
			api = c
		}
	}
	if *api.SecurityContext.RunAsUser != 1000 || api.Ports[0].ContainerPort != 8000 {
		t.Fatalf("api = %+v", api)
	}
	if api.Resources.Limits.Memory().Value() != 1<<30 || api.Resources.Limits.Cpu().MilliValue() != 1500 {
		t.Fatalf("limits = %v", api.Resources.Limits)
	}
	if m := api.VolumeMounts[0]; m.SubPath != "docker" || !m.ReadOnly {
		t.Fatalf("mount = %+v", m)
	}
}

func TestCloneReceivesTheRepositoryByEnvironment(t *testing.T) {
	c := render(t).Spec.InitContainers[0]
	env := map[string]string{}
	for _, e := range c.Env {
		env[e.Name] = e.Value
	}
	if env["REPO_URL"] != "https://forge.test/r.git" || env["REPO_REF"] != "main" || c.Image != kube.DefaultCloneImage {
		t.Fatalf("clone = %+v", c)
	}
	for _, arg := range c.Command {
		if arg == "https://forge.test/r.git" {
			t.Fatal("the URL must not be in the script")
		}
	}
}

func TestDependencyCycle(t *testing.T) {
	env := domain.Environment{Containers: []domain.Container{
		{Name: "a", Image: "a", After: []domain.Ordering{{Service: "b", Condition: domain.WaitStarted}}},
		{Name: "b", Image: "b", After: []domain.Ordering{{Service: "a", Condition: domain.WaitStarted}}},
	}}
	var cycle *kube.DependencyCycleError
	if _, err := kube.EnvironmentPod(env, kube.PodOptions{}); !errors.As(err, &cycle) || len(cycle.Services) != 3 {
		t.Fatalf("err = %v, want a cycle a, b, a", err)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Spec branch-merge, « Hostile workspace »: the push container receives PushEnv after its own environment, which turns on
// the isolated push of a merge-change run.
func TestIsolatedPushEnvOfThePushContainer(t *testing.T) {
	pushEnv := []corev1.EnvVar{{Name: "PUSH_ISOLATED", Value: "1"}, {Name: "PUSH_BRANCH", Value: "change/export-csv"}}
	pod := corev1.PodSpec{Containers: []corev1.Container{{Name: "agent"}}}
	if err := kube.AddEnvironment(&pod, "agent", environment(), kube.PodOptions{RepoURL: "https://forge.test/r.git", RepoRef: "main",
		Push: true, PushEnv: pushEnv}); err != nil {
		t.Fatal(err)
	}
	var push *corev1.Container
	for i, c := range pod.InitContainers {
		if c.Name == "workspace-push" {
			push = &pod.InitContainers[i]
		}
	}
	if push == nil {
		t.Fatalf("no workspace-push in %v", names(pod.InitContainers))
	}
	if n := len(push.Env); n < len(pushEnv) || !slices.Equal(push.Env[n-len(pushEnv):], pushEnv) {
		t.Errorf("the push container ends its environment with %v, want %v appended", push.Env, pushEnv)
	}
	for _, c := range pod.InitContainers {
		if c.Name == "workspace-clone" && slices.ContainsFunc(c.Env, func(e corev1.EnvVar) bool { return e.Name == "PUSH_ISOLATED" }) {
			t.Errorf("the clone container receives PushEnv: %v", c.Env)
		}
	}
}
