package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

const fixture = "../../internal/operator/infrastructure/compose/testdata/stack"

// unprivileged is a third file for the fixture: api keeps its other findings but is no longer refused.
func unprivileged(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "compose.local.yaml")
	if err := os.WriteFile(file, []byte("services:\n  api:\n    privileged: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestEnvironmentConvert(t *testing.T) {
	var out, errs bytes.Buffer
	code := environmentCommand(context.Background(), []string{"convert",
		"-f", filepath.Join(fixture, "compose.yaml"), "-f", filepath.Join(fixture, "compose.override.yaml"), "-f", unprivileged(t),
		"-allow-root", "db", "-allow-root", "migrate", "-allow-root", "ui",
		"-env", "HOME=/home/dev", "-name", "run-7", "-namespace", "proj", "-ref", "abc123"}, &out, &errs)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, errs.String())
	}
	var pod corev1.Pod
	if err := yaml.Unmarshal(out.Bytes(), &pod); err != nil {
		t.Fatalf("stdout is not a pod: %v", err)
	}
	if pod.Name != "run-7" || pod.Namespace != "proj" || len(pod.Spec.InitContainers) < 2 {
		t.Fatalf("pod = %s/%s with %d init containers", pod.Namespace, pod.Name, len(pod.Spec.InitContainers))
	}
	for _, want := range []string{"warning: api: build:", "warning: api: ports.published:", "warning: api: extra_hosts.host-gateway:", "warning: api: volumes.host-path:"} {
		if !strings.Contains(errs.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, errs.String())
		}
	}
	if strings.Contains(out.String(), "warning:") {
		t.Fatal("warnings belong on stderr")
	}
}

func TestEnvironmentConvertUsageAndFailure(t *testing.T) {
	cases := map[string]struct {
		args []string
		code int
	}{
		"no subcommand": {nil, 2},
		"no file":       {[]string{"convert"}, 2},
		"bad env":       {[]string{"convert", "-f", "x", "-env", "oops"}, 2},
		"unknown file":  {[]string{"convert", "-f", "/nonexistent/compose.yaml"}, 1},
	}
	for name, c := range cases {
		var out, errs bytes.Buffer
		if got := environmentCommand(context.Background(), c.args, &out, &errs); got != c.code {
			t.Errorf("%s: code = %d, want %d (%s)", name, got, c.code, errs.String())
		}
		if out.Len() != 0 {
			t.Errorf("%s: nothing should reach stdout", name)
		}
	}
}

func TestEnvironmentConvertRefusesAPrivilegedService(t *testing.T) {
	var out, errs bytes.Buffer
	code := environmentCommand(context.Background(), []string{"convert",
		"-f", filepath.Join(fixture, "compose.yaml"), "-f", filepath.Join(fixture, "compose.override.yaml"),
		"-allow-root", "db", "-allow-root", "migrate", "-allow-root", "ui", "-env", "HOME=/home/dev"}, &out, &errs)
	if code != 1 || out.Len() != 0 {
		t.Fatalf("code = %d, stdout = %q, want 1 and no manifest", code, out.String())
	}
	if !strings.Contains(errs.String(), "error: api: privileged:") {
		t.Fatalf("stderr = %s, want the privileged refusal naming api", errs.String())
	}
}
