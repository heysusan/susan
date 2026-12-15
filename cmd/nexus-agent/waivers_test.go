package main

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Spec run-agent, « Waiver registry of the clone »: the content of `nexus.waivers` is written to awf/waivers.yaml under
// the git common directory of the working copy, replacing it; without a working copy, nothing is written and the log
// says so.
func TestWaiverRegistryIsWritten(t *testing.T) {
	const registry = "- {change: add-login, gate: scope, reason: \"r\", author: \"a\", granted: 2026-12-01, expires: 2026-12-31}\n"

	t.Run("under the git common directory, replacing an existing file", func(t *testing.T) {
		dir := t.TempDir()
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
		path := filepath.Join(dir, ".git", "awf", "waivers.yaml")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("- {change: old, gate: dod}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeWaiverRegistry(dir, registry); err != nil {
			t.Fatalf("write: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != registry {
			t.Errorf("registry: %q (%v)", got, err)
		}
	})

	t.Run("without working copy, nothing is written and the warning is logged", func(t *testing.T) {
		cwd := t.TempDir() // a repository in the current directory would be taken for the working copy
		if out, err := exec.Command("git", "init", "-q", cwd).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
		t.Chdir(cwd)
		var logs bytes.Buffer
		log := slog.New(slog.NewTextHandler(&logs, nil))
		if err := writeWaivers(log, Settings{Waivers: registry}); err != nil {
			t.Fatalf("write: %v", err)
		}
		if _, err := os.Stat(filepath.Join(cwd, ".git", "awf", "waivers.yaml")); !os.IsNotExist(err) {
			t.Errorf("a registry was written without working copy: %v", err)
		}
		if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "waivers not written: the run has no working copy") {
			t.Errorf("log: %q", logs.String())
		}
	})
}
