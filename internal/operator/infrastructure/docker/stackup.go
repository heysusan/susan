package docker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// This file starts the services of the stack of a run, in the background, once the clone is there: the images built from the
// clone, the volumes of the run, the containers on the network of the run in the order of depends_on, then the wait for
// their healthchecks. It ends with a marker in the volume of the run, which the agent container waits for.

const (
	serviceLabel = "nexus.dashboard/service"
	// execLabel lists, comma separated, the programs nexus-exec may run in a service: the label nexus.exec of Compose.
	execLabel = "nexus.exec"
	// pollEvery is the interval of the waits on the engine (clone, health).
	pollEvery = 250 * time.Millisecond
	// logLines is how many lines of the log of a service, or of the output of a build, a failure shows.
	logLines = 20
)

// ServiceName is the name of the container of a service of the stack of a run.
func ServiceName(id domain.RunID, service string) string {
	return ContainerName(id) + "-svc-" + service
}

// stackFailure is why the services of a run did not reach their state: Text names the service and the rule, and gives the
// end of its log. It goes to the agent, then to the cause of the run.
type stackFailure struct{ Text string }

func (*stackFailure) Error() string { return "the services of the stack did not reach their state" }

// startStack starts the services of a run in the background, once per run. Discard and Stop cancel it.
func (e *Executor) startStack(spec application.StartSpec) {
	ctx, cancel := context.WithTimeout(context.Background(), e.cfg.StackTimeout)
	if _, busy := e.starting.LoadOrStore(spec.Run, cancel); busy {
		cancel()
		return
	}
	go func() {
		defer e.starting.Delete(spec.Run)
		defer cancel()
		e.bringUp(ctx, spec)
	}()
}

// stopStack cancels the start of the services of a run, when one runs.
func (e *Executor) stopStack(id domain.RunID) {
	if cancel, ok := e.starting.LoadAndDelete(id); ok {
		cancel.(context.CancelFunc)()
	}
}

// bringUp is a boundary: what fails becomes the failure marker that the agent reports, or a line of the log when even the
// marker cannot be written.
func (e *Executor) bringUp(ctx context.Context, spec application.StartSpec) {
	ws := WorkspaceName(spec.Run)
	done, err := e.cloned(ctx, ws)
	if err != nil || !done {
		if err != nil {
			e.cfg.Log.Warn("the clone of a run could not be awaited: its services do not start", "run", spec.Run, "cause", err)
		}
		return // a failed clone ends the agent already
	}
	err = (&stackUp{e: e, spec: spec, env: *spec.Environment, started: map[string]bool{}}).run(ctx)
	name, content := ".nexus-stack-ready", ""
	if err != nil {
		var failure *stackFailure
		if !errors.As(err, &failure) {
			failure = &stackFailure{Text: "The services of the stack could not be started: the Docker engine answered with an error. The log of the operator gives the detail."}
			if errors.Is(err, context.DeadlineExceeded) {
				failure.Text = "The services of the stack were not ready after " + e.cfg.StackTimeout.String() + "."
			}
			e.cfg.Log.Warn("the services of a run could not be started", "run", spec.Run, "cause", err)
		}
		name, content = ".nexus-stack-failed", failure.Text+"\n"
	}
	if err := e.putFile(context.Background(), ws, stateDir, name, content); err != nil {
		e.cfg.Log.Warn("the state of the services of a run could not be told to its agent", "run", spec.Run, "cause", err)
	}
}

// cloned waits for the end of the clone and tells whether it succeeded.
func (e *Executor) cloned(ctx context.Context, ws string) (bool, error) {
	for {
		done, err := e.exists(ctx, ws, stateDir+"/.nexus-clone-done")
		if err != nil {
			return false, err
		}
		if done {
			return e.exists(ctx, ws, stateDir+"/.nexus-clone-ok")
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(pollEvery):
		}
	}
}

// putFile writes a file, readable by all, owned by the user of the runner, into a folder of a container.
func (e *Executor) putFile(ctx context.Context, container, dir, name, content string) error {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(content)), Uid: agentUser, Gid: agentUser}); err != nil {
		return &EngineError{Op: "marker", Err: err}
	}
	if _, err := io.WriteString(w, content); err != nil {
		return &EngineError{Op: "marker", Err: err}
	}
	if err := w.Close(); err != nil {
		return &EngineError{Op: "marker", Err: err}
	}
	status, body, err := e.call(ctx, "marker", http.MethodPut, "/containers/"+container+"/archive", url.Values{"path": {dir}}, "application/x-tar", &buf)
	if err != nil {
		return err
	} else if status != http.StatusOK {
		return unexpected("marker", status, body)
	}
	return nil
}

type stackUp struct {
	e       *Executor
	spec    application.StartSpec
	env     domain.Environment
	started map[string]bool
}

func (u *stackUp) byName(name string) (domain.Container, bool) {
	for _, c := range u.env.Containers {
		if c.Name == name {
			return c, true
		}
	}
	return domain.Container{}, false
}

func (u *stackUp) run(ctx context.Context) error {
	for _, v := range u.env.Volumes {
		if v.Kind == domain.ScratchVolume {
			if err := u.e.createVolume(ctx, u.volume(v.Name), u.spec); err != nil {
				return err
			}
		}
	}
	for _, c := range u.env.Containers {
		if err := u.up(ctx, c, nil); err != nil {
			return err
		}
	}
	for _, c := range u.env.Containers {
		if c.Health != nil {
			if err := u.reach(ctx, domain.Ordering{Service: c.Name, Condition: domain.WaitHealthy}); err != nil {
				return err
			}
		}
	}
	return nil
}

// up starts a service after the services it waits for have reached their condition.
func (u *stackUp) up(ctx context.Context, c domain.Container, path []string) error {
	if u.started[c.Name] {
		return nil
	}
	if slices.Contains(path, c.Name) {
		return &stackFailure{Text: "The services of the stack wait for one another (" + strings.Join(append(path, c.Name), " -> ") + "): none can start. Remove one of these depends_on."}
	}
	for _, o := range c.After {
		dep, ok := u.byName(o.Service)
		if !ok {
			continue
		}
		if err := u.up(ctx, dep, append(path, c.Name)); err != nil {
			return err
		}
		if err := u.reach(ctx, o); err != nil {
			return err
		}
	}
	image, err := u.image(ctx, c)
	if err != nil {
		return err
	}
	name := ServiceName(u.spec.Run, c.Name)
	if _, err := u.e.create(ctx, name, u.config(c, image)); err != nil {
		return err
	}
	if err := u.e.start(ctx, name); err != nil {
		return err
	}
	u.started[c.Name] = true
	return nil
}

// reach waits for a service to reach a condition: started (already so), healthy (its healthcheck passes; a service without
// one is taken as started), completed (it exits with 0).
func (u *stackUp) reach(ctx context.Context, o domain.Ordering) error {
	c, _ := u.byName(o.Service)
	name := ServiceName(u.spec.Run, o.Service)
	switch {
	case o.Condition == domain.WaitCompleted:
		status, body, err := u.e.call(ctx, "wait", http.MethodPost, "/containers/"+name+"/wait", url.Values{"condition": {"not-running"}}, "", nil)
		if err != nil {
			return err
		} else if status != http.StatusOK {
			return unexpected("wait", status, body)
		}
		var end struct{ StatusCode int }
		if err := json.Unmarshal(body, &end); err != nil {
			return &EngineError{Op: "wait", Status: status, Err: err}
		}
		if end.StatusCode != 0 {
			return u.failure(ctx, o.Service, "did not complete successfully (exit code "+strconv.Itoa(end.StatusCode)+"), and a service waits for it to")
		}
		return nil
	case o.Condition == domain.WaitHealthy && c.Health != nil:
		for {
			state, err := u.state(ctx, name)
			if err != nil {
				return err
			}
			switch {
			case state.Health.Status == "healthy":
				return nil
			case state.Health.Status == "unhealthy":
				return u.failure(ctx, o.Service, "did not become healthy: its healthcheck failed "+strconv.Itoa(max(c.Health.Retries, 1))+" times")
			case !state.Running:
				return u.failure(ctx, o.Service, "stopped (exit code "+strconv.Itoa(state.ExitCode)+") before it became healthy")
			}
			select {
			case <-ctx.Done():
				return u.failure(context.Background(), o.Service, "did not become healthy before the deadline of the stack ("+u.e.cfg.StackTimeout.String()+")")
			case <-time.After(pollEvery):
			}
		}
	}
	return nil
}

type containerState struct {
	Running  bool
	ExitCode int
	Health   struct{ Status string }
}

func (u *stackUp) state(ctx context.Context, name string) (containerState, error) {
	status, body, err := u.e.call(ctx, "inspect", http.MethodGet, "/containers/"+name+"/json", nil, "", nil)
	if err != nil {
		return containerState{}, err
	} else if status != http.StatusOK {
		return containerState{}, unexpected("inspect", status, body)
	}
	var inspected struct{ State containerState }
	if err := json.Unmarshal(body, &inspected); err != nil {
		return containerState{}, &EngineError{Op: "inspect", Status: status, Err: err}
	}
	return inspected.State, nil
}

// failure names the service, says what went wrong, and gives the end of its log.
func (u *stackUp) failure(ctx context.Context, service, what string) error {
	text := "The service " + service + " of the stack " + what + "."
	if log, err := u.e.failure(ctx, ServiceName(u.spec.Run, service), logLines); err == nil && log != "" {
		text += "\nEnd of its log:\n" + log
	}
	return &stackFailure{Text: text}
}

func (u *stackUp) volume(name string) string { return ContainerName(u.spec.Run) + "-" + name }

// config is the configuration of the container of a service: no published port, no capability, no gain of privilege, the
// runtime set, on the network of the run under the name of the service.
func (u *stackUp) config(c domain.Container, image string) map[string]any {
	network := NetworkName(u.spec.Run)
	host := u.e.host()
	host["NetworkMode"] = network
	kinds := map[string]domain.VolumeKind{}
	for _, v := range u.env.Volumes {
		kinds[v.Name] = v.Kind
	}
	mounts := []map[string]any{}
	for _, m := range c.Mounts {
		switch kinds[m.Volume] {
		case domain.RepoVolume:
			sub := "work"
			if m.SubPath != "" {
				sub += "/" + m.SubPath
			}
			mounts = append(mounts, map[string]any{"Type": "volume", "Source": StateVolume(u.spec.Run), "Target": m.Path, "ReadOnly": m.ReadOnly,
				"VolumeOptions": map[string]any{"Subpath": sub}})
		case domain.MemoryVolume:
			mounts = append(mounts, map[string]any{"Type": "tmpfs", "Target": m.Path})
		default:
			mounts = append(mounts, map[string]any{"Type": "volume", "Source": u.volume(m.Volume), "Target": m.Path, "ReadOnly": m.ReadOnly})
		}
	}
	host["Mounts"] = mounts
	services := map[string]bool{}
	for _, s := range u.env.Containers {
		services[s.Name] = true
	}
	hosts := []string{}
	for _, h := range u.env.Hosts {
		if !slices.ContainsFunc(h.Names, func(n string) bool { return !services[n] }) {
			continue // the names of the services, for the pod: here the network of the run resolves them
		}
		for _, n := range h.Names {
			hosts = append(hosts, n+":"+h.IP)
		}
	}
	if len(hosts) > 0 {
		host["ExtraHosts"] = hosts
	}
	if c.MemoryBytes > 0 {
		host["Memory"] = c.MemoryBytes
	}
	if c.CPUMilli > 0 {
		host["NanoCpus"] = c.CPUMilli * 1_000_000
	}
	env := make([]string, 0, len(c.Env))
	for _, v := range c.Env {
		env = append(env, v.Name+"="+v.Value)
	}
	l := labels(u.spec)
	l[serviceLabel] = c.Name
	l[execLabel] = strings.Join(c.Exec, ",")
	config := map[string]any{
		"Image": image, "Env": env, "Labels": l, "HostConfig": host,
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{network: map[string]any{"Aliases": []string{c.Name}}}},
	}
	if len(c.Command) > 0 {
		config["Entrypoint"] = c.Command
	}
	if len(c.Args) > 0 {
		config["Cmd"] = c.Args
	}
	if c.WorkingDir != "" {
		config["WorkingDir"] = c.WorkingDir
	}
	if c.User != nil {
		user := strconv.FormatInt(*c.User, 10)
		if c.Group != nil {
			user += ":" + strconv.FormatInt(*c.Group, 10)
		}
		config["User"] = user
	}
	if h := c.Health; h != nil {
		config["Healthcheck"] = map[string]any{"Test": append([]string{"CMD"}, h.Command...), "Interval": h.Interval, "Timeout": h.Timeout,
			"StartPeriod": h.StartPeriod, "Retries": h.Retries}
	}
	return config
}

// image is the image of a service: the one it names when the engine holds it, otherwise the image built from the clone, by
// its identifier, so that two runs that build at the same time keep their own.
// The engine pulls no image: one it does not hold, and that is not built, fails the stack with the command to run.
func (u *stackUp) image(ctx context.Context, c domain.Container) (string, error) {
	if c.Image != "" {
		held, err := u.e.Exists(ctx, c.Image)
		if err != nil {
			return "", err
		}
		if held {
			return c.Image, nil
		}
	}
	if c.Build == nil {
		return "", &stackFailure{Text: "The image " + c.Image + " of the service " + c.Name + " is not on this machine, and the docker engine pulls no image. Run docker pull " + c.Image + ", then start the run again."}
	}
	return u.build(ctx, c)
}

var notTag = regexp.MustCompile(`[^a-z0-9_.-]+`)

// build sends the folder of the clone to the builder of the engine and returns the identifier of the image. The image keeps
// the tag nexus-stack-<project>-<service>:latest and the label of the project: the next build of the project uses it as
// its cache.
func (u *stackUp) build(ctx context.Context, c domain.Container) (string, error) {
	source := path.Join(workDir, c.Build.Context)
	archive, err := u.e.stream(ctx, "context", http.MethodGet, "/containers/"+WorkspaceName(u.spec.Run)+"/archive", url.Values{"path": {source}}, "", nil)
	if err != nil {
		return "", err
	}
	defer archive.Close() //nolint:errcheck // read whole by the build
	context, writer := io.Pipe()
	go func() { writer.CloseWithError(stripFirst(archive, writer)) }()

	tag := "nexus-stack-" + notTag.ReplaceAllString(strings.ToLower(string(u.spec.Project)+"-"+c.Name), "-") + ":latest"
	args, _ := json.Marshal(c.Build.Args)                                                   // a map of strings always marshals
	buildLabels, _ := json.Marshal(map[string]string{projectLabel: string(u.spec.Project)}) // same
	query := url.Values{"t": {tag}, "rm": {"1"}, "forcerm": {"1"}, "buildargs": {string(args)}, "labels": {string(buildLabels)}}
	dockerfile := c.Build.Dockerfile
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	query.Set("dockerfile", dockerfile)
	if c.Build.Target != "" {
		query.Set("target", c.Build.Target)
	}
	out, err := u.e.stream(ctx, "build", http.MethodPost, "/build", query, "application/x-tar", context)
	if err != nil {
		return "", err
	}
	defer out.Close() //nolint:errcheck // read whole below
	var lines []string
	id := ""
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		var msg struct {
			Stream string
			Error  string
			Aux    struct{ ID string }
		}
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue // a line that is not JSON says nothing of the outcome
		}
		for _, line := range strings.Split(strings.TrimRight(msg.Stream, "\n"), "\n") {
			if line != "" {
				lines = append(lines[max(0, len(lines)-logLines+1):], line)
			}
		}
		if msg.Error != "" {
			lines = append(lines, msg.Error)
			return "", &stackFailure{Text: "The image of the service " + c.Name + " could not be built from " + c.Build.Context + ".\nEnd of the build:\n" + strings.Join(lines, "\n")}
		}
		if msg.Aux.ID != "" {
			id = msg.Aux.ID
		}
	}
	if err := scanner.Err(); err != nil {
		return "", &EngineError{Op: "build", Err: err}
	}
	if id == "" {
		return "", &stackFailure{Text: "The build of the image of the service " + c.Name + " gave no image.\nEnd of the build:\n" + strings.Join(lines, "\n")}
	}
	return id, nil
}

// stripFirst copies a tar archive without the first component of its names: the engine gives a folder under its base name,
// the builder wants its content at the root.
func stripFirst(in io.Reader, out io.Writer) error {
	r, w := tar.NewReader(in), tar.NewWriter(out)
	for {
		header, err := r.Next()
		if errors.Is(err, io.EOF) {
			return w.Close()
		} else if err != nil {
			return err
		}
		_, rest, _ := strings.Cut(header.Name, "/")
		if rest == "" {
			continue // the folder itself
		}
		header.Name = rest
		if err := w.WriteHeader(header); err != nil {
			return err
		}
		if _, err := io.Copy(w, r); err != nil {
			return err
		}
	}
}

// stream sends a request to the engine and returns the body of a successful answer, to read as it comes. A status other
// than 200 is an EngineError with the message of the engine.
func (e *Executor) stream(ctx context.Context, op, method, p string, query url.Values, contentType string, body io.Reader) (io.ReadCloser, error) {
	target := "http://docker/" + apiVersion + p
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, &EngineError{Op: op, Err: err}
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := e.waiter.Do(req)
	if err != nil {
		return nil, &EngineError{Op: op, Err: err}
	}
	if resp.StatusCode != http.StatusOK {
		answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)) // a cut answer still carries the status
		_ = resp.Body.Close()
		return nil, unexpected(op, resp.StatusCode, answer)
	}
	return resp.Body, nil
}
