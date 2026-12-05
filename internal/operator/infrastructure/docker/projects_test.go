package docker_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

var _ application.ProjectSource = docker.ConfiguredProjects(nil)

// Spec project-registry, « List on Solo », seen from the source: the configured projects sorted by name.
func TestConfiguredProjectsSortedByName(t *testing.T) {
	configured := docker.ConfiguredProjects{{Name: "park", Repository: "gplanchat/park-app"}, {Name: "local"}}
	got, err := configured.Projects(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []application.ProjectRepository{{Name: "local"}, {Name: "park", Repository: "gplanchat/park-app"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Projects = %v, want %v", got, want)
	}
}
