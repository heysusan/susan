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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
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
	// The budgets were never wired: GET /v1/budgets dereferenced a nil store and the connection closed.
	if status, _ := call(http.MethodGet, "/v1/budgets", ""); status != http.StatusOK {
		t.Errorf("GET /v1/budgets = %d, want 200", status)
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
	opts, err := dockerAPIOptions(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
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

// recordingSweeper records the passes the sweep timer calls, in order. Its EnforceBudgets fails on its first call. It
// cancels the sweep when the third tick starts, so that the test sees two whole ticks.
type recordingSweeper struct {
	mu      sync.Mutex
	calls   []string
	ticks   int
	enforce error
	stop    context.CancelFunc
}

func (s *recordingSweeper) record(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, name)
}

func (s *recordingSweeper) Schedule(context.Context) error {
	s.mu.Lock()
	s.ticks++
	third := s.ticks == 3
	s.mu.Unlock()
	s.record("Schedule")
	if third {
		s.stop()
	}
	return nil
}

func (s *recordingSweeper) DetectLost(context.Context) ([]domain.RunID, error) {
	s.record("DetectLost")
	return nil, nil
}

func (s *recordingSweeper) EnforceBudgets(context.Context) error {
	s.mu.Lock()
	first := !slices.Contains(s.calls, "EnforceBudgets")
	s.mu.Unlock()
	s.record("EnforceBudgets")
	if first {
		return s.enforce
	}
	return nil
}

func (s *recordingSweeper) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

var errBudgetPassFailed = errors.New("the budget pass failed in the test")

// Spec project-budget, « Stop at the first cap reached », « Cluster cost between two passes »: each sweep tick of the
// docker engine runs the budget pass after the detection of lost runs; a failed pass is logged and the next tick runs.
func TestSweepEnforcesBudgets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	op := &recordingSweeper{enforce: errBudgetPassFailed, stop: cancel}
	logs := &syncBuffer{}
	done := make(chan struct{})
	go func() {
		sweep(ctx, op, time.Millisecond, slog.New(slog.NewTextHandler(logs, nil)))
		close(done)
	}()
	<-done
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("the sweep did not reach its third tick : %v", op.recorded())
	}
	got := op.recorded()
	want := []string{"Schedule", "DetectLost", "EnforceBudgets", "Schedule", "DetectLost", "EnforceBudgets", "Schedule"}
	if len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
		t.Errorf("passes of the sweep = %v, want %v first", got, want)
	}
	if !strings.Contains(logs.String(), errBudgetPassFailed.Error()) {
		t.Errorf("the failed budget pass is not logged : %s", logs.String())
	}
}

// Spec project-budget, « Stop at the first cap reached », « Cluster cost between two passes »: the sweep interval of
// the docker engine is at most one minute.
func TestSweepAboveAMinuteFails(t *testing.T) {
	var usage *UsageError
	_, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_SWEEP": "2m"})), files)
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_SWEEP" {
		t.Errorf("NEXUS_OPERATOR_SWEEP=2m : %v, want a UsageError naming NEXUS_OPERATOR_SWEEP", err)
	}
	cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_SWEEP": "60s"})), files)
	if err != nil || cfg.Sweep != time.Minute {
		t.Errorf("NEXUS_OPERATOR_SWEEP=60s : %v, %v, want one minute accepted", cfg.Sweep, err)
	}
}

// Spec branch-merge, « Gate account on the forge »: the docker engine sets the gate with the admin token of the forge.
func TestDockerGate(t *testing.T) {
	client := &http.Client{Timeout: 3 * time.Second}
	merger := &forgejo.Merger{BaseURL: "https://forge.example", Client: client}
	gated := GateSettings{Projects: []domain.ProjectID{"susan", "gladia"}}

	t.Run("a merger and a readable token file give a preparer with the admin adapter of the merger", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "forge-admin-token")
		if err := os.WriteFile(path, []byte("admin-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		p := dockerGate(DockerConfig{ForgeAdminTokenFile: path, Gate: gated}, merger, os.ReadFile, slog.New(slog.DiscardHandler))
		if p == nil {
			t.Fatal("no preparer")
		}
		admin, ok := p.Forge.(*forgejo.Admin)
		if !ok {
			t.Fatalf("forge : %T", p.Forge)
		}
		if admin.BaseURL != merger.BaseURL || admin.Client != client || admin.Token != "admin-token" {
			t.Errorf("admin : %+v", admin)
		}
		if !slices.Equal(p.GateProjects, gated.Projects) {
			t.Errorf("gated projects : %v", p.GateProjects)
		}
	})

	t.Run("without the token file variable or without a merger there is no preparer", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "forge-admin-token")
		if err := os.WriteFile(path, []byte("admin-token"), 0o600); err != nil {
			t.Fatal(err)
		}
		if p := dockerGate(DockerConfig{Gate: gated}, merger, os.ReadFile, slog.New(slog.DiscardHandler)); p != nil {
			t.Errorf("without the variable : %+v", p)
		}
		if p := dockerGate(DockerConfig{ForgeAdminTokenFile: path, Gate: gated}, nil, os.ReadFile, slog.New(slog.DiscardHandler)); p != nil {
			t.Errorf("without a merger : %+v", p)
		}
	})

	t.Run("an unreadable token file gives no preparer and a warning naming the variable", func(t *testing.T) {
		for name, content := range map[string][]byte{"missing": nil, "empty": {}} {
			path := filepath.Join(t.TempDir(), "forge-admin-token")
			if content != nil {
				if err := os.WriteFile(path, content, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var buf syncBuffer
			log := slog.New(slog.NewJSONHandler(&buf, nil))
			if p := dockerGate(DockerConfig{ForgeAdminTokenFile: path, Gate: gated}, merger, os.ReadFile, log); p != nil {
				t.Errorf("%s file : %+v", name, p)
			}
			out := buf.String()
			if !strings.Contains(out, `"level":"WARN"`) || !strings.Contains(out, `"variable":"NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE"`) {
				t.Errorf("%s file, log : %q", name, out)
			}
		}
	})

	t.Run("the docker settings read the forge admin token file and never the admin token file", func(t *testing.T) {
		values := dockerSettings(t.TempDir(), map[string]string{
			"NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE": " /credentials/forge-admin-token ",
			"NEXUS_OPERATOR_ADMIN_TOKEN_FILE":       "/credentials/admin-token",
		})
		var read []string
		getenv := func(name string) string { read = append(read, name); return values[name] }
		cfg, err := parseDocker(getenv, files)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ForgeAdminTokenFile != "/credentials/forge-admin-token" {
			t.Errorf("forge admin token file : %q", cfg.ForgeAdminTokenFile)
		}
		if slices.Contains(read, "NEXUS_OPERATOR_ADMIN_TOKEN_FILE") {
			t.Errorf("NEXUS_OPERATOR_ADMIN_TOKEN_FILE was read : %v", read)
		}
	})
}
