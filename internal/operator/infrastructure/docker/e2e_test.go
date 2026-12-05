package docker_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

// TestARunWithARepositoryOnARealEngine runs a run with a repository on the Docker engine of this machine, on a network of
// its own: a git daemon stands for the forge, an image derived from the runner stands for nexus-agent and commits. It
// checks the clone, the secrets, the push and the removal of the containers and their volume. It needs
// NEXUS_DOCKER_E2E=1 and the image named by NEXUS_DOCKER_E2E_RUNNER (nexus-runner:local by default); NEXUS_DOCKER_E2E_RUNTIME
// sets the runtime (runsc for gVisor).
func TestARunWithARepositoryOnARealEngine(t *testing.T) {
	if os.Getenv("NEXUS_DOCKER_E2E") != "1" {
		t.Skip("NEXUS_DOCKER_E2E=1 runs this test on the Docker engine of this machine")
	}
	runner := os.Getenv("NEXUS_DOCKER_E2E_RUNNER")
	if runner == "" {
		runner = "nexus-runner:local"
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	network, gitd, image := "nexus-e2e-"+suffix, "nexus-e2e-gitd-"+suffix, "nexus-e2e-agent:"+suffix
	run := domain.RunID("e2e-" + suffix)
	docker1 := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	docker1("network", "create", network)
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", "-v", gitd, docker.ContainerName(run), docker.WorkspaceName(run)).Run()
		_ = exec.Command("docker", "network", "rm", network).Run()
		_ = exec.Command("docker", "rmi", image).Run()
	})
	docker1("run", "-d", "--name", gitd, "--network", network, "--entrypoint", "sh", runner, "-c", `set -e
cd /state/tmp && git init -q --bare srv/susan.git && git init -q seed && cd seed
git -c user.name=s -c user.email=s@s commit -q --allow-empty -m seed && git push -q ../srv/susan.git HEAD:refs/heads/main
exec git daemon --reuseaddr --base-path=/state/tmp/srv --export-all --enable=receive-pack /state/tmp/srv`)

	build := t.TempDir()
	agent := `#!/bin/sh
set -eu
sleep 3
cd "$NEXUS_AGENT_WORKDIR"
test "$ANTHROPIC_API_KEY" = "` + modelKey + `"
test ! -e /run/nexus/credentials/forge-token
git switch -q -c feature/e2e
git -c user.name=a -c user.email=a@a commit -q --allow-empty -m e2e
: > "$NEXUS_AGENT_PUSH_DIR/nexus-push-request"
while [ ! -e "$NEXUS_AGENT_PUSH_DIR/nexus-push-result" ]; do sleep 0.2; done
`
	if err := os.WriteFile(filepath.Join(build, "nexus-agent"), []byte(agent), 0o755); err != nil {
		t.Fatal(err)
	}
	dockerfile := "FROM " + runner + "\nCOPY --chmod=755 nexus-agent /usr/local/bin/nexus-agent\n"
	if err := os.WriteFile(filepath.Join(build, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	docker1("build", "-q", "-t", image, build)

	files := credentialFiles(t, "susan", map[string]string{"anthropic-api-key": modelKey, "forge-user": "susan-bot", "forge-token": forgeToken})
	exec1 := docker.NewExecutor(docker.Config{
		Socket: "/var/run/docker.sock", Image: runner, Runtime: os.Getenv("NEXUS_DOCKER_E2E_RUNTIME"), Network: network,
		Endpoint: "operator:7443", Credentials: files, PushGrace: 30 * time.Second,
	}, fixedTokens{})
	ctx := context.Background()
	if found, err := exec1.Exists(ctx, image); err != nil || !found {
		t.Fatalf("Exists(%s) = %v, %v", image, found, err)
	}
	spec := application.StartSpec{Run: run, Project: "susan", Workflow: "openspec-tdd/flow-propose", Environment: &domain.Environment{},
		Repository: &domain.Repository{URL: "git://" + gitd + "/susan.git", Ref: "main"}, Image: image}
	time.Sleep(time.Second) // the git daemon starts
	if err := exec1.Start(ctx, spec); err != nil {
		t.Fatalf("Start = %v", err)
	}
	for _, name := range []string{docker.WorkspaceName(run), docker.ContainerName(run)} {
		inspect := docker1("inspect", name)
		for _, secret := range []string{modelKey, forgeToken, "susan-bot"} {
			if strings.Contains(inspect, secret) {
				t.Errorf("docker inspect %s shows a secret", name)
			}
		}
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		w, err := exec1.Observe(ctx, "susan", run)
		if err != nil {
			t.Fatal(err)
		}
		if w.Phase == application.WorkloadSucceeded {
			break
		}
		if w.Phase != application.WorkloadActive || time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", docker.ContainerName(run)).CombinedOutput()
			wlogs, _ := exec.Command("docker", "logs", docker.WorkspaceName(run)).CombinedOutput()
			t.Fatalf("agent: %+v\n%s\nworkspace:\n%s", w, logs, wlogs)
		}
		time.Sleep(500 * time.Millisecond)
	}
	volume := docker1("inspect", "-f", "{{range .Mounts}}{{.Name}}{{end}}", docker.WorkspaceName(run))
	if err := exec1.Discard(ctx, "susan", run); err != nil {
		t.Fatal(err)
	}
	for time.Now().Before(deadline) {
		if out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=nexus.dashboard/run="+string(run)).Output(); len(strings.TrimSpace(string(out))) == 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=nexus.dashboard/run="+string(run)).Output(); len(strings.TrimSpace(string(out))) != 0 {
		t.Fatalf("containers of the run are left: %s", out)
	}
	if err := exec.Command("docker", "volume", "inspect", volume).Run(); err == nil {
		t.Errorf("the volume %s of the run is left", volume)
	}
	branches := docker1("exec", gitd, "git", "--git-dir", "/state/tmp/srv/susan.git", "for-each-ref", "--format=%(refname:short) %(subject)", "refs/heads/")
	if !strings.Contains(branches, "feature/e2e e2e") {
		t.Fatalf("branches of the forge:\n%s", branches)
	}
}
