package compose_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
)

// A build context of the repository is carried as paths of the clone, so that an engine can build the image from it. The
// warning stays: the cluster does not build.
func TestABuildContextOfTheRepositoryIsCarriedAsAPathOfTheClone(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docker", "php"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "compose.yaml")
	body := "services:\n  tools:\n    user: '1'\n    build:\n      context: ./docker/php\n      dockerfile: Dockerfile.dev\n      target: dev\n      args: {PHP: '8.4'}\n" +
		"  far:\n    user: '1'\n    build: ../elsewhere\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := compose.Convert(context.Background(), compose.Request{Files: []string{file}})
	if err != nil {
		t.Fatal(err)
	}
	tools := container(t, env, "tools")
	want := domain.Build{Context: "docker/php", Dockerfile: "Dockerfile.dev", Target: "dev", Args: map[string]string{"PHP": "8.4"}}
	if tools.Build == nil || tools.Build.Context != want.Context || tools.Build.Dockerfile != want.Dockerfile || tools.Build.Target != want.Target || tools.Build.Args["PHP"] != "8.4" {
		t.Errorf("build = %+v, want %+v", tools.Build, want)
	}
	if _, ok := warned(env, "tools", domain.FeatureBuild); !ok {
		t.Error("the warning of the cluster is gone")
	}
	if far := container(t, env, "far"); far.Build != nil {
		t.Errorf("a context outside the repository is carried: %+v", far.Build)
	}
}

// The detail of a build warning names the context relative to the folder of the stack, never the folder where the
// operator wrote the files (D7).
func TestTheDetailOfABuildWarningIsTheContextRelativeToTheStack(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docker", "php"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "compose.yaml")
	body := "services:\n  tools:\n    user: '1'\n    build:\n      context: ./docker/php\n" +
		"  far:\n    user: '1'\n    build: ../elsewhere\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := compose.Convert(context.Background(), compose.Request{Files: []string{file}})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, service, detail string
	}{
		{"a context inside the stack is relative to it", "tools", "docker/php"},
		{"a context outside the stack climbs out of it", "far", "../elsewhere"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, ok := warned(env, tc.service, domain.FeatureBuild)
			if !ok {
				t.Fatalf("no build warning for %s in %+v", tc.service, env.Warnings)
			}
			if w.Detail != tc.detail {
				t.Errorf("detail = %q, want %q", w.Detail, tc.detail)
			}
		})
	}
	t.Run("no detail names the folder of the conversion", func(t *testing.T) {
		for _, w := range env.Warnings {
			if w.Feature == domain.FeatureBuild && strings.Contains(w.Detail, dir) {
				t.Errorf("detail of %s cites the folder of the conversion: %q", w.Service, w.Detail)
			}
		}
	})
}

func TestAnExternalNetworkIsLeftOutWithAWarning(t *testing.T) {
	file := write(t, "services:\n  web:\n    image: w\n    user: '1'\n    networks: [proxy, default]\nnetworks:\n  proxy:\n    external: true\n")
	env, err := compose.Convert(context.Background(), compose.Request{Files: []string{file}})
	if err != nil {
		t.Fatal(err)
	}
	w, ok := warned(env, "web", domain.FeatureExternalNetwork)
	if !ok || w.Detail != "proxy" || w.Severity != domain.WarningSeverity {
		t.Errorf("warnings = %+v, want proxy reported", env.Warnings)
	}
}

// The engine sets variables of its own (UID and GID on the docker engine), over the .env file of the repository.
func TestTheVariablesOfTheEngineWinOverTheDotEnvFile(t *testing.T) {
	stack := domain.Stack{Compose: []string{"c.yaml"}, Files: map[string]string{
		"c.yaml": "services:\n  a:\n    image: a\n    user: '${UID}:${GID}'\n", ".env": "UID=1000\nGID=1000\n",
	}, Repository: domain.Repository{URL: "u", Ref: "r"}}
	env, err := compose.StackConverter{Env: map[string]string{"UID": "65532", "GID": "65532"}}.Convert(context.Background(), stack)
	if err != nil {
		t.Fatal(err)
	}
	a := container(t, env, "a")
	if a.User == nil || *a.User != 65532 || a.Group == nil || *a.Group != 65532 {
		t.Errorf("user = %v:%v, want 65532:65532", a.User, a.Group)
	}
}
