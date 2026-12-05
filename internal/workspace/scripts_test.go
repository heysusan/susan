package workspace_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/workspace"
)

// The clone script names the repository and the commit when the fetch fails, without the token.
func TestTheCloneScriptNamesTheRepositoryWhenTheFetchFails(t *testing.T) {
	cmd := exec.Command("sh", "-c", workspace.CloneScript)
	cmd.Env = append(os.Environ(), "REPO_DIR="+t.TempDir()+"/repo", "REPO_URL=file:///nowhere", "REPO_REF=main", "FORGE_TOKEN=s3cret")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "The clone of file:///nowhere at main failed") || strings.Contains(string(out), "s3cret") {
		t.Fatalf("clone: %v\n%s", err, out)
	}
}

// git runs git in dir and returns its trimmed output; it fails the test on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_NOSYSTEM=1", "HOME="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// forge is a bare repository whose default branch is def, with two commits on it and a branch feature/x from the first.
// It returns the URL of the forge and the two commits of def.
func forge(t *testing.T, def string) (url, first, second string) {
	t.Helper()
	root := t.TempDir()
	bare, work := filepath.Join(root, "forge.git"), filepath.Join(root, "seed")
	git(t, root, "init", "-q", "--bare", "-b", def, bare)
	git(t, root, "init", "-q", "-b", def, work)
	git(t, work, "commit", "-q", "--allow-empty", "-m", "one")
	first = git(t, work, "rev-parse", "HEAD")
	git(t, work, "branch", "feature/x")
	git(t, work, "commit", "-q", "--allow-empty", "-m", "two")
	second = git(t, work, "rev-parse", "HEAD")
	git(t, work, "push", "-q", bare, def, "feature/x")
	return "file://" + bare, first, second
}

func clone(t *testing.T, url, ref string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	cmd := exec.Command("sh", "-c", workspace.CloneScript)
	cmd.Env = append(os.Environ(), "REPO_DIR="+dir, "REPO_URL="+url, "REPO_REF="+ref, "HOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clone at %s: %v\n%s", ref, err, out)
	}
	return dir
}

// The clone is on the default branch the forge declares, at the commit asked for, and holds every branch of the forge.
func TestTheCloneIsOnTheDefaultBranchAtTheCommitAndHoldsEveryBranch(t *testing.T) {
	url, first, _ := forge(t, "trunk")
	dir := clone(t, url, first)
	if got := git(t, dir, "symbolic-ref", "--short", "HEAD"); got != "trunk" {
		t.Fatalf("branch = %q, want trunk", got)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != first {
		t.Fatalf("HEAD = %s, want %s", got, first)
	}
	if got := git(t, dir, "config", "nexus.defaultBranch"); got != "trunk" {
		t.Fatalf("default branch noted = %q", got)
	}
	git(t, dir, "remote", "set-url", "origin", "file:///nowhere") // no network from here on
	git(t, dir, "switch", "-q", "feature/x")
	if got := git(t, dir, "rev-parse", "HEAD"); got != first {
		t.Fatalf("feature/x at %s, want %s", got, first)
	}
}

// A ref that names a branch of the forge puts the clone on that branch.
func TestTheCloneIsOnTheBranchTheRunNames(t *testing.T) {
	url, _, second := forge(t, "main")
	if got := git(t, clone(t, url, "feature/x"), "symbolic-ref", "--short", "HEAD"); got != "feature/x" {
		t.Fatalf("branch = %q, want feature/x", got)
	}
	dir := clone(t, url, "main")
	if git(t, dir, "symbolic-ref", "--short", "HEAD") != "main" || git(t, dir, "rev-parse", "HEAD") != second {
		t.Fatal("the clone of main is not on main at its last commit")
	}
}
