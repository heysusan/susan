package docker_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

// stackOperator is the operator of the docker engine with the stacks turned on, as cmd/nexus-operator wires it.
func stackOperator(t *testing.T, engine *fakeEngine) *application.Operator {
	t.Helper()
	db := database(t)
	exec := workspaceExecutor(t, engine.socket, "")
	return application.New(application.Config{Limits: domain.Limits{Global: 4, DefaultPerProject: 4}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, application.Deps{
		Runs: db.Runs(), Projects: anyProject{}, Vault: db.Vault(), Usage: db.Usage(), Channel: noChannel{}, IDs: &countIDs{}, Clock: time.Now,
		Executor: exec, Workloads: exec, Stacks: db.Stacks(), Images: exec,
		Converter:   docker.StackConverter{Next: compose.NewStackConverter()},
		Credentials: credentialFiles(t, "susan", map[string]string{"anthropic-api-key": modelKey, "forge-user": "susan-bot", "forge-token": forgeToken}),
	})
}

func susanStack(t *testing.T, file string) *domain.Stack {
	t.Helper()
	return &domain.Stack{
		Compose: []string{".awf/stack.compose.yaml"}, Files: map[string]string{".awf/stack.compose.yaml": file},
		Repository: domain.Repository{URL: "https://forgejo.example/o/susan.git", Ref: "abc123"}, Image: "localhost:5000/nexus/nexus-runner-flow:1",
	}
}

// The stack of the project susan, as its repository holds it, starts a run with its repository and its image, without a
// warning: the engine runs its idle service.
func TestTheStackOfSusanStartsARunWithItsRepositoryAndItsImage(t *testing.T) {
	file, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", ".awf", "stack.compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	engine := newEngine(t)
	engine.images = []string{"localhost:5000/nexus/nexus-runner-flow:1"}
	view, err := stackOperator(t, engine).Request(context.Background(), application.RequestRun{Project: "susan", Workflow: "openspec-tdd/flow-propose", Stack: susanStack(t, string(file))})
	if err != nil {
		t.Fatalf("Request = %v", err)
	}
	if len(view.Warnings) != 0 {
		t.Errorf("warnings: %+v", view.Warnings)
	}
	agent := engine.container(docker.ContainerName(view.Run.ID()))
	workspace := engine.container(docker.WorkspaceName(view.Run.ID()))
	if agent == nil || workspace == nil || agent.Config["Image"] != "localhost:5000/nexus/nexus-runner-flow:1" || envOf(workspace.Config)["REPO_REF"] != "abc123" {
		t.Fatalf("containers: agent %+v, workspace %+v", agent, workspace)
	}
}

// A merge-change run of susan starts its agent in runtime.image of .awf/factory.json, like any run of the project: the
// image comes from the stack, never from the workflow (spec branch-merge « Merge check run in the project image »).
func TestMergeRunImage(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "..") // the root of the monorepo, above susan/
	raw, err := os.ReadFile(filepath.Join(root, ".awf", "factory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var factory struct {
		Runtime struct {
			Image string `json:"image"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(raw, &factory); err != nil {
		t.Fatal(err)
	}
	image := factory.Runtime.Image
	if !strings.HasPrefix(image, "localhost:32000/nexus/nexus-runner-flow-go:") {
		t.Fatalf("runtime.image = %q, want an image of nexus-runner-flow-go", image)
	}
	file, err := os.ReadFile(filepath.Join(root, ".awf", "stack.compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	stack := susanStack(t, string(file))
	stack.Image = image
	engine := newEngine(t)
	engine.images = []string{image}
	view, err := stackOperator(t, engine).Request(context.Background(), application.RequestRun{Project: "susan", Workflow: "factory/merge-change", Stack: stack})
	if err != nil {
		t.Fatalf("Request = %v", err)
	}
	if agent := engine.container(docker.ContainerName(view.Run.ID())); agent == nil || agent.Config["Image"] != image {
		t.Fatalf("agent container: %+v, want the image %s", agent, image)
	}
}

// The agent container of a merge-change run receives no model credential, only its inputs; any other run keeps both keys
// (spec branch-merge « Verification run without credentials »).
func TestMergeRunCredentials(t *testing.T) {
	const oauthToken = "oauth-token-value"
	start := func(t *testing.T, workflow string) *container {
		t.Helper()
		engine := newEngine(t)
		exec := docker.NewExecutor(docker.Config{
			Socket: engine.socket, Image: "nexus-runner:local", Network: "nexus-local", Endpoint: "operator:7443", ExecEndpoint: "http://operator:7444",
			Credentials: credentialFiles(t, "susan", map[string]string{
				"anthropic-api-key": modelKey, "claude-code-oauth-token": oauthToken, "forge-user": "susan-bot", "forge-token": forgeToken,
			}),
		}, fixedTokens{})
		spec := stackRun("run-9")
		spec.Workflow = workflow
		spec.Inputs = domain.NewInputs(map[string]string{"branch": "change/export-csv", "expected_head": "m1", "base": "b1"})
		if err := exec.Start(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
		agent := engine.container(docker.ContainerName("run-9"))
		if agent == nil {
			t.Fatal("no agent container")
		}
		return agent
	}

	t.Run("a merge-change run gives its agent neither model key and still its inputs", func(t *testing.T) {
		agent := start(t, "merge-change")
		for _, key := range []string{"anthropic-api-key", "claude-code-oauth-token"} {
			if _, has := agent.Files["/run/nexus/credentials/"+key]; has {
				t.Errorf("the agent of merge-change holds %s", key)
			}
		}
		for name, value := range map[string]string{"branch": "change/export-csv", "expected_head": "m1", "base": "b1"} {
			if agent.Files["/run/nexus/inputs/"+name] != value {
				t.Errorf("input %s: %v", name, agent.Files)
			}
		}
	})

	t.Run("a flow-apply run gives its agent both model keys", func(t *testing.T) {
		agent := start(t, "openspec-tdd/flow-apply")
		if agent.Files["/run/nexus/credentials/anthropic-api-key"] != modelKey || agent.Files["/run/nexus/credentials/claude-code-oauth-token"] != oauthToken {
			t.Errorf("agent files: %v", agent.Files)
		}
	})
}

// A service that reaches the host fails the request; an image the engine lacks too. No run is created.
func TestAStackTheDockerEngineCannotServeFailsTheRequest(t *testing.T) {
	engine := newEngine(t)
	op := stackOperator(t, engine)
	db := "services:\n  db:\n    image: postgres:17\n    user: \"999:999\"\n    volumes: [\"/var/run/docker.sock:/var/run/docker.sock\"]\n"
	var refused *application.StackRefusedError
	if _, err := op.Request(context.Background(), application.RequestRun{Project: "susan", Workflow: "w", Stack: susanStack(t, db)}); !errors.As(err, &refused) || len(refused.Warnings) != 1 || refused.Warnings[0].Service != "db" || refused.Warnings[0].Feature != domain.FeatureHostPath {
		t.Fatalf("a stack that mounts the socket of Docker: %v", err)
	}
	idle := "services:\n  idle:\n    image: busybox:1.36\n    user: \"65534:65534\"\n"
	var missing *application.ImageMissingError
	if _, err := op.Request(context.Background(), application.RequestRun{Project: "susan", Workflow: "w", Stack: susanStack(t, idle)}); !errors.As(err, &missing) || missing.Image != "localhost:5000/nexus/nexus-runner-flow:1" {
		t.Fatalf("an image the engine lacks: %v", err)
	}
	for _, call := range engine.seen() {
		if strings.HasPrefix(call, "POST /containers/create") {
			t.Errorf("a container was created: %v", engine.seen())
		}
	}
}

// Spec branch-merge, « Hostile workspace » and « Push report forged in the workspace »: the workspace container, which runs
// the push on the docker engine, pushes a merge-change run in isolation with the inputs of the verification and writes its
// report to a file of its own /tmp, which no other container shares; the one of any other run pushes as before.
func TestIsolatedPush(t *testing.T) {
	workspaceOf := func(t *testing.T, workflow string) map[string]string {
		t.Helper()
		engine := newEngine(t)
		exec := docker.NewExecutor(docker.Config{
			Socket: engine.socket, Image: "nexus-runner:local", Network: "nexus-local", Endpoint: "operator:7443", ExecEndpoint: "http://operator:7444",
			Credentials: credentialFiles(t, "susan", map[string]string{"anthropic-api-key": modelKey, "forge-user": "susan-bot", "forge-token": forgeToken}),
		}, fixedTokens{})
		spec := stackRun("run-9")
		spec.Workflow = workflow
		spec.Inputs = domain.NewInputs(map[string]string{"branch": "change/export-csv", "expected_head": "m1", "base": "b1"})
		if err := exec.Start(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
		ws := engine.container(docker.WorkspaceName("run-9"))
		if ws == nil {
			t.Fatal("no workspace container")
		}
		return envOf(ws.Config)
	}

	t.Run("the workspace container of a merge-change run has the isolated push, its three inputs and a report file in its /tmp", func(t *testing.T) {
		env := workspaceOf(t, "merge-change")
		want := map[string]string{
			"PUSH_ISOLATED": "1", "PUSH_BRANCH": "change/export-csv", "PUSH_EXPECTED_HEAD": "m1", "PUSH_BASE": "b1",
			"PUSH_REPORT_FILE": "/tmp/nexus-push-report",
		}
		for name, value := range want {
			if got, ok := env[name]; !ok || got != value {
				t.Errorf("%s = %q (set: %v), want %q", name, got, ok, value)
			}
		}
	})

	t.Run("the workspace container of a flow-apply run has none of the variables of the isolated push", func(t *testing.T) {
		env := workspaceOf(t, "openspec-tdd/flow-apply")
		for _, name := range []string{"PUSH_ISOLATED", "PUSH_BRANCH", "PUSH_EXPECTED_HEAD", "PUSH_BASE", "PUSH_REPORT_FILE"} {
			if got, ok := env[name]; ok {
				t.Errorf("the workspace of flow-apply has %s=%q", name, got)
			}
		}
	})
}
