package docker_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

// The engine does not pull: an image of a project is there or the request fails before any container.
func TestImagesTellWhetherTheEngineHoldsTheImageOfAProject(t *testing.T) {
	engine := newEngine(t)
	engine.images = []string{"localhost:5000/nexus/nexus-runner-flow:1"}
	var images application.Images = executor(engine.socket)

	if found, err := images.Exists(context.Background(), "localhost:5000/nexus/nexus-runner-flow:1"); err != nil || !found {
		t.Fatalf("held image: %v, %v", found, err)
	}
	if found, err := images.Exists(context.Background(), "localhost:32000/nexus/nexus-runner-flow:1"); err != nil || found {
		t.Fatalf("absent image: %v, %v", found, err)
	}
	engine.refuse = "images"
	var failed *docker.EngineError
	if _, err := images.Exists(context.Background(), "localhost:5000/nexus/nexus-runner-flow:1"); !errors.As(err, &failed) || failed.Op != "image" {
		t.Fatalf("engine failure: %v", err)
	}
}
