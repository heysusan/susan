package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

func dockerSettings(dir string, extra map[string]string) map[string]string {
	values := map[string]string{
		"NEXUS_OPERATOR_DATABASE": filepath.Join(dir, "operator.db"), "NEXUS_OPERATOR_RUNNER_IMAGE": "nexus-runner:local",
		"NEXUS_OPERATOR_DOCKER_NETWORK": "nexus_default", "NEXUS_OPERATOR_ENDPOINT": "nexus-operator:7443",
		"NEXUS_OPERATOR_PROJECTS": "proj-a, proj-b", "NEXUS_OPERATOR_TOKEN_KEY_FILE": "key", "NEXUS_OPERATOR_API_TOKEN_FILE": "api",
	}
	for k, v := range extra {
		values[k] = v
	}
	return values
}

func files(name string) ([]byte, error) {
	switch name {
	case "key":
		return []byte(strings.Repeat("k", 32) + "\n"), nil
	case "api":
		return []byte("api-token\n"), nil
	}
	return nil, os.ErrNotExist
}

func TestTheDockerSettingsHaveTheirDefaultsAndNameWhatIsMissing(t *testing.T) {
	cfg, err := parseDocker(only(dockerSettings(t.TempDir(), nil)), files)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Socket != "/var/run/docker.sock" || cfg.GRPCAddr != ":7443" || cfg.APIAddr != ":8443" || len(cfg.Projects) != 2 || cfg.Projects[1] != "proj-b" || string(cfg.APIToken) != "api-token" {
		t.Errorf("settings : %+v", cfg)
	}
	if cfg.Runtime != "" {
		t.Errorf("runtime without the variable : %q", cfg.Runtime)
	}
	if cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_DOCKER_RUNTIME": " runsc "})), files); err != nil || cfg.Runtime != "runsc" {
		t.Errorf("runtime from the variable : %q, %v", cfg.Runtime, err)
	}
	for _, name := range []string{"NEXUS_OPERATOR_DATABASE", "NEXUS_OPERATOR_RUNNER_IMAGE", "NEXUS_OPERATOR_DOCKER_NETWORK", "NEXUS_OPERATOR_ENDPOINT", "NEXUS_OPERATOR_PROJECTS", "NEXUS_OPERATOR_TOKEN_KEY_FILE", "NEXUS_OPERATOR_API_TOKEN_FILE"} {
		values := dockerSettings(t.TempDir(), map[string]string{name: ""})
		var usage *UsageError
		if _, err := parseDocker(only(values), files); !errors.As(err, &usage) || usage.Variable != name {
			t.Errorf("%s missing : %v", name, err)
		}
	}
	var usage *UsageError
	if _, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_PROJECTS": " , "})), files); !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_PROJECTS" {
		t.Errorf("a list of projects without a name : %v", err)
	}
}

func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // the address is what the test needs
	return l.Addr().String()
}

// Spec operator-engine, « Poste sans cluster » et « Démarrage avec le moteur docker » : without any Kubernetes setting, the
// operator starts on the docker engine, says it is made for local development, and its API answers a request of a run.
func TestTheDockerEngineStartsOnAWorkstationWithoutACluster(t *testing.T) {
	t.Setenv("KUBECONFIG", "")
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	api := freeAddress(t)
	cfg, err := parseDocker(only(dockerSettings(dir, map[string]string{
		"NEXUS_OPERATOR_API_ADDR": api, "NEXUS_OPERATOR_GRPC_ADDR": freeAddress(t),
		"NEXUS_OPERATOR_DOCKER_SOCKET": filepath.Join(dir, "absent.sock"), "NEXUS_OPERATOR_SWEEP": "50ms",
	})), files)
	if err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runDocker(ctx, cfg, slog.New(slog.NewJSONHandler(&logs, nil))) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("runDocker = %v", err)
		}
	}()

	call := func(method, path, body string) (int, map[string]any) {
		req, _ := http.NewRequest(method, "http://"+api+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer api-token")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil
		}
		defer resp.Body.Close() //nolint:errcheck // test
		raw, _ := io.ReadAll(resp.Body)
		out := map[string]any{}
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}
	var status int
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if status, _ = call(http.MethodGet, "/v1/runs", ""); status == http.StatusOK {
			break
		}
	}
	if status != http.StatusOK {
		t.Fatalf("GET /v1/runs = %d", status)
	}
	status, run := call(http.MethodPost, "/v1/runs", `{"project":"proj-a","workflow":"factory/ask"}`)
	if status/100 != 2 || run["id"] == nil {
		t.Fatalf("POST /v1/runs = %d %v", status, run)
	}
	// No Docker engine answers on the socket of this test: the run fails with a readable cause, the operator goes on.
	if run["state"] != "failed" {
		t.Errorf("run without an engine : %v", run)
	}
	if status, _ := call(http.MethodGet, "/v1/runs", ""); status != http.StatusOK {
		t.Errorf("the API no longer answers after a failed run : %d", status)
	}
	if !strings.Contains(logs.String(), "local development") || !strings.Contains(logs.String(), "no collector") {
		t.Errorf("the log does not say the configuration is for local development : %s", logs.String())
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}
func (b *syncBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.buf.String() }

// Spec project-registry, « Entries with and without repository »: each entry is <project>[=<repository>].
func TestDockerProjectsWithRepository(t *testing.T) {
	cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_PROJECTS": "park=gplanchat/park-app,local"})), files)
	if err != nil {
		t.Fatal(err)
	}
	if want := []domain.ProjectID{"park", "local"}; !reflect.DeepEqual(cfg.Projects, want) {
		t.Errorf("Projects = %v, want %v", cfg.Projects, want)
	}
	if want := []application.ProjectRepository{{Name: "park", Repository: "gplanchat/park-app"}, {Name: "local"}}; !reflect.DeepEqual(cfg.ProjectList, want) {
		t.Errorf("ProjectList = %v, want %v", cfg.ProjectList, want)
	}
}

// Spec project-registry, « Refused entry »: the start stops with an error naming NEXUS_OPERATOR_PROJECTS.
func TestDockerProjectsRefusedRepositoryNamesTheVariable(t *testing.T) {
	_, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_PROJECTS": "park=https://github.com/org/app"})), files)
	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_PROJECTS" {
		t.Fatalf("error = %v, want a UsageError naming NEXUS_OPERATOR_PROJECTS", err)
	}
	var invalid *domain.InvalidRepositoryError
	if !errors.As(usage.Err, &invalid) {
		t.Errorf("cause = %v, want a *domain.InvalidRepositoryError", usage.Err)
	}
}

// Spec project-registry, « Entries with and without repository », seen from the API: the options list the configured
// projects sorted by name.
func TestDockerAPIOptionsCarryTheConfiguredProjects(t *testing.T) {
	cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_PROJECTS": "park=gplanchat/park-app,local"})), files)
	if err != nil {
		t.Fatal(err)
	}
	opts := dockerAPIOptions(cfg, slog.New(slog.DiscardHandler))
	if opts.ProjectList == nil {
		t.Fatal("ProjectList is nil, want the configured projects")
	}
	got, err := opts.ProjectList.Projects(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []application.ProjectRepository{{Name: "local"}, {Name: "park", Repository: "gplanchat/park-app"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Projects = %v, want %v", got, want)
	}
}
