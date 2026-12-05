// Package compose converts a Docker Compose project into a domain.Environment. Compose files are loaded, merged and
// interpolated by compose-go, so the files are read as docker compose reads them. What the pod cannot carry is left out of
// the Environment and reported as a domain.Warning.
package compose

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/sirupsen/logrus"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Request names the files to convert. Files are merged in order, like docker compose -f a -f b.
type Request struct {
	Files      []string
	WorkingDir string // bind mounts below it become paths of the repository clone; defaults to the folder of the first file
	Profiles   []string
	Env        map[string]string // values for the interpolation, over the .env file of WorkingDir
	Name       string            // project name, for the interpolation of ${COMPOSE_PROJECT_NAME}
	// AllowRoot lists the services the project allows to run as root. Any other service must name a numeric user other than 0.
	AllowRoot []string
}

// Convert reads the files and returns the environment, services sorted by name.
func Convert(ctx context.Context, req Request) (domain.Environment, error) {
	if len(req.Files) == 0 {
		return domain.Environment{}, &NoFileError{}
	}
	workdir := req.WorkingDir
	if workdir == "" {
		workdir = filepath.Dir(req.Files[0])
	}
	workdir, err := filepath.Abs(workdir)
	if err != nil {
		return domain.Environment{}, &LoadError{Files: req.Files, cause: err}
	}
	name := req.Name
	if name == "" {
		name = "environment"
	}
	env := make([]string, 0, len(req.Env))
	for k, v := range req.Env {
		env = append(env, k+"="+v)
	}
	sort.Strings(env)

	var project *types.Project
	unset, err := captureUnset(func() error {
		opts := []cli.ProjectOptionsFn{cli.WithWorkingDirectory(workdir), cli.WithEnv(env)}
		// compose-go looks for .env in the current directory of the process; the one of the project is read instead.
		if dotenv := filepath.Join(workdir, ".env"); fileExists(dotenv) {
			opts = append(opts, cli.WithEnvFiles(dotenv))
		}
		opts = append(opts, cli.WithDotEnv, cli.WithProfiles(req.Profiles), cli.WithName(name))
		options, err := cli.NewProjectOptions(req.Files, opts...)
		if err != nil {
			return err
		}
		project, err = options.LoadProject(ctx)
		return err
	})
	if err != nil {
		return domain.Environment{}, &LoadError{Files: req.Files, cause: err}
	}
	if len(project.Services) == 0 {
		return domain.Environment{}, &NoServiceError{Files: req.Files}
	}

	c := converter{workdir: workdir, project: project, allowRoot: req.AllowRoot, volumes: map[string]domain.Volume{}, claimed: map[int]string{}}
	for _, variable := range unset {
		c.warn("", domain.FeatureUnsetVariable, "the variable is not set and is read as an empty string", variable)
	}
	names := project.ServiceNames()
	for _, n := range names {
		c.service(project.Services[n])
	}
	c.checkHealthy()
	c.out.Hosts = append(c.out.Hosts, domain.Host{IP: "127.0.0.1", Names: names})
	c.out.Hosts = append(c.out.Hosts, c.hosts...)
	c.out.Volumes = append([]domain.Volume{{Name: domain.RepoVolumeName, Kind: domain.RepoVolume}}, c.sortedVolumes()...)
	return c.out, nil
}

type converter struct {
	workdir   string
	project   *types.Project
	out       domain.Environment
	volumes   map[string]domain.Volume
	hosts     []domain.Host
	claimed   map[int]string // port -> first service that declares it
	allowRoot []string
}

func (c *converter) warn(service string, feature domain.Feature, reason, detail string) {
	c.report(domain.WarningSeverity, service, feature, reason, detail)
}

// refuse reports a finding the run is refused for.
func (c *converter) refuse(service string, feature domain.Feature, reason, detail string) {
	c.report(domain.ErrorSeverity, service, feature, reason, detail)
}

func (c *converter) report(severity domain.Severity, service string, feature domain.Feature, reason, detail string) {
	c.out.Warnings = append(c.out.Warnings, domain.Warning{
		Severity: severity, Service: service, Feature: feature, Reason: reason, Detail: detail,
	})
}

func (c *converter) service(s types.ServiceConfig) {
	ct := domain.Container{
		Name:       s.Name,
		Image:      s.Image,
		Command:    []string(s.Entrypoint),
		Args:       []string(s.Command),
		WorkingDir: s.WorkingDir,
		Exec:       programs(s.Labels[ExecLabel]),
	}
	if s.Build != nil {
		detail := s.Build.Context // a Git or HTTP URL stays as it is
		if filepath.IsAbs(detail) {
			if rel, err := filepath.Rel(c.workdir, detail); err == nil {
				detail = filepath.ToSlash(rel) // the folder of the conversion stays out of the warning (D7)
			}
		}
		c.warn(s.Name, domain.FeatureBuild, "the image is built from a context; the pod pulls the image by name, which you publish beforehand", detail)
		if ct.Image == "" {
			ct.Image = c.project.Name + "-" + s.Name // the name docker compose gives a built image
		}
		ct.Build = c.build(*s.Build)
	}
	c.externalNetworks(s)

	keys := make([]string, 0, len(s.Environment))
	for k := range s.Environment {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := s.Environment[k]; v != nil {
			ct.Env = append(ct.Env, domain.EnvVar{Name: k, Value: *v})
		}
	}

	c.ports(&ct, s)
	c.mounts(&ct, s)
	c.health(&ct, s)
	c.after(&ct, s)
	c.extraHosts(s)
	c.user(&ct, s)
	c.resources(&ct, s)
	c.unsupported(s)
	c.out.Containers = append(c.out.Containers, ct)
}

// build carries a build whose context is a folder of the project, as paths of the clone. A remote context, one outside the
// project or an inline Dockerfile gives nil: the engine that builds refuses it.
func (c *converter) build(b types.BuildConfig) *domain.Build {
	if b.DockerfileInline != "" || !filepath.IsAbs(b.Context) {
		return nil // a Git or HTTP URL stays as it is
	}
	rel, err := filepath.Rel(c.workdir, b.Context)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	dockerfile := b.Dockerfile
	if filepath.IsAbs(dockerfile) {
		if dockerfile, err = filepath.Rel(b.Context, dockerfile); err != nil || !filepath.IsLocal(dockerfile) {
			return nil
		}
	}
	out := &domain.Build{Context: filepath.ToSlash(rel), Dockerfile: filepath.ToSlash(dockerfile), Target: b.Target}
	for k, v := range b.Args {
		if v != nil {
			if out.Args == nil {
				out.Args = map[string]string{}
			}
			out.Args[k] = *v
		}
	}
	return out
}

// externalNetworks reports the external networks a service joins: the run has a network of its own.
func (c *converter) externalNetworks(s types.ServiceConfig) {
	names := make([]string, 0, len(s.Networks))
	for n := range s.Networks {
		if def, ok := c.project.Networks[n]; ok && bool(def.External) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		c.warn(s.Name, domain.FeatureExternalNetwork, "the network exists outside the project; the services of the run share a network of their own", n)
	}
}

func (c *converter) ports(ct *domain.Container, s types.ServiceConfig) {
	seen := map[int]bool{}
	add := func(p int) {
		if p <= 0 || seen[p] {
			return
		}
		seen[p] = true
		ct.Ports = append(ct.Ports, p)
		if first, ok := c.claimed[p]; ok && first != s.Name {
			c.warn(s.Name, domain.FeaturePortConflict, "the port is also declared by "+first+"; the containers of a pod share one network", strconv.Itoa(p))
			return
		}
		c.claimed[p] = s.Name
	}
	for _, p := range s.Ports {
		add(int(p.Target))
		if p.Published != "" {
			c.warn(s.Name, domain.FeaturePublishedPort, "the port is not published outside the pod; reach it by the name of the service, inside the pod", p.Published+":"+strconv.Itoa(int(p.Target)))
		}
	}
	for _, e := range s.Expose {
		if n, err := strconv.Atoi(e); err == nil {
			add(n)
		}
	}
	sort.Ints(ct.Ports)
}

func (c *converter) mounts(ct *domain.Container, s types.ServiceConfig) {
	anonymous := 0
	for _, v := range s.Volumes {
		switch v.Type {
		case types.VolumeTypeBind:
			c.bind(ct, s.Name, v)
		case types.VolumeTypeTmpfs:
			anonymous++
			c.mount(ct, c.volume(s.Name+"-tmpfs-"+strconv.Itoa(anonymous), domain.MemoryVolume), v)
		case types.VolumeTypeVolume:
			name := v.Source
			if name == "" {
				anonymous++
				name = s.Name + "-anon-" + strconv.Itoa(anonymous)
			} else if def, ok := c.project.Volumes[name]; ok && bool(def.External) {
				c.warn(s.Name, domain.FeatureExternalVolume, "the volume exists outside the project; the pod starts it empty", name)
			}
			c.mount(ct, c.volume(name, domain.ScratchVolume), v)
		default:
			c.warn(s.Name, domain.FeatureHostPath, "this volume type is not converted", string(v.Type)+" "+v.Target)
		}
	}
	for _, target := range s.Tmpfs {
		anonymous++
		c.mount(ct, c.volume(s.Name+"-tmpfs-"+strconv.Itoa(anonymous), domain.MemoryVolume), types.ServiceVolumeConfig{Target: target})
	}
	if len(s.VolumesFrom) > 0 {
		c.warn(s.Name, domain.FeatureHostPath, "volumes_from is not converted; mount the same named volume in both services", strings.Join(s.VolumesFrom, ","))
	}
}

// bind maps a path of the project to the clone of the repository, and reports the paths that live elsewhere on the host.
func (c *converter) bind(ct *domain.Container, service string, v types.ServiceVolumeConfig) {
	rel, err := filepath.Rel(c.workdir, v.Source)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		c.warn(service, domain.FeatureHostPath, "the path is outside the project and does not exist in the pod; the mount is left out", v.Source+":"+v.Target)
		return
	}
	m := domain.Mount{Volume: domain.RepoVolumeName, Path: v.Target, ReadOnly: v.ReadOnly}
	if rel != "." {
		m.SubPath = filepath.ToSlash(rel)
	}
	ct.Mounts = append(ct.Mounts, m)
}

func (c *converter) mount(ct *domain.Container, name string, v types.ServiceVolumeConfig) {
	ct.Mounts = append(ct.Mounts, domain.Mount{Volume: name, Path: v.Target, ReadOnly: v.ReadOnly})
}

// volume registers a volume under a DNS-1123 name and returns the name.
func (c *converter) volume(name string, kind domain.VolumeKind) string {
	name = dnsName(name)
	if kind == domain.ScratchVolume {
		name = "data-" + name // keeps clear of the name of the repository volume
	}
	c.volumes[name] = domain.Volume{Name: name, Kind: kind}
	return name
}

func (c *converter) sortedVolumes() []domain.Volume {
	out := make([]domain.Volume, 0, len(c.volumes))
	for _, v := range c.volumes {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (c *converter) health(ct *domain.Container, s types.ServiceConfig) {
	h := s.HealthCheck
	if h == nil || h.Disable || len(h.Test) == 0 || h.Test[0] == "NONE" {
		return
	}
	out := &domain.Health{}
	switch h.Test[0] {
	case "CMD":
		out.Command = append([]string(nil), h.Test[1:]...)
	case "CMD-SHELL":
		out.Command = []string{"sh", "-c", strings.Join(h.Test[1:], " ")}
	default:
		c.warn(s.Name, domain.FeatureHealthcheck, "the healthcheck form is not converted; the service is not probed", h.Test[0])
		return
	}
	if h.Interval != nil {
		out.Interval = timeOf(*h.Interval)
	}
	if h.Timeout != nil {
		out.Timeout = timeOf(*h.Timeout)
	}
	if h.StartPeriod != nil {
		out.StartPeriod = timeOf(*h.StartPeriod)
	}
	if h.Retries != nil {
		out.Retries = int(*h.Retries)
	}
	ct.Health = out
}

func (c *converter) after(ct *domain.Container, s types.ServiceConfig) {
	names := make([]string, 0, len(s.DependsOn))
	for n := range s.DependsOn {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		cond := domain.WaitStarted
		switch s.DependsOn[n].Condition {
		case types.ServiceConditionHealthy:
			cond = domain.WaitHealthy
		case types.ServiceConditionCompletedSuccessfully:
			cond = domain.WaitCompleted
		}
		if _, ok := c.project.Services[n]; !ok {
			continue // a disabled profile or an optional dependency
		}
		ct.After = append(ct.After, domain.Ordering{Service: n, Condition: cond})
	}
}

// checkHealthy reports a service that waits for another to be healthy when the other has no healthcheck to wait for.
func (c *converter) checkHealthy() {
	byName := map[string]domain.Container{}
	for _, ct := range c.out.Containers {
		byName[ct.Name] = ct
	}
	for _, ct := range c.out.Containers {
		for _, o := range ct.After {
			if o.Condition == domain.WaitHealthy && byName[o.Service].Health == nil {
				c.warn(ct.Name, domain.FeatureHealthcheck, "the service waits for "+o.Service+" to be healthy, which has no healthcheck; it waits for it to start", o.Service)
			}
		}
	}
}

func (c *converter) extraHosts(s types.ServiceConfig) {
	names := make([]string, 0, len(s.ExtraHosts))
	for n := range s.ExtraHosts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, ip := range s.ExtraHosts[n] {
			if ip == "host-gateway" || strings.HasPrefix(ip, "host-gateway") {
				c.warn(s.Name, domain.FeatureHostGateway, "the host of the pod is not reachable by name; the entry is left out", n)
				continue
			}
			c.hosts = append(c.hosts, domain.Host{IP: ip, Names: []string{n}})
		}
	}
}

func (c *converter) user(ct *domain.Container, s types.ServiceConfig) {
	defer c.checkRoot(ct, s)
	if s.User == "" {
		return
	}
	uid, gid, ok := numericUser(s.User)
	if !ok {
		c.warn(s.Name, domain.FeatureUser, "a user by name needs the passwd file of the image; the image user applies", s.User)
		return
	}
	ct.User, ct.Group = uid, gid
}

// checkRoot refuses a service that does not name a numeric user other than 0, unless the project allows it to run as root.
func (c *converter) checkRoot(ct *domain.Container, s types.ServiceConfig) {
	if ct.User != nil && *ct.User != 0 {
		return
	}
	if slices.Contains(c.allowRoot, s.Name) {
		return
	}
	c.refuse(s.Name, domain.FeatureRoot, "the image may run as root; give the service a numeric user, or list it among the services allowed to run as root", s.User)
}

func (c *converter) resources(ct *domain.Container, s types.ServiceConfig) {
	ct.MemoryBytes = int64(s.MemLimit)
	cpus := float64(s.CPUS)
	if r := s.Deploy; r != nil && r.Resources.Limits != nil {
		if ct.MemoryBytes == 0 {
			ct.MemoryBytes = int64(r.Resources.Limits.MemoryBytes)
		}
		if cpus == 0 {
			cpus = float64(r.Resources.Limits.NanoCPUs)
		}
	}
	ct.CPUMilli = int64(cpus * 1000)
}

func (c *converter) unsupported(s types.ServiceConfig) {
	if s.Privileged {
		c.refuse(s.Name, domain.FeaturePrivileged, "privileged mode is not granted to the pod; remove it from the stack", "")
	}
	if len(s.CapAdd) > 0 {
		c.warn(s.Name, domain.FeatureCapAdd, "capabilities are not added; the pod drops all of them", strings.Join(s.CapAdd, ","))
	}
	if len(s.Devices) > 0 {
		c.warn(s.Name, domain.FeatureDevices, "devices of the host are not available in the pod", strconv.Itoa(len(s.Devices)))
	}
	if s.NetworkMode != "" {
		c.warn(s.Name, domain.FeatureNetworkMode, "the containers of a pod share one network namespace", s.NetworkMode)
	}
	if s.Pid != "" || s.Ipc != "" {
		c.warn(s.Name, domain.FeaturePidIpc, "the pid and ipc modes are not converted", strings.TrimSpace(s.Pid+" "+s.Ipc))
	}
	if len(s.Sysctls) > 0 {
		c.warn(s.Name, domain.FeatureSysctls, "sysctls need a pod security policy and are left out", "")
	}
	if len(s.Ulimits) > 0 {
		c.warn(s.Name, domain.FeatureUlimits, "ulimits are not converted", "")
	}
	if len(s.Configs) > 0 || len(s.Secrets) > 0 {
		c.warn(s.Name, domain.FeatureConfigsSecrets, "configs and secrets are not mounted", "")
	}
	if s.ShmSize > 0 {
		c.warn(s.Name, domain.FeatureShmSize, "/dev/shm is not resized", strconv.FormatInt(int64(s.ShmSize), 10))
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

var invalidDNS = regexp.MustCompile(`[^a-z0-9-]+`)

// dnsName turns a Compose name into a DNS-1123 label.
func dnsName(name string) string {
	n := strings.Trim(invalidDNS.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if n == "" {
		return "volume"
	}
	if len(n) > 50 {
		n = strings.TrimRight(n[:50], "-")
	}
	return n
}

func numericUser(u string) (uid, gid *int64, ok bool) {
	user, group, hasGroup := strings.Cut(u, ":")
	n, err := strconv.ParseInt(user, 10, 64)
	if err != nil {
		return nil, nil, false
	}
	uid = &n
	if hasGroup {
		g, err := strconv.ParseInt(group, 10, 64)
		if err != nil {
			return nil, nil, false
		}
		gid = &g
	}
	return uid, gid, true
}

func timeOf(d types.Duration) time.Duration { return time.Duration(d) }

var unsetPattern = regexp.MustCompile(`The "([^"]+)" variable is not set`)

type unsetHook struct {
	mu   sync.Mutex
	seen []string
}

func (h *unsetHook) Levels() []logrus.Level { return []logrus.Level{logrus.WarnLevel} }

func (h *unsetHook) Fire(e *logrus.Entry) error {
	if m := unsetPattern.FindStringSubmatch(e.Message); m != nil {
		h.mu.Lock()
		h.seen = append(h.seen, m[1])
		h.mu.Unlock()
	}
	return nil
}

// loggerLock keeps two conversions from sharing the process-wide logger while one of them listens to it.
var loggerLock sync.Mutex

// captureUnset runs load and returns the sorted names of the variables compose-go reported as unset. compose-go has no other way
// to say it: it writes a line to the logrus logger, so the logger is listened to and silenced for the duration of the call.
func captureUnset(load func() error) ([]string, error) {
	loggerLock.Lock()
	defer loggerLock.Unlock()
	std := logrus.StandardLogger()
	hook := &unsetHook{}
	previous, out := std.ReplaceHooks(logrus.LevelHooks{}), std.Out
	std.AddHook(hook)
	std.SetOutput(io.Discard)
	err := load()
	std.ReplaceHooks(previous)
	std.SetOutput(out)

	seen := map[string]bool{}
	var names []string
	for _, n := range hook.seen {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names, err
}

// ExecLabel is the label of a service that lists, comma separated, the programs nexus-exec may run in it.
const ExecLabel = "nexus.exec"

func programs(list string) []string {
	var out []string
	for _, p := range strings.Split(list, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
