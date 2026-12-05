package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheTempDirOfTheRunIsCreatedWhenTheVolumeHidesIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state", "tmp") // a fresh volume: nothing below it exists

	err := ensureTempDir(func(k string) string { return map[string]string{"TMPDIR": dir}[k] })

	info, statErr := os.Stat(dir)
	if err != nil || statErr != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("erreur %v, stat %v, mode %v", err, statErr, info)
	}
}

func TestNoTempDirIsCreatedWithoutTMPDIR(t *testing.T) {
	if err := ensureTempDir(func(string) string { return "" }); err != nil {
		t.Fatal(err)
	}
}

func TestThePacksOfTheImageAppearWhereAwfLooksForThem(t *testing.T) {
	root := t.TempDir()
	packs := filepath.Join(root, "usr", "share", "awf", "packs")
	if err := os.MkdirAll(filepath.Join(packs, "openspec-tdd"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "state") // a fresh volume
	env := map[string]string{"NEXUS_AGENT_PACKS_DIR": packs, "XDG_DATA_HOME": data}

	if err := linkPacks(func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(data, "awf", "workflow-packs", "openspec-tdd")); err != nil || !info.IsDir() {
		t.Fatalf("pack not seen through the link: %v", err)
	}
	if err := linkPacks(func(k string) string { return env[k] }); err != nil {
		t.Errorf("a second start (a resumed run on the same volume): %v", err)
	}
}

func TestPacksAreNotLinkedWithoutAPacksDir(t *testing.T) {
	data := t.TempDir()
	if err := linkPacks(func(k string) string { return map[string]string{"XDG_DATA_HOME": data}[k] }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(data, "awf", "workflow-packs")); !os.IsNotExist(err) {
		t.Errorf("a link was made: %v", err)
	}
}
