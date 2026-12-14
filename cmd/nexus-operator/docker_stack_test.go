package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
	"github.com/gplanchat/susan/internal/operator/infrastructure/sqlite"
)

func withCA(name string) ([]byte, error) {
	if name == "ca" {
		return []byte("-----BEGIN CERTIFICATE-----\n"), nil
	}
	return files(name)
}

// The folder of the credentials turns the stacks on; the authority of the forge is read once, at the start.
func TestTheDockerSettingsReadTheFolderOfTheCredentialsAndTheAuthorityOfTheForge(t *testing.T) {
	cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_CREDENTIALS_DIR": " /credentials ", "NEXUS_OPERATOR_FORGE_CA_FILE": "ca"})), withCA)
	if err != nil || cfg.CredentialsDir != "/credentials" || string(cfg.ForgeCA) != "-----BEGIN CERTIFICATE-----\n" {
		t.Fatalf("settings: %+v, %v", cfg, err)
	}
	var usage *UsageError
	_, err = parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_FORGE_CA_FILE": "absent"})), withCA)
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_FORGE_CA_FILE" || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unreadable authority: %v", err)
	}
}

// Without the folder, a run with a stack stays unsupported; with it, the operator keeps, converts and checks the stacks.
func TestTheStacksOfTheDockerEngineNeedTheFolderOfTheCredentials(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "operator.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	exec := docker.NewExecutor(docker.Config{}, nil)
	var deps application.Deps
	withStacks(&deps, DockerConfig{}, db, exec)
	if deps.Stacks != nil || deps.Converter != nil || deps.Credentials != nil || deps.Images != nil {
		t.Fatalf("stacks without the folder: %+v", deps)
	}
	withStacks(&deps, DockerConfig{CredentialsDir: "/credentials"}, db, exec)
	if _, ok := deps.Converter.(docker.StackConverter); !ok || deps.Stacks == nil || deps.Images == nil {
		t.Fatalf("stacks with the folder: %+v", deps)
	}
	if files, ok := deps.Credentials.(docker.CredentialFiles); !ok || files.Dir != "/credentials" {
		t.Fatalf("credentials: %#v", deps.Credentials)
	}
}

// The relay of nexus-exec listens on its own port; the agents reach it on the host of the gRPC flow.
func TestTheRelayOfNexusExecListensBesideTheFlowOfTheRuns(t *testing.T) {
	cfg, err := parseDocker(only(dockerSettings(t.TempDir(), nil)), files)
	if err != nil || cfg.ExecAddr != ":7444" || cfg.ExecEndpoint != "http://nexus-operator:7444" {
		t.Fatalf("settings: %q %q, %v", cfg.ExecAddr, cfg.ExecEndpoint, err)
	}
	cfg, err = parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_EXEC_ADDR": "0.0.0.0:9000"})), files)
	if err != nil || cfg.ExecEndpoint != "http://nexus-operator:9000" {
		t.Fatalf("settings: %q, %v", cfg.ExecEndpoint, err)
	}
}

// The stacks of the docker engine are converted with UID and GID set to the owner of the clone.
func TestTheStacksOfTheDockerEngineRunAsTheOwnerOfTheClone(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "operator.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var deps application.Deps
	withStacks(&deps, DockerConfig{CredentialsDir: "/credentials"}, db, docker.NewExecutor(docker.Config{}, nil))
	next, ok := deps.Converter.(docker.StackConverter).Next.(compose.StackConverter)
	if !ok || next.Env["UID"] != "65532" || next.Env["GID"] != "65532" {
		t.Fatalf("converter: %#v", deps.Converter)
	}
}

type fakeLeftovers struct {
	runs      []domain.RunID
	discarded []domain.RunID
}

func (f *fakeLeftovers) Leftovers(context.Context) ([]domain.RunID, error) { return f.runs, nil }
func (f *fakeLeftovers) Discard(_ context.Context, _ domain.ProjectID, id domain.RunID) error {
	f.discarded = append(f.discarded, id)
	return nil
}

// At its start, the operator removes what its closed runs left on the engine; an open run keeps its own.
func TestTheLeftoversOfClosedRunsAreRemovedAtTheStart(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "operator.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now()
	open, err := domain.Request("open-1", "p", "w", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	closed, err := domain.Request("closed-1", "p", "w", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := closed.Cancel(now, domain.CancelRequested); err != nil {
		t.Fatal(err)
	}
	for _, run := range []*domain.Run{open, closed} {
		if err := db.Runs().Save(context.Background(), run); err != nil {
			t.Fatal(err)
		}
	}
	// A run the database does not know belongs to another operator on the same engine (another chain, a test): it stays.
	engine := &fakeLeftovers{runs: []domain.RunID{"closed-1", "open-1", "other-1"}}
	reclaim(context.Background(), engine, db.Runs(), slog.New(slog.DiscardHandler))
	if !slices.Equal(engine.discarded, []domain.RunID{"closed-1"}) {
		t.Fatalf("discarded %v", engine.discarded)
	}
}
