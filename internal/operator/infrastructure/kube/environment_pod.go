package kube

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/workspace"
)

// DefaultCloneImage runs the first init container of an environment pod, which fetches the repository of the run.
const DefaultCloneImage = "alpine/git:2.47.2"

// PodOptions says where the pod lives and which commit its repository volume holds.
type PodOptions struct {
	Name       string
	Namespace  string
	RepoURL    string
	RepoRef    string // branch, tag or commit
	CloneImage string
	// CredentialsSecret, when set, gives the clone the forge account of the project (keys forge-user and forge-token).
	CredentialsSecret string
	// Push adds the push container, which hands the current branch of the clone to the branch of the same name on the
	// repository, when the agent asks for it or at the end of the pod.
	Push bool
	// VolumePrefix is put before the name of every volume the environment adds, so a volume of the stack cannot take the name
	// of one of the run ("state", "socket"). Empty for a pod of its own.
	VolumePrefix string
	// Sidecars makes every service that is not a one-shot a native sidecar, so the pod can end when the main container does.
	// A service nothing waits for would otherwise keep the pod, and the Job, running forever.
	Sidecars bool
	// Author, when set, is the name of the commits of the agent: the forge account of the project, with ForgeEmail.
	Author string
	// PushEnv is added to the environment of the push container: the isolated push of a merge-change run.
	PushEnv []corev1.EnvVar
}

// environmentParts is what an environment adds to a pod.
type environmentParts struct {
	InitContainers []corev1.Container
	Containers     []corev1.Container
	Volumes        []corev1.Volume
	HostAliases    []corev1.HostAlias
}

// EnvironmentPod renders an environment as one pod. A service that another waits to complete runs as an init container; a
// service that another waits to start or to be healthy runs as a native sidecar (an init container that stays up) with a
// startup probe, so the pod holds the next container back until the condition is met; the others are regular containers.
func EnvironmentPod(env domain.Environment, opts PodOptions) (*corev1.Pod, error) {
	parts, err := renderEnvironment(env, opts)
	if err != nil {
		return nil, err
	}
	return &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: opts.Name, Namespace: opts.Namespace, Labels: map[string]string{"app.kubernetes.io/name": "nexus-run-environment"}},
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			AutomountServiceAccountToken: ptr.To(false),
			SecurityContext:              &corev1.PodSecurityContext{SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
			InitContainers:               parts.InitContainers,
			Containers:                   parts.Containers,
			Volumes:                      parts.Volumes,
			HostAliases:                  parts.HostAliases,
		},
	}, nil
}

func renderEnvironment(env domain.Environment, opts PodOptions) (environmentParts, error) {
	order, err := startOrder(env.Containers)
	if err != nil {
		return environmentParts{}, err
	}
	waited := map[string]domain.Condition{} // the strongest condition any service waits for
	for _, c := range env.Containers {
		for _, o := range c.After {
			if rank(o.Condition) > rank(waited[o.Service]) {
				waited[o.Service] = o.Condition
			}
		}
	}
	prefixed := func(name string) string { return opts.VolumePrefix + name }

	var parts environmentParts
	parts.InitContainers = append(parts.InitContainers, cloneContainer(opts))
	for _, c := range order {
		k := container(c, waited[c.Name], opts.Sidecars)
		for i := range k.VolumeMounts {
			k.VolumeMounts[i].Name = prefixed(k.VolumeMounts[i].Name)
		}
		switch {
		case waited[c.Name] == domain.WaitCompleted:
			parts.InitContainers = append(parts.InitContainers, k)
		case waited[c.Name] == domain.WaitHealthy, waited[c.Name] == domain.WaitStarted, opts.Sidecars:
			k.RestartPolicy = ptr.To(corev1.ContainerRestartPolicyAlways)
			parts.InitContainers = append(parts.InitContainers, k)
		default:
			parts.Containers = append(parts.Containers, k)
		}
	}
	for _, v := range env.Volumes {
		src := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
		if v.Kind == domain.MemoryVolume {
			src.EmptyDir.Medium = corev1.StorageMediumMemory
		}
		parts.Volumes = append(parts.Volumes, corev1.Volume{Name: prefixed(v.Name), VolumeSource: src})
	}
	parts.Volumes = append(parts.Volumes, corev1.Volume{Name: prefixed("tmp"), VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
	for _, h := range env.Hosts {
		parts.HostAliases = append(parts.HostAliases, corev1.HostAlias{IP: h.IP, Hostnames: h.Names})
	}
	return parts, nil
}

// reservedNames are the containers a run already has.
var reservedNames = []string{"agent", "collector", cloneName, pushName}

// mountWorkspace is where the clone of the repository appears in the main container; awf starts there.
const mountWorkspace = "/state/work"

// AddEnvironment adds an environment to the pod of a run: the clone of the repository, the services as init containers and
// native sidecars (after the containers the pod already has), their volumes and host names. The main container, the one that
// runs awf, gets the clone at /state/work as its working directory. The sidecars carry startup probes, so the main container
// starts once every service that has a healthcheck is healthy.
func AddEnvironment(pod *corev1.PodSpec, main string, env domain.Environment, opts PodOptions) error {
	for _, c := range env.Containers {
		if slices.Contains(reservedNames, dnsLabel(c.Name)) {
			return &ReservedNameError{Service: c.Name}
		}
	}
	if opts.VolumePrefix == "" {
		opts.VolumePrefix = "env-"
	}
	opts.Sidecars = true
	parts, err := renderEnvironment(env, opts)
	if err != nil {
		return err
	}
	pod.InitContainers = append(pod.InitContainers, parts.InitContainers...)
	if opts.Push {
		// Last: sidecars stop in reverse order, so the push gets SIGTERM first and the most of the grace.
		pod.InitContainers = append(pod.InitContainers, pushContainer(opts))
	}
	pod.Containers = append(pod.Containers, parts.Containers...)
	pod.Volumes = append(pod.Volumes, parts.Volumes...)
	pod.HostAliases = append(pod.HostAliases, parts.HostAliases...)
	for i := range pod.Containers {
		if pod.Containers[i].Name != main {
			continue
		}
		pod.Containers[i].VolumeMounts = append(pod.Containers[i].VolumeMounts,
			corev1.VolumeMount{Name: opts.VolumePrefix + domain.RepoVolumeName, MountPath: mountWorkspace})
		pod.Containers[i].Env = append(pod.Containers[i].Env, corev1.EnvVar{Name: "NEXUS_AGENT_WORKDIR", Value: mountWorkspace})
		if opts.Author == "" {
			pod.Containers[i].Env = append(pod.Containers[i].Env, gitTrustsTheClone...)
		} else {
			email := application.ForgeEmail(opts.Author)
			pod.Containers[i].Env = append(pod.Containers[i].Env, gitConfigOfTheAgent(opts.Author, email)...)
			pod.Containers[i].Env = append(pod.Containers[i].Env,
				corev1.EnvVar{Name: "GIT_AUTHOR_NAME", Value: opts.Author}, corev1.EnvVar{Name: "GIT_AUTHOR_EMAIL", Value: email},
				corev1.EnvVar{Name: "GIT_COMMITTER_NAME", Value: opts.Author}, corev1.EnvVar{Name: "GIT_COMMITTER_EMAIL", Value: email})
		}
		if opts.Push {
			pod.Containers[i].Env = append(pod.Containers[i].Env, corev1.EnvVar{Name: "NEXUS_AGENT_PUSH_DIR", Value: mountWorkspace + "/.git"})
		}
	}
	return nil
}

// ReservedNameError: a service of the stack has the name of a container the run already has.
type ReservedNameError struct{ Service string }

func (*ReservedNameError) Error() string {
	return "A service of the stack has the name of a container of the run."
}

func rank(c domain.Condition) int {
	switch c {
	case domain.WaitCompleted:
		return 3
	case domain.WaitHealthy:
		return 2
	case domain.WaitStarted:
		return 1
	}
	return 0
}

func hardened() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: ptr.To(false),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
}

const (
	cloneName = "workspace-clone"
	pushName  = "workspace-push"
)

// cloneScript fetches the repository into REPO_DIR (see workspace.CloneScript).
const cloneScript = workspace.CloneScript

// pushScript pushes when the agent asks, or at the end of the pod (see workspace.PushFunctions).
const pushScript = `set -u
export GIT_TERMINAL_PROMPT=0
` + workspace.PushFunctions + `
push_wait`

// pushContainer is a native sidecar that waits for the agent to ask for the push once awf is over, pushes, and writes what it
// did for the agent, which hands it to the operator with the result of the run. When the kubelet stops it before (an agent
// killed, a pod deleted), it pushes then: that report reaches its log only. It exits 0 either way: the phase of the pod
// does not depend on it.
func pushContainer(o PodOptions) corev1.Container {
	c := cloneContainer(o)
	c.Name = pushName
	c.Command = []string{"sh", "-c", pushScript}
	c.RestartPolicy = ptr.To(corev1.ContainerRestartPolicyAlways)
	c.Env = append(slices.DeleteFunc(c.Env, func(e corev1.EnvVar) bool { return e.Name == "REPO_REF" }), o.PushEnv...)
	return c
}

// gitTrustsTheClone tells every git of a container to trust the clone: its volume belongs to root and git runs as 65532,
// which git refuses as "dubious ownership". The pod serves one run, so the check protects nothing here; the push sets the
// same (workspace.PushFunctions).
var gitTrustsTheClone = []corev1.EnvVar{
	{Name: "GIT_CONFIG_COUNT", Value: "1"}, {Name: "GIT_CONFIG_KEY_0", Value: "safe.directory"}, {Name: "GIT_CONFIG_VALUE_0", Value: "*"},
}

// gitConfigOfTheAgent adds the identity to the configuration of gitTrustsTheClone: the workflows read it through
// `git config user.name` and `user.email` (flow-accept names the reviewer so), which the GIT_AUTHOR_* variables do not answer.
func gitConfigOfTheAgent(name, email string) []corev1.EnvVar {
	return []corev1.EnvVar{
		{Name: "GIT_CONFIG_COUNT", Value: "3"}, {Name: "GIT_CONFIG_KEY_0", Value: "safe.directory"}, {Name: "GIT_CONFIG_VALUE_0", Value: "*"},
		{Name: "GIT_CONFIG_KEY_1", Value: "user.name"}, {Name: "GIT_CONFIG_VALUE_1", Value: name},
		{Name: "GIT_CONFIG_KEY_2", Value: "user.email"}, {Name: "GIT_CONFIG_VALUE_2", Value: email},
	}
}

// cloneContainer fetches one commit (a branch, a tag or a hash) into the repo volume. The values come through the environment,
// never through the script.
func cloneContainer(o PodOptions) corev1.Container {
	image := o.CloneImage
	if image == "" {
		image = DefaultCloneImage
	}
	sc := hardened()
	sc.ReadOnlyRootFilesystem = ptr.To(true)
	sc.RunAsNonRoot = ptr.To(true)
	sc.RunAsUser, sc.RunAsGroup = ptr.To(int64(65532)), ptr.To(int64(65532))
	env := []corev1.EnvVar{
		{Name: "REPO_URL", Value: o.RepoURL}, {Name: "REPO_REF", Value: o.RepoRef}, {Name: "REPO_DIR", Value: "/repo"}, {Name: "HOME", Value: "/tmp"},
	}
	env = append(env, gitTrustsTheClone...)
	if o.CredentialsSecret != "" {
		key := func(k string) *corev1.EnvVarSource {
			return &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: o.CredentialsSecret}, Key: k}}
		}
		env = append(env, corev1.EnvVar{Name: "FORGE_USER", ValueFrom: key("forge-user")}, corev1.EnvVar{Name: "FORGE_TOKEN", ValueFrom: key("forge-token")})
	}
	return corev1.Container{
		Name:                     cloneName,
		Image:                    image,
		Command:                  []string{"sh", "-c", cloneScript},
		Env:                      env,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		SecurityContext:          sc,
		VolumeMounts: []corev1.VolumeMount{
			{Name: o.VolumePrefix + domain.RepoVolumeName, MountPath: "/repo"},
			{Name: o.VolumePrefix + "tmp", MountPath: "/tmp"},
		},
	}
}

func container(c domain.Container, waited domain.Condition, sidecar bool) corev1.Container {
	k := corev1.Container{
		Name:            dnsLabel(c.Name),
		Image:           c.Image,
		Command:         c.Command,
		Args:            c.Args,
		WorkingDir:      c.WorkingDir,
		SecurityContext: hardened(),
	}
	for _, e := range c.Env {
		k.Env = append(k.Env, corev1.EnvVar{Name: e.Name, Value: e.Value})
	}
	for _, p := range c.Ports {
		k.Ports = append(k.Ports, corev1.ContainerPort{ContainerPort: int32(p)})
	}
	for _, m := range c.Mounts {
		k.VolumeMounts = append(k.VolumeMounts, corev1.VolumeMount{Name: m.Volume, MountPath: m.Path, SubPath: m.SubPath, ReadOnly: m.ReadOnly})
	}
	k.SecurityContext.RunAsUser, k.SecurityContext.RunAsGroup = c.User, c.Group
	if c.MemoryBytes > 0 || c.CPUMilli > 0 {
		k.Resources.Limits = corev1.ResourceList{}
		if c.MemoryBytes > 0 {
			k.Resources.Limits[corev1.ResourceMemory] = *resource.NewQuantity(c.MemoryBytes, resource.BinarySI)
		}
		if c.CPUMilli > 0 {
			k.Resources.Limits[corev1.ResourceCPU] = *resource.NewMilliQuantity(c.CPUMilli, resource.DecimalSI)
		}
	}
	if (waited == domain.WaitHealthy || sidecar && waited != domain.WaitCompleted) && c.Health != nil {
		k.StartupProbe = startupProbe(*c.Health)
	}
	return k
}

// startupProbe turns a Compose healthcheck into a probe that holds the pod back until it passes. Compose retries a failing check
// "retries" times after the start period; the probe gets the same number of attempts after the same delay.
func startupProbe(h domain.Health) *corev1.Probe {
	period := seconds(h.Interval, 30, 1, 10)
	timeout := seconds(h.Timeout, 30, 1, 30)
	retries := h.Retries
	if retries == 0 {
		retries = 3
	}
	grace := int((h.StartPeriod + time.Duration(period)*time.Second - 1) / (time.Duration(period) * time.Second))
	return &corev1.Probe{
		ProbeHandler:     corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: h.Command}},
		PeriodSeconds:    int32(period),
		TimeoutSeconds:   int32(timeout),
		FailureThreshold: int32(retries + grace),
	}
}

// seconds returns d in whole seconds, or def when d is zero, held between lo and hi.
func seconds(d time.Duration, def, lo, hi int) int {
	s := def
	if d > 0 {
		s = int(d / time.Second)
	}
	return min(max(s, lo), hi)
}

var notLabel = regexp.MustCompile(`[^a-z0-9-]+`)

func dnsLabel(name string) string {
	n := strings.Trim(notLabel.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(n) > 63 {
		n = strings.TrimRight(n[:63], "-")
	}
	return n
}

// startOrder sorts the containers so that each follows the services it waits for. Ties keep the order of the input, which is
// sorted by name.
func startOrder(all []domain.Container) ([]domain.Container, error) {
	byName := map[string]domain.Container{}
	for _, c := range all {
		byName[c.Name] = c
	}
	state := map[string]int{} // 1 visiting, 2 done
	var out []domain.Container
	var visit func(name string, path []string) error
	visit = func(name string, path []string) error {
		switch state[name] {
		case 2:
			return nil
		case 1:
			return &DependencyCycleError{Services: append(path, name)}
		}
		state[name] = 1
		c := byName[name]
		deps := make([]string, 0, len(c.After))
		for _, o := range c.After {
			if _, ok := byName[o.Service]; ok {
				deps = append(deps, o.Service)
			}
		}
		sort.Strings(deps)
		for _, d := range deps {
			if err := visit(d, append(path, name)); err != nil {
				return err
			}
		}
		state[name] = 2
		out = append(out, c)
		return nil
	}
	for _, c := range all {
		if err := visit(c.Name, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DependencyCycleError reports services that wait for one another. Services lists the cycle.
type DependencyCycleError struct{ Services []string }

func (*DependencyCycleError) Error() string {
	return "The services of the environment wait for one another and cannot start."
}
