package docker_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
	"github.com/gplanchat/susan/internal/podexec"
)

// relayFor starts the stack of a run on the fake engine and serves the relay of nexus-exec for it.
func relayFor(t *testing.T) (*fakeEngine, string) {
	t.Helper()
	engine := newEngine(t)
	engine.images = []string{"postgres:16-alpine"}
	exec := workspaceExecutor(t, engine.socket, "")
	if err := exec.Start(context.Background(), parkRun("run-7")); err != nil {
		t.Fatal(err)
	}
	cloned(engine, "run-7")
	if state, text := marker(t, engine, "run-7"); state != "ready" {
		t.Fatalf("stack %s: %s", state, text)
	}
	server := httptest.NewServer(docker.NewExecRelay(exec, fixedTokens{}))
	t.Cleanup(server.Close)
	return engine, server.URL
}

// A declared program runs in the container of the service, in the folder of the service that matches the folder of the
// agent; its streams and its exit code come back.
func TestTheRelayRunsADeclaredProgramInTheServiceOfTheRun(t *testing.T) {
	_, endpoint := relayFor(t)
	var out, errOut bytes.Buffer
	call := podexec.OperatorCall(endpoint, "run-7", "token-of-run-7", "tools")
	code, err := call(context.Background(), podexec.Command("/state/work/api/src", "/tmp/nexus-exec-1.pid", []string{"psql", "-c", "select 1"}),
		podexec.Streams{In: strings.NewReader("input"), Out: &out, Err: &errOut})
	if err != nil || code != 3 {
		t.Fatalf("code = %d, err = %v", code, err)
	}
	want := strings.Join(podexec.Command("/app/src", "/tmp/nexus-exec-1.pid", []string{"psql", "-c", "select 1"}), " ")
	if out.String() != want+"\ninput" || errOut.String() != "done\n" {
		t.Errorf("out = %q, err = %q; want the command run in /app/src", out.String(), errOut.String())
	}
}

// A folder of the agent that no mount of the service holds becomes the working directory of the service.
func TestAFolderTheServiceDoesNotMountBecomesItsWorkingDirectory(t *testing.T) {
	_, endpoint := relayFor(t)
	var out bytes.Buffer
	call := podexec.OperatorCall(endpoint, "run-7", "token-of-run-7", "tools")
	if _, err := call(context.Background(), podexec.Command("/state/work/docs", "/tmp/nexus-exec-1.pid", []string{"composer"}), podexec.Streams{Out: &out, Err: &out}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "nexus-exec /app /tmp/nexus-exec-1.pid composer") {
		t.Errorf("out = %q", out.String())
	}
}

func TestTheRelayRefusesWhatTheRunMayNotRun(t *testing.T) {
	_, endpoint := relayFor(t)
	for name, c := range map[string]struct {
		token, service string
		program        string
		status         int
		says           []string
	}{
		"undeclared program": {"token-of-run-7", "tools", "sh", http.StatusForbidden, []string{"sh", "tools", "nexus.exec"}},
		"token of another":   {"token-of-run-8", "tools", "psql", http.StatusUnauthorized, nil},
		"unknown service":    {"token-of-run-7", "web", "psql", http.StatusNotFound, []string{"web"}},
		"path as a service":  {"token-of-run-7", "tools/../../nexus-run-run-8-svc-tools", "psql", http.StatusNotFound, nil},
	} {
		call := podexec.OperatorCall(endpoint, "run-7", c.token, c.service)
		_, err := call(context.Background(), podexec.Command("/state/work", "/tmp/nexus-exec-1.pid", []string{c.program}), podexec.Streams{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}})
		var refused *podexec.OperatorRefusedError
		if !errors.As(err, &refused) || refused.Status != c.status {
			t.Errorf("%s: err = %v", name, err)
			continue
		}
		for _, word := range c.says {
			if !strings.Contains(refused.Message, word) {
				t.Errorf("%s: %q does not say %s", name, refused.Message, word)
			}
		}
	}
}

// Spec branch-merge, « Integrity of the verified commit »: the agent cannot exec into the workspace container, which runs
// the push and holds its report; the relay targets only the container of a service (docker.ServiceName).
func TestNoExecIntoThePush(t *testing.T) {
	engine, endpoint := relayFor(t)
	for _, service := range []string{"tools", "workspace", "-workspace", "nexus-run-run-7-workspace"} {
		call := podexec.OperatorCall(endpoint, "run-7", "token-of-run-7", service)
		_, _ = call(context.Background(), podexec.Command("/state/work", "/tmp/nexus-exec-1.pid", []string{"psql"}), podexec.Streams{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}})
	}
	var targets []string
	for _, call := range engine.seen() {
		if name, ok := strings.CutSuffix(strings.TrimPrefix(strings.TrimSuffix(call, "?"), "POST /containers/"), "/exec"); ok && strings.HasPrefix(call, "POST /containers/") {
			targets = append(targets, name)
		}
	}
	if len(targets) == 0 {
		t.Fatal("no exec reached the engine: the declared program of the service tools did not run")
	}
	for _, name := range targets {
		if name == docker.WorkspaceName("run-7") || name != docker.ServiceName("run-7", "tools") {
			t.Errorf("an exec targets %s; only %s may be targeted", name, docker.ServiceName("run-7", "tools"))
		}
	}
}
