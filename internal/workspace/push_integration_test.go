//go:build integration

package workspace_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/workspace"
)

// verification is a forge (a bare repository) and the inputs of a merge-change run of the branch change/x.
type verification struct {
	url, bare, seed        string
	branch, expected, base string
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH: the push script runs git, so this test cannot run without it")
	}
}

// commitFile adds the file name with the content body in dir and commits it; it returns the commit.
func commitFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", name)
	git(t, dir, "commit", "-q", "-m", "add "+name)
	return git(t, dir, "rev-parse", "HEAD")
}

// diverged is a forge whose main and change/x each hold a commit the other lacks: base is main, expected_head is change/x.
func diverged(t *testing.T) verification {
	t.Helper()
	v := newForge(t)
	git(t, v.seed, "switch", "-q", "-c", "change/x")
	v.expected = commitFile(t, v.seed, "branch.txt", "branch\n")
	git(t, v.seed, "switch", "-q", "main")
	v.base = commitFile(t, v.seed, "main.txt", "main\n")
	git(t, v.seed, "push", "-q", v.bare, "main", "change/x")
	return v
}

// newForge is a bare repository with main at one commit, and the working copy that seeds it.
func newForge(t *testing.T) verification {
	t.Helper()
	root := t.TempDir()
	v := verification{bare: filepath.Join(root, "forge.git"), seed: filepath.Join(root, "seed"), branch: "change/x"}
	git(t, root, "init", "-q", "--bare", "-b", "main", v.bare)
	git(t, root, "init", "-q", "-b", "main", v.seed)
	commitFile(t, v.seed, "README", "one\n")
	v.url = "file://" + v.bare
	return v
}

// workspaceOf clones the branch of v as the clone container does and merges base into it, as merge-change does.
func workspaceOf(t *testing.T, v verification) string {
	t.Helper()
	ws := clone(t, v.url, v.branch)
	git(t, ws, "merge", "-q", "--no-edit", v.base)
	return ws
}

// own gives the workspace to another uid when the test runs as root, as the agent container owns it in a pod.
func own(t *testing.T, ws string) {
	t.Helper()
	if os.Geteuid() != 0 {
		return
	}
	if out, err := exec.Command("chown", "-R", "65534:65534", ws).CombinedOutput(); err != nil {
		t.Fatalf("chown of the workspace: %v\n%s", err, out)
	}
}

// pushIsolated runs push once with PUSH_ISOLATED=1 and returns the line of the report and its tab-separated fields.
func pushIsolated(t *testing.T, ws string, v verification) (string, []string) {
	t.Helper()
	report := filepath.Join(t.TempDir(), "push-report")
	cmd := exec.Command("sh", "-c", "set -u\n"+workspace.PushFunctions+"\npush")
	cmd.Env = append(os.Environ(),
		"REPO_DIR="+ws, "REPO_URL="+v.url, "HOME="+t.TempDir(), "FORGE_TOKEN=s3cret",
		"PUSH_ISOLATED=1", "PUSH_BRANCH="+v.branch, "PUSH_EXPECTED_HEAD="+v.expected, "PUSH_BASE="+v.base,
		"PUSH_REPORT_FILE="+report)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("the push wrote no report to PUSH_REPORT_FILE: %v", err)
	}
	line := strings.TrimSuffix(string(raw), "\n")
	if strings.Contains(line, "s3cret") {
		t.Fatal("the push report holds the token")
	}
	return line, strings.Split(line, "\t")
}

func field(fields []string, i int) string {
	if i < len(fields) {
		return fields[i]
	}
	return ""
}

func forgeHead(t *testing.T, v verification) string {
	t.Helper()
	return git(t, v.bare, "rev-parse", "refs/heads/"+v.branch)
}

// The push reads neither the hooks nor the git configuration of the workspace: an insteadOf of the workspace would send
// the push to another repository, whose HEAD names the branch under verification, so that a ls-remote that read it would
// give default_branch.
func TestPushIgnoresTheWorkspace(t *testing.T) {
	requireGit(t)
	v := diverged(t)
	ws := workspaceOf(t, v)
	other := filepath.Join(t.TempDir(), "other.git")
	git(t, filepath.Dir(other), "init", "-q", "--bare", "-b", v.branch, other)
	git(t, ws, "config", "url.file://"+other+".insteadOf", v.url)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	if err := os.WriteFile(filepath.Join(ws, ".git", "hooks", "pre-push"), []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	own(t, ws)

	_, fields := pushIsolated(t, ws, v)

	if field(fields, 0) != "pushed" || field(fields, 1) != v.branch {
		t.Fatalf("report = %q, want pushed on %s", fields, v.branch)
	}
	head := forgeHead(t, v)
	if field(fields, 2) != head {
		t.Fatalf("report commit = %q, the forge holds %s", field(fields, 2), head)
	}
	if got, want := git(t, v.bare, "rev-list", "--parents", "-n", "1", head), head+" "+v.expected+" "+v.base; got != want {
		t.Fatalf("parents of the pushed commit = %q, want %q (expected_head then base)", got, want)
	}
	if got := git(t, v.bare, "log", "-1", "--format=%an <%ae>", head); got != "Susan verification <verification@susan.invalid>" {
		t.Fatalf("author of the merge commit = %q", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the pre-push hook of the workspace ran")
	}
	if refs := git(t, other, "for-each-ref"); refs != "" {
		t.Fatalf("the repository of the insteadOf received refs: %s", refs)
	}
	if _, err := os.Stat(filepath.Join(ws, workspace.PushResultFile)); err == nil {
		t.Fatal("the isolated push wrote .git/nexus-push-result in the workspace")
	}
}

func TestPushTree(t *testing.T) {
	requireGit(t)

	t.Run("a merge commit whose tree adds a file is not pushed and reports tree_mismatch", func(t *testing.T) {
		v := diverged(t)
		ws := workspaceOf(t, v)
		commitFile(t, ws, ".awf/workflows/extra.yaml", "steps: {}\n")
		git(t, ws, "reset", "-q", "--soft", "HEAD~1")
		git(t, ws, "commit", "-q", "--amend", "--no-edit")
		if got, want := git(t, ws, "rev-list", "--parents", "-n", "1", "HEAD"), " "+v.expected+" "+v.base; !strings.HasSuffix(got, want) {
			t.Fatalf("set-up: the amended commit has the parents %q", got)
		}
		own(t, ws)

		_, fields := pushIsolated(t, ws, v)

		if field(fields, 0) != "failed" || !strings.HasPrefix(field(fields, 3), "tree_mismatch:") {
			t.Fatalf("report = %q, want failed with a message that starts with tree_mismatch:", fields)
		}
		if got := forgeHead(t, v); got != v.expected {
			t.Fatalf("the forge moved the branch to %s, want it at expected_head %s", got, v.expected)
		}
	})

	t.Run("a branch behind base is fast-forwarded to base", func(t *testing.T) {
		v := newForge(t)
		v.expected = git(t, v.seed, "rev-parse", "HEAD")
		v.base = commitFile(t, v.seed, "main.txt", "main\n")
		git(t, v.seed, "push", "-q", v.bare, "main", v.expected+":refs/heads/change/x")
		ws := clone(t, v.url, v.branch)
		git(t, ws, "merge", "-q", "--ff-only", v.base)
		own(t, ws)

		_, fields := pushIsolated(t, ws, v)

		if field(fields, 0) != "pushed" || field(fields, 2) != v.base {
			t.Fatalf("report = %q, want pushed at base %s", fields, v.base)
		}
		if got := forgeHead(t, v); got != v.base {
			t.Fatalf("the forge holds the branch at %s, want base %s", got, v.base)
		}
	})

	t.Run("a branch that already holds base is unchanged at expected_head", func(t *testing.T) {
		v := newForge(t)
		v.base = git(t, v.seed, "rev-parse", "HEAD")
		git(t, v.seed, "switch", "-q", "-c", "change/x")
		v.expected = commitFile(t, v.seed, "branch.txt", "branch\n")
		git(t, v.seed, "push", "-q", v.bare, "main", "change/x")
		ws := workspaceOf(t, v)
		own(t, ws)

		_, fields := pushIsolated(t, ws, v)

		if field(fields, 0) != "unchanged" || field(fields, 2) != v.expected {
			t.Fatalf("report = %q, want unchanged at expected_head %s", fields, v.expected)
		}
	})

	t.Run("a workspace that ends on main reports default_branch", func(t *testing.T) {
		v := diverged(t)
		ws := clone(t, v.url, "main")
		own(t, ws)

		_, fields := pushIsolated(t, ws, v)

		if field(fields, 0) != "default_branch" {
			t.Fatalf("report = %q, want default_branch", fields)
		}
		if got := forgeHead(t, v); got != v.expected {
			t.Fatalf("the forge moved the branch to %s", got)
		}
	})
}

// A second push of the same verification builds the same commit, which the forge already holds.
func TestPushRetried(t *testing.T) {
	requireGit(t)
	v := diverged(t)
	ws := workspaceOf(t, v)
	own(t, ws)

	_, first := pushIsolated(t, ws, v)
	_, second := pushIsolated(t, ws, v)

	if field(first, 0) != "pushed" || field(first, 2) == "" {
		t.Fatalf("first report = %q, want pushed with a commit", first)
	}
	if field(second, 0) != "unchanged" || field(second, 2) != field(first, 2) {
		t.Fatalf("second report = %q, want unchanged at %s", second, field(first, 2))
	}
}

// A push the forge rejects gives one line of 4 fields that ParsePushReport reads.
func TestPushReport(t *testing.T) {
	requireGit(t)
	v := diverged(t)
	ws := workspaceOf(t, v)
	own(t, ws)
	git(t, v.seed, "switch", "-q", v.branch)
	theirs := commitFile(t, v.seed, "theirs.txt", "theirs\n")
	git(t, v.seed, "push", "-q", v.bare, v.branch)

	line, fields := pushIsolated(t, ws, v)

	if len(fields) != 4 || fields[0] != "rejected" {
		t.Fatalf("report = %q, want 4 tab-separated fields with the status rejected", line)
	}
	if len(line) >= 4096 {
		t.Fatalf("the report line is %d bytes, want under 4096", len(line))
	}
	if strings.ContainsAny(fields[3], "\t\n") {
		t.Fatalf("the message holds a tab or a new line: %q", fields[3])
	}
	if got := forgeHead(t, v); got != theirs {
		t.Fatalf("the forge lost the commit of the other source: %s", got)
	}
	p := application.ParsePushReport(line)
	if p == nil || p.Status != domain.PushRejected || p.Branch != v.branch {
		t.Fatalf("ParsePushReport(%q) = %+v, want rejected on %s", line, p, v.branch)
	}
}
