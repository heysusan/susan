package docker_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

// stackE2E is a forge (git daemon) serving the test project of testdata/stack-project on a network of its own, an agent
// image derived from the runner with a fresh nexus-exec and a stub of nexus-agent, and the relay of nexus-exec served by
// the test on the gateway of the network.
type stackE2E struct {
	t                       *testing.T
	runner, network, gitd   string
	image, endpoint, suffix string
	docker1                 func(args ...string) string
	converter               application.StackConverter
	compose                 string
}

const stubAgent = `#!/bin/sh
set -eu
cd "$NEXUS_AGENT_WORKDIR/app"
echo "agent: running the test of the project in the service tools"
nexus-exec tools -- sh test.sh
grep -q 'tests="1"' report.xml
echo "agent: the report written by the service is in the clone"
if nexus-exec tools -- id 2>"$STATE_DIR/refused"; then echo "agent: id was admitted" >&2; exit 9; fi
cat "$STATE_DIR/refused"
grep -q "id is not declared for the service tools" "$STATE_DIR/refused"
test ! -e /var/run/docker.sock
start=$(date +%s)
code=0
nexus-exec --timeout 3s tools -- sh -c 'sleep 60; echo late' || code=$?
took=$(( $(date +%s) - start ))
echo "agent: nexus-exec --timeout 3s ended with code $code after $took s"
test "$code" -ne 0 && test "$code" -ne 70 && test "$took" -lt 15
git switch -q -c feature/e2e
git add report.xml
git -c user.name=a -c user.email=a@a commit -q -m e2e
: > "$NEXUS_AGENT_PUSH_DIR/nexus-push-request"
while [ ! -e "$NEXUS_AGENT_PUSH_DIR/nexus-push-result" ]; do sleep 0.2; done
`

func newStackE2E(t *testing.T) *stackE2E {
	t.Helper()
	if os.Getenv("NEXUS_DOCKER_E2E") != "1" {
		t.Skip("NEXUS_DOCKER_E2E=1 runs this test on the Docker engine of this machine")
	}
	r := &stackE2E{t: t, runner: os.Getenv("NEXUS_DOCKER_E2E_RUNNER")}
	if r.runner == "" {
		r.runner = "nexus-runner:local"
	}
	r.suffix = strconv.FormatInt(time.Now().UnixNano(), 36)
	r.network, r.gitd, r.image = "nexus-e2e-"+r.suffix, "nexus-e2e-gitd-"+r.suffix, "nexus-e2e-agent:"+r.suffix
	r.docker1 = func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	r.docker1("network", "create", r.network)
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", "-v", r.gitd).Run()
		_ = exec.Command("docker", "network", "rm", r.network).Run()
		_ = exec.Command("docker", "rmi", r.image, "nexus-stack-susan-tools:latest").Run()
	})
	r.docker1("run", "-d", "--name", r.gitd, "--network", r.network, "--entrypoint", "sh", r.runner, "-c", `while [ ! -e /state/tmp/ready ]; do sleep 0.2; done
set -e
cd /state/tmp && git init -q --bare srv/susan.git && cp -r src seed && cd seed && git init -q
git add -A && git -c user.name=s -c user.email=s@s commit -q -m seed && git push -q ../srv/susan.git HEAD:refs/heads/main
exec git daemon --reuseaddr --base-path=/state/tmp/srv --export-all --enable=receive-pack /state/tmp/srv`)
	r.docker1("cp", "testdata/stack-project/.", r.gitd+":/state/tmp/src")
	r.docker1("exec", "-u", "0", r.gitd, "sh", "-c", "chmod -R a+rX /state/tmp/src && touch /state/tmp/ready")

	build := t.TempDir()
	gobuild := exec.Command("go", "build", "-o", filepath.Join(build, "nexus-exec"), "github.com/gplanchat/susan/cmd/nexus-exec")
	gobuild.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := gobuild.CombinedOutput(); err != nil {
		t.Fatalf("go build nexus-exec: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(build, "nexus-agent"), []byte(stubAgent), 0o755); err != nil {
		t.Fatal(err)
	}
	dockerfile := "FROM " + r.runner + "\nCOPY nexus-exec nexus-agent /usr/local/bin/\n"
	if err := os.WriteFile(filepath.Join(build, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	r.docker1("build", "-q", "-t", r.image, build)

	content, err := os.ReadFile("testdata/stack-project/.awf/stack.compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r.compose = string(content)
	r.converter = docker.StackConverter{Next: compose.StackConverter{Env: map[string]string{"UID": "65532", "GID": "65532"}}}
	return r
}

// relay serves the relay of nexus-exec of the executor on the gateway of the network of the test, where the containers
// reach the host.
func (r *stackE2E) relay(e *docker.Executor) string {
	gateway := r.docker1("network", "inspect", "-f", "{{(index .IPAM.Config 0).Gateway}}", r.network)
	listener, err := net.Listen("tcp", net.JoinHostPort(gateway, "0"))
	if err != nil {
		r.t.Fatal(err)
	}
	server := &http.Server{Handler: docker.NewExecRelay(e, fixedTokens{}), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	r.t.Cleanup(func() { _ = server.Close() })
	return "http://" + listener.Addr().String()
}

// start converts the stack, then starts a run with it.
func (r *stackE2E) start(run domain.RunID, stack string) *docker.Executor {
	r.t.Helper()
	env, err := r.converter.Convert(context.Background(), domain.Stack{Compose: []string{".awf/stack.compose.yaml"},
		Files: map[string]string{".awf/stack.compose.yaml": stack}, Repository: domain.Repository{URL: "u", Ref: "r"}})
	if err != nil {
		r.t.Fatal(err)
	}
	if err := env.Check(); err != nil {
		r.t.Fatalf("Check = %v", err)
	}
	for _, w := range env.Warnings {
		r.t.Logf("warning of the run: %s %s %s (%s)", w.Service, w.Feature, w.Reason, w.Detail)
	}
	files := credentialFiles(r.t, "susan", map[string]string{"anthropic-api-key": modelKey, "forge-user": "susan-bot", "forge-token": forgeToken})
	cfg := docker.Config{Socket: "/var/run/docker.sock", Image: r.runner, Runtime: os.Getenv("NEXUS_DOCKER_E2E_RUNTIME"), Network: r.network,
		Endpoint: "operator:7443", Credentials: files, PushGrace: 30 * time.Second, StackTimeout: 4 * time.Minute}
	e := docker.NewExecutor(cfg, fixedTokens{})
	cfg.ExecEndpoint = r.relay(e)
	e = docker.NewExecutor(cfg, fixedTokens{})
	r.t.Cleanup(func() { // what a failed test left
		for _, kind := range [][]string{{"ps", "-aq"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}} {
			out, _ := exec.Command("docker", append(kind, "--filter", "label=nexus.dashboard/run="+string(run))...).Output()
			for _, id := range strings.Fields(string(out)) {
				rm := map[string][]string{"ps": {"rm", "-f", "-v"}, "volume": {"volume", "rm", "-f"}, "network": {"network", "rm"}}[kind[0]]
				_ = exec.Command("docker", append(rm, id)...).Run()
			}
		}
	})
	time.Sleep(time.Second) // the git daemon starts
	spec := application.StartSpec{Run: run, Project: "susan", Workflow: "openspec-tdd/flow-apply", Environment: &env,
		Repository: &domain.Repository{URL: "git://" + r.gitd + "/susan.git", Ref: "main"}, Image: r.image}
	if err := e.Start(context.Background(), spec); err != nil {
		r.t.Fatalf("Start = %v", err)
	}
	return e
}

// await observes the run until it ends, and returns how.
func (r *stackE2E) await(e *docker.Executor, run domain.RunID) application.Workload {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Minute)
	for {
		w, err := e.Observe(context.Background(), "susan", run)
		if err != nil {
			r.t.Fatal(err)
		}
		if w.Phase != application.WorkloadActive && w.Phase != application.WorkloadStarting {
			logs, _ := exec.Command("docker", "logs", docker.ContainerName(run)).CombinedOutput()
			r.t.Logf("log of the agent:\n%s", logs)
			return w
		}
		if time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", docker.ContainerName(run)).CombinedOutput()
			r.t.Fatalf("the run did not end: %+v\n%s", w, logs)
		}
		time.Sleep(time.Second)
	}
}

// discard ends the run and checks that nothing of it is left.
func (r *stackE2E) discard(e *docker.Executor, run domain.RunID) {
	r.t.Helper()
	if err := e.Discard(context.Background(), "susan", run); err != nil {
		r.t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		left := ""
		for _, kind := range [][]string{{"ps", "-a"}, {"volume", "ls"}, {"network", "ls"}} {
			out, _ := exec.Command("docker", append(kind, "-q", "--filter", "label=nexus.dashboard/run="+string(run))...).Output()
			left += strings.TrimSpace(string(out))
		}
		if left == "" {
			r.t.Logf("docker ps -a, docker volume ls, docker network ls --filter label=nexus.dashboard/run=%s: nothing left", run)
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("left of the run: %s", left)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// TestAStackRunsBesideTheAgentOnARealEngine runs the test project on the Docker engine of this machine: PostgreSQL with
// its healthcheck and a script of the repository, a tool service built from the repository; the agent runs the test of the
// project in the tool service with nexus-exec, which reads the database, and an undeclared program is refused. Nothing of
// the run is left at its end. It needs NEXUS_DOCKER_E2E=1, the runner image and postgres:16-alpine.
func TestAStackRunsBesideTheAgentOnARealEngine(t *testing.T) {
	r := newStackE2E(t)
	run := domain.RunID("e2e-" + r.suffix)

	// A stack that reaches the host is refused before anything starts.
	dangerous := strings.Replace(r.compose, "      - ./app:/app\n", "      - ./app:/app\n      - /var/run/docker.sock:/var/run/docker.sock\n", 1)
	env, err := r.converter.Convert(context.Background(), domain.Stack{Compose: []string{"c.yaml"}, Files: map[string]string{"c.yaml": dangerous},
		Repository: domain.Repository{URL: "u", Ref: "r"}})
	var refused *domain.RefusedError
	if err != nil || !errors.As(env.Check(), &refused) || refused.Warnings[0].Service != "tools" || refused.Warnings[0].Feature != domain.FeatureHostPath {
		t.Fatalf("a stack that mounts the socket of Docker: %v, %v", err, env.Check())
	}
	t.Logf("refused: service %s, rule %s: %s (%s)", refused.Warnings[0].Service, refused.Warnings[0].Feature, refused.Warnings[0].Reason, refused.Warnings[0].Detail)

	e := r.start(run, r.compose)
	w := r.await(e, run)
	if w.Phase != application.WorkloadSucceeded {
		t.Fatalf("the run ended %+v", w)
	}
	if ports := r.docker1("port", docker.ServiceName(run, "db")); ports != "" {
		t.Errorf("db publishes ports: %s", ports)
	}
	r.discard(e, run)
	branches := r.docker1("exec", r.gitd, "git", "--git-dir", "/state/tmp/srv/susan.git", "for-each-ref", "--format=%(refname:short) %(subject)", "refs/heads/")
	if !strings.Contains(branches, "feature/e2e e2e") {
		t.Fatalf("branches of the forge:\n%s", branches)
	}
}

// TestAServiceThatIsNotHealthyFailsTheRunOnARealEngine: a database whose healthcheck never passes fails the run before
// nexus-agent, with a cause that names it, and nothing of the run is left.
func TestAServiceThatIsNotHealthyFailsTheRunOnARealEngine(t *testing.T) {
	r := newStackE2E(t)
	run := domain.RunID("e2e-sick-" + r.suffix)
	sick := strings.Replace(r.compose, `test: ["CMD", "pg_isready", "-U", "postgres", "-h", "127.0.0.1"]`, `test: ["CMD", "false"]`, 1)
	sick = strings.Replace(sick, "retries: 60", "retries: 2", 1)
	e := r.start(run, sick)
	w := r.await(e, run)
	if w.Phase != application.WorkloadFailed || w.Cause == nil || w.Cause.Reason != docker.ReasonStackServices || !strings.Contains(w.Cause.Message, "service db") {
		t.Fatalf("the run ended %+v", w)
	}
	t.Logf("cause of the run: %s\n%s", w.Cause.Reason, w.Cause.Message)
	r.discard(e, run)
}
