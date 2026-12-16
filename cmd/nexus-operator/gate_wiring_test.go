package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

// gateTokenFile writes the token file of the gate account and gives its path.
func gateTokenFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nexus-gate-token")
	if err := os.WriteFile(path, []byte("gate-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// checkGatedMerges fails unless the merge service merges the gated projects with the token of the gate account.
func checkGatedMerges(t *testing.T, merges *application.Service, gated []domain.ProjectID) {
	t.Helper()
	if merges == nil {
		t.Fatal("Merges is nil, want the merge service of the forge")
	}
	if !slices.Equal(merges.GateProjects, gated) {
		t.Errorf("Merges.GateProjects = %v, want %v", merges.GateProjects, gated)
	}
	if merges.GateToken == nil {
		t.Fatal("Merges.GateToken is nil: a gated project would answer gate_not_configured")
	}
	if token, err := merges.GateToken(context.Background()); err != nil || token != "gate-token" {
		t.Errorf("Merges.GateToken() = %q, %v, want the content of the token file", token, err)
	}
}

// Spec branch-merge, « Gate account on the forge »; dashboard-api, « Gate of an item »: on the docker engine, the project
// list marks the gated projects and the merge service merges them as the gate account.
func TestDockerAPIOptionsCarryTheGate(t *testing.T) {
	cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{
		"NEXUS_OPERATOR_PROJECTS":        "gate=trial/gate,local",
		"NEXUS_OPERATOR_FORGE_URL":       "http://forgejo:3000",
		"NEXUS_OPERATOR_GATE_PROJECTS":   "gate",
		"NEXUS_OPERATOR_GATE_TOKEN_FILE": gateTokenFile(t),
		"NEXUS_OPERATOR_CREDENTIALS_DIR": t.TempDir(),
	})), files)
	if err != nil {
		t.Fatal(err)
	}

	opts, err := dockerAPIOptions(cfg, slog.New(slog.DiscardHandler))

	if err != nil {
		t.Fatal(err)
	}
	gated := []domain.ProjectID{"gate"}
	if !slices.Equal(opts.GateProjects, gated) {
		t.Errorf("GateProjects = %v, want %v: the project list would mark no project gated", opts.GateProjects, gated)
	}
	checkGatedMerges(t, opts.Merges, gated)
}

// Same wiring on the cluster, and the preparer of the projects knows the gated projects.
func TestAPIOptionsCarryTheGate(t *testing.T) {
	gated := []domain.ProjectID{"susan"}
	cfg := Config{
		Admin: AdminSettings{Token: []byte("admin-token")},
		Forge: ForgeSettings{URL: "https://forge.example"},
		Gate:  GateSettings{TokenFile: gateTokenFile(t), Projects: gated},
	}
	prepared := &application.Preparer{}
	preparer := func() (*application.Preparer, error) { return prepared, nil }

	opts, err := apiOptions(cfg, fake.NewClientBuilder().Build(), &kube.ClusterModelCredential{}, preparer, slog.New(slog.DiscardHandler))

	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opts.GateProjects, gated) {
		t.Errorf("GateProjects = %v, want %v", opts.GateProjects, gated)
	}
	checkGatedMerges(t, opts.Merges, gated)
	if !slices.Equal(prepared.GateProjects, gated) {
		t.Errorf("Preparer.GateProjects = %v, want %v: EnsureGate would protect nothing", prepared.GateProjects, gated)
	}
}

// gateForge answers the calls of EnsureGate as Forgejo 17.0.1 does for a repository without protection, and records them.
type gateForge struct {
	mu    sync.Mutex
	calls []string
}

func (f *gateForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPut:
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/trial/gate":
		_, _ = w.Write([]byte(`{"full_name":"trial/gate","default_branch":"main"}`))
	case r.Method == http.MethodGet:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"The target couldn't be found.","errors":[]}`))
	case r.Method == http.MethodPost:
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *gateForge) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Spec branch-merge, « Gate account on the forge »: at its start, the operator of the docker engine adds nexus-gate to the
// repository of each gated project and protects its default branch with the admin token of the forge.
func TestDockerGateAtStart(t *testing.T) {
	forge := &gateForge{}
	srv := httptest.NewServer(forge)
	defer srv.Close()
	admin := filepath.Join(t.TempDir(), "forge-admin-token")
	if err := os.WriteFile(admin, []byte("admin-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DockerConfig{
		Forge: ForgeSettings{URL: srv.URL}, ForgeAdminTokenFile: admin,
		Gate: GateSettings{Projects: []domain.ProjectID{"gate"}},
	}
	projects := docker.ConfiguredProjects([]application.ProjectRepository{{Name: "gate", Repository: "trial/gate"}, {Name: "local"}})

	if err := dockerGateAtStart(context.Background(), cfg, projects, os.ReadFile, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"PUT /api/v1/repos/trial/gate/collaborators/nexus-gate token admin-token",
		"GET /api/v1/repos/trial/gate token admin-token",
		"GET /api/v1/repos/trial/gate/branch_protections/main token admin-token",
		"POST /api/v1/repos/trial/gate/branch_protections token admin-token",
	}
	if got := forge.recorded(); !slices.Equal(got, want) {
		t.Errorf("calls =\n%q\nwant\n%q", got, want)
	}
}

// Without the admin token of the forge, the start sets no gate and calls no forge.
func TestDockerGateAtStartWithoutAdminToken(t *testing.T) {
	forge := &gateForge{}
	srv := httptest.NewServer(forge)
	defer srv.Close()
	cfg := DockerConfig{Forge: ForgeSettings{URL: srv.URL}, Gate: GateSettings{Projects: []domain.ProjectID{"gate"}}}
	projects := docker.ConfiguredProjects([]application.ProjectRepository{{Name: "gate", Repository: "trial/gate"}})

	if err := dockerGateAtStart(context.Background(), cfg, projects, os.ReadFile, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if got := forge.recorded(); len(got) != 0 {
		t.Errorf("calls = %q, want none", got)
	}
}
