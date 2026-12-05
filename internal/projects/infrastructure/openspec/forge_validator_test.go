package openspec_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/openspec"
)

// fakeForge holds the files of each repository at one commit, the head of each branch, and the refs it was read at.
type fakeForge struct {
	heads map[string]string            // "repository branch" -> commit
	files map[string]map[string]string // commit -> path -> content
	err   error                        // returned by every read when set

	mu   sync.Mutex
	refs []string // the ref of every File and Tree call
}

func (f *fakeForge) Commit(_ context.Context, repository, branch string) (string, bool, error) {
	if f.err != nil {
		return "", false, f.err
	}
	sha, ok := f.heads[repository+" "+branch]
	return sha, ok, nil
}

func (f *fakeForge) File(_ context.Context, _, ref, path string) ([]byte, bool, error) {
	f.mu.Lock()
	f.refs = append(f.refs, ref)
	f.mu.Unlock()
	content, ok := f.files[ref][path]
	return []byte(content), ok, nil
}

func (f *fakeForge) Tree(_ context.Context, _, ref, dir string) ([]string, bool, error) {
	f.mu.Lock()
	f.refs = append(f.refs, ref)
	f.mu.Unlock()
	var paths []string
	for path := range f.files[ref] {
		if strings.HasPrefix(path, dir+"/") {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths, len(paths) > 0, nil
}

// acmeWeb is acme/web with main at c1: the change add-auth with a delta of auth, the specs auth and billing, another change.
func acmeWeb() *fakeForge {
	return &fakeForge{
		heads: map[string]string{"acme/web main": "c1"},
		files: map[string]map[string]string{"c1": {
			"openspec/config.yaml":                             "schema: spec-driven\n",
			"openspec/changes/add-auth/.openspec.yaml":         "schema: spec-driven\n",
			"openspec/changes/add-auth/proposal.md":            "## Why\n",
			"openspec/changes/add-auth/specs/auth/spec.md":     "## ADDED Requirements\n",
			"openspec/changes/add-auth/specs/billing/notes.md": "x\n",
			"openspec/changes/other/proposal.md":               "x\n",
			"openspec/specs/auth/spec.md":                      "# auth\n",
			"openspec/specs/search/spec.md":                    "# search\n",
			"README.md":                                        "x\n",
		}},
	}
}

// treeBinary is a fake openspec that records its directory, its arguments and every file under its directory, then runs body.
func treeBinary(t *testing.T, body string) (binary, record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	binary = filepath.Join(dir, "openspec")
	script := "#!/usr/bin/env bash\n{ printf '%s\\n' \"$PWD\" \"$@\"; find . -type f | sort; } > " + record + "\n" + body + "\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binary, record
}

func TestTheChangeIsValidatedOnTheFilesOfItsRepositoryAtTheHeadOfTheBranch(t *testing.T) {
	binary, record := treeBinary(t, "exit 0")
	forge := acmeWeb()

	ok, err := (&openspec.ForgeValidator{Files: forge, Branch: "main", Binary: binary}).Valid(context.Background(), "acme/web", "add-auth")

	if err != nil || !ok {
		t.Fatalf("valid %v, error %v", ok, err)
	}
	raw, _ := os.ReadFile(record)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := []string{"validate", "add-auth", "--strict",
		"./openspec/changes/add-auth/.openspec.yaml",
		"./openspec/changes/add-auth/proposal.md",
		"./openspec/changes/add-auth/specs/auth/spec.md",
		"./openspec/changes/add-auth/specs/billing/notes.md",
		"./openspec/config.yaml",
		"./openspec/specs/auth/spec.md",
	}
	if !slices.Equal(lines[1:], want) {
		t.Errorf("call and tree %q, want %q", lines[1:], want)
	}
	if _, err := os.Stat(lines[0]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder of the validation %s is left behind: %v", lines[0], err)
	}
	for _, ref := range forge.refs {
		if ref != "c1" {
			t.Errorf("a file is read at %q, want the head commit c1", ref)
		}
	}
}

func TestAChangeThatFailsOrIsMissingOnTheForgeIsInvalidWithoutError(t *testing.T) {
	t.Run("the command exits with 1", func(t *testing.T) {
		binary, _ := treeBinary(t, "exit 1")

		ok, err := (&openspec.ForgeValidator{Files: acmeWeb(), Branch: "main", Binary: binary}).Valid(context.Background(), "acme/web", "add-auth")

		if ok || err != nil {
			t.Fatalf("valid %v, error %v", ok, err)
		}
	})
	t.Run("the change is not on the branch: the command does not run", func(t *testing.T) {
		binary, record := treeBinary(t, "exit 0")

		ok, err := (&openspec.ForgeValidator{Files: acmeWeb(), Branch: "main", Binary: binary}).Valid(context.Background(), "acme/web", "add-billing")

		if ok || err != nil {
			t.Fatalf("valid %v, error %v", ok, err)
		}
		if _, err := os.Stat(record); err == nil {
			t.Error("the command ran for a change the forge does not hold")
		}
	})
}

func TestARepositoryThatIsMissingOrLacksTheBranchIsAChangeRepositoryNotFoundError(t *testing.T) {
	for name, repository := range map[string]string{"no repository": "", "a repository the forge does not show": "acme/gone"} {
		t.Run(name, func(t *testing.T) {
			binary, record := treeBinary(t, "exit 0")

			ok, err := (&openspec.ForgeValidator{Files: acmeWeb(), Branch: "main", Binary: binary}).Valid(context.Background(), repository, "add-auth")

			var missing *application.ChangeRepositoryNotFoundError
			if ok || !errors.As(err, &missing) || missing.Repository != repository || missing.Branch != "main" {
				t.Fatalf("valid %v, error %v", ok, err)
			}
			if _, err := os.Stat(record); err == nil {
				t.Error("the command ran without a repository")
			}
		})
	}
}

func TestTheBranchIsMainWhenUnset(t *testing.T) {
	binary, _ := treeBinary(t, "exit 0")

	ok, err := (&openspec.ForgeValidator{Files: acmeWeb(), Binary: binary}).Valid(context.Background(), "acme/web", "add-auth")

	if err != nil || !ok {
		t.Fatalf("valid %v, error %v", ok, err)
	}
}

func TestAForgeThatCannotBeReadIsAForgeReadErrorWithItsCause(t *testing.T) {
	binary, _ := treeBinary(t, "exit 0")
	cause := errors.New("connection refused")
	forge := acmeWeb()
	forge.err = cause

	ok, err := (&openspec.ForgeValidator{Files: forge, Branch: "main", Binary: binary}).Valid(context.Background(), "acme/web", "add-auth")

	var read *openspec.ForgeReadError
	if ok || !errors.As(err, &read) || read.Repository != "acme/web" || !errors.Is(err, cause) {
		t.Fatalf("valid %v, error %v", ok, err)
	}
}

func TestAPathOfTheForgeOutsideTheChangeNeverReachesTheDisk(t *testing.T) {
	for _, path := range []string{
		"openspec/changes/add-auth/../../../escape.md",
		"openspec/changes/add-auth/specs/../../../../escape.md",
		"openspec/changes/add-auth//x.md",
		"openspec/changes/add-auth/specs/a\\b/spec.md",
	} {
		t.Run(path, func(t *testing.T) {
			binary, record := treeBinary(t, "exit 0")
			forge := acmeWeb()
			forge.files["c1"][path] = "x\n"

			ok, err := (&openspec.ForgeValidator{Files: forge, Branch: "main", Binary: binary}).Valid(context.Background(), "acme/web", "add-auth")

			var unsafe *openspec.UnsafePathError
			if ok || !errors.As(err, &unsafe) || unsafe.Path != path {
				t.Fatalf("valid %v, error %v", ok, err)
			}
			if _, err := os.Stat(record); err == nil {
				t.Error("the command ran with a path outside the change")
			}
		})
	}
}

func TestANameThatCouldBeReadAsAnOptionNeverReachesTheForge(t *testing.T) {
	forge := acmeWeb()
	forge.err = errors.New("not called")

	for _, change := range []string{"", "--help", "a b", "../x", "UPPER"} {
		ok, err := (&openspec.ForgeValidator{Files: forge, Branch: "main"}).Valid(context.Background(), "acme/web", change)

		if ok || err != nil {
			t.Errorf("%q : valid %v, error %v", change, ok, err)
		}
	}
}

// The real openspec command, when it is installed: a change read from the forge passes or fails as in a working copy.
func TestTheRealCommandValidatesTheFilesReadFromTheForge(t *testing.T) {
	if _, err := exec.LookPath("openspec"); err != nil {
		t.Skip("openspec is not installed")
	}
	files := map[string]string{
		"openspec/changes/add-auth/proposal.md": "## Why\n\nUsers need to sign in before they reach their data, and the service has no sign-in yet.\n\n" +
			"## What Changes\n\n- Add a sign-in with a password.\n",
		"openspec/changes/add-auth/specs/auth/spec.md": "## ADDED Requirements\n\n### Requirement: Sign-in\n" +
			"The service SHALL ask for a password before it shows the data of a user.\n\n#### Scenario: Wrong password\n" +
			"- **WHEN** a user gives a wrong password\n- **THEN** the service shows no data\n",
		"openspec/changes/no-delta/proposal.md": "nothing\n",
	}
	forge := &fakeForge{heads: map[string]string{"acme/web main": "c1"}, files: map[string]map[string]string{"c1": files}}
	v := &openspec.ForgeValidator{Files: forge, Branch: "main"}

	if ok, err := v.Valid(context.Background(), "acme/web", "add-auth"); err != nil || !ok {
		t.Errorf("add-auth: valid %v, error %v", ok, err)
	}
	if ok, err := v.Valid(context.Background(), "acme/web", "no-delta"); err != nil || ok {
		t.Errorf("no-delta: valid %v, error %v", ok, err)
	}
}
