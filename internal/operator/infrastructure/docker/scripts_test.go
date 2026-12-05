package docker_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

// scriptRig runs the scripts of the two containers of a run on this machine, as the engine would: the volume is a folder,
// the credentials a folder of files, the forge a bare repository.
type scriptRig struct {
	t                           *testing.T
	origin, state, creds, agent string
	workspaceCmd, agentCmd      []string
	workspaceEnv, agentEnv      []string
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newScriptRig renders the containers of a run on the fake engine, then prepares their files. agentBody is the shell
// script that stands for nexus-agent; it runs in the clone.
func newScriptRig(t *testing.T, agentBody string) *scriptRig {
	t.Helper()
	return newScriptRigFor(t, stackRun("run-7"), agentBody)
}

func newScriptRigFor(t *testing.T, spec application.StartSpec, agentBody string) *scriptRig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	r := &scriptRig{t: t, origin: filepath.Join(t.TempDir(), "origin.git"), state: t.TempDir(), creds: t.TempDir()}
	seed := t.TempDir()
	gitIn(t, seed, "init", "-q", "-b", "main")
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "seed")
	gitIn(t, seed, "clone", "-q", "--bare", seed, r.origin)
	for name, value := range map[string]string{"forge-user": "susan-bot", "forge-token": forgeToken, "anthropic-api-key": modelKey} {
		if err := os.WriteFile(filepath.Join(r.creds, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.agent = filepath.Join(t.TempDir(), "nexus-agent")
	body := "#!/bin/sh\nset -eu\ncd " + filepath.Join(r.state, "work") + "\nexport GIT_AUTHOR_NAME=a GIT_AUTHOR_EMAIL=a@a GIT_COMMITTER_NAME=a GIT_COMMITTER_EMAIL=a@a\n" +
		"printf '%s' \"$ANTHROPIC_API_KEY\" > " + filepath.Join(r.state, "key-seen") + "\n" + agentBody + "\n"
	if err := os.WriteFile(r.agent, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	local := func(env []string) []string {
		out := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
		for _, kv := range env {
			name, _, _ := strings.Cut(kv, "=")
			switch name {
			case "REPO_URL":
				kv = "REPO_URL=file://" + r.origin
			case "REPO_REF":
				kv = "REPO_REF=main"
			case "REPO_DIR":
				kv = "REPO_DIR=" + filepath.Join(r.state, "work")
			case "STATE_DIR":
				kv = "STATE_DIR=" + r.state
			case "CREDENTIALS_DIR":
				kv = "CREDENTIALS_DIR=" + r.creds
			case "AGENT_COMMAND":
				kv = "AGENT_COMMAND=" + r.agent
			case "NEXUS_AGENT_PUSH_DIR":
				kv = "NEXUS_AGENT_PUSH_DIR=" + filepath.Join(r.state, "work", ".git")
			}
			out = append(out, kv)
		}
		return out
	}
	ws, agent := engine.container(docker.WorkspaceName("run-7")), engine.container(docker.ContainerName("run-7"))
	r.workspaceCmd, r.agentCmd = entrypoint(ws.Config), entrypoint(agent.Config)
	r.workspaceEnv, r.agentEnv = local(rawEnv(ws.Config)), local(rawEnv(agent.Config))
	return r
}

func entrypoint(c map[string]any) []string {
	var out []string
	for _, v := range c["Entrypoint"].([]any) {
		out = append(out, v.(string))
	}
	return out
}

func rawEnv(c map[string]any) []string {
	var out []string
	for _, v := range c["Env"].([]any) {
		out = append(out, v.(string))
	}
	return out
}

func (r *scriptRig) startWorkspace() (*exec.Cmd, *bytes.Buffer) {
	cmd := exec.Command(r.workspaceCmd[0], r.workspaceCmd[1:]...)
	cmd.Env = r.workspaceEnv
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	return cmd, &out
}

func (r *scriptRig) runAgent() (int, string) {
	cmd := exec.Command(r.agentCmd[0], r.agentCmd[1:]...)
	cmd.Env = r.agentEnv
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), string(out)
	} else if err != nil {
		r.t.Fatal(err)
	}
	return 0, string(out)
}

func waitFor(t *testing.T, cmd *exec.Cmd, out *bytes.Buffer) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("workspace: %v\n%s", err, out)
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("the workspace did not end\n%s", out)
	}
}

func branches(t *testing.T, origin string) string {
	return gitIn(t, origin, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
}

// askPush stands for nexus-agent at the end of awf: it asks the workspace for the push and prints what it did.
const askPush = `: > "$NEXUS_AGENT_PUSH_DIR/nexus-push-request"
while [ ! -e "$NEXUS_AGENT_PUSH_DIR/nexus-push-result" ]; do sleep 0.1; done
cat "$NEXUS_AGENT_PUSH_DIR/nexus-push-result"`

// The workspace clones, the agent works in the clone with the key of the model on the branch it chose, asks for the push,
// and reads what the workspace did before it ends: the branch reaches the forge under its name.
func TestTheBranchOfTheRunReachesTheForgeBeforeTheAgentEnds(t *testing.T) {
	r := newScriptRig(t, "git switch -q -c feature/x\ngit commit -q --allow-empty -m work\n"+askPush)
	ws, out := r.startWorkspace()
	code, log := r.runAgent()
	if code != 0 || !strings.Contains(log, "status=pushed") || !strings.Contains(log, "branch=feature/x") {
		t.Fatalf("agent exited %d\n%s\n%s", code, log, out)
	}
	waitFor(t, ws, out)
	if got := branches(t, r.origin); got != "feature/x\nmain" {
		t.Fatalf("branches of the forge: %q\n%s", got, out)
	}
	if key, _ := os.ReadFile(filepath.Join(r.state, "key-seen")); string(key) != modelKey {
		t.Errorf("the agent saw the key %q", key)
	}
	if strings.Contains(log+out.String(), forgeToken) {
		t.Error("the token is in the output")
	}
}

// An agent that ends without asking (it failed before awf ended) still has its branch pushed, when its marker appears.
func TestTheBranchOfAnAgentThatDidNotAskIsPushedAtItsEnd(t *testing.T) {
	r := newScriptRig(t, "git switch -q -c feature/x\ngit commit -q --allow-empty -m work\nexit 3")
	ws, out := r.startWorkspace()
	if code, _ := r.runAgent(); code != 3 {
		t.Fatalf("agent exited %d, want the code of the agent", code)
	}
	waitFor(t, ws, out)
	if got := branches(t, r.origin); !strings.Contains(got, "feature/x") || strings.Contains(got, "nexus/") {
		t.Fatalf("branches of the forge: %q\n%s", got, out)
	}
}

// A run that stays on main pushes nothing.
func TestARunOnTheDefaultBranchPushesNothing(t *testing.T) {
	r := newScriptRig(t, "git commit -q --allow-empty -m work\n"+askPush)
	ws, out := r.startWorkspace()
	code, log := r.runAgent()
	if code != 0 || !strings.Contains(log, "status=default_branch") {
		t.Fatalf("agent exited %d\n%s", code, log)
	}
	waitFor(t, ws, out)
	if got := branches(t, r.origin); got != "main" {
		t.Fatalf("branches of the forge: %q", got)
	}
}

// A failed clone stops the agent before nexus-agent, with the line of the clone and its own code; nothing is pushed.
func TestAFailedCloneEndsTheAgentWithTheLineOfTheClone(t *testing.T) {
	r := newScriptRig(t, "echo nexus-agent ran")
	for i, kv := range r.workspaceEnv {
		if strings.HasPrefix(kv, "REPO_URL=") {
			r.workspaceEnv[i] = "REPO_URL=file:///nowhere/susan.git"
		}
	}
	ws, out := r.startWorkspace()
	code, log := r.runAgent()
	if code != 70 || !strings.Contains(log, "The clone of file:///nowhere/susan.git at main failed") || strings.Contains(log, "nexus-agent ran") {
		t.Fatalf("agent exited %d\n%s", code, log)
	}
	waitFor(t, ws, out)
	if strings.Contains(out.String()+log, forgeToken) {
		t.Errorf("the token is in the output:\n%s\n%s", out, log)
	}
}

// An agent killed without its marker leaves the workspace waiting: SIGTERM makes it push the branch of the clone.
func TestTheWorkspacePushesOnSIGTERM(t *testing.T) {
	r := newScriptRig(t, "")
	ws, out := r.startWorkspace()
	work := filepath.Join(r.state, "work")
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(r.state, ".nexus-clone-ok")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no clone\n%s", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
	gitIn(t, work, "-c", "safe.directory=*", "switch", "-q", "-c", "feature/t")
	gitIn(t, work, "-c", "safe.directory=*", "commit", "-q", "--allow-empty", "-m", "work")
	if err := ws.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ws, out)
	if got := branches(t, r.origin); !strings.Contains(got, "feature/t") {
		t.Fatalf("branches of the forge: %q\n%s", got, out)
	}
}

// awaitFile waits for a file of the volume of the run.
func awaitFile(t *testing.T, path string, out *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s\n%s", path, out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// With services, the agent starts nexus-agent once the operator says they are ready, and leaves the marker of its start.
func TestTheAgentWaitsForTheServicesOfItsStack(t *testing.T) {
	r := newScriptRigFor(t, servicesRun("run-7"), "test -e "+"\"$STATE_DIR/.nexus-agent-started\" && echo nexus-agent ran")
	ws, out := r.startWorkspace()
	awaitFile(t, filepath.Join(r.state, ".nexus-clone-done"), out)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(r.state, ".nexus-stack-ready"), nil, 0o600)
	}()
	start := time.Now()
	code, log := r.runAgent()
	if code != 0 || !strings.Contains(log, "nexus-agent ran") || time.Since(start) < time.Second {
		t.Fatalf("agent exited %d after %s\n%s", code, time.Since(start), log)
	}
	waitFor(t, ws, out)
}

// Services that failed end the agent with code 71 and the text of the failure, before nexus-agent.
func TestServicesThatFailedEndTheAgentWithTheirFailure(t *testing.T) {
	r := newScriptRigFor(t, servicesRun("run-7"), "echo nexus-agent ran")
	ws, out := r.startWorkspace()
	awaitFile(t, filepath.Join(r.state, ".nexus-clone-done"), out)
	if err := os.WriteFile(filepath.Join(r.state, ".nexus-stack-failed"), []byte("The service db did not become healthy.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, log := r.runAgent()
	if code != 71 || !strings.Contains(log, "The service db did not become healthy.") || strings.Contains(log, "nexus-agent ran") {
		t.Fatalf("agent exited %d\n%s", code, log)
	}
	waitFor(t, ws, out)
}

// Without an answer of the operator (stopped while the stack started), the agent ends at the deadline.
func TestTheAgentStopsWaitingForTheServicesAtTheDeadline(t *testing.T) {
	r := newScriptRigFor(t, servicesRun("run-7"), "echo nexus-agent ran")
	for i, kv := range r.agentEnv {
		if strings.HasPrefix(kv, "NEXUS_STACK_TIMEOUT=") {
			r.agentEnv[i] = "NEXUS_STACK_TIMEOUT=1"
		}
	}
	ws, out := r.startWorkspace()
	code, log := r.runAgent()
	if code != 71 || !strings.Contains(log, "not ready") || strings.Contains(log, "nexus-agent ran") {
		t.Fatalf("agent exited %d\n%s", code, log)
	}
	waitFor(t, ws, out)
}
