package workspace_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/workspace"
)

type pushed struct{ status, branch, commit, message string }

// push runs the push function once on dir and reads the result file it writes.
func push(t *testing.T, dir, url string) pushed {
	t.Helper()
	cmd := exec.Command("sh", "-c", "set -u\n"+workspace.PushFunctions+"\npush")
	cmd.Env = append(os.Environ(), "REPO_DIR="+dir, "REPO_URL="+url, "HOME="+dir, "FORGE_TOKEN=s3cret")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(filepath.Join(dir, workspace.PushResultFile))
	if err != nil {
		t.Fatalf("no result file: %v", err)
	}
	var p pushed
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "status":
			p.status = v
		case "branch":
			p.branch = v
		case "commit":
			p.commit = v
		case "message":
			p.message = v
		}
	}
	if strings.Contains(string(raw), "s3cret") {
		t.Fatal("the result file holds the token")
	}
	return p
}

func bareOf(url string) string { return strings.TrimPrefix(url, "file://") }

func TestThePushHandsTheCurrentBranchUnderItsName(t *testing.T) {
	url, _, _ := forge(t, "main")
	dir := clone(t, url, "main")
	git(t, dir, "switch", "-q", "-c", "feature/new")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
	head := git(t, dir, "rev-parse", "HEAD")
	if p := push(t, dir, url); p.status != "pushed" || p.branch != "feature/new" || p.commit != head {
		t.Fatalf("push = %+v", p)
	}
	if got := git(t, bareOf(url), "rev-parse", "refs/heads/feature/new"); got != head {
		t.Fatalf("forge has feature/new at %s, want %s", got, head)
	}
}

func TestThePushAdvancesAnExistingBranch(t *testing.T) {
	url, _, _ := forge(t, "main")
	dir := clone(t, url, "main")
	git(t, dir, "switch", "-q", "feature/x")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "more")
	if p := push(t, dir, url); p.status != "pushed" || git(t, bareOf(url), "rev-parse", "refs/heads/feature/x") != p.commit {
		t.Fatalf("push = %+v", p)
	}
}

func TestThePushLeavesTheDefaultBranchAlone(t *testing.T) {
	url, _, second := forge(t, "main")
	dir := clone(t, url, "main")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "on main")
	if p := push(t, dir, url); p.status != "default_branch" || p.branch != "main" {
		t.Fatalf("push = %+v", p)
	}
	if git(t, bareOf(url), "rev-parse", "refs/heads/main") != second {
		t.Fatal("main moved on the forge")
	}
}

func TestThePushLeavesADetachedHeadAlone(t *testing.T) {
	url, _, _ := forge(t, "main")
	dir := clone(t, url, "main")
	git(t, dir, "switch", "-q", "--detach")
	if p := push(t, dir, url); p.status != "detached" {
		t.Fatalf("push = %+v", p)
	}
}

func TestThePushSkipsABranchWithNothingNew(t *testing.T) {
	url, _, _ := forge(t, "main")
	dir := clone(t, url, "main")
	git(t, dir, "switch", "-q", "-c", "feature/empty")
	if p := push(t, dir, url); p.status != "unchanged" {
		t.Fatalf("push = %+v", p)
	}
	git(t, dir, "switch", "-q", "feature/x")
	if p := push(t, dir, url); p.status != "unchanged" {
		t.Fatalf("push of an untouched branch = %+v", p)
	}
}

// A branch that another source moved on the forge refuses a push that is not a fast-forward: the forge keeps its commit.
func TestThePushIsRejectedWhenItIsNotAFastForward(t *testing.T) {
	url, _, _ := forge(t, "main")
	dir := clone(t, url, "main")
	other := clone(t, url, "main")
	git(t, other, "switch", "-q", "-c", "feature/y")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "theirs")
	git(t, other, "push", "-q", url, "feature/y")
	theirs := git(t, other, "rev-parse", "HEAD")

	git(t, dir, "switch", "-q", "-c", "feature/y")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "ours")
	if p := push(t, dir, url); p.status != "rejected" || p.branch != "feature/y" {
		t.Fatalf("push = %+v", p)
	}
	if git(t, bareOf(url), "rev-parse", "refs/heads/feature/y") != theirs {
		t.Fatal("the forge lost the commit of the other source")
	}
}

func TestThePushFailsWhenTheForgeIsGone(t *testing.T) {
	url, _, _ := forge(t, "main")
	dir := clone(t, url, "main")
	git(t, dir, "switch", "-q", "-c", "feature/z")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
	if p := push(t, dir, "file:///nowhere"); p.status != "failed" || p.branch != "feature/z" {
		t.Fatalf("push = %+v", p)
	}
}

// The push targets the URL of the run and runs no hook of the clone: the workflow can write in .git, and the token is in
// the environment of the push.
func TestThePushIgnoresTheRemoteAndTheHooksOfTheClone(t *testing.T) {
	url, _, _ := forge(t, "main")
	dir := clone(t, url, "main")
	git(t, dir, "remote", "set-url", "origin", "file:///elsewhere")
	hook := filepath.Join(dir, ".git", "hooks", "pre-push")
	marker := filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "switch", "-q", "-c", "feature/h")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
	if p := push(t, dir, url); p.status != "pushed" {
		t.Fatalf("push = %+v", p)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the pre-push hook of the clone ran")
	}
}

// The wait loop pushes once when the agent asks, and the TERM that ends the container pushes nothing more.
func TestTheWaitLoopPushesOnTheRequestOfTheAgent(t *testing.T) {
	url, _, _ := forge(t, "main")
	dir := clone(t, url, "main")
	git(t, dir, "switch", "-q", "-c", "feature/w")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
	stop := filepath.Join(t.TempDir(), "done")
	cmd := exec.Command("sh", "-c", "set -u\n"+workspace.PushFunctions+"\npush_wait")
	cmd.Env = append(os.Environ(), "REPO_DIR="+dir, "REPO_URL="+url, "HOME="+dir, "STOP_FILE="+stop)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, workspace.PushRequestFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(dir, workspace.PushResultFile)
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(result); err == nil {
			break
		}
		exec.Command("sleep", "0.1").Run() //nolint:errcheck // a pause between two looks
	}
	raw, err := os.ReadFile(result)
	if err != nil || !strings.Contains(string(raw), "status=pushed") {
		t.Fatalf("result after the request: %v\n%s", err, raw)
	}
	if err := os.WriteFile(stop, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the loop did not end on the stop file: %v", err)
	}
}
