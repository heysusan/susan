package kube_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

func workspaceClone(t *testing.T, pod corev1.PodSpec) corev1.Container {
	t.Helper()
	for _, c := range pod.InitContainers {
		if c.Name == "workspace-clone" {
			return c
		}
	}
	t.Fatalf("no workspace-clone in %v", names(pod.InitContainers))
	return corev1.Container{}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// runClone runs the command of the rendered container on this machine, with its environment, the repository directory
// moved under a temporary folder.
func runClone(t *testing.T, c corev1.Container, url, ref string) (string, string, error) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	for _, e := range c.Env {
		switch e.Name {
		case "REPO_URL":
			env = append(env, "REPO_URL="+url)
		case "REPO_REF":
			env = append(env, "REPO_REF="+ref)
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
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	return repo, stderr.String(), err
}

func originWithTwoCommits(t *testing.T) (string, string) {
	t.Helper()
	origin := t.TempDir()
	git(t, origin, "init", "-q", "-b", "main")
	git(t, origin, "commit", "-q", "--allow-empty", "-m", "first")
	first := git(t, origin, "rev-parse", "HEAD")
	git(t, origin, "commit", "-q", "--allow-empty", "-m", "second")
	return origin, first
}

func TestTheRunStartsInACloneAtTheRequestedCommit(t *testing.T) {
	origin, first := originWithTwoCommits(t)
	c := workspaceClone(t, started(t, stackSpec(environment())).Spec.Template.Spec)

	repo, stderr, err := runClone(t, c, "file://"+origin, first)
	if err != nil {
		t.Fatalf("clone failed: %v\n%s", err, stderr)
	}
	if head := git(t, repo, "rev-parse", "HEAD"); head != first {
		t.Errorf("HEAD = %s, want %s", head, first)
	}
}

func TestAnUnreachableRepositoryFailsTheCloneWithACauseThatNamesItAndTheCommit(t *testing.T) {
	c := workspaceClone(t, started(t, stackSpec(environment())).Spec.Template.Spec)
	missing := "file://" + filepath.Join(t.TempDir(), "missing.git")

	_, stderr, err := runClone(t, c, missing, "ab12cd3")
	if err == nil {
		t.Fatal("the clone of a missing repository succeeded")
	}
	if !strings.Contains(stderr, missing) || !strings.Contains(stderr, "ab12cd3") {
		t.Errorf("message = %q, want the repository and the commit", stderr)
	}
	// The last lines of the output become the termination message the operator reads.
	if c.TerminationMessagePolicy != corev1.TerminationMessageFallbackToLogsOnError {
		t.Errorf("termination message policy = %q", c.TerminationMessagePolicy)
	}
}

func TestTheCloneReadsTheForgeAccessFromTheCredentialsSecretOnly(t *testing.T) {
	c := workspaceClone(t, started(t, stackSpec(environment())).Spec.Template.Spec)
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
		t.Errorf("secret keys = %v, want forge-user and forge-token, and not the key of the model", keys)
	}
	if slices.ContainsFunc(c.Command, func(s string) bool { return strings.Contains(s, "forge-token") }) {
		t.Error("the script names the token")
	}
}

func TestAFailedCloneEndsTheJobWithoutRetry(t *testing.T) {
	job := started(t, stackSpec(environment()))
	for _, rule := range job.Spec.PodFailurePolicy.Rules {
		if r := rule.OnExitCodes; r != nil && r.ContainerName != nil && *r.ContainerName == "workspace-clone" && rule.Action == "FailJob" {
			return
		}
	}
	t.Error("a clone that fails would be retried: the repository answers the same each time")
}

func TestAStandalonePodClonesWithoutCredentials(t *testing.T) {
	c := render(t).Spec.InitContainers[0]
	for _, e := range c.Env {
		if e.ValueFrom != nil {
			t.Errorf("%s comes from a Secret in a pod that names none", e.Name)
		}
	}
}
