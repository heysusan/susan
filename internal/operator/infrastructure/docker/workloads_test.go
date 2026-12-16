package docker_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
	"github.com/gplanchat/susan/internal/operator/infrastructure/portcontract"
)

func TestTheProjectsOfTheConfigurationHonourTheContract(t *testing.T) {
	for _, c := range portcontract.CasesFor(portcontract.Projects) {
		t.Run(c.Name, func(t *testing.T) {
			c.Run(t, portcontract.Subject{Projects: docker.Projects{"proj-a", "proj-b"}, Served: "proj-a", Unserved: "proj-off"})
		})
	}
}

func TestObserveTellsWhatBecameOfTheContainer(t *testing.T) {
	engine := newEngine(t)
	exec := executor(engine.socket)
	start := func(id domain.RunID) {
		t.Helper()
		if err := exec.Start(context.Background(), application.StartSpec{Run: id, Project: "proj-a", Workflow: "w"}); err != nil {
			t.Fatal(err)
		}
	}
	start("running")
	start("succeeded")
	engine.exit("nexus-run-succeeded", 0)
	start("failed")
	engine.exit("nexus-run-failed", 3)
	for id, want := range map[domain.RunID]application.Workload{
		"running":   {Phase: application.WorkloadActive},
		"succeeded": {Phase: application.WorkloadSucceeded},
		"failed":    {Phase: application.WorkloadFailed, ExitCode: 3},
		"absent":    {Phase: application.WorkloadGone},
	} {
		got, err := exec.Observe(context.Background(), "proj-a", id)
		if err != nil || got.Phase != want.Phase || got.ExitCode != want.ExitCode {
			t.Errorf("%s : %+v, %v ; want %+v", id, got, err, want)
		}
	}
}

// Spec branch-merge, « Integrity of the verified commit »: on the docker engine, the push report of a merge-change run is
// the file /tmp/nexus-push-report of its workspace container, read once that container has stopped.
func TestObservePushReport(t *testing.T) {
	start := func(t *testing.T) (*fakeEngine, *docker.Executor) {
		t.Helper()
		engine := newEngine(t)
		exec := workspaceExecutor(t, engine.socket, "")
		spec := stackRun("run-9")
		spec.Workflow = "merge-change"
		spec.Inputs = domain.NewInputs(map[string]string{"branch": "change/export-csv", "expected_head": "m1", "base": "b1"})
		if err := exec.Start(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
		return engine, exec
	}

	t.Run("a stopped workspace container whose archive holds the report gives that push", func(t *testing.T) {
		engine, exec := start(t)
		engine.set(docker.WorkspaceName("run-9"), func(c *container) {
			c.Files["/tmp/nexus-push-report"] = "pushed\tchange/export-csv\tm1\t"
		})
		engine.exit(docker.ContainerName("run-9"), 0)
		engine.exit(docker.WorkspaceName("run-9"), 0)

		got, err := exec.Observe(context.Background(), "susan", "run-9")
		want := domain.Push{Status: domain.PushPushed, Branch: "change/export-csv", Commit: "m1"}
		if err != nil || got.Phase != application.WorkloadSucceeded || got.Push == nil || *got.Push != want {
			t.Errorf("got %+v, push %+v, err %v; want succeeded with push %+v", got, got.Push, err, want)
		}
	})

	t.Run("a workspace container that is gone gives no push", func(t *testing.T) {
		engine, exec := start(t)
		engine.exit(docker.ContainerName("run-9"), 0)
		engine.mu.Lock()
		delete(engine.containers, docker.WorkspaceName("run-9"))
		engine.mu.Unlock()

		got, err := exec.Observe(context.Background(), "susan", "run-9")
		if err != nil || got.Phase != application.WorkloadSucceeded || got.Push != nil {
			t.Errorf("got %+v, push %+v, err %v; want succeeded with no push", got, got.Push, err)
		}
	})

	t.Run("an agent container that exited while the workspace container still runs gives an active workload with no push", func(t *testing.T) {
		engine, exec := start(t)
		engine.set(docker.WorkspaceName("run-9"), func(c *container) {
			c.Files["/tmp/nexus-push-report"] = "pushed\tchange/export-csv\tm1\t" // written early: the push is not over
		})
		engine.exit(docker.ContainerName("run-9"), 0)

		got, err := exec.Observe(context.Background(), "susan", "run-9")
		if err != nil || got.Phase != application.WorkloadActive || got.Push != nil {
			t.Errorf("got %+v, push %+v, err %v; want active with no push", got, got.Push, err)
		}
	})
}

// clock is the time of the operator, which the test moves forward.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

// dockerOperator is the operator wired on the docker engine as the binary does, with a ceiling of one run per project.
func dockerOperator(t *testing.T, engine *fakeEngine, c *clock) *application.Operator {
	t.Helper()
	db := database(t)
	exec := executor(engine.socket)
	return application.New(application.Config{
		Limits: domain.Limits{Global: 4, DefaultPerProject: 1}, HeartbeatInterval: 10 * time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, application.Deps{
		Runs: db.Runs(), Projects: docker.Projects{"proj-a"}, Vault: db.Vault(), Usage: db.Usage(), Channel: noChannel{},
		Executor: exec, Workloads: exec, IDs: &countIDs{}, Clock: c.Now,
	})
}

// Spec operator-engine, « Plafond du projet atteint » et « Conteneur disparu » : the second run of the project waits ; the
// container of the first one disappears without a result, the first run is lost without a catch-up, and the second one
// starts in the place it freed.
func TestAQueuedRunStartsWhenTheContainerOfTheFirstOneDisappears(t *testing.T) {
	engine := newEngine(t)
	c := &clock{now: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)}
	op := dockerOperator(t, engine, c)
	first, err := op.Request(context.Background(), application.RequestRun{Project: "proj-a", Workflow: "factory/ask"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := op.Request(context.Background(), application.RequestRun{Project: "proj-a", Workflow: "factory/ask"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Run.State() != domain.Starting || second.Run.State() != domain.Queued {
		t.Fatalf("states : %s and %s, want starting and queued", first.Run.State(), second.Run.State())
	}
	if engine.container(docker.ContainerName(second.Run.ID())) != nil {
		t.Fatal("the second run has a container before a place is free")
	}

	engine.mu.Lock()
	delete(engine.containers, docker.ContainerName(first.Run.ID())) // removed behind the operator's back
	engine.mu.Unlock()
	c.now = c.now.Add(time.Minute) // longer than three heartbeats of silence
	lost, err := op.DetectLost(context.Background())
	if err != nil || len(lost) != 1 || lost[0] != first.Run.ID() {
		t.Fatalf("DetectLost = %v, %v", lost, err)
	}
	for _, call := range engine.seen() {
		if call == "POST /containers/create?name=nexus-catchup-"+string(first.Run.ID()) {
			t.Error("a catch-up was started : the docker engine has none")
		}
	}
	got, err := op.Get(context.Background(), second.Run.ID())
	if err != nil || got.Run.State() != domain.Starting || engine.container(docker.ContainerName(second.Run.ID())) == nil {
		t.Fatalf("second run after the loss of the first : %v, %v", got.Run.State(), err)
	}
}

// A container that ended without its agent's result tells the outcome of the run.
func TestARunWhoseContainerEndedFinishesWithItsExitCode(t *testing.T) {
	engine := newEngine(t)
	c := &clock{now: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)}
	op := dockerOperator(t, engine, c)
	view, err := op.Request(context.Background(), application.RequestRun{Project: "proj-a", Workflow: "factory/ask"})
	if err != nil {
		t.Fatal(err)
	}
	engine.exit(docker.ContainerName(view.Run.ID()), 3)
	c.now = c.now.Add(time.Minute)
	if _, err := op.DetectLost(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := op.Get(context.Background(), view.Run.ID())
	if err != nil || got.Run.State() != domain.Failed || engine.container(docker.ContainerName(view.Run.ID())) != nil {
		t.Fatalf("run whose container exited with 3 : %v, %v ; the container must be removed", got.Run.State(), err)
	}
}
