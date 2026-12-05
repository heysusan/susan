package openspec_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/infrastructure/openspec"
)

// fakeBinary is a script that plays the part of openspec: it records its arguments and directory, then runs body.
func fakeBinary(t *testing.T, body string) (binary, record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	binary = filepath.Join(dir, "openspec")
	script := "#!/usr/bin/env bash\nprintf '%s\\n' \"$PWD\" \"$@\" > " + record + "\n" + body + "\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binary, record
}

func TestAChangeThatPassesIsValidAndTheCommandRunsStrictInTheRepository(t *testing.T) {
	binary, record := fakeBinary(t, "exit 0")
	repo := t.TempDir()

	ok, err := (&openspec.Validator{Binary: binary, Dir: repo}).Valid(context.Background(), "", "add-auth")

	if err != nil || !ok {
		t.Fatalf("valide %v, erreur %v", ok, err)
	}
	raw, _ := os.ReadFile(record)
	want := repo + "\nvalidate\nadd-auth\n--strict\n"
	if got := string(raw); got != want {
		t.Errorf("appel %q au lieu de %q", got, want)
	}
}

func TestAChangeThatFailsTheValidationIsInvalidWithoutError(t *testing.T) {
	binary, _ := fakeBinary(t, "echo 'Change is invalid'; exit 1")

	ok, err := (&openspec.Validator{Binary: binary}).Valid(context.Background(), "", "add-auth")

	if ok || err != nil {
		t.Fatalf("valide %v, erreur %v", ok, err)
	}
}

func TestACommandThatCannotRunOrEndsAbnormallyIsAnErrorWithItsCause(t *testing.T) {
	for name, v := range map[string]*openspec.Validator{
		"binaire absent": {Binary: filepath.Join(t.TempDir(), "absent")},
		"code 2":         func() *openspec.Validator { b, _ := fakeBinary(t, "exit 2"); return &openspec.Validator{Binary: b} }(),
		"délai dépassé": func() *openspec.Validator {
			b, _ := fakeBinary(t, "exec sleep 5")
			return &openspec.Validator{Binary: b, Timeout: 100 * time.Millisecond}
		}(),
	} {
		ok, err := v.Valid(context.Background(), "", "add-auth")

		var run *openspec.RunError
		if ok || !errors.As(err, &run) || run.Unwrap() == nil {
			t.Errorf("%s : valide %v, erreur %v", name, ok, err)
		}
	}
}

func TestANameThatCouldBeReadAsAnOptionNeverReachesTheCommand(t *testing.T) {
	binary, record := fakeBinary(t, "exit 0")

	for _, change := range []string{"", "--help", "-x", "a b", "../x", "UPPER"} {
		ok, err := (&openspec.Validator{Binary: binary}).Valid(context.Background(), "", change)

		if ok || err != nil {
			t.Errorf("%q : valide %v, erreur %v", change, ok, err)
		}
	}
	if _, err := os.Stat(record); err == nil {
		t.Error("la commande a été lancée avec un nom refusé")
	}
}
