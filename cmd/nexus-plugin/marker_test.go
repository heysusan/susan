package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestInitLeavesTheMarkerWithItsPid(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "plugin.started")
	t.Setenv("NEXUS_AGENT_PLUGIN_MARKER", marker)
	p := &Dashboard{stopWatch: func() {}}

	if err := p.Init(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(raw)) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("témoin %q, erreur %v", raw, err)
	}
}

func TestNoMarkerIsWrittenWithoutAPath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	writeMarker("")

	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("fichiers : %v", entries)
	}
}
