package docker_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

func leftOf(engine *fakeEngine) (containers, volumes, networks int) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return len(engine.containers), len(engine.volumes), len(engine.networks)
}

// The end of a run removes its services, its volumes and its network, once the agent and the push are over.
func TestTheEndOfARunLeavesNothingOfItsStack(t *testing.T) {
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
	if err := exec.Discard(context.Background(), "susan", "run-7"); err != nil {
		t.Fatal(err)
	}
	engine.exit(docker.ContainerName("run-7"), 0)
	engine.exit(docker.WorkspaceName("run-7"), 0)
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, v, n := leftOf(engine)
		if c == 0 && v == 0 && n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("left: %d containers, %d volumes, %d networks; calls %v", c, v, n, engine.seen())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// What a stopped operator left of a run (no workspace any more) is found by its label, and Discard removes it.
func TestLeftoversOfARunAreFoundByLabelAndDiscarded(t *testing.T) {
	engine := newEngine(t)
	engine.images = []string{"postgres:16-alpine"}
	exec := workspaceExecutor(t, engine.socket, "")
	if err := exec.Start(context.Background(), parkRun("run-9")); err != nil {
		t.Fatal(err)
	}
	cloned(engine, "run-9")
	if state, text := marker(t, engine, "run-9"); state != "ready" {
		t.Fatalf("stack %s: %s", state, text)
	}
	engine.mu.Lock()
	delete(engine.containers, docker.WorkspaceName("run-9"))
	delete(engine.containers, docker.ContainerName("run-9"))
	engine.mu.Unlock()

	runs, err := exec.Leftovers(context.Background())
	if err != nil || !slices.Equal(runs, []domain.RunID{"run-9"}) {
		t.Fatalf("Leftovers = %v, %v", runs, err)
	}
	if err := exec.Discard(context.Background(), "susan", "run-9"); err != nil {
		t.Fatal(err)
	}
	if c, v, n := leftOf(engine); c != 0 || v != 0 || n != 0 {
		t.Fatalf("left: %d containers, %d volumes, %d networks", c, v, n)
	}
}
