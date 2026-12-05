package kube_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

func workspacePush(t *testing.T) corev1.Container {
	t.Helper()
	pod := started(t, stackSpec(environment())).Spec.Template.Spec
	for _, c := range pod.InitContainers {
		if c.Name == "workspace-push" {
			return c
		}
	}
	t.Fatalf("no workspace-push in %v", names(pod.InitContainers))
	return corev1.Container{}
}

// cloned runs the clone container of the run on this machine against origin, and returns the repository it fills.
func cloned(t *testing.T, origin, ref string) string {
	t.Helper()
	repo, stderr, err := runClone(t, workspaceClone(t, started(t, stackSpec(environment())).Spec.Template.Spec), "file://"+origin, ref)
	if err != nil {
		t.Fatalf("clone failed: %v\n%s", err, stderr)
	}
	return repo
}

func commit(t *testing.T, repo, message string) {
	t.Helper()
	git(t, repo, "-c", "safe.directory=*", "commit", "-q", "--allow-empty", "-m", message)
}

// runPush starts the push container on this machine as the pod would. With ask, the agent asks for the push and the test
// waits for the result file; then the end of the pod sends SIGTERM. It returns what the container wrote and the result file.
func runPush(t *testing.T, c corev1.Container, origin, repo string, ask bool) (string, string) {
	t.Helper()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	for _, e := range c.Env {
		switch e.Name {
		case "REPO_URL":
			env = append(env, "REPO_URL=file://"+origin)
		case "REPO_DIR":
			env = append(env, "REPO_DIR="+repo)
		case "HOME":
		default:
			if e.ValueFrom == nil {
				env = append(env, e.Name+"="+e.Value)
			}
		}
	}
	cmd := exec.Command(c.Command[0], c.Command[1:]...)
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(repo, ".git", "nexus-push-result")
	if ask {
		if err := os.WriteFile(filepath.Join(repo, ".git", "nexus-push-request"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(result); err == nil {
				break
			}
		}
	} else {
		time.Sleep(200 * time.Millisecond) // the container waits for the end of the pod
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the push ended with %v\n%s", err, out.String())
		}
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill() // the test fails below: a push that never ends would use up the grace of the pod
		t.Fatal("the push did not end after SIGTERM")
	}
	raw, _ := os.ReadFile(result) // absent when nothing ran: the test says what it expected
	return out.String(), string(raw)
}

func remoteBranches(t *testing.T, origin string) []string {
	t.Helper()
	out := git(t, origin, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	return strings.Fields(out)
}

func TestTheBranchTheRunChoseReachesTheForgeUnderItsName(t *testing.T) {
	origin, _ := originWithTwoCommits(t)
	repo := cloned(t, origin, "main")
	git(t, repo, "-c", "safe.directory=*", "switch", "-q", "-c", "feature/x")
	commit(t, repo, "one")
	commit(t, repo, "two")
	head := git(t, repo, "-c", "safe.directory=*", "rev-parse", "HEAD")

	out, result := runPush(t, workspacePush(t), origin, repo, true)
	if !strings.Contains(result, "status=pushed") || !strings.Contains(result, "branch=feature/x") {
		t.Fatalf("result = %q\n%s", result, out)
	}
	if got := git(t, origin, "rev-parse", "feature/x"); got != head {
		t.Errorf("feature/x = %s, want %s", got, head)
	}
	if got := remoteBranches(t, origin); !slices.Equal(got, []string{"feature/x", "main"}) {
		t.Errorf("branches = %v: a run creates no branch of its own", got)
	}
}

// An agent killed before it asks leaves the push to the end of the pod: the commits still reach the forge.
func TestTheEndOfThePodPushesWhenTheAgentDidNotAsk(t *testing.T) {
	origin, _ := originWithTwoCommits(t)
	repo := cloned(t, origin, "main")
	git(t, repo, "-c", "safe.directory=*", "switch", "-q", "-c", "feature/x")
	commit(t, repo, "partial")

	out, result := runPush(t, workspacePush(t), origin, repo, false)
	if !strings.Contains(result, "status=pushed") {
		t.Fatalf("result = %q\n%s", result, out)
	}
}

func TestARunThatStaysOnTheDefaultBranchPushesNothing(t *testing.T) {
	origin, _ := originWithTwoCommits(t)
	before := git(t, origin, "rev-parse", "main")
	repo := cloned(t, origin, "main")
	commit(t, repo, "one")

	out, result := runPush(t, workspacePush(t), origin, repo, true)
	if !strings.Contains(result, "status=default_branch") {
		t.Errorf("result = %q\n%s", result, out)
	}
	if got := git(t, origin, "rev-parse", "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

func TestAPushNeverForcesABranchThatHasMovedOn(t *testing.T) {
	origin, _ := originWithTwoCommits(t)
	git(t, origin, "update-ref", "refs/heads/feature/y", git(t, origin, "commit-tree", "-m", "elsewhere", "-p", "main", "main^{tree}"))
	theirs := git(t, origin, "rev-parse", "feature/y")
	repo := cloned(t, origin, "main")
	git(t, repo, "-c", "safe.directory=*", "switch", "-q", "-C", "feature/y", "main")
	commit(t, repo, "mine")

	out, result := runPush(t, workspacePush(t), origin, repo, true)
	if !strings.Contains(result, "status=rejected") || !strings.Contains(result, "branch=feature/y") {
		t.Errorf("result = %q\n%s", result, out)
	}
	if got := git(t, origin, "rev-parse", "feature/y"); got != theirs {
		t.Error("the branch was overwritten")
	}
}

func TestThePushReadsTheForgeAccessFromTheCredentialsSecretOnly(t *testing.T) {
	c := workspacePush(t)
	keys := map[string]string{}
	for _, e := range c.Env {
		if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
			if e.ValueFrom.SecretKeyRef.Name != kube.CredentialsSecret {
				t.Errorf("%s comes from %s", e.Name, e.ValueFrom.SecretKeyRef.Name)
			}
			keys[e.Name] = e.ValueFrom.SecretKeyRef.Key
		}
	}
	if keys["FORGE_USER"] != "forge-user" || keys["FORGE_TOKEN"] != "forge-token" || len(keys) != 2 {
		t.Errorf("secret keys = %v", keys)
	}
	if c.TerminationMessagePolicy != corev1.TerminationMessageFallbackToLogsOnError {
		t.Errorf("termination message policy = %q", c.TerminationMessagePolicy)
	}
}

func TestThePushStopsFirstAndHasTimeToFinish(t *testing.T) {
	pod := started(t, stackSpec(environment())).Spec.Template.Spec
	last := pod.InitContainers[len(pod.InitContainers)-1]
	if last.Name != "workspace-push" {
		t.Errorf("last init container = %s: sidecars stop in reverse order, the push must get SIGTERM before the services", last.Name)
	}
	if last.RestartPolicy == nil || *last.RestartPolicy != corev1.ContainerRestartPolicyAlways {
		t.Error("the push is not a sidecar: it would run before the agent")
	}
	if g := pod.TerminationGracePeriodSeconds; g == nil || *g < 120 {
		t.Errorf("grace = %v, want at least 120 s for the push", g)
	}
	agent := pod.Containers[0]
	if envOf(agent)["NEXUS_AGENT_PUSH_DIR"].Value != "/state/work/.git" {
		t.Errorf("the agent asks for the push in %q", envOf(agent)["NEXUS_AGENT_PUSH_DIR"].Value)
	}
	if _, ok := envOf(last)["PUSH_BRANCH"]; ok {
		t.Error("the push still names a branch of its own")
	}
}

func TestTheCloneAndThePushRunInTheImageOfTheRun(t *testing.T) {
	pod := started(t, stackSpec(environment())).Spec.Template.Spec
	agent := pod.Containers[0].Image
	for _, c := range pod.InitContainers {
		if (c.Name == "workspace-clone" || c.Name == "workspace-push") && c.Image != agent {
			t.Errorf("%s runs %s, want the image of the run %s, which has git", c.Name, c.Image, agent)
		}
	}
}

func TestTheAgentRunsTheImageOfTheProjectAndTheOtherContainersTheBaseImage(t *testing.T) {
	base := started(t, stackSpec(environment())).Spec.Template.Spec.Containers[0].Image
	spec := stackSpec(environment())
	spec.Image = "localhost:32000/p/runner-php:1"
	pod := started(t, spec).Spec.Template.Spec
	if got := pod.Containers[0].Image; got != spec.Image {
		t.Errorf("agent image = %s, want %s", got, spec.Image)
	}
	for _, c := range pod.InitContainers {
		if (c.Name == "collector" || c.Name == "workspace-clone" || c.Name == "workspace-push") && c.Image != base {
			t.Errorf("%s runs %s, want the base image %s", c.Name, c.Image, base)
		}
	}
}
