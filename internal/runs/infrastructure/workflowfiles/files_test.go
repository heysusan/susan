package workflowfiles_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/infrastructure/workflowfiles"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const ask = `name: ask
version: "1.0.0"
description: Pose une question
inputs:
  - name: reponse_1
    type: string
    default: "none"
states:
  initial: before
  orphan:
    type: step
    command: "true"
  done:
    type: terminal
  use:
    type: step
    command: echo ok
    on_success: done
  check:
    type: step
    command: "test x"
    on_success: use
    on_failure: before
  before:
    type: step
    command: echo avant
    on_success: check
`

func steps(def application.WorkflowDefinition) []string {
	var names []string
	for _, s := range def.Steps {
		names = append(names, s["name"].(string))
	}
	return names
}

func TestTheFirstDeclaredFolderThatHoldsTheFileWins(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	write(t, first, "ask.yaml", strings.Replace(ask, "Pose une question", "du premier", 1))
	write(t, second, "ask.yaml", strings.Replace(ask, "Pose une question", "du second", 1))
	write(t, second, "apply-change.yaml", ask)
	files := workflowfiles.New(first, second)

	def, err := files.Definition(context.Background(), "p", "ask")
	if err != nil || def.Description != "du premier" {
		t.Fatalf("ask: %q, %v, want the file of the first folder", def.Description, err)
	}
	if _, err := files.Definition(context.Background(), "p", "apply-change"); err != nil {
		t.Errorf("apply-change, which only the second folder holds: %v", err)
	}
	if !files.Known("ask") || !files.Known("apply-change") {
		t.Error("a workflow whose file exists is not known")
	}
}

func TestWithoutAFolderNothingIsKnown(t *testing.T) {
	files := workflowfiles.New()

	if files.Known("ask") {
		t.Error("a workflow is known without any folder")
	}
	_, err := files.Definition(context.Background(), "p", "ask")
	var missing *application.WorkflowNotFoundError
	if !errors.As(err, &missing) || missing.Project != "p" || missing.Workflow != "ask" {
		t.Errorf("error %v, want WorkflowNotFoundError for p/ask", err)
	}
}

func TestANameThatCouldLeaveTheFolderIsUnknownAndNoFileOutsideIsOpened(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "workflows")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, parent, "outside.yaml", ask) // one level above the declared folder
	write(t, dir, "a..b.yaml", ask)       // a file that exists, with a name the rule refuses
	files := workflowfiles.New(dir)

	for _, name := range []string{"../outside", "../../etc/passwd", "factory/apply-change", "a..b", "", ".hidden", "/abs"} {
		if files.Known(name) {
			t.Errorf("%q is known", name)
		}
		_, err := files.Definition(context.Background(), "p", name)
		var missing *application.WorkflowNotFoundError
		if !errors.As(err, &missing) {
			t.Errorf("%q: error %v, want WorkflowNotFoundError", name, err)
		}
	}
}

func TestTheStepsFollowTheFlowAndTheUnreachedOnesComeLast(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "ask.yaml", ask)

	def, err := workflowfiles.New(dir).Definition(context.Background(), "p", "ask")

	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"before", "check", "use", "done", "orphan"}; !reflect.DeepEqual(steps(def), want) {
		t.Errorf("steps %v, want %v", steps(def), want)
	}
	if def.Name != "ask" || def.Version != "1.0.0" || def.Initial != "before" || len(def.Inputs) != 1 || def.Inputs[0]["name"] != "reponse_1" {
		t.Errorf("definition %+v", def)
	}
	if def.Steps[0]["type"] != "step" || def.Steps[0]["command"] != "echo avant" || def.Steps[0]["on_success"] != "check" {
		t.Errorf("first step %v keeps the fields of the author", def.Steps[0])
	}
	if def.RetrievedAt.IsZero() {
		t.Error("the time of the reading is not set")
	}
}

const private = `name: private
version: "1.0.0"
env:
  DB_URL: postgres://u:p@h/db
hooks:
  pre: echo start
inputs:
  - name: api_token
    type: string
    default: "s3cr3t"
  - name: change
    type: string
    default: "x"
states:
  initial: call
  call:
    type: operation
    operation: http.request
    dir: /home/someone/secret-place
    env:
      TOKEN: abc
    inputs:
      url: https://x.example
      token: abc
      headers:
        Authorization: Bearer abc
        X-Api-Key: k
    on_success: done
  done:
    type: terminal
`

func TestWhatMustStayPrivateNeverLeavesTheAdapter(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "private.yaml", private)

	def, err := workflowfiles.New(dir).Definition(context.Background(), "p", "private")

	if err != nil {
		t.Fatal(err)
	}
	call := def.Steps[0]
	for _, field := range []string{"env", "dir", "hooks"} {
		if _, ok := call[field]; ok {
			t.Errorf("the step still holds %q", field)
		}
	}
	if want := []string{"dir", "env", "hooks"}; !reflect.DeepEqual(def.OmittedFields, want) {
		t.Errorf("omitted %v, want %v", def.OmittedFields, want)
	}
	in, _ := call["inputs"].(map[string]any)
	if in["token"] != application.Masked || in["url"] != "https://x.example" {
		t.Errorf("inputs %v: the token must be masked and the url kept", in)
	}
	if headers, _ := in["headers"].(map[string]any); headers["X-Api-Key"] != application.Masked || headers["Authorization"] != "Bearer abc" {
		t.Errorf("headers %v: the key must be masked, Authorization is not a secret name", headers)
	}
	if def.Inputs[0]["default"] != application.Masked || def.Inputs[1]["default"] != "x" {
		t.Errorf("inputs %v: the default of a secret input must be masked", def.Inputs)
	}
}

func TestAFileThatIsNotAWorkflowIsASourceFailureThatNamesNeitherThePathNorTheContent(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "broken.yaml", "key: [unclosed\nCONTENU-SENSIBLE: oui\n")
	write(t, dir, "empty.yaml", "name: empty\nstates:\n  initial: ghost\n")
	files := workflowfiles.New(dir)

	for _, name := range []string{"broken", "empty"} {
		_, err := files.Definition(context.Background(), "p", name)
		var down *application.WorkflowSourceUnavailableError
		if !errors.As(err, &down) || down.Project != "p" {
			t.Fatalf("%s: error %v, want WorkflowSourceUnavailableError", name, err)
		}
		for _, leak := range []string{dir, "CONTENU-SENSIBLE", "unclosed", ".yaml"} {
			if strings.Contains(err.Error(), leak) || strings.Contains(down.Error(), leak) {
				t.Errorf("%s: the message %q cites %q", name, err.Error(), leak)
			}
		}
		if down.Cause == nil {
			t.Errorf("%s: the cause is lost", name)
		}
	}
}

func TestAFileThatDisappearsMakesTheWorkflowUnknownAgain(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "ask.yaml", ask)
	files := workflowfiles.New(dir)
	if !files.Known("ask") {
		t.Fatal("not known with its file")
	}

	if err := os.Remove(filepath.Join(dir, "ask.yaml")); err != nil {
		t.Fatal(err)
	}

	if files.Known("ask") {
		t.Error("still known after the file disappeared")
	}
}

// A run of a pack names its workflow "<pack>/<name>", as awf does: the file is <folder>/<pack>/workflows/<name>.yaml, the
// layout of an awf pack. Neither part may leave the folder.
func TestAWorkflowOfAPackIsReadFromTheFolderOfThePack(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "openspec-tdd", "workflows"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "openspec-tdd", "workflows"), "flow-apply.yaml", ask)
	files := workflowfiles.New(root)
	if _, err := files.Definition(context.Background(), "p", "openspec-tdd/flow-apply"); err != nil {
		t.Fatalf("openspec-tdd/flow-apply: %v", err)
	}
	if !files.Known("openspec-tdd/flow-apply") {
		t.Error("the workflow of the pack is not known")
	}
	for _, name := range []string{"../openspec-tdd/flow-apply", "openspec-tdd/../x", "a/b/c", "/flow-apply", "openspec-tdd/"} {
		if files.Known(name) {
			t.Errorf("%q is known", name)
		}
		var notFound *application.WorkflowNotFoundError
		if _, err := files.Definition(context.Background(), "p", name); !errors.As(err, &notFound) {
			t.Errorf("%q: %v, want *WorkflowNotFoundError", name, err)
		}
	}
}
