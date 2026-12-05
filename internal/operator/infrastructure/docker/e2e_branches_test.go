package docker_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// branchWorkflows are the workflows of the repository of the test, one per case of the change run-branches. awf reads them
// in .awf/workflows of the clone.
var branchWorkflows = map[string]string{
	"branch-x": `name: branch-x
states:
  initial: work
  work:
    type: step
    command: git switch -q -c feature/x && git -c user.name=a -c user.email=a@a commit -q --allow-empty -m e2e-x
    on_success: done
    on_failure: err
  done: {type: terminal, status: success}
  err: {type: terminal, status: failure}
`,
	"stay-main": `name: stay-main
states:
  initial: work
  work:
    type: step
    command: git -c user.name=a -c user.email=a@a commit -q --allow-empty -m e2e-main
    on_success: done
    on_failure: err
  done: {type: terminal, status: success}
  err: {type: terminal, status: failure}
`,
	"diverge": `name: diverge
states:
  initial: work
  work:
    type: step
    command: git switch -q -c feature/y && git -c user.name=a -c user.email=a@a commit -q --allow-empty -m e2e-ours
    on_success: done
    on_failure: err
  done: {type: terminal, status: success}
  err: {type: terminal, status: failure}
`,
	"fail-init": `name: fail-init
states:
  initial: init
  init:
    type: step
    command: 'for i in $(seq 1 60); do echo "line $i"; done; echo "token $NEXUS_AGENT_TOKEN"; echo "Invalid input, open boxes" >&2; exit 3'
    on_success: done
    on_failure: err
  done: {type: terminal, status: success}
  err: {type: terminal, status: failure}
`,
}

// TestTheBranchesOfRunsOnARealOperator runs the operator and nexus-agent built from this tree on the Docker engine of this
// machine, against a git daemon that stands for the forge, and checks the change run-branches end to end: the branch a
// workflow creates reaches the forge under its name, a run that stays on main pushes nothing, a push that is not a
// fast-forward fails the run with BranchPushRejected, and the output of a failed step is in the detail of the run, masked.
// It needs NEXUS_DOCKER_E2E=1 and the image named by NEXUS_DOCKER_E2E_RUNNER (nexus-runner:local by default), which it
// only reads: the binaries go into an image of its own.
func TestTheBranchesOfRunsOnARealOperator(t *testing.T) {
	if os.Getenv("NEXUS_DOCKER_E2E") != "1" {
		t.Skip("NEXUS_DOCKER_E2E=1 runs this test on the Docker engine of this machine")
	}
	runner := os.Getenv("NEXUS_DOCKER_E2E_RUNNER")
	if runner == "" {
		runner = "nexus-runner:local"
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	network, gitd, operator, image := "nexus-e2e-"+suffix, "nexus-e2e-gitd-"+suffix, "nexus-e2e-operator-"+suffix, "nexus-e2e-runner:"+suffix
	docker1 := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// The binaries of this tree, in an image derived from the runner.
	build := t.TempDir()
	root := strings.TrimSpace(string(must1(exec.Command("go", "env", "GOMOD").Output())))
	for _, cmd := range []string{"nexus-agent", "nexus-operator"} {
		c := exec.Command("go", "build", "-o", filepath.Join(build, cmd), "./cmd/"+cmd)
		c.Dir, c.Env = filepath.Dir(root), append(os.Environ(), "CGO_ENABLED=0")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", cmd, err, out)
		}
	}
	dockerfile := "FROM " + runner + "\nCOPY --chmod=755 nexus-agent /usr/local/bin/nexus-agent\nCOPY --chmod=755 nexus-operator /usr/local/bin/nexus-operator-e2e\n"
	if err := os.WriteFile(filepath.Join(build, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	docker1("build", "-q", "-t", image, build)
	docker1("network", "create", network)
	ids := map[string]string{}
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("docker", "logs", "--tail", "60", operator).CombinedOutput()
			t.Logf("operator:\n%s", out)
		}
		_ = exec.Command("docker", "rm", "-f", "-v", gitd, operator).Run()
		// The operator removes what a run created in the background: stopped first, it leaves the services of the runs.
		for _, id := range ids {
			filter := "label=nexus.dashboard/run=" + id
			if out, _ := exec.Command("docker", "ps", "-aq", "--filter", filter).Output(); len(bytes.TrimSpace(out)) > 0 {
				_ = exec.Command("docker", append([]string{"rm", "-f", "-v"}, strings.Fields(string(out))...)...).Run()
			}
			if out, _ := exec.Command("docker", "volume", "ls", "-q", "--filter", filter).Output(); len(bytes.TrimSpace(out)) > 0 {
				_ = exec.Command("docker", append([]string{"volume", "rm", "-f"}, strings.Fields(string(out))...)...).Run()
			}
			if out, _ := exec.Command("docker", "network", "ls", "-q", "--filter", filter).Output(); len(bytes.TrimSpace(out)) > 0 {
				_ = exec.Command("docker", append([]string{"network", "rm"}, strings.Fields(string(out))...)...).Run()
			}
		}
		_ = exec.Command("docker", "network", "rm", network).Run()
		_ = exec.Command("docker", "rmi", image).Run()
	})

	// The forge: main with the workflows, and feature/y moved on by someone else.
	var seed strings.Builder
	seed.WriteString("set -e\ncd /state/tmp && git init -q --bare -b main srv/susan.git && git init -q -b main seed && cd seed\nmkdir -p .awf/workflows\n")
	for name, body := range branchWorkflows {
		seed.WriteString("cat > .awf/workflows/" + name + ".yaml <<'EOF'\n" + body + "EOF\n")
	}
	seed.WriteString(`git add . && git -c user.name=s -c user.email=s@s commit -q -m seed
git switch -q -c feature/y && git -c user.name=s -c user.email=s@s commit -q --allow-empty -m theirs
git push -q ../srv/susan.git main feature/y
exec git daemon --reuseaddr --base-path=/state/tmp/srv --export-all --enable=receive-pack /state/tmp/srv`)
	docker1("run", "-d", "--name", gitd, "--network", network, "--entrypoint", "sh", runner, "-c", seed.String())

	// The operator, with its keys and the credentials of the project.
	keys, creds := t.TempDir(), t.TempDir()
	apiToken := "e2e-api-token-" + suffix
	for path, value := range map[string]string{
		filepath.Join(keys, "token-key"): strings.Repeat("k", 48), filepath.Join(keys, "api-token"): apiToken,
		filepath.Join(creds, "susan", "anthropic-api-key"): modelKey, filepath.Join(creds, "susan", "forge-user"): "susan-bot",
		filepath.Join(creds, "susan", "forge-token"): forgeToken,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	docker1("run", "-d", "--name", operator, "--network", network, "--user", "0", "-p", "127.0.0.1::8443",
		"-v", "/var/run/docker.sock:/var/run/docker.sock", "-v", keys+":/keys:ro", "-v", creds+":/credentials:ro",
		"-e", "NEXUS_OPERATOR_ENGINE=docker", "-e", "NEXUS_OPERATOR_DATABASE=/tmp/operator.db", "-e", "NEXUS_OPERATOR_RUNNER_IMAGE="+image,
		"-e", "NEXUS_OPERATOR_DOCKER_NETWORK="+network, "-e", "NEXUS_OPERATOR_ENDPOINT="+operator+":7443", "-e", "NEXUS_OPERATOR_PROJECTS=susan",
		"-e", "NEXUS_OPERATOR_TOKEN_KEY_FILE=/keys/token-key", "-e", "NEXUS_OPERATOR_API_TOKEN_FILE=/keys/api-token",
		"-e", "NEXUS_OPERATOR_CREDENTIALS_DIR=/credentials", "--entrypoint", "/usr/local/bin/nexus-operator-e2e", image)
	api := "http://" + docker1("port", operator, "8443/tcp")
	call := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, api+path, reader)
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(300 * time.Millisecond) {
		if status, _ := call("GET", "/v1/runs", nil); status == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the operator does not answer")
		}
	}

	for _, workflow := range []string{"branch-x", "stay-main", "diverge", "fail-init"} {
		status, run := call("POST", "/v1/runs", map[string]any{"project": "susan", "workflow": workflow, "stack": map[string]any{
			"compose": []string{"compose.yaml"}, "files": map[string]string{"compose.yaml": "services:\n  idle:\n    image: " + image + "\n    user: \"65532\"\n    entrypoint: [\"sleep\", \"infinity\"]\n"},
			"repository": map[string]string{"url": "git://" + gitd + "/susan.git", "ref": "main"},
		}})
		if status != http.StatusCreated {
			t.Fatalf("%s: %d %v", workflow, status, run)
		}
		ids[workflow] = run["id"].(string)
	}
	details := map[string]map[string]any{}
	for deadline := time.Now().Add(5 * time.Minute); len(details) < len(ids); time.Sleep(time.Second) {
		for workflow, id := range ids {
			if _, done := details[workflow]; done {
				continue
			}
			if _, d := call("GET", "/v1/runs/"+id, nil); d != nil {
				switch d["state"] {
				case "completed", "failed", "cancelled", "lost":
					details[workflow] = d
					pretty, _ := json.MarshalIndent(map[string]any{"state": d["state"], "exit_code": d["exit_code"], "push": d["push"], "failure": d["failure"], "steps": d["steps"]}, "", "  ")
					t.Logf("%s (%s):\n%s", workflow, id, pretty)
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("runs not over: %v", ids)
		}
	}
	forge := docker1("exec", gitd, "git", "--git-dir", "/state/tmp/srv/susan.git", "for-each-ref", "--format=%(refname:short) %(subject)", "refs/heads/")
	t.Logf("branches of the forge:\n%s", forge)

	pushOf := func(workflow string) map[string]any { p, _ := details[workflow]["push"].(map[string]any); return p }
	if d, p := details["branch-x"], pushOf("branch-x"); d["state"] != "completed" || p["status"] != "pushed" || p["branch"] != "feature/x" || !strings.Contains(forge, "feature/x e2e-x") {
		t.Errorf("branch-x: state %v, push %v", d["state"], p)
	}
	if d, p := details["stay-main"], pushOf("stay-main"); d["state"] != "completed" || p["status"] != "default_branch" || !strings.Contains(forge, "main seed") {
		t.Errorf("stay-main: state %v, push %v", d["state"], p)
	}
	failure, _ := details["diverge"]["failure"].(map[string]any)
	if d, p := details["diverge"], pushOf("diverge"); d["state"] != "failed" || p["status"] != "rejected" || failure["reason"] != "BranchPushRejected" ||
		!strings.Contains(failure["message"].(string), "feature/y") || !strings.Contains(forge, "feature/y theirs") {
		t.Errorf("diverge: state %v, push %v, failure %v", d["state"], p, failure)
	}
	if strings.Contains(forge, "nexus/") {
		t.Errorf("a run created a branch of its own:\n%s", forge)
	}
	steps, _ := details["fail-init"]["steps"].([]any)
	var output string
	for _, s := range steps {
		if step := s.(map[string]any); step["name"] == "init" {
			output, _ = step["output"].(string)
		}
	}
	if details["fail-init"]["state"] != "failed" || !strings.Contains(output, "Invalid input, open boxes") || !strings.Contains(output, "token [masqué]") ||
		strings.Contains(output, "line 1\n") || len(strings.Split(strings.TrimRight(output, "\n"), "\n")) > 40 {
		t.Errorf("fail-init: state %v, output %q", details["fail-init"]["state"], output)
	}
}

func must1[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
