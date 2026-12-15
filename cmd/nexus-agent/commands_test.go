package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newClone returns a working copy under t.TempDir() with an empty .git/info directory.
func newClone(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func bufferLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), &buf
}

// Requirement « Questions of the openspec-tdd pack filed as requests »: a clone without
// .awf/commands.yaml gets the file with the ask line, excluded from git once.
func TestCommandsFileWritten(t *testing.T) {
	dir := newClone(t)
	log, _ := bufferLogger()

	for call := 1; call <= 2; call++ {
		if err := declareAsk(dir, log); err != nil {
			t.Fatalf("call %d: declareAsk() error = %v", call, err)
		}
	}

	got, err := os.ReadFile(filepath.Join(dir, ".awf", "commands.yaml"))
	if err != nil {
		t.Fatalf("read commands file: %v", err)
	}
	if string(got) != "ask: nexus-agent ask\n" {
		t.Errorf("commands file = %q, want %q", got, "ask: nexus-agent ask\n")
	}

	exclude, err := os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
	if err != nil {
		t.Fatalf("read exclude file: %v", err)
	}
	count := 0
	for _, line := range strings.Split(string(exclude), "\n") {
		if line == "/.awf/commands.yaml" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("exclude file holds %d lines /.awf/commands.yaml, want 1:\n%s", count, exclude)
	}
}

// Scenario « Clone with its own commands file ».
func TestCommandsFileKept(t *testing.T) {
	dir := newClone(t)
	path := filepath.Join(dir, ".awf", "commands.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	own := "lint: make lint\n"
	if err := os.WriteFile(path, []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	log, buf := bufferLogger()

	if err := declareAsk(dir, log); err != nil {
		t.Fatalf("declareAsk() error = %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read commands file: %v", err)
	}
	if string(got) != own {
		t.Errorf("commands file = %q, want it unchanged %q", got, own)
	}
	logged := buf.String()
	if !strings.Contains(logged, "level=WARN") ||
		!strings.Contains(logged, "the clone declares its own commands file without ask: the questions of the pack are not filed") {
		t.Errorf("log = %q, want the warning about the commands file without ask:", logged)
	}
}
