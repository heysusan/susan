package docker_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

func ptr[T any](v T) *T { return &v }

// parkRun is a run whose stack looks like the one of park: a database with a healthcheck, an initialisation script mounted
// from the repository and a volume, and a tool service built from the repository that waits for it.
func parkRun(run domain.RunID) application.StartSpec {
	spec := stackRun(run)
	spec.Environment = &domain.Environment{
		Containers: []domain.Container{
			{Name: "db", Image: "postgres:16-alpine", User: ptr(int64(70)), Group: ptr(int64(70)), Ports: []int{5432},
				Env:    []domain.EnvVar{{Name: "POSTGRES_PASSWORD", Value: "postgres"}},
				Health: &domain.Health{Command: []string{"pg_isready", "-U", "postgres"}, Interval: 3 * time.Second, Retries: 20},
				Mounts: []domain.Mount{
					{Volume: domain.RepoVolumeName, Path: "/docker-entrypoint-initdb.d/10-init.sh", SubPath: "docker/postgres/init.sh", ReadOnly: true},
					{Volume: "data-postgres-data", Path: "/var/lib/postgresql/data"},
				}},
			{Name: "tools", Image: "park-php:dev", User: ptr(int64(65532)), Group: ptr(int64(65532)), WorkingDir: "/app",
				Build: &domain.Build{Context: "docker/php", Dockerfile: "Dockerfile", Args: map[string]string{"PHP": "8.4"}},
				Args:  []string{"sleep", "infinity"}, Exec: []string{"psql", "composer"},
				After: []domain.Ordering{{Service: "db", Condition: domain.WaitHealthy}},
				Mounts: []domain.Mount{
					{Volume: domain.RepoVolumeName, Path: "/app", SubPath: "api"},
					{Volume: "tools-tmpfs-1", Path: "/tmp"},
				}},
		},
		Volumes: []domain.Volume{{Name: domain.RepoVolumeName, Kind: domain.RepoVolume}, {Name: "data-postgres-data", Kind: domain.ScratchVolume},
			{Name: "tools-tmpfs-1", Kind: domain.MemoryVolume}},
		Hosts: []domain.Host{{IP: "127.0.0.1", Names: []string{"db", "tools"}}, {IP: "10.0.0.5", Names: []string{"forge.local"}}},
	}
	return spec
}

// cloned stands for the clone of the workspace: the operator waits for it before it starts the services.
func cloned(engine *fakeEngine, run domain.RunID) {
	engine.set(docker.WorkspaceName(run), func(c *container) {
		c.Files["/state/.nexus-clone-done"], c.Files["/state/.nexus-clone-ok"] = "", ""
	})
}

func marker(t *testing.T, engine *fakeEngine, run domain.RunID) (string, string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ws := engine.container(docker.WorkspaceName(run))
		engine.mu.Lock()
		ready, isReady := ws.Files["/state/.nexus-stack-ready"]
		failed, isFailed := ws.Files["/state/.nexus-stack-failed"]
		engine.mu.Unlock()
		if isReady {
			return "ready", ready
		}
		if isFailed {
			return "failed", failed
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no marker; calls %v", engine.seen())
	return "", ""
}

func mountOf(t *testing.T, c *container, target string) map[string]any {
	t.Helper()
	for _, m := range c.Config["HostConfig"].(map[string]any)["Mounts"].([]any) {
		if m.(map[string]any)["Target"] == target {
			return m.(map[string]any)
		}
	}
	t.Fatalf("no mount on %s: %v", target, c.Config["HostConfig"])
	return nil
}

// Once the clone is there, the operator builds, creates and starts the services on the network of the run, in the order of
// depends_on, with the rules of the cluster, then tells the agent they are ready.
func TestTheServicesOfAStackStartOnTheNetworkOfTheRunOnceTheCloneIsThere(t *testing.T) {
	engine := newEngine(t)
	engine.images = []string{"postgres:16-alpine"}
	if err := workspaceExecutor(t, engine.socket, "runsc").Start(context.Background(), parkRun("run-7")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if engine.container(docker.ServiceName("run-7", "db")) != nil {
		t.Fatal("a service started before the clone")
	}
	cloned(engine, "run-7")
	if state, text := marker(t, engine, "run-7"); state != "ready" {
		t.Fatalf("stack %s: %s", state, text)
	}
	db, tools := engine.container(docker.ServiceName("run-7", "db")), engine.container(docker.ServiceName("run-7", "tools"))
	if db == nil || tools == nil || !db.Running || !tools.Running {
		t.Fatalf("services: db %+v, tools %+v", db, tools)
	}
	starts := []int{}
	for i, call := range engine.seen() {
		if strings.HasPrefix(call, "POST /containers/"+docker.ServiceName("run-7", "db")+"/start") || strings.HasPrefix(call, "POST /containers/"+docker.ServiceName("run-7", "tools")+"/start") {
			starts = append(starts, i)
		}
	}
	if len(starts) != 2 || !strings.Contains(engine.seen()[starts[0]], "-svc-db/") {
		t.Errorf("db must start before tools: %v", engine.seen())
	}

	host := hostOf(t, db)
	if host["NetworkMode"] != "nexus-run-run-7" || host["Runtime"] != "runsc" || host["PortBindings"] != nil || host["CapAdd"] != nil {
		t.Errorf("host of db: %v", host)
	}
	if hosts := host["ExtraHosts"].([]any); !slices.Equal(hosts, []any{"forge.local:10.0.0.5"}) {
		t.Errorf("extra hosts: %v", hosts)
	}
	aliases := db.Config["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)["nexus-run-run-7"].(map[string]any)["Aliases"]
	if !slices.Equal(aliases.([]any), []any{"db"}) {
		t.Errorf("aliases of db: %v", aliases)
	}
	if init := mountOf(t, db, "/docker-entrypoint-initdb.d/10-init.sh"); init["Source"] != "nexus-run-run-7-state" || init["ReadOnly"] != true ||
		init["VolumeOptions"].(map[string]any)["Subpath"] != "work/docker/postgres/init.sh" {
		t.Errorf("mount of the script: %v", init)
	}
	if data := mountOf(t, db, "/var/lib/postgresql/data"); data["Source"] != "nexus-run-run-7-data-postgres-data" || engine.volume("nexus-run-run-7-data-postgres-data")["nexus.dashboard/run"] != "run-7" {
		t.Errorf("volume of the data: %v, volumes %v", data, engine.volumes)
	}
	if tmp := mountOf(t, tools, "/tmp"); tmp["Type"] != "tmpfs" {
		t.Errorf("tmpfs: %v", tmp)
	}
	if db.Config["User"] != "70:70" || db.Config["Healthcheck"].(map[string]any)["Test"].([]any)[0] != "CMD" || envOf(db.Config)["POSTGRES_PASSWORD"] != "postgres" {
		t.Errorf("config of db: %v", db.Config)
	}
	if tools.Config["Image"] != "sha256:built" || tools.Config["WorkingDir"] != "/app" || !slices.Equal(tools.Config["Cmd"].([]any), []any{"sleep", "infinity"}) ||
		tools.Config["Labels"].(map[string]any)["nexus.exec"] != "psql,composer" || tools.Config["Labels"].(map[string]any)["nexus.dashboard/service"] != "tools" {
		t.Errorf("config of tools: %v", tools.Config)
	}
	if len(engine.builds) != 1 || !strings.Contains(engine.builds[0], "t=nexus-stack-susan-tools") || !strings.Contains(engine.builds[0], " Dockerfile") ||
		!strings.Contains(engine.builds[0], "buildargs=") {
		t.Errorf("builds: %v", engine.builds)
	}
}

// A service that does not become healthy fails the stack: the text names it and gives the end of its log; nothing waits
// for it starts.
func TestAServiceThatIsNotHealthyFailsTheStackWithTheEndOfItsLog(t *testing.T) {
	engine := newEngine(t)
	engine.images = []string{"postgres:16-alpine"}
	engine.onCreate = func(name string, c *container) {
		if name == docker.ServiceName("run-7", "db") {
			c.Health, c.Logs = "unhealthy", "FATAL: data directory has wrong ownership\n"
		}
	}
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), parkRun("run-7")); err != nil {
		t.Fatal(err)
	}
	cloned(engine, "run-7")
	state, text := marker(t, engine, "run-7")
	if state != "failed" || !strings.Contains(text, "db") || !strings.Contains(text, "healthy") || !strings.Contains(text, "FATAL: data directory has wrong ownership") {
		t.Fatalf("stack %s: %s", state, text)
	}
	if engine.container(docker.ServiceName("run-7", "tools")) != nil && engine.container(docker.ServiceName("run-7", "tools")).Running {
		t.Error("tools started without its database")
	}
}

// A build that fails fails the stack with the end of its output.
func TestABuildThatFailsFailsTheStackWithItsOutput(t *testing.T) {
	engine := newEngine(t)
	engine.images = []string{"postgres:16-alpine"}
	spec := parkRun("run-7")
	spec.Environment.Containers[1].Build.Dockerfile = "broken.Dockerfile"
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	cloned(engine, "run-7")
	state, text := marker(t, engine, "run-7")
	if state != "failed" || !strings.Contains(text, "tools") || !strings.Contains(text, "returned a non-zero code: 1") {
		t.Fatalf("stack %s: %s", state, text)
	}
}

// An image the engine holds is used as it is, as docker compose up does, without a build.
func TestAnImageTheEngineHoldsIsNotBuilt(t *testing.T) {
	engine := newEngine(t)
	engine.images = []string{"park-php:dev", "postgres:16-alpine"}
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), parkRun("run-7")); err != nil {
		t.Fatal(err)
	}
	cloned(engine, "run-7")
	if state, text := marker(t, engine, "run-7"); state != "ready" {
		t.Fatalf("stack %s: %s", state, text)
	}
	if len(engine.builds) != 0 || engine.container(docker.ServiceName("run-7", "tools")).Config["Image"] != "park-php:dev" {
		t.Errorf("builds %v, image %v", engine.builds, engine.container(docker.ServiceName("run-7", "tools")).Config["Image"])
	}
}

// The engine pulls no image: a missing one fails the stack with the command that pulls it.
func TestAnImageTheEngineLacksFailsTheStackWithTheCommandThatPullsIt(t *testing.T) {
	engine := newEngine(t)
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), parkRun("run-7")); err != nil {
		t.Fatal(err)
	}
	cloned(engine, "run-7")
	if state, text := marker(t, engine, "run-7"); state != "failed" || !strings.Contains(text, "docker pull postgres:16-alpine") || !strings.Contains(text, "db") {
		t.Fatalf("stack %s: %s", state, text)
	}
}

// A service that waits for another to complete does not start when the other exits with a failure: the stack fails and
// names the one that failed.
func TestAServiceThatFailsToCompleteStopsTheServicesThatWaitForIt(t *testing.T) {
	engine := newEngine(t)
	engine.images = []string{"migrate:1", "app:1"}
	engine.onCreate = func(name string, c *container) {
		if name == docker.ServiceName("run-7", "migrate") {
			c.Logs = "ERROR: relation fruits already exists\n"
		}
	}
	spec := stackRun("run-7")
	spec.Environment = &domain.Environment{Containers: []domain.Container{
		{Name: "app", Image: "app:1", After: []domain.Ordering{{Service: "migrate", Condition: domain.WaitCompleted}}},
		{Name: "migrate", Image: "migrate:1"},
	}}
	if err := workspaceExecutor(t, engine.socket, "").Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	go func() {
		for engine.container(docker.ServiceName("run-7", "migrate")) == nil || !engine.container(docker.ServiceName("run-7", "migrate")).Running {
			time.Sleep(5 * time.Millisecond)
		}
		engine.exit(docker.ServiceName("run-7", "migrate"), 1)
	}()
	cloned(engine, "run-7")
	state, text := marker(t, engine, "run-7")
	if state != "failed" || !strings.Contains(text, "service migrate") || !strings.Contains(text, "exit code 1") || !strings.Contains(text, "relation fruits already exists") {
		t.Fatalf("stack %s: %s", state, text)
	}
	if engine.container(docker.ServiceName("run-7", "app")) != nil {
		t.Error("app was created although migrate failed")
	}
}
