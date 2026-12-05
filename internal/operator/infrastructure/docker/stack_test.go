package docker_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

func convertStack(t *testing.T, body string) domain.Environment {
	t.Helper()
	var conv application.StackConverter = docker.StackConverter{Next: compose.StackConverter{}}
	env, err := conv.Convert(context.Background(), domain.Stack{Compose: []string{"c.yaml"}, Files: map[string]string{"c.yaml": body},
		Repository: domain.Repository{URL: "u", Ref: "r"}})
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func severityOf(env domain.Environment, service string, feature domain.Feature) domain.Severity {
	for _, w := range env.Warnings {
		if w.Service == service && w.Feature == feature {
			return w.Severity
		}
	}
	return ""
}

// The docker engine runs the services: what reaches the host (a path outside the repository, the Docker socket, its network,
// its processes, its devices) or a build it cannot make refuses the run, with the service and the rule.
func TestTheDockerEngineRefusesWhatReachesTheHost(t *testing.T) {
	env := convertStack(t, `services:
  sock:   {image: a, user: '1', volumes: ['/var/run/docker.sock:/var/run/docker.sock']}
  hostnet: {image: a, user: '1', network_mode: host}
  pid:    {image: a, user: '1', pid: host}
  dev:    {image: a, user: '1', devices: ['/dev/fuse:/dev/fuse']}
  far:    {user: '1', build: ../elsewhere}
  local:  {user: '1', build: ./docker}
  caps:   {image: a, user: '1', cap_add: [SYS_ADMIN], ports: ['5432:5432']}
  idle:   {image: busybox, user: '65534:65534', command: [sleep, infinity]}
`)
	for service, feature := range map[string]domain.Feature{
		"sock": domain.FeatureHostPath, "hostnet": domain.FeatureNetworkMode, "pid": domain.FeaturePidIpc, "dev": domain.FeatureDevices, "far": domain.FeatureBuild,
	} {
		if got := severityOf(env, service, feature); got != domain.ErrorSeverity {
			t.Errorf("%s %s: %q, want an error", service, feature, got)
		}
	}
	if got := severityOf(env, "local", domain.FeatureBuild); got != "" {
		t.Errorf("a build of the repository is reported: %q", got)
	}
	if severityOf(env, "caps", domain.FeatureCapAdd) != domain.WarningSeverity || severityOf(env, "caps", domain.FeaturePublishedPort) != domain.WarningSeverity {
		t.Errorf("cap_add and published ports are warnings: %+v", env.Warnings)
	}
	for _, w := range env.Warnings {
		if w.Feature == "engine.docker" || w.Service == "idle" {
			t.Errorf("finding left: %+v", w)
		}
	}
	var refused *domain.RefusedError
	if err := env.Check(); !errors.As(err, &refused) || len(refused.Warnings) != 5 {
		t.Fatalf("Check = %v", err)
	}
}
