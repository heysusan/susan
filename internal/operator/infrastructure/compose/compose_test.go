package compose_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
)

func stack(t *testing.T, profiles ...string) domain.Environment {
	t.Helper()
	dir, err := filepath.Abs("testdata/stack")
	if err != nil {
		t.Fatal(err)
	}
	out, err := compose.Convert(context.Background(), compose.Request{
		Files:     []string{filepath.Join(dir, "compose.yaml"), filepath.Join(dir, "compose.override.yaml")},
		Profiles:  profiles,
		Env:       map[string]string{"HOME": "/home/dev"},
		AllowRoot: []string{"db", "migrate", "ui", "tools"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func container(t *testing.T, env domain.Environment, name string) domain.Container {
	t.Helper()
	for _, c := range env.Containers {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no container %s in %v", name, env.Containers)
	return domain.Container{}
}

func warned(env domain.Environment, service string, feature domain.Feature) (domain.Warning, bool) {
	for _, w := range env.Warnings {
		if w.Service == service && w.Feature == feature {
			return w, true
		}
	}
	return domain.Warning{}, false
}

func write(t *testing.T, body string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "compose.yaml")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestServicesAreSortedAndProfilesApply(t *testing.T) {
	var names []string
	for _, c := range stack(t).Containers {
		names = append(names, c.Name)
	}
	want := []string{"api", "db", "migrate", "ui"}
	if len(names) != len(want) {
		t.Fatalf("services = %v, want %v (tools sits in the unselected debug profile)", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("services = %v, want %v", names, want)
		}
	}
	if got := len(stack(t, "debug").Containers); got != 5 {
		t.Fatalf("with the debug profile: %d services, want 5", got)
	}
}

func TestOverrideIsMerged(t *testing.T) {
	api := container(t, stack(t), "api")
	vars := map[string]string{}
	for _, e := range api.Env {
		vars[e.Name] = e.Value
	}
	if vars["APP_ENV"] != "dev" || vars["LOG_LEVEL"] != "info" {
		t.Fatalf("env = %v, want APP_ENV from the override and LOG_LEVEL from the anchor", vars)
	}
	if api.MemoryBytes != 1<<30 || api.CPUMilli != 1500 {
		t.Fatalf("limits = %d bytes, %d milli, want 1 GiB and 1500m from the override", api.MemoryBytes, api.CPUMilli)
	}
}

func TestInterpolationAndDotEnv(t *testing.T) {
	env := stack(t)
	for _, e := range container(t, env, "db").Env {
		if e.Name == "POSTGRES_PASSWORD" && e.Value == "secret" {
			if _, unset := warned(env, "", domain.FeatureUnsetVariable); unset {
				t.Fatalf("warnings = %v, want none for variables set by .env and Env", env.Warnings)
			}
			return
		}
	}
	t.Fatal("want POSTGRES_PASSWORD=secret from .env")
}

func TestUnsetVariableIsReported(t *testing.T) {
	env, err := compose.Convert(context.Background(), compose.Request{Files: []string{write(t, "services:\n  a:\n    image: a:${TAG}\n")}})
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := warned(env, "", domain.FeatureUnsetVariable); !ok || w.Detail != "TAG" {
		t.Fatalf("warnings = %v, want the unset variable TAG", env.Warnings)
	}
}

func TestBindMounts(t *testing.T) {
	env := stack(t)
	api := container(t, env, "api")
	var root *domain.Mount
	for i, m := range api.Mounts {
		switch m.Path {
		case "/srv/app":
			root = &api.Mounts[i]
		case "/certs/ca.pem", "/host.sock":
			t.Fatalf("mount %s should be left out: it is outside the project", m.Path)
		}
	}
	if root == nil || root.Volume != domain.RepoVolumeName || root.SubPath != "" {
		t.Fatalf("mounts = %v, want the project root on the repo volume", api.Mounts)
	}
	var init *domain.Mount
	db := container(t, env, "db")
	for i, m := range db.Mounts {
		if m.Path == "/docker-entrypoint-initdb.d" {
			init = &db.Mounts[i]
		}
	}
	if init == nil || init.Volume != domain.RepoVolumeName || init.SubPath != "docker/init" || !init.ReadOnly {
		t.Fatalf("db mounts = %v, want docker/init of the repo, read only", db.Mounts)
	}
	count := 0
	for _, w := range env.Warnings {
		if w.Service == "api" && w.Feature == domain.FeatureHostPath {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("warnings = %v, want two host-path warnings for api", env.Warnings)
	}
}

func TestVolumes(t *testing.T) {
	env := stack(t)
	kinds := map[string]domain.VolumeKind{}
	for _, v := range env.Volumes {
		kinds[v.Name] = v.Kind
	}
	want := map[string]domain.VolumeKind{
		"repo": domain.RepoVolume, "data-db-data": domain.ScratchVolume, "data-shared": domain.ScratchVolume,
		"ui-tmpfs-1": domain.MemoryVolume,
	}
	for name, kind := range want {
		if kinds[name] != kind {
			t.Fatalf("volumes = %v, want %s as %s", kinds, name, kind)
		}
	}
	if _, ok := warned(env, "api", domain.FeatureExternalVolume); !ok {
		t.Fatalf("warnings = %v, want the external volume shared reported", env.Warnings)
	}
}

func TestHealthAndOrdering(t *testing.T) {
	env := stack(t)
	db := container(t, env, "db")
	if db.Health == nil || len(db.Health.Command) != 3 || db.Health.Command[0] != "sh" || db.Health.Retries != 10 ||
		db.Health.Interval != 5*time.Second || db.Health.StartPeriod != 20*time.Second {
		t.Fatalf("health = %+v", db.Health)
	}
	if container(t, env, "ui").Health != nil {
		t.Fatal("a NONE healthcheck should leave the service unprobed")
	}
	api := container(t, env, "api")
	want := []domain.Ordering{{Service: "db", Condition: domain.WaitHealthy}, {Service: "migrate", Condition: domain.WaitCompleted}}
	if len(api.After) != 2 || api.After[0] != want[0] || api.After[1] != want[1] {
		t.Fatalf("after = %v, want %v", api.After, want)
	}
}

func TestPortsAndConflicts(t *testing.T) {
	env := stack(t)
	api := container(t, env, "api")
	if len(api.Ports) != 2 || api.Ports[0] != 8000 || api.Ports[1] != 9000 {
		t.Fatalf("api ports = %v, want [8000 9000] from ports and expose", api.Ports)
	}
	if len(env.Warnings) > 0 {
		if _, ok := warned(env, "ui", domain.FeaturePortConflict); ok {
			t.Fatal("only target ports can conflict, not published ones")
		}
	}
}

func TestPortConflictOnTargets(t *testing.T) {
	body := "services:\n  a:\n    image: a\n    ports: ['8080:8080']\n  b:\n    image: b\n    expose: ['8080']\n"
	env, err := compose.Convert(context.Background(), compose.Request{Files: []string{write(t, body)}})
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := warned(env, "b", domain.FeaturePortConflict); !ok || w.Detail != "8080" {
		t.Fatalf("warnings = %v, want b to conflict with a on 8080", env.Warnings)
	}
}

func TestHostsAndUsers(t *testing.T) {
	env := stack(t)
	if len(env.Hosts) < 2 || env.Hosts[0].IP != "127.0.0.1" || len(env.Hosts[0].Names) != 4 {
		t.Fatalf("hosts = %v, want the four services on 127.0.0.1", env.Hosts)
	}
	last := env.Hosts[len(env.Hosts)-1]
	if last.IP != "10.0.0.9" || last.Names[0] != "legacy.test" {
		t.Fatalf("hosts = %v, want legacy.test kept", env.Hosts)
	}
	if _, ok := warned(env, "api", domain.FeatureHostGateway); !ok {
		t.Fatalf("warnings = %v, want host-gateway reported", env.Warnings)
	}
	api := container(t, env, "api")
	if api.User == nil || *api.User != 1000 || api.Group == nil || *api.Group != 1000 {
		t.Fatalf("api user = %v:%v", api.User, api.Group)
	}
	if _, ok := warned(env, "ui", domain.FeatureUser); !ok {
		t.Fatalf("warnings = %v, want the user name www reported", env.Warnings)
	}
}

func TestUnsupportedFeaturesAreReported(t *testing.T) {
	env := stack(t)
	for _, f := range []domain.Feature{domain.FeatureBuild, domain.FeaturePrivileged, domain.FeatureCapAdd} {
		if _, ok := warned(env, "api", f); !ok {
			t.Errorf("no %s warning for api in %v", f, env.Warnings)
		}
	}
}

func TestLoadErrors(t *testing.T) {
	var none *compose.NoFileError
	if _, err := compose.Convert(context.Background(), compose.Request{}); !errors.As(err, &none) {
		t.Fatalf("err = %v, want NoFileError", err)
	}
	var load *compose.LoadError
	_, err := compose.Convert(context.Background(), compose.Request{Files: []string{write(t, "services: [oops")}})
	if !errors.As(err, &load) || errors.Unwrap(err) == nil {
		t.Fatalf("err = %v, want LoadError with its cause", err)
	}
	var empty *compose.NoServiceError
	_, err = compose.Convert(context.Background(), compose.Request{Files: []string{write(t, "services:\n  a:\n    image: a\n    profiles: [x]\n")}})
	if !errors.As(err, &empty) {
		t.Fatalf("err = %v, want NoServiceError", err)
	}
}

func TestPrivilegedRefusesTheRun(t *testing.T) {
	env := stack(t)
	var refused *domain.RefusedError
	if err := env.Check(); !errors.As(err, &refused) {
		t.Fatalf("err = %v, want RefusedError", err)
	}
	if len(refused.Warnings) != 1 || refused.Warnings[0].Service != "api" || refused.Warnings[0].Feature != domain.FeaturePrivileged {
		t.Fatalf("refusals = %v, want only api for privileged", refused.Warnings)
	}
}

func TestRootNeedsAnAllowance(t *testing.T) {
	body := "services:\n  a:\n    image: a\n    user: '1000'\n  b:\n    image: b\n  c:\n    image: c\n    user: '0'\n  d:\n    image: d\n    user: www\n"
	file := write(t, body)
	env, err := compose.Convert(context.Background(), compose.Request{Files: []string{file}})
	if err != nil {
		t.Fatal(err)
	}
	for _, service := range []string{"b", "c", "d"} {
		if w, ok := warned(env, service, domain.FeatureRoot); !ok || w.Severity != domain.ErrorSeverity {
			t.Errorf("service %s: warnings = %v, want a root refusal", service, env.Warnings)
		}
	}
	if _, ok := warned(env, "a", domain.FeatureRoot); ok {
		t.Error("a names a numeric user other than 0: nothing to refuse")
	}
	env, err = compose.Convert(context.Background(), compose.Request{Files: []string{file}, AllowRoot: []string{"b", "c", "d"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Check(); err != nil {
		t.Fatalf("every service is allowed: %v", err)
	}
}

func TestPublishedPortIsReported(t *testing.T) {
	env := stack(t)
	w, ok := warned(env, "api", domain.FeaturePublishedPort)
	if !ok || w.Severity != domain.WarningSeverity || w.Detail != "8000:8000" {
		t.Fatalf("warnings = %v, want the published port 8000 of api reported", env.Warnings)
	}
}

func TestTheProgramsOfAServiceComeFromItsExecLabel(t *testing.T) {
	file := write(t, `services:
  api:
    image: registry.test/api:1
    labels:
      nexus.exec: " composer, php ,vendor/bin/phpunit,"
  db:
    image: registry.test/db:1
`)
	env, err := compose.Convert(context.Background(), compose.Request{Files: []string{file}})
	if err != nil {
		t.Fatal(err)
	}
	if got := container(t, env, "api").Exec; len(got) != 3 || got[0] != "composer" || got[1] != "php" || got[2] != "vendor/bin/phpunit" {
		t.Errorf("api programs = %q", got)
	}
	if got := container(t, env, "db").Exec; len(got) != 0 {
		t.Errorf("db programs = %q, a service without the label receives no execution", got)
	}
}
