package docker_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
	"github.com/gplanchat/susan/internal/operator/infrastructure/portcontract"
	"github.com/gplanchat/susan/internal/operator/infrastructure/sqlite"
)

type fixedTokens struct{}

func (fixedTokens) Token(run domain.RunID) string { return "token-of-" + string(run) }

func (f fixedTokens) Valid(run domain.RunID, presented string) bool { return presented == f.Token(run) }

func executor(socket string) *docker.Executor {
	return docker.NewExecutor(docker.Config{
		Socket: socket, Image: "nexus-runner:local", Network: "nexus_default", Endpoint: "nexus-operator:7443",
		Heartbeat: 10 * time.Second, StopGrace: 30 * time.Second,
	}, fixedTokens{})
}

func database(t *testing.T) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "operator.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestTheDockerExecutorHonoursTheContractOfTheExecutor(t *testing.T) {
	for _, c := range portcontract.CasesFor(portcontract.Executor) {
		t.Run(c.Name, func(t *testing.T) {
			engine := newEngine(t)
			c.Run(t, portcontract.Subject{
				Runs: database(t).Runs(), Executor: executor(engine.socket), Served: "proj-a", Unserved: "proj-off",
				Workload: func(_ portcontract.Reporter, _ domain.ProjectID, id domain.RunID) bool {
					return engine.container(docker.ContainerName(id)) != nil
				},
			})
		})
	}
}

func envOf(c map[string]any) map[string]string {
	out := map[string]string{}
	list, _ := c["Env"].([]any)
	for _, raw := range list {
		name, value, _ := strings.Cut(raw.(string), "=")
		out[name] = value
	}
	return out
}

// Spec operator-engine, « Run demandé depuis le tableau de bord » : a container of the nexus-runner image runs nexus-agent
// set to speak to the operator, on the network of the operator ; the inputs are files of the container.
func TestStartRunsTheAgentInAContainerSetToSpeakToTheOperator(t *testing.T) {
	engine := newEngine(t)
	spec := application.StartSpec{Run: "run-1", Project: "proj-a", Workflow: "factory/ask", Inputs: domain.NewInputs(map[string]string{"change": "add-login", "prompt": "ligne 1\nligne 2\n"})}
	if err := executor(engine.socket).Start(context.Background(), spec); err != nil {
		t.Fatalf("Start = %v", err)
	}
	c := engine.container("nexus-run-run-1")
	if c == nil || !c.Running || c.Config["Image"] != "nexus-runner:local" {
		t.Fatalf("container : %+v", c)
	}
	env := envOf(c.Config)
	for name, want := range map[string]string{
		"NEXUS_AGENT_RUN_ID": "run-1", "NEXUS_AGENT_ENDPOINT": "nexus-operator:7443", "NEXUS_AGENT_TOKEN": "token-of-run-1",
		"NEXUS_AGENT_WORKFLOW": "factory/ask", "NEXUS_AGENT_INPUTS_DIR": "/run/nexus/inputs", "NEXUS_AGENT_HEARTBEAT": "10s",
	} {
		if env[name] != want {
			t.Errorf("%s = %q, want %q", name, env[name], want)
		}
	}
	for _, name := range []string{"NEXUS_AGENT_SOCKET", "NEXUS_AGENT_TLS_CERT", "NEXUS_AGENT_RESUME_FROM"} {
		if _, has := env[name]; has {
			t.Errorf("%s is set : the container speaks to the operator in clear, without a collector", name)
		}
	}
	host, _ := c.Config["HostConfig"].(map[string]any)
	labels, _ := c.Config["Labels"].(map[string]any)
	if host["NetworkMode"] != "nexus_default" || labels["nexus.dashboard/run"] != "run-1" || labels["nexus.dashboard/project"] != "proj-a" {
		t.Errorf("network %v, labels %v", host, labels)
	}
	if c.Files["/run/nexus/inputs/change"] != "add-login" || c.Files["/run/nexus/inputs/prompt"] != "ligne 1\nligne 2\n" {
		t.Errorf("input files : %v", c.Files)
	}
	for _, call := range engine.seen() {
		if strings.Contains(call, "add-login") {
			t.Errorf("an input value is in a request to the engine : %s", call)
		}
	}
	for _, value := range env {
		if strings.Contains(value, "add-login") {
			t.Error("an input value is in the environment of the container")
		}
	}
}

// The container of a run has the bounds of the pod on the cluster, and the default runtime of the engine unless one is set.
func TestTheContainerOfARunDropsItsCapabilitiesAndUsesTheRuntimeSet(t *testing.T) {
	engine := newEngine(t)
	if err := executor(engine.socket).Start(context.Background(), application.StartSpec{Run: "run-1", Project: "proj-a", Workflow: "w"}); err != nil {
		t.Fatal(err)
	}
	host, _ := engine.container("nexus-run-run-1").Config["HostConfig"].(map[string]any)
	if !slices.Equal(host["CapDrop"].([]any), []any{"ALL"}) || !slices.Equal(host["SecurityOpt"].([]any), []any{"no-new-privileges"}) {
		t.Errorf("bounds of the container : %v", host)
	}
	if _, has := host["Runtime"]; has {
		t.Errorf("a runtime is set without one asked : %v", host)
	}

	gvisor := docker.NewExecutor(docker.Config{Socket: engine.socket, Image: "nexus-runner:local", Runtime: "runsc"}, fixedTokens{})
	if err := gvisor.Start(context.Background(), application.StartSpec{Run: "run-2", Project: "proj-a", Workflow: "w"}); err != nil {
		t.Fatal(err)
	}
	if host, _ := engine.container("nexus-run-run-2").Config["HostConfig"].(map[string]any); host["Runtime"] != "runsc" {
		t.Errorf("runtime of the container : %v", host)
	}
}

func TestCheckRuntimeNamesTheRuntimesTheEngineDeclaresWhenTheOneSetIsMissing(t *testing.T) {
	engine := newEngine(t)
	engine.runtimes = []string{"runc", "io.containerd.runc.v2"}
	if err := executor(engine.socket).CheckRuntime(context.Background()); err != nil || len(engine.seen()) != 0 {
		t.Fatalf("without a runtime set, CheckRuntime = %v and asks the engine %v", err, engine.seen())
	}
	gvisor := docker.NewExecutor(docker.Config{Socket: engine.socket, Runtime: "runsc"}, fixedTokens{})
	var missing *docker.RuntimeMissingError
	if err := gvisor.CheckRuntime(context.Background()); !errors.As(err, &missing) || missing.Runtime != "runsc" || !slices.Equal(missing.Known, []string{"io.containerd.runc.v2", "runc"}) {
		t.Fatalf("CheckRuntime without runsc declared = %v", err)
	}
	engine.runtimes = append(engine.runtimes, "runsc")
	if err := gvisor.CheckRuntime(context.Background()); err != nil {
		t.Fatalf("CheckRuntime with runsc declared = %v", err)
	}
	var failed *docker.EngineError
	absent := docker.NewExecutor(docker.Config{Socket: filepath.Join(t.TempDir(), "absent.sock"), Runtime: "runsc"}, fixedTokens{})
	if err := absent.CheckRuntime(context.Background()); !errors.As(err, &failed) || failed.Op != "info" {
		t.Fatalf("CheckRuntime on an absent engine = %v", err)
	}
}

func TestAResumeRunAsksTheAgentToResumeInsteadOfRunningAWorkflow(t *testing.T) {
	engine := newEngine(t)
	spec := application.StartSpec{Run: "run-2", Project: "proj-a", Workflow: "factory/ask", Resume: &domain.Resume{Predecessor: "run-1", From: "check"}}
	if err := executor(engine.socket).Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	env := envOf(engine.container("nexus-run-run-2").Config)
	// The workflow is named too: nexus-agent finds the pack of a resumed pack workflow by it.
	if env["NEXUS_AGENT_WORKFLOW"] != "factory/ask" || env["NEXUS_AGENT_RESUME_FROM"] != "check" {
		t.Errorf("environment : %v", env)
	}
}

// Spec operator-engine, « Annulation » : the container gets the stop with the grace delay before the forced stop, then it
// is removed.
func TestStopGivesTheAgentItsGraceDelayThenRemovesTheContainer(t *testing.T) {
	engine := newEngine(t)
	exec := executor(engine.socket)
	if err := exec.Start(context.Background(), application.StartSpec{Run: "run-1", Project: "proj-a", Workflow: "factory/ask"}); err != nil {
		t.Fatal(err)
	}
	if err := exec.Stop(context.Background(), "run-1"); err != nil {
		t.Fatalf("Stop = %v", err)
	}
	calls := engine.seen()
	stop := slices.Index(calls, "POST /containers/nexus-run-run-1/stop?t=30")
	remove := slices.Index(calls, "DELETE /containers/nexus-run-run-1?force=true")
	if stop < 0 || remove < stop || engine.container("nexus-run-run-1") != nil {
		t.Errorf("calls : %v", calls)
	}
}

func TestDiscardRemovesTheContainerOfAFinishedRun(t *testing.T) {
	engine := newEngine(t)
	exec := executor(engine.socket)
	if err := exec.Start(context.Background(), application.StartSpec{Run: "run-1", Project: "proj-a", Workflow: "factory/ask"}); err != nil {
		t.Fatal(err)
	}
	engine.exit("nexus-run-run-1", 0)
	if err := exec.Discard(context.Background(), "proj-a", "run-1"); err != nil || engine.container("nexus-run-run-1") != nil {
		t.Fatalf("Discard = %v ; the container must be gone", err)
	}
}

func TestAnAbsentEngineIsAnEngineErrorWithItsCause(t *testing.T) {
	var failed *docker.EngineError
	err := executor(filepath.Join(t.TempDir(), "absent.sock")).Start(context.Background(), application.StartSpec{Run: "run-9", Project: "proj-a", Workflow: "w"})
	if !errors.As(err, &failed) || failed.Op != "create" || errors.Unwrap(failed) == nil {
		t.Fatalf("Start on an absent engine = %v", err)
	}
}

func TestAStatusTheEngineShouldNotAnswerIsAnEngineErrorWithItsMessage(t *testing.T) {
	engine := newEngine(t)
	engine.refuse = "start"
	err := executor(engine.socket).Start(context.Background(), application.StartSpec{Run: "run-1", Project: "proj-a", Workflow: "w"})
	var failed *docker.EngineError
	if !errors.As(err, &failed) || failed.Op != "start" || failed.Status != 500 || failed.Message != "refused by the fake engine" {
		t.Fatalf("Start refused by the engine = %v", err)
	}
}

type anyProject struct{}

func (anyProject) Known(context.Context, domain.ProjectID) (bool, error) { return true, nil }

type noChannel struct{}

func (noChannel) Cancel(context.Context, domain.RunID) error { return nil }

type countIDs struct{ n int }

func (c *countIDs) New() domain.RunID { c.n++; return domain.RunID("run-" + string(rune('0'+c.n))) }

// Spec operator-engine, « Moteur Docker injoignable » : the run fails with a readable cause, and the operator goes on
// serving the other runs.
func TestARunWhoseEngineCannotBeReachedFailsAndTheOperatorGoesOn(t *testing.T) {
	db := database(t)
	op := application.New(application.Config{Limits: domain.Limits{Global: 4, DefaultPerProject: 4}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, application.Deps{
		Runs: db.Runs(), Projects: anyProject{}, Vault: db.Vault(), Usage: db.Usage(), Channel: noChannel{}, IDs: &countIDs{}, Clock: time.Now,
		Executor: executor(filepath.Join(t.TempDir(), "absent.sock")),
	})

	first, err := op.Request(context.Background(), application.RequestRun{Project: "proj-a", Workflow: "factory/ask"})
	if err != nil {
		t.Fatalf("Request = %v ; the operator must answer", err)
	}
	got, err := op.Get(context.Background(), first.Run.ID())
	if err != nil || got.Run.State() != domain.Failed {
		t.Fatalf("run after a failed start : %v, %v", got.Run.State(), err)
	}
	if cause := got.Run.Cause(); cause == nil || cause.Reason != domain.ReasonWorkloadStart || !strings.Contains(cause.Message, "relancez le run") {
		t.Errorf("cause of the failed run : %+v", cause)
	}
	if _, err := op.Request(context.Background(), application.RequestRun{Project: "proj-a", Workflow: "factory/ask"}); err != nil {
		t.Fatalf("a second request after the failure = %v", err)
	}
}
