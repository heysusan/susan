package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/workspace"
)

const (
	credentialsDir = "/run/nexus/credentials"
	stateDir       = "/state" // the home of awf in the image, and the volume the workspace shares with the agent
	workDir        = stateDir + "/work"
	agentCommand   = "/usr/local/bin/nexus-agent"
	// cloneFailedExit is the code of the agent container when the clone failed: nexus-agent never ran.
	cloneFailedExit = 70
	// stackFailedExit is the code of the agent container when the services of its stack did not reach their state.
	stackFailedExit = 71
	// startedMarker is the file the agent container leaves just before nexus-agent starts.
	startedMarker = stateDir + "/.nexus-agent-started"
)

// ReasonStackServices is the Cause of a run whose services did not reach their state: nexus-agent never ran.
const ReasonStackServices = "StackServicesFailed"

// StateVolume is the volume of /state of a run with a repository: the clone, which the services mount folders of.
func StateVolume(id domain.RunID) string { return ContainerName(id) + "-state" }

// NetworkName is the network of a run with services.
func NetworkName(id domain.RunID) string { return ContainerName(id) }

// WorkspaceName is the name of the workspace container of a run with a repository.
func WorkspaceName(id domain.RunID) string { return ContainerName(id) + "-workspace" }

// workspaceScript runs in the workspace container: it clones the repository into REPO_DIR and says how it went with a marker
// in STATE_DIR, then pushes the branch of the clone when the agent asks (once awf is over), or else when the marker the agent
// leaves at its end appears (STOP_FILE), or on SIGTERM. The forge account comes from files: it is in no variable of the
// container.
const workspaceScript = `set -u
export GIT_TERMINAL_PROMPT=0
FORGE_USER="$(cat "$CREDENTIALS_DIR/forge-user")"
FORGE_TOKEN="$(cat "$CREDENTIALS_DIR/forge-token")"
export FORGE_USER FORGE_TOKEN
if [ -s "$CREDENTIALS_DIR/forge-ca.crt" ]; then export GIT_SSL_CAINFO="$CREDENTIALS_DIR/forge-ca.crt"; fi
if ( ` + workspace.CloneScript + `
) 2>"$STATE_DIR/.nexus-clone-failed"; then
  rm -f "$STATE_DIR/.nexus-clone-failed"
  touch "$STATE_DIR/.nexus-clone-ok"
else
  cat "$STATE_DIR/.nexus-clone-failed" >&2
  touch "$STATE_DIR/.nexus-clone-done"
  exit 0 # nothing to push: the agent reads the line and fails the run
fi
touch "$STATE_DIR/.nexus-clone-done"
` + workspace.PushFunctions + `
STOP_FILE="$STATE_DIR/.nexus-agent-done"
push_wait`

// agentScript starts nexus-agent once the clone is done and, with NEXUS_STACK_TIMEOUT, once the operator says the services
// are ready, with the key of the model read from its file. It leaves a marker when nexus-agent starts, and the marker the
// workspace waits for when it ends. It hands SIGTERM to nexus-agent. A failed clone ends it with cloneFailedExit and the line
// of the clone; services that failed, or no answer before the deadline, with stackFailedExit and the text of the failure.
const agentScript = `set -u
while [ ! -e "$STATE_DIR/.nexus-clone-done" ]; do sleep 1; done
if [ ! -e "$STATE_DIR/.nexus-clone-ok" ]; then
  cat "$STATE_DIR/.nexus-clone-failed" >&2
  touch "$STATE_DIR/.nexus-agent-done"
  exit 70
fi
if [ -n "${NEXUS_STACK_TIMEOUT:-}" ]; then
  waited=0
  while [ ! -e "$STATE_DIR/.nexus-stack-ready" ] && [ ! -e "$STATE_DIR/.nexus-stack-failed" ]; do
    if [ "$waited" -ge "$NEXUS_STACK_TIMEOUT" ]; then
      echo "The services of the stack were not ready after $NEXUS_STACK_TIMEOUT s: the operator may have stopped while it started them." >&2
      touch "$STATE_DIR/.nexus-agent-done"
      exit 71
    fi
    sleep 1
    waited=$((waited + 1))
  done
  if [ ! -e "$STATE_DIR/.nexus-stack-ready" ]; then
    cat "$STATE_DIR/.nexus-stack-failed" >&2
    touch "$STATE_DIR/.nexus-agent-done"
    exit 71
  fi
fi
# One of the two credentials of the model: the key of the API or the OAuth token of Claude Code.
if [ -s "$CREDENTIALS_DIR/anthropic-api-key" ]; then
  ANTHROPIC_API_KEY="$(cat "$CREDENTIALS_DIR/anthropic-api-key")"
  export ANTHROPIC_API_KEY
fi
if [ -s "$CREDENTIALS_DIR/claude-code-oauth-token" ]; then
  CLAUDE_CODE_OAUTH_TOKEN="$(cat "$CREDENTIALS_DIR/claude-code-oauth-token")"
  export CLAUDE_CODE_OAUTH_TOKEN
fi
touch "$STATE_DIR/.nexus-agent-started"
"$AGENT_COMMAND" &
agent=$!
trap 'kill -TERM "$agent" 2>/dev/null' TERM INT
wait "$agent"
code=$?
while kill -0 "$agent" 2>/dev/null; do
  wait "$agent"
  code=$?
done
touch "$STATE_DIR/.nexus-agent-done"
exit "$code"`

// startWorkspace starts a run with a repository: the workspace container, which owns the volume on /state and holds the
// forge account, then the agent container, which shares that volume and holds the key of the model. Nothing waits for the
// clone here: the agent container does.
func (e *Executor) startWorkspace(ctx context.Context, spec application.StartSpec) error {
	// The keys the project holds: one of the two credentials of the model is enough (application.ModelKeys).
	missing, err := e.cfg.Credentials.Missing(ctx, spec.Project)
	if err != nil {
		return err
	}
	var keys []string
	for _, k := range application.CredentialKeys {
		if !slices.Contains(missing, k) {
			keys = append(keys, k)
		}
	}
	values, err := e.cfg.Credentials.Read(spec.Project, keys...)
	if err != nil {
		return err
	}
	ws, agent := WorkspaceName(spec.Run), ContainerName(spec.Run)
	if err := e.createVolume(ctx, StateVolume(spec.Run), spec); err != nil {
		return err
	}
	services := spec.Environment != nil && len(spec.Environment.Containers) > 0
	if services {
		if err := e.createNetwork(ctx, NetworkName(spec.Run), spec); err != nil {
			return err
		}
	}
	host := e.host()
	host["Mounts"] = []map[string]any{{"Type": "volume", "Source": StateVolume(spec.Run), "Target": stateDir}}
	wsEnv := []string{
		"REPO_URL=" + spec.Repository.URL, "REPO_REF=" + spec.Repository.Ref, "REPO_DIR=" + workDir,
		"STATE_DIR=" + stateDir, "CREDENTIALS_DIR=" + credentialsDir,
		// A transfer slower than 1 kB/s for a minute stops: a stuck push does not keep the container forever.
		"GIT_HTTP_LOW_SPEED_LIMIT=1000", "GIT_HTTP_LOW_SPEED_TIME=60",
	}
	if spec.Workflow == mergeWorkflow {
		// The isolated push (see workspace.PushFunctions) with the inputs of the verification; its report goes to the /tmp of
		// the workspace container, which no other container shares.
		value := func(k string) string { v, _ := spec.Inputs.Value(k); return v }
		wsEnv = append(wsEnv, "PUSH_ISOLATED=1", "PUSH_BRANCH="+value("branch"), "PUSH_EXPECTED_HEAD="+value("expected_head"),
			"PUSH_BASE="+value("base"), "PUSH_REPORT_FILE=/tmp/nexus-push-report")
	}
	created, err := e.create(ctx, ws, map[string]any{
		"Image":      e.cfg.Image,
		"Entrypoint": []string{"sh", "-c", workspaceScript},
		"Cmd":        []string{},
		"Env":        wsEnv,
		"Labels":     labels(spec),
		"HostConfig": host,
	})
	if err != nil {
		return err
	}
	if created {
		forge := map[string]string{"forge-user": values["forge-user"], "forge-token": values["forge-token"]}
		if len(e.cfg.ForgeCA) > 0 {
			forge["forge-ca.crt"] = string(e.cfg.ForgeCA)
		}
		if err := e.put(ctx, ws, domain.NewInputs(nil), forge); err != nil {
			return err
		}
	}
	image := e.cfg.Image
	if spec.Image != "" { // the image the project derives from nexus-runner with its tools; the workspace keeps the base
		image = spec.Image
	}
	host = e.host()
	host["VolumesFrom"] = []string{ws}
	env := append(e.agentEnv(spec),
		"NEXUS_AGENT_WORKDIR="+workDir, "NEXUS_AGENT_PUSH_DIR="+workDir+"/.git", "NEXUS_AGENT_CREDENTIALS_DIR="+credentialsDir,
		"STATE_DIR="+stateDir, "CREDENTIALS_DIR="+credentialsDir, "AGENT_COMMAND="+agentCommand)
	// The commits of the run and `git config user.name` (flow-accept names the reviewer so) under the forge account of the
	// project, as on the cluster. The workspace and the agent run as the same user: no safe.directory here.
	author := application.ForgeUser(spec.Project)
	env = append(env, "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0="+author,
		"GIT_CONFIG_KEY_1=user.email", "GIT_CONFIG_VALUE_1="+application.ForgeEmail(author))
	if e.cfg.ExecEndpoint != "" {
		env = append(env, "NEXUS_EXEC_ENDPOINT="+e.cfg.ExecEndpoint)
	}
	config := map[string]any{
		"Image":      image,
		"Entrypoint": []string{"sh", "-c", agentScript},
		"Cmd":        []string{},
		"Labels":     withLabel(labels(spec), workspaceLabel, "true"),
		"HostConfig": host,
	}
	if services {
		env = append(env, "NEXUS_STACK_TIMEOUT="+strconv.Itoa(int(e.cfg.StackTimeout.Seconds())))
		config["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{e.cfg.Network: map[string]any{}, NetworkName(spec.Run): map[string]any{}}}
	}
	config["Env"] = env
	created, err = e.create(ctx, agent, config)
	if err != nil {
		return err
	}
	if created {
		model := map[string]string{}
		for _, k := range application.ModelKeys {
			if v, ok := values[k]; ok && spec.Workflow != mergeWorkflow { // the merge runs no model: no model credential
				model[k] = v
			}
		}
		if err := e.put(ctx, agent, spec.Inputs, model); err != nil {
			return err
		}
	}
	if err := e.start(ctx, ws); err != nil {
		return err
	}
	if err := e.start(ctx, agent); err != nil {
		return err
	}
	if services {
		e.startStack(spec)
	}
	return nil
}

// createVolume creates a volume of the run, with its label. A volume that exists is the one of an earlier Start.
func (e *Executor) createVolume(ctx context.Context, name string, spec application.StartSpec) error {
	return e.createObject(ctx, "volume", "/volumes/create", map[string]any{"Name": name, "Labels": labels(spec)})
}

// createNetwork creates the network of a run with services, with its label. A network that exists is the one of an earlier
// Start.
func (e *Executor) createNetwork(ctx context.Context, name string, spec application.StartSpec) error {
	return e.createObject(ctx, "network", "/networks/create", map[string]any{"Name": name, "Labels": labels(spec)})
}

func (e *Executor) createObject(ctx context.Context, op, path string, config map[string]any) error {
	body, err := json.Marshal(config)
	if err != nil {
		return &EngineError{Op: op, Err: err}
	}
	status, answer, err := e.call(ctx, op, http.MethodPost, path, nil, "application/json", bytes.NewReader(body))
	switch {
	case err != nil:
		return err
	case status == http.StatusCreated || status == http.StatusOK || status == http.StatusConflict:
		return nil
	}
	return unexpected(op, status, answer)
}

// exists tells whether a file is in a container (HEAD of its archive).
func (e *Executor) exists(ctx context.Context, container, path string) (bool, error) {
	status, body, err := e.call(ctx, "stat", http.MethodHead, "/containers/"+container+"/archive", url.Values{"path": {path}}, "", nil)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusOK:
		return true, nil
	case status == http.StatusNotFound:
		return false, nil
	}
	return false, unexpected("stat", status, body)
}

// workspaceLabel marks the agent container of a run with a repository: its code cloneFailedExit means a failed clone.
const workspaceLabel = "nexus.dashboard/workspace"

// mergeWorkflow is the workflow that merges a change into main without a model.
const mergeWorkflow = "merge-change"

// cleanupWorkspace starts, once per run, the removal of the containers of a run with a repository, in the background, and
// tells whether the run has a workspace. Nothing waits under the lock of the operator: the agent writes its outcome after
// its result is acknowledged, and the workspace pushes after the agent.
func (e *Executor) cleanupWorkspace(ctx context.Context, id domain.RunID) bool {
	status, body, err := e.call(ctx, "inspect", http.MethodGet, "/containers/"+WorkspaceName(id)+"/json", nil, "", nil)
	switch {
	case err != nil:
		e.cfg.Log.Warn("the workspace of a run could not be read: it is left to docker rm -f", "run", id, "cause", err)
		return false
	case status == http.StatusNotFound:
		return false
	case status != http.StatusOK:
		e.cfg.Log.Warn("the workspace of a run could not be read: it is left to docker rm -f", "run", id, "cause", unexpected("inspect", status, body))
		return false
	}
	if _, busy := e.cleaning.LoadOrStore(id, true); !busy {
		go e.cleanup(id)
	}
	return true
}

// cleanup waits for the agent, removes it and the services of the run, waits for the push of the workspace for PushGrace,
// sends it SIGTERM if it still waits (an agent killed without its marker), waits again, then removes it, and last the
// volumes and the network of the run. It is a boundary: what fails is
// logged, and the containers keep the label of the run for docker rm -f.
func (e *Executor) cleanup(id domain.RunID) {
	defer e.cleaning.Delete(id)
	ctx := context.Background()
	agent, ws := ContainerName(id), WorkspaceName(id)
	e.waitEnd(ctx, agent, e.cfg.StopGrace+e.cfg.PushGrace)
	if err := e.remove(ctx, id); err != nil {
		e.cfg.Log.Warn("the agent container of a run could not be removed", "run", id, "container", agent, "cause", err)
	}
	if err := e.removeServices(ctx, id); err != nil {
		e.cfg.Log.Warn("the services of a run could not be removed: they keep its label for docker rm -f", "run", id, "cause", err)
	}
	if !e.waitEnd(ctx, ws, e.cfg.PushGrace) {
		if status, body, err := e.call(ctx, "kill", http.MethodPost, "/containers/"+ws+"/kill", url.Values{"signal": {"TERM"}}, "", nil); err != nil {
			e.cfg.Log.Warn("the workspace of a run could not be told to push", "run", id, "cause", err)
		} else if status != http.StatusNoContent && status != http.StatusConflict && status != http.StatusNotFound {
			e.cfg.Log.Warn("the workspace of a run could not be told to push", "run", id, "cause", unexpected("kill", status, body))
		}
		e.waitEnd(ctx, ws, e.cfg.PushGrace)
	}
	status, body, err := e.call(ctx, "remove", http.MethodDelete, "/containers/"+ws, url.Values{"force": {"true"}, "v": {"true"}}, "", nil)
	if err == nil && status != http.StatusNoContent && status != http.StatusNotFound {
		err = unexpected("remove", status, body)
	}
	if err != nil {
		e.cfg.Log.Warn("the workspace of a run could not be removed", "run", id, "container", ws, "cause", err)
	}
	if err := e.removeLeftovers(ctx, id); err != nil {
		e.cfg.Log.Warn("the volumes or the network of a run could not be removed: they keep its label", "run", id, "cause", err)
	}
}

// waitEnd waits at most limit for the container to stop running, and tells whether it did. A container that is gone has ended.
func (e *Executor) waitEnd(ctx context.Context, name string, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	status, _, err := e.call(ctx, "wait", http.MethodPost, "/containers/"+name+"/wait", url.Values{"condition": {"not-running"}}, "", nil)
	return err == nil && (status == http.StatusOK || status == http.StatusNotFound)
}

// failure reads the end of the stderr of a container, from the stream of its logs: a header of 8 bytes before each frame.
// It returns the last line when lines is 1, the last lines otherwise.
func (e *Executor) failure(ctx context.Context, container string, lines int) (string, error) {
	status, body, err := e.call(ctx, "logs", http.MethodGet, "/containers/"+container+"/logs", url.Values{"stderr": {"1"}, "stdout": {"1"}, "tail": {strconv.Itoa(lines + 4)}}, "", nil)
	if err != nil {
		return "", err
	} else if status != http.StatusOK {
		return "", unexpected("logs", status, body)
	}
	var text strings.Builder
	for len(body) >= 8 {
		size := int(binary.BigEndian.Uint32(body[4:8]))
		end := min(8+size, len(body))
		text.Write(body[8:end])
		body = body[end:]
	}
	all := strings.Split(strings.TrimSpace(text.String()), "\n")
	return strings.TrimSpace(strings.Join(all[max(0, len(all)-lines):], "\n")), nil
}

func withLabel(l map[string]string, name, value string) map[string]string {
	l[name] = value
	return l
}
