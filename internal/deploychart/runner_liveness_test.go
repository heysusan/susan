package deploychart_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

const heartbeatWorkflow = "../../../.forgejo/workflows/runner-heartbeat.yml"

// TestTheHeartbeatWorkflow covers the requirement "Heartbeat workflow" of the spec forge-runner-liveness.
func TestTheHeartbeatWorkflow(t *testing.T) {
	raw, err := os.ReadFile(heartbeatWorkflow)
	if err != nil {
		t.Fatalf("the heartbeat workflow cannot be read: %v", err)
	}
	var workflow map[string]any
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatalf("the heartbeat workflow is not valid YAML: %v", err)
	}

	// A YAML 1.1 parser reads the unquoted key `on` as the boolean true.
	on, ok := workflow["on"].(map[string]any)
	if !ok {
		on, ok = workflow["true"].(map[string]any)
	}
	if !ok {
		t.Fatalf("the heartbeat workflow has no triggers under `on`: %v", workflow)
	}

	t.Run("scheduled run on a healthy runner", func(t *testing.T) {
		schedule, _ := on["schedule"].([]any)
		if len(schedule) == 0 {
			t.Fatalf("on.schedule is empty: %v", on)
		}
		first, _ := schedule[0].(map[string]any)
		if got := first["cron"]; got != "*/10 * * * *" {
			t.Errorf("on.schedule[0].cron = %v, want */10 * * * *", got)
		}
		if _, ok := on["workflow_dispatch"]; !ok {
			t.Errorf("on has no workflow_dispatch: %v", on)
		}

		jobs, _ := workflow["jobs"].(map[string]any)
		if len(jobs) != 1 {
			t.Fatalf("jobs = %v, want a single job", jobs)
		}
		for name, j := range jobs {
			job, _ := j.(map[string]any)
			if got := job["runs-on"]; got != "test" {
				t.Errorf("jobs.%s.runs-on = %v, want test", name, got)
			}
			steps, _ := job["steps"].([]any)
			if len(steps) != 1 {
				t.Fatalf("jobs.%s.steps = %v, want one step", name, steps)
			}
			for i, s := range steps {
				step, _ := s.(map[string]any)
				if _, ok := step["uses"]; ok {
					t.Errorf("jobs.%s.steps[%d] has uses: %v", name, i, step)
				}
			}
			step, _ := steps[0].(map[string]any)
			if got := step["run"]; got != "true" {
				t.Errorf("jobs.%s.steps[0].run = %v, want true", name, got)
			}
		}

		if strings.Contains(string(raw), "secrets.") {
			t.Errorf("the heartbeat workflow reads a secret")
		}
	})

	t.Run("schedule fires during a run in progress", func(t *testing.T) {
		concurrency, _ := workflow["concurrency"].(map[string]any)
		if got := concurrency["group"]; got != "runner-heartbeat" {
			t.Errorf("concurrency.group = %v, want runner-heartbeat", got)
		}
		if got, ok := concurrency["cancel-in-progress"]; !ok || got != false {
			t.Errorf("concurrency.cancel-in-progress = %v (set: %v), want false", got, ok)
		}
	})
}

const livenessScript = "../../deploy/helm/nexus-factory/files/runner-liveness.sh"

// runLivenessScript runs the probe script against the Docker API at address (host:port) and returns its combined
// output and its exit code.
func runLivenessScript(t *testing.T, address string, args ...string) (string, int) {
	t.Helper()
	if _, err := exec.LookPath("wget"); err != nil {
		t.Fatalf("the liveness script tests need wget on the machine, and wget is not in PATH: %v", err)
	}
	if _, err := os.Stat(livenessScript); err != nil {
		t.Fatalf("the liveness script cannot be read: %v", err)
	}
	cmd := exec.Command("sh", append([]string{livenessScript}, args...)...)
	cmd.Env = append(os.Environ(),
		"DOCKER_HOST=tcp://"+address,
		"http_proxy=", "HTTP_PROXY=", "https_proxy=", "HTTPS_PROXY=", "no_proxy=*",
	)
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &exitErr):
		return string(out), exitErr.ExitCode()
	default:
		t.Fatalf("the liveness script cannot be run: %v", err)
		return "", -1
	}
}

func fakeDockerAPI(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.Listener.Addr().String()
}

// TestTheLivenessScriptPassesWithACreateEvent covers the scenario "Container created in the window".
func TestTheLivenessScriptPassesWithACreateEvent(t *testing.T) {
	address := fakeDockerAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Type":"container","Action":"create","Actor":{"ID":"0123456789ab"},"time":1764102480}` + "\n"))
	})

	out, code := runLivenessScript(t, address, "1800")
	if code != 0 {
		t.Errorf("exit code = %d, want 0 (output: %q)", code, out)
	}
	if out != "" {
		t.Errorf("output = %q, want none", out)
	}
}

// TestTheLivenessScriptFailsOnAnEmptyWindow covers the scenarios "No container created in the window" and
// "Failure for an empty window".
func TestTheLivenessScriptFailsOnAnEmptyWindow(t *testing.T) {
	var query url.Values
	var path string
	address := fakeDockerAPI(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		query = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
	})

	now := time.Now()
	out, code := runLivenessScript(t, address, "1800")
	if code != 1 {
		t.Errorf("exit code = %d, want 1 (output: %q)", code, out)
	}
	if query == nil {
		t.Fatalf("the fake Docker API received no request (output: %q)", out)
	}
	if path != "/events" {
		t.Errorf("request path = %q, want /events", path)
	}

	since, err := strconv.ParseInt(query.Get("since"), 10, 64)
	if err != nil {
		t.Fatalf("since = %q, want epoch seconds", query.Get("since"))
	}
	until, err := strconv.ParseInt(query.Get("until"), 10, 64)
	if err != nil {
		t.Fatalf("until = %q, want epoch seconds", query.Get("until"))
	}
	if until-since != 1800 {
		t.Errorf("until - since = %d, want 1800", until-since)
	}
	if d := until - now.Unix(); d < -5 || d > 5 {
		t.Errorf("until = %d, want within 5 s of %d", until, now.Unix())
	}

	var filters map[string][]string
	if err := json.Unmarshal([]byte(query.Get("filters")), &filters); err != nil {
		t.Fatalf("filters = %q, want JSON: %v", query.Get("filters"), err)
	}
	want := map[string][]string{"type": {"container"}, "event": {"create"}}
	if len(filters) != len(want) || strings.Join(filters["type"], ",") != "container" || strings.Join(filters["event"], ",") != "create" {
		t.Errorf("filters = %v, want %v", filters, want)
	}

	const layout = "2006-01-02T15:04:05Z"
	for name, bound := range map[string]int64{"since": since, "until": until} {
		formatted := time.Unix(bound, 0).UTC().Format(layout)
		if !strings.Contains(out, formatted) {
			t.Errorf("output %q does not name %s as %s", out, name, formatted)
		}
	}
	if !strings.Contains(out, "window 1800 s") {
		t.Errorf("output %q does not name the window as window 1800 s", out)
	}
}

// TestTheLivenessScriptFailsWhenTheAPIDoesNotAnswer covers the scenario "Docker API of dind unreachable".
func TestTheLivenessScriptFailsWhenTheAPIDoesNotAnswer(t *testing.T) {
	closedPort := func(t *testing.T) string {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("no free port: %v", err)
		}
		address := listener.Addr().String()
		_ = listener.Close()
		return address
	}
	serverError := func(t *testing.T) string {
		return fakeDockerAPI(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "internal error", http.StatusInternalServerError)
		})
	}

	for name, address := range map[string]func(*testing.T) string{
		"closed port": closedPort,
		"HTTP 500":    serverError,
	} {
		t.Run(name, func(t *testing.T) {
			out, code := runLivenessScript(t, address(t), "1800")
			if code != 1 {
				t.Errorf("exit code = %d, want 1 (output: %q)", code, out)
			}
			if !strings.Contains(out, "did not return its events") {
				t.Errorf("output %q does not say the Docker API did not return its events", out)
			}
		})
	}
}

// TestTheLivenessScriptNeedsAWindow covers the argument check of design D3: a missing or non-numeric window.
func TestTheLivenessScriptNeedsAWindow(t *testing.T) {
	address := fakeDockerAPI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the script called the Docker API without a valid window: %s", r.URL)
	})

	for name, args := range map[string][]string{
		"no argument": nil,
		"abc":         {"abc"},
	} {
		t.Run(name, func(t *testing.T) {
			out, code := runLivenessScript(t, address, args...)
			if code != 2 {
				t.Errorf("exit code = %d, want 2 (output: %q)", code, out)
			}
			if !regexp.MustCompile(`(?i)window`).MatchString(out) {
				t.Errorf("output %q does not name the expected window argument", out)
			}
		})
	}
}

// runnerContainer returns the container name of the Deployment forgejo-runner.
func runnerContainer(t *testing.T, scenario string, objects []unstructured.Unstructured, name string) map[string]any {
	t.Helper()
	deployment := mustFind(t, objects, "Deployment", "forgejo-runner")
	containers, _, _ := unstructured.NestedSlice(deployment.Object, "spec", "template", "spec", "containers")
	for _, c := range containers {
		if container, ok := c.(map[string]any); ok && container["name"] == name {
			return container
		}
	}
	t.Fatalf("%s: the Deployment forgejo-runner has no container %s", scenario, name)
	return nil
}

// TestTheRunnerHasALivenessProbe covers the scenario "Default values" of the requirement "Probe settings in the chart
// values", and the probe of the requirement "Runner liveness probe".
func TestTheRunnerHasALivenessProbe(t *testing.T) {
	script, err := os.ReadFile(livenessScript)
	if err != nil {
		t.Fatalf("the liveness script cannot be read: %v", err)
	}
	for _, c := range []struct {
		name   string
		values []string
	}{
		{"default values", nil},
		{"values of nexus", []string{filepath.Join(chart, "values.yaml"), valuesNexus}},
	} {
		t.Run(c.name, func(t *testing.T) {
			objects := render(t, c.values...)

			probe, ok := runnerContainer(t, c.name, objects, "runner")["livenessProbe"].(map[string]any)
			if !ok {
				t.Fatalf("%s: the container runner has no livenessProbe", c.name)
			}
			command, _, _ := unstructured.NestedStringSlice(probe, "exec", "command")
			if want := []string{"sh", "/config/runner-liveness.sh", "1800"}; !reflect.DeepEqual(command, want) {
				t.Errorf("%s: livenessProbe.exec.command = %q, want %q", c.name, command, want)
			}
			for setting, want := range map[string]string{
				"periodSeconds":       "300",
				"timeoutSeconds":      "15",
				"failureThreshold":    "1",
				"initialDelaySeconds": "1800",
			} {
				if got := fmt.Sprint(probe[setting]); got != want {
					t.Errorf("%s: livenessProbe.%s = %s, want %s", c.name, setting, got, want)
				}
			}

			if _, has := runnerContainer(t, c.name, objects, "dind")["livenessProbe"]; has {
				t.Errorf("%s: the container dind has a livenessProbe, want none", c.name)
			}

			configMap := mustFind(t, objects, "ConfigMap", "forgejo-runner")
			data, _, _ := unstructured.NestedStringMap(configMap.Object, "data")
			if got, has := data["runner-liveness.sh"]; !has || got != string(script) {
				t.Errorf("%s: the ConfigMap forgejo-runner key runner-liveness.sh (present %v) differs from %s", c.name, has, livenessScript)
			}
		})
	}
}

// TestTheRunnerLivenessProbeCanBeTurnedOff covers the scenario "Probe turned off".
func TestTheRunnerLivenessProbeCanBeTurnedOff(t *testing.T) {
	off := filepath.Join(t.TempDir(), "liveness-off.yaml")
	if err := os.WriteFile(off, []byte("forge:\n  runner:\n    liveness:\n      enabled: false\n"), 0o600); err != nil {
		t.Fatalf("the values file cannot be written: %v", err)
	}
	objects := render(t, filepath.Join(chart, "values.yaml"), off)
	if probe, has := runnerContainer(t, "probe turned off", objects, "runner")["livenessProbe"]; has {
		t.Errorf("the container runner has a livenessProbe %v, want none", probe)
	}
	// Design D4: turning the probe off changes the Deployment only, the script stays in the ConfigMap.
	configMap := mustFind(t, objects, "ConfigMap", "forgejo-runner")
	if _, has, _ := unstructured.NestedString(configMap.Object, "data", "runner-liveness.sh"); !has {
		t.Errorf("the ConfigMap forgejo-runner has no key runner-liveness.sh when the probe is turned off")
	}
}

// TestTheRunnerPodRestartsWhenTheLivenessScriptChanges covers the scenario "Script edited" of the requirement "Pod
// restarted on a script change".
func TestTheRunnerPodRestartsWhenTheLivenessScriptChanges(t *testing.T) {
	script, err := os.ReadFile(livenessScript)
	if err != nil {
		t.Fatalf("the liveness script cannot be read: %v", err)
	}
	sum := sha256.Sum256(script)
	want := hex.EncodeToString(sum[:])

	deployment := mustFind(t, render(t), "Deployment", "forgejo-runner")
	annotations, _, _ := unstructured.NestedStringMap(deployment.Object, "spec", "template", "metadata", "annotations")
	if got, has := annotations["checksum/liveness"]; got != want {
		t.Errorf("checksum/liveness of the pod template of forgejo-runner = %q (present %v), want %q, the SHA-256 of %s", got, has, want, livenessScript)
	}
}
