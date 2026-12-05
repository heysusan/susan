package statewatch_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/infrastructure/statewatch"
)

func writeState(t *testing.T, dir, name, content string, at time.Time) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestACapturedStateIsTheLatestFileOfTheRunStoppedOnTheSuspensionStep(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	raw := "{\n \"WorkflowID\": \"main\", \"Status\": \"failed\", \"CurrentStep\": \"waiting\", \"Extra\": [0, 255]\n}\n"
	writeState(t, dir, "old.json", `{"WorkflowID":"old","CurrentStep":"waiting"}`, now.Add(-time.Hour))
	writeState(t, dir, "main.json", raw, now)
	writeState(t, dir, "child.json", `{"WorkflowID":"child","ParentRunID":"main","CurrentStep":"waiting"}`, now.Add(time.Minute))

	state, suspended, err := statewatch.Suspension{Dir: dir, Step: "waiting"}.Capture()

	if err != nil || !suspended || string(state.Content) != raw {
		t.Fatalf("capture : %q, %v, %v", state.Content, suspended, err)
	}
	if state.ExecutionID == "" || filepath.Dir(state.Path) != dir {
		t.Errorf("exécution %q, chemin %q : le fichier capturé se désigne par son exécution et son chemin", state.ExecutionID, state.Path)
	}
}

func TestARunThatStoppedElsewhereOrHasNoFileIsNotSuspended(t *testing.T) {
	dir := t.TempDir()
	if _, suspended, err := (statewatch.Suspension{Dir: dir, Step: "waiting"}).Capture(); err != nil || suspended {
		t.Fatalf("dossier vide : %v, %v", suspended, err)
	}
	writeState(t, dir, "main.json", `{"WorkflowID":"main","CurrentStep":"err"}`, time.Now())

	if _, suspended, err := (statewatch.Suspension{Dir: dir, Step: "waiting"}).Capture(); err != nil || suspended {
		t.Fatalf("arrêt sur err : %v, %v", suspended, err)
	}
}

func TestAnUnreadableStateFileIsATypedErrorWithItsCause(t *testing.T) {
	dir := t.TempDir()
	writeState(t, dir, "main.json", `{"WorkflowID":`, time.Now())

	_, _, err := statewatch.Suspension{Dir: dir, Step: "waiting"}.Capture()

	var read *statewatch.ReadError
	if !errors.As(err, &read) || read.Err == nil {
		t.Fatalf("erreur : %v", err)
	}
}
