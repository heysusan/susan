package domain

import "time"

// Environment is the set of services a run needs next to its agent, in the model of a pod: the containers, the volumes they
// share and the names they use for one another. It is converted from a Compose project (infrastructure/compose) and rendered as
// a pod (infrastructure/kube). Everything the conversion could not carry over is a Warning.
type Environment struct {
	Containers []Container
	Volumes    []Volume
	Hosts      []Host
	Warnings   []Warning
}

// Container is one service.
type Container struct {
	Name        string
	Image       string
	Command     []string // Compose entrypoint
	Args        []string // Compose command
	Env         []EnvVar
	Ports       []int
	Mounts      []Mount
	Health      *Health
	After       []Ordering
	User        *int64
	Group       *int64
	WorkingDir  string
	MemoryBytes int64
	CPUMilli    int64
	// Exec lists the programs nexus-exec may run in the container, from the label nexus.exec of the service. None: no execution.
	Exec []string
	// Build is set when the image is built from a context of the repository; nil otherwise. Image is then the name Compose
	// gives the image.
	Build *Build
}

// Build is a Compose build whose context is a folder of the repository. Context is relative to the root of the clone, with
// slashes ("." for the root); Dockerfile is relative to the context.
type Build struct {
	Context    string
	Dockerfile string
	Target     string
	Args       map[string]string
}

type EnvVar struct{ Name, Value string }

// Mount puts a volume at Path. SubPath is relative to the root of the volume.
type Mount struct {
	Volume   string
	Path     string
	SubPath  string
	ReadOnly bool
}

// VolumeKind says where the content of a volume comes from.
type VolumeKind string

const (
	// RepoVolume holds the clone of the repository of the run, at its commit. The bind mounts of the project point into it.
	RepoVolume VolumeKind = "repo"
	// ScratchVolume starts empty and ends with the run: a named volume of Compose.
	ScratchVolume VolumeKind = "scratch"
	// MemoryVolume is a scratch volume in memory: a tmpfs of Compose.
	MemoryVolume VolumeKind = "memory"
)

type Volume struct {
	Name string
	Kind VolumeKind
}

// RepoVolumeName is the name of the volume that holds the clone.
const RepoVolumeName = "repo"

// Health is a Compose healthcheck. Command is the program and its arguments, without the shell form.
type Health struct {
	Command     []string
	Interval    time.Duration
	Timeout     time.Duration
	StartPeriod time.Duration
	Retries     int
}

// Condition is what a service waits for in another before it starts.
type Condition string

const (
	WaitStarted   Condition = "started"
	WaitHealthy   Condition = "healthy"
	WaitCompleted Condition = "completed"
)

// Ordering says that a container starts after Service reached Condition.
type Ordering struct {
	Service   string
	Condition Condition
}

// Host is a name that resolves to an address inside the pod.
type Host struct {
	IP    string
	Names []string
}

// Severity of a finding. A warning is a feature the pod does not carry: it is left out and reported, and the run starts. An
// error is a finding the run is refused for: Environment.Check turns the errors into a RefusedError.
type Severity string

const (
	WarningSeverity Severity = "warning"
	ErrorSeverity   Severity = "error"
)

// Feature names what could not be converted. The names are stable: a project may choose to accept one.
type Feature string

const (
	FeatureBuild           Feature = "build"
	FeatureHostGateway     Feature = "extra_hosts.host-gateway"
	FeatureHostPath        Feature = "volumes.host-path"
	FeatureExternalVolume  Feature = "volumes.external"
	FeaturePrivileged      Feature = "privileged"
	FeatureCapAdd          Feature = "cap_add"
	FeatureDevices         Feature = "devices"
	FeatureNetworkMode     Feature = "network_mode"
	FeaturePidIpc          Feature = "pid-ipc"
	FeatureSysctls         Feature = "sysctls"
	FeatureUlimits         Feature = "ulimits"
	FeatureConfigsSecrets  Feature = "configs-secrets"
	FeatureShmSize         Feature = "shm_size"
	FeatureUser            Feature = "user.name"
	FeatureHealthcheck     Feature = "healthcheck.form"
	FeaturePortConflict    Feature = "ports.conflict"
	FeatureUnsetVariable   Feature = "interpolation.unset"
	FeaturePublishedPort   Feature = "ports.published"
	FeatureRoot            Feature = "user.root"
	FeatureExternalNetwork Feature = "networks.external"
)

// Warning reports a feature of a service that the pod does not carry. Detail names the value at fault, when there is one.
type Warning struct {
	Severity Severity
	Service  string
	Feature  Feature
	Reason   string
	Detail   string
}

// RefusedError says the environment holds findings the run is refused for. Warnings lists them, each naming its service.
type RefusedError struct{ Warnings []Warning }

func (*RefusedError) Error() string { return "the environment holds services the run is refused for" }

// Check returns a RefusedError when a finding has the error severity, nil otherwise.
func (e Environment) Check() error {
	var refused []Warning
	for _, w := range e.Warnings {
		if w.Severity == ErrorSeverity {
			refused = append(refused, w)
		}
	}
	if len(refused) == 0 {
		return nil
	}
	return &RefusedError{Warnings: refused}
}

// Repository is the commit of the project a run works on: the clone of the repository goes into the pod at this commit.
type Repository struct {
	URL string
	Ref string // branch, tag or commit
}
