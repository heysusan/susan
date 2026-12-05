// Package docker runs each run of the docker engine in a container of the local Docker engine, through its HTTP API on
// its Unix socket, with the standard library. The container runs nexus-agent, set to speak to the operator directly,
// without nexus-collector. It is made for local development under Docker Compose.
package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// apiVersion is the version of the Docker API the executor speaks: 1.45 (Docker 26) mounts a folder of a volume, which the
// services of a stack need for the paths of the clone.
const apiVersion = "v1.45"

const (
	runLabel     = "nexus.dashboard/run"
	projectLabel = "nexus.dashboard/project"
	inputsDir    = "/run/nexus/inputs"
	agentUser    = 65532 // the user of the nexus-runner image
)

// EngineError is a failure of the Docker engine: it cannot be reached, or it answered an unexpected status. Op names the
// step, Status the HTTP status when there is one, Message what the engine said; the cause, when there is one, is chained.
type EngineError struct {
	Op      string
	Status  int
	Message string
	Err     error
}

func (e *EngineError) Error() string { return "the Docker engine could not run the container of a run" }
func (e *EngineError) Unwrap() error { return e.Err }

// RuntimeMissingError tells that the Docker engine does not declare the runtime the containers of the runs must use.
// Runtime is the one asked, Known the ones the engine declares.
type RuntimeMissingError struct {
	Runtime string
	Known   []string
}

func (*RuntimeMissingError) Error() string {
	return "the Docker engine does not declare the runtime set for the runs: install it on the host (sudo runsc install for gVisor), restart Docker, or leave the runtime empty"
}

// Config sets the containers of the runs.
type Config struct {
	Socket    string        // the Unix socket of the Docker engine
	Image     string        // the nexus-runner image
	Runtime   string        // the OCI runtime of the containers, as the engine declares it (runsc for gVisor); empty keeps the default
	Network   string        // the Docker network where the operator is reachable
	Endpoint  string        // host:port of the gRPC flow of the operator, as the containers reach it
	Heartbeat time.Duration // interval of the heartbeat of nexus-agent; 0 keeps its default
	StopGrace time.Duration // wait between the stop asked and the stop forced
	// Credentials holds the key of the model and the forge account of each project, for the runs with a repository.
	Credentials CredentialFiles
	// ForgeCA is the certificate of the authority of the forge, for the clone and the push; empty: the system authorities.
	ForgeCA []byte
	// PushGrace is how long the workspace of a run has to push once its agent is over; 120 s when zero.
	PushGrace time.Duration
	// ExecEndpoint is the address of the relay of nexus-exec, as the agent containers reach it (http://operator:7444); empty:
	// nexus-exec has no transport in the runs.
	ExecEndpoint string
	// StackTimeout bounds the wait of the agent for the services of its stack; 15 min when zero.
	StackTimeout time.Duration
	// Log receives what the cleanup of a run in the background could not do; nothing is logged when nil.
	Log *slog.Logger
}

// TokenSource gives the token of a run, which the container presents to the operator.
type TokenSource interface {
	Token(run domain.RunID) string
}

// Executor runs the containers of the runs.
type Executor struct {
	cfg    Config
	tokens TokenSource
	http   *http.Client
	// waiter has no timeout of its own: a wait for the end of a container is bounded by its context.
	waiter   *http.Client
	cleaning sync.Map // the runs whose containers a cleanup is removing
	starting sync.Map // the runs whose services are starting: their context.CancelFunc
}

func NewExecutor(cfg Config, tokens TokenSource) *Executor {
	if cfg.StopGrace <= 0 {
		cfg.StopGrace = 30 * time.Second
	}
	if cfg.PushGrace <= 0 {
		cfg.PushGrace = 120 * time.Second
	}
	if cfg.StackTimeout <= 0 {
		cfg.StackTimeout = 15 * time.Minute
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", cfg.Socket)
	}}
	return &Executor{cfg: cfg, tokens: tokens, http: &http.Client{Transport: transport, Timeout: cfg.StopGrace + 30*time.Second},
		waiter: &http.Client{Transport: transport}}
}

var _ application.Executor = (*Executor)(nil)

// ContainerName is the name of the container of a run.
func ContainerName(id domain.RunID) string { return "nexus-run-" + string(id) }

// call sends a request to the engine and returns the status and the body. A failure to reach it is an EngineError.
func (e *Executor) call(ctx context.Context, op, method, path string, query url.Values, contentType string, body io.Reader) (int, []byte, error) {
	target := "http://docker/" + apiVersion + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return 0, nil, &EngineError{Op: op, Err: err}
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := e.http
	if op == "wait" {
		client = e.waiter
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, &EngineError{Op: op, Err: err}
	}
	defer resp.Body.Close() //nolint:errcheck // the body is read whole below
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, &EngineError{Op: op, Status: resp.StatusCode, Err: err}
	}
	return resp.StatusCode, out, nil
}

// unexpected turns a status the engine should not have answered into an EngineError that carries its message.
func unexpected(op string, status int, body []byte) error {
	var answer struct{ Message string }
	_ = json.Unmarshal(body, &answer) // a body without a message keeps the status alone
	return &EngineError{Op: op, Status: status, Message: answer.Message}
}

// CheckRuntime makes sure the engine declares the runtime of the configuration, so that a missing one stops the operator
// at its start instead of failing every run. Without a runtime set, it asks nothing of the engine.
func (e *Executor) CheckRuntime(ctx context.Context) error {
	if e.cfg.Runtime == "" {
		return nil
	}
	status, body, err := e.call(ctx, "info", http.MethodGet, "/info", nil, "", nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return unexpected("info", status, body)
	}
	var info struct{ Runtimes map[string]json.RawMessage }
	if err := json.Unmarshal(body, &info); err != nil {
		return &EngineError{Op: "info", Status: status, Err: err}
	}
	if _, ok := info.Runtimes[e.cfg.Runtime]; ok {
		return nil
	}
	known := make([]string, 0, len(info.Runtimes))
	for name := range info.Runtimes {
		known = append(known, name)
	}
	slices.Sort(known)
	return &RuntimeMissingError{Runtime: e.cfg.Runtime, Known: known}
}

// Start creates the container of the run, gives it its inputs as files, then starts it. A run with a repository gets a
// workspace container too (see startWorkspace). A container that already exists is the one of an earlier Start: starting
// twice is not an error.
func (e *Executor) Start(ctx context.Context, spec application.StartSpec) error {
	if spec.Repository != nil {
		return e.startWorkspace(ctx, spec)
	}
	created, err := e.create(ctx, ContainerName(spec.Run), map[string]any{
		"Image": e.cfg.Image, "Env": e.agentEnv(spec), "Labels": labels(spec), "HostConfig": e.host(),
	})
	if err != nil || !created {
		return err
	}
	if err := e.put(ctx, ContainerName(spec.Run), spec.Inputs, nil); err != nil {
		return err
	}
	return e.start(ctx, ContainerName(spec.Run))
}

func labels(spec application.StartSpec) map[string]string {
	return map[string]string{runLabel: string(spec.Run), projectLabel: string(spec.Project)}
}

// agentEnv is the environment of nexus-agent: no secret but the token of the run.
func (e *Executor) agentEnv(spec application.StartSpec) []string {
	env := []string{
		"NEXUS_AGENT_RUN_ID=" + string(spec.Run),
		"NEXUS_AGENT_ENDPOINT=" + e.cfg.Endpoint,
		// ponytail: the token is in the environment of the container, which docker inspect shows. Acceptable for the
		// engine of a workstation; a file given like the inputs if this engine ever runs elsewhere.
		"NEXUS_AGENT_TOKEN=" + e.tokens.Token(spec.Run),
		"NEXUS_AGENT_INPUTS_DIR=" + inputsDir,
	}
	env = append(env, "NEXUS_AGENT_WORKFLOW="+spec.Workflow) // on a resume too: nexus-agent finds the pack of the workflow by it
	if spec.Resume != nil {
		env = append(env, "NEXUS_AGENT_RESUME_FROM="+spec.Resume.From)
	}
	if e.cfg.Heartbeat > 0 {
		env = append(env, "NEXUS_AGENT_HEARTBEAT="+e.cfg.Heartbeat.String())
	}
	return env
}

// host is the HostConfig of every container of a run: the same bounds as the pod of a run on the cluster, no capability and
// no gain of privilege, under the runtime set.
func (e *Executor) host() map[string]any {
	host := map[string]any{"NetworkMode": e.cfg.Network, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"}}
	if e.cfg.Runtime != "" {
		host["Runtime"] = e.cfg.Runtime
	}
	return host
}

// create creates a container. It returns false, without error, when the container exists: an earlier Start made it.
func (e *Executor) create(ctx context.Context, name string, config map[string]any) (bool, error) {
	body, err := json.Marshal(config)
	if err != nil {
		return false, &EngineError{Op: "create", Err: err}
	}
	status, answer, err := e.call(ctx, "create", http.MethodPost, "/containers/create", url.Values{"name": {name}}, "application/json", bytes.NewReader(body))
	switch {
	case err != nil:
		return false, err
	case status == http.StatusConflict:
		return false, nil
	case status != http.StatusCreated:
		return false, unexpected("create", status, answer)
	}
	return true, nil
}

// put gives a created container its inputs and credentials as files under /run/nexus. The values go into files of the
// container, never into its environment, its arguments or its configuration.
func (e *Executor) put(ctx context.Context, name string, inputs domain.Inputs, credentials map[string]string) error {
	archive, err := runArchive(inputs, credentials)
	if err != nil {
		return &EngineError{Op: "inputs", Err: err}
	}
	status, body, err := e.call(ctx, "inputs", http.MethodPut, "/containers/"+name+"/archive", url.Values{"path": {"/run"}}, "application/x-tar", archive)
	if err != nil {
		return err
	} else if status != http.StatusOK {
		return unexpected("inputs", status, body)
	}
	return nil
}

func (e *Executor) start(ctx context.Context, name string) error {
	status, body, err := e.call(ctx, "start", http.MethodPost, "/containers/"+name+"/start", nil, "", nil)
	if err != nil {
		return err
	} else if status != http.StatusNoContent && status != http.StatusNotModified {
		return unexpected("start", status, body)
	}
	return nil
}

// runArchive lays the inputs out as one file per input under /run/nexus/inputs, and the credentials under
// /run/nexus/credentials, readable by the user of the image only.
func runArchive(in domain.Inputs, credentials map[string]string) (io.Reader, error) {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	dirs := []string{"nexus/", "nexus/inputs/"}
	if len(credentials) > 0 {
		dirs = append(dirs, "nexus/credentials/")
	}
	for _, dir := range dirs {
		if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir, Mode: 0o755, Uid: agentUser, Gid: agentUser}); err != nil {
			return nil, err
		}
	}
	file := func(name, value string) error {
		if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o400, Size: int64(len(value)), Uid: agentUser, Gid: agentUser}); err != nil {
			return err
		}
		_, err := io.WriteString(w, value)
		return err
	}
	for _, name := range in.Names() {
		value, _ := in.Value(name)
		if err := file("nexus/inputs/"+name, value); err != nil {
			return nil, err
		}
	}
	keys := make([]string, 0, len(credentials))
	for key := range credentials {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if err := file("nexus/credentials/"+key, credentials[key]); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

// Stop asks the container of the run to stop, forces the stop after StopGrace, then removes it. A run without a container
// is not an error.
func (e *Executor) Stop(ctx context.Context, id domain.RunID) error {
	name := ContainerName(id)
	defer e.cleanupWorkspace(ctx, id)
	grace := strconv.Itoa(int(e.cfg.StopGrace.Seconds()))
	status, body, err := e.call(ctx, "stop", http.MethodPost, "/containers/"+name+"/stop", url.Values{"t": {grace}}, "", nil)
	switch {
	case err != nil:
		return err
	case status == http.StatusNotFound:
		return nil
	case status != http.StatusNoContent && status != http.StatusNotModified:
		return unexpected("stop", status, body)
	}
	return e.remove(ctx, id)
}

// Discard removes the container of a run that ended: the run keeps nothing in it. A run without a container is not an
// error.
func (e *Executor) Discard(ctx context.Context, _ domain.ProjectID, id domain.RunID) error {
	if e.cleanupWorkspace(ctx, id) {
		return nil
	}
	if err := e.remove(ctx, id); err != nil {
		return err
	}
	return e.removeLeftovers(ctx, id) // what an operator stopped during a cleanup left, found by the label of the run
}

func (e *Executor) remove(ctx context.Context, id domain.RunID) error {
	status, body, err := e.call(ctx, "remove", http.MethodDelete, "/containers/"+ContainerName(id), url.Values{"force": {"true"}}, "", nil)
	switch {
	case err != nil:
		return err
	case status != http.StatusNoContent && status != http.StatusNotFound:
		return unexpected("remove", status, body)
	}
	return nil
}

// CatchUp has nothing to deliver: without nexus-collector, a container keeps no journal.
func (e *Executor) CatchUp(context.Context, domain.ProjectID, domain.RunID) error { return nil }

// Journals is empty: the containers of the runs keep no journal.
func (e *Executor) Journals(context.Context) ([]application.Journal, error) { return nil, nil }
