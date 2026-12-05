package docker_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

const (
	modelKey   = "sk-ant-model-key"
	forgeToken = "forge-token-value"
	forgeCA    = "-----BEGIN CERTIFICATE-----\nnexus-ca\n-----END CERTIFICATE-----\n"
)

func workspaceExecutor(t *testing.T, socket, runtime string) *docker.Executor {
	t.Helper()
	files := credentialFiles(t, "susan", map[string]string{"anthropic-api-key": modelKey, "forge-user": "susan-bot", "forge-token": forgeToken})
	return docker.NewExecutor(docker.Config{
		Socket: socket, Image: "nexus-runner:local", Runtime: runtime, Network: "nexus-local", Endpoint: "operator:7443",
		ExecEndpoint: "http://operator:7444", Heartbeat: 10 * time.Second, Credentials: files, ForgeCA: []byte(forgeCA),
	}, fixedTokens{})
}

func stackRun(run domain.RunID) application.StartSpec {
	return application.StartSpec{
		Run: run, Project: "susan", Workflow: "openspec-tdd/flow-propose", Inputs: domain.NewInputs(map[string]string{"idea": "x"}),
		Environment: &domain.Environment{}, Repository: &domain.Repository{URL: "https://forgejo.example/o/susan.git", Ref: "abc123"},
		Image: "localhost:5000/nexus/nexus-runner-flow:1",
	}
}

func hostOf(t *testing.T, c *container) map[string]any {
	t.Helper()
	host, _ := c.Config["HostConfig"].(map[string]any)
	if !slices.Equal(host["CapDrop"].([]any), []any{"ALL"}) || !slices.Equal(host["SecurityOpt"].([]any), []any{"no-new-privileges"}) {
		t.Errorf("bounds of the container: %v", host)
	}
	return host
}

// A run with a stack gets a workspace container, which clones and pushes with the forge account, and the agent container,
// which works in the clone with the key of the model. Each secret reaches only its container, as a file, never through the
// configuration that docker inspect shows.
func TestARunWithAStackGetsAWorkspaceAndAnAgentEachWithItsOwnSecrets(t *testing.T) {
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "runsc").Start(context.Background(), stackRun("run-7")); err != nil {
		t.Fatal(err)
	}
	workspace, agent := engine.container(docker.WorkspaceName("run-7")), engine.container(docker.ContainerName("run-7"))
	if workspace == nil || agent == nil || !workspace.Running || !agent.Running {
		t.Fatalf("containers: workspace %+v, agent %+v", workspace, agent)
	}

	if workspace.Config["Image"] != "nexus-runner:local" || agent.Config["Image"] != "localhost:5000/nexus/nexus-runner-flow:1" {
		t.Errorf("images: workspace %v, agent %v", workspace.Config["Image"], agent.Config["Image"])
	}
	if mounts := hostOf(t, workspace)["Mounts"].([]any); len(mounts) != 1 || mounts[0].(map[string]any)["Source"] != "nexus-run-run-7-state" || mounts[0].(map[string]any)["Target"] != "/state" {
		t.Errorf("the workspace does not hold the volume of the run on /state: %v", mounts)
	}
	if labels := engine.volume("nexus-run-run-7-state"); labels["nexus.dashboard/run"] != "run-7" {
		t.Errorf("the volume of the run is not created with its label: %v", labels)
	}
	for name, c := range map[string]*container{"workspace": workspace, "agent": agent} {
		if host := hostOf(t, c); host["Runtime"] != "runsc" || host["NetworkMode"] != "nexus-local" {
			t.Errorf("%s: host %v", name, host)
		}
		raw, _ := json.Marshal(c.Config)
		for _, secret := range []string{modelKey, forgeToken, "susan-bot"} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("%s: a secret is in the configuration: %s", name, raw)
			}
		}
	}
	if from := hostOf(t, agent)["VolumesFrom"]; !slices.Equal(from.([]any), []any{docker.WorkspaceName("run-7")}) {
		t.Errorf("the agent does not share the volume of the workspace: %v", from)
	}

	wenv, aenv := envOf(workspace.Config), envOf(agent.Config)
	if wenv["REPO_URL"] != "https://forgejo.example/o/susan.git" || wenv["REPO_REF"] != "abc123" {
		t.Errorf("workspace env: %v", wenv)
	}
	if aenv["NEXUS_EXEC_ENDPOINT"] != "http://operator:7444" || aenv["NEXUS_STACK_TIMEOUT"] != "" {
		t.Errorf("agent env, for a run without services: %v", aenv)
	}
	if _, named := wenv["PUSH_BRANCH"]; named {
		t.Error("the workspace still names a branch of its own")
	}
	if aenv["NEXUS_AGENT_PUSH_DIR"] != "/state/work/.git" || aenv["NEXUS_AGENT_CREDENTIALS_DIR"] != "/run/nexus/credentials" {
		t.Errorf("agent env, for the push and the masking of the output: %v", aenv)
	}
	if aenv["NEXUS_AGENT_WORKDIR"] != "/state/work" || aenv["NEXUS_AGENT_WORKFLOW"] != "openspec-tdd/flow-propose" {
		t.Errorf("agent env: %v", aenv)
	}
	// The workflows read the identity through git config (flow-accept names the reviewer with `git config user.name`).
	if aenv["GIT_CONFIG_COUNT"] != "2" || aenv["GIT_CONFIG_KEY_0"] != "user.name" || aenv["GIT_CONFIG_VALUE_0"] != "nexus-susan" ||
		aenv["GIT_CONFIG_KEY_1"] != "user.email" || aenv["GIT_CONFIG_VALUE_1"] != "nexus-susan@nexus.invalid" {
		t.Errorf("agent env, for the git identity: %v", aenv)
	}

	if workspace.Files["/run/nexus/credentials/forge-token"] != forgeToken || workspace.Files["/run/nexus/credentials/forge-user"] != "susan-bot" ||
		workspace.Files["/run/nexus/credentials/forge-ca.crt"] != forgeCA {
		t.Errorf("workspace files: %v", workspace.Files)
	}
	if _, has := workspace.Files["/run/nexus/credentials/anthropic-api-key"]; has {
		t.Error("the workspace holds the key of the model")
	}
	if agent.Files["/run/nexus/credentials/anthropic-api-key"] != modelKey || agent.Files["/run/nexus/inputs/idea"] != "x" {
		t.Errorf("agent files: %v", agent.Files)
	}
	for _, key := range []string{"forge-token", "forge-user", "forge-ca.crt"} {
		if _, has := agent.Files["/run/nexus/credentials/"+key]; has {
			t.Errorf("the agent holds %s", key)
		}
	}
}

// A run without a stack keeps its single container, without credentials.
func TestARunWithoutAStackHasNoWorkspace(t *testing.T) {
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), application.StartSpec{Run: "run-8", Project: "susan", Workflow: "factory/ask"}); err != nil {
		t.Fatal(err)
	}
	if engine.container(docker.WorkspaceName("run-8")) != nil {
		t.Error("a workspace exists for a run without a stack")
	}
	if _, has := engine.container(docker.ContainerName("run-8")).Files["/run/nexus/credentials/anthropic-api-key"]; has {
		t.Error("the key of the model reached a run without a stack")
	}
}

func gone(t *testing.T, engine *fakeEngine, name string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for engine.container(name) != nil {
		if time.Now().After(deadline) {
			t.Fatalf("%s is still there; calls %v", name, engine.seen())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Discard does not cut the end of a run: the agent writes its outcome after its result is acknowledged, and the workspace
// pushes after the agent. Discard returns at once; the containers go once each one is over, the volume with the workspace.
func TestDiscardLetsTheAgentAndThePushEndBeforeRemovingThem(t *testing.T) {
	engine := newEngine(t)
	exec := workspaceExecutor(t, engine.socket, "")
	if err := exec.Start(context.Background(), stackRun("run-7")); err != nil {
		t.Fatal(err)
	}
	if err := exec.Discard(context.Background(), "susan", "run-7"); err != nil {
		t.Fatalf("Discard = %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if engine.container(docker.ContainerName("run-7")) == nil || engine.container(docker.WorkspaceName("run-7")) == nil {
		t.Fatal("a container of the run went before its end")
	}
	engine.exit(docker.ContainerName("run-7"), 0)
	gone(t, engine, docker.ContainerName("run-7"))
	engine.exit(docker.WorkspaceName("run-7"), 0)
	gone(t, engine, docker.WorkspaceName("run-7"))
	if !slices.Contains(engine.seen(), "DELETE /containers/"+docker.WorkspaceName("run-7")+"?force=true&v=true") {
		t.Errorf("the workspace was not removed with its volume: %v", engine.seen())
	}
}

// A workspace that still waits after PushGrace (an agent killed without its marker) gets SIGTERM, which makes it push.
func TestAWorkspaceThatStillWaitsIsToldToPush(t *testing.T) {
	engine := newEngine(t)
	exec := docker.NewExecutor(docker.Config{Socket: engine.socket, Image: "nexus-runner:local", Network: "nexus-local",
		Credentials: credentialFiles(t, "susan", map[string]string{"anthropic-api-key": modelKey, "forge-user": "u", "forge-token": forgeToken}),
		PushGrace:   50 * time.Millisecond}, fixedTokens{})
	if err := exec.Start(context.Background(), stackRun("run-7")); err != nil {
		t.Fatal(err)
	}
	if err := exec.Stop(context.Background(), "run-7"); err != nil {
		t.Fatalf("Stop = %v", err)
	}
	gone(t, engine, docker.WorkspaceName("run-7"))
	if !slices.Contains(engine.seen(), "POST /containers/"+docker.WorkspaceName("run-7")+"/kill?signal=TERM") {
		t.Errorf("the workspace was not told to push: %v", engine.seen())
	}
}

// A clone that failed ends the agent with its own code: the run fails with the line of the clone as its cause.
func TestObserveGivesTheLineOfAFailedCloneAsTheCause(t *testing.T) {
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), stackRun("run-7")); err != nil {
		t.Fatal(err)
	}
	engine.exit(docker.ContainerName("run-7"), 70)
	engine.container(docker.ContainerName("run-7")).Logs = "The clone of https://forgejo.example/o/susan.git at abc123 failed: 403\n"
	got, err := executor(engine.socket).Observe(context.Background(), "susan", "run-7")
	if err != nil || got.Phase != application.WorkloadFailed || got.Cause == nil || got.Cause.Reason != domain.ReasonWorkspaceClone ||
		got.Cause.Message != "The clone of https://forgejo.example/o/susan.git at abc123 failed: 403" {
		t.Fatalf("Observe = %+v, %v", got, err)
	}
}

// servicesRun is a run whose stack has a service: the services wait for the clone, then the agent waits for them.
func servicesRun(run domain.RunID) application.StartSpec {
	spec := stackRun(run)
	spec.Environment = &domain.Environment{Containers: []domain.Container{{Name: "db", Image: "postgres:16-alpine"}}}
	return spec
}

// A run with services has a network of its own, which the agent joins next to the network of the operator, and its agent
// waits for the services, for a bounded time.
func TestARunWithServicesHasItsNetworkAndItsAgentWaitsForThem(t *testing.T) {
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), servicesRun("run-7")); err != nil {
		t.Fatal(err)
	}
	if labels, ok := engine.networks["nexus-run-run-7"]; !ok || labels["nexus.dashboard/run"] != "run-7" {
		t.Fatalf("networks: %v", engine.networks)
	}
	agent := engine.container(docker.ContainerName("run-7"))
	networks := agent.Config["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)
	if _, ok := networks["nexus-local"]; !ok || len(networks) != 2 {
		t.Errorf("networks of the agent: %v", networks)
	}
	if _, ok := networks["nexus-run-run-7"]; !ok {
		t.Errorf("the agent does not join the network of the run: %v", networks)
	}
	if envOf(agent.Config)["NEXUS_STACK_TIMEOUT"] != "900" {
		t.Errorf("agent env: %v", envOf(agent.Config))
	}
}

// Until nexus-agent starts, a run with a workspace is starting: no heartbeat is due. Then it is active.
func TestObserveSaysStartingUntilNexusAgentStarts(t *testing.T) {
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), servicesRun("run-7")); err != nil {
		t.Fatal(err)
	}
	got, err := executor(engine.socket).Observe(context.Background(), "susan", "run-7")
	if err != nil || got.Phase != application.WorkloadStarting {
		t.Fatalf("Observe = %+v, %v", got, err)
	}
	engine.container(docker.ContainerName("run-7")).Files["/state/.nexus-agent-started"] = ""
	if got, err := executor(engine.socket).Observe(context.Background(), "susan", "run-7"); err != nil || got.Phase != application.WorkloadActive {
		t.Fatalf("Observe = %+v, %v", got, err)
	}
}

// Services that did not reach their state end the agent with its own code: the cause names them with the end of their log.
func TestObserveGivesTheFailureOfTheServicesAsTheCause(t *testing.T) {
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), servicesRun("run-7")); err != nil {
		t.Fatal(err)
	}
	engine.exit(docker.ContainerName("run-7"), 71)
	engine.container(docker.ContainerName("run-7")).Logs = "The service db did not become healthy.\nFATAL: password authentication failed\n"
	got, err := executor(engine.socket).Observe(context.Background(), "susan", "run-7")
	if err != nil || got.Phase != application.WorkloadFailed || got.Cause == nil || got.Cause.Reason != docker.ReasonStackServices ||
		got.Cause.Message != "The service db did not become healthy.\nFATAL: password authentication failed" {
		t.Fatalf("Observe = %+v, %v", got, err)
	}
}

// A workspace that ended before nexus-agent started (killed, out of memory) will never let it start: the run is no longer
// starting, so its silence makes it lost.
func TestARunWhoseWorkspaceEndedBeforeTheAgentStartedIsNoLongerStarting(t *testing.T) {
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), stackRun("run-7")); err != nil {
		t.Fatal(err)
	}
	engine.exit(docker.WorkspaceName("run-7"), 137)
	if got, err := executor(engine.socket).Observe(context.Background(), "susan", "run-7"); err != nil || got.Phase != application.WorkloadActive {
		t.Fatalf("Observe = %+v, %v", got, err)
	}
}
