package repoprep

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const image = "localhost:32000/nexus/nexus-runner-flow:20261201-1000-abcdef01"

// files is a repository at one commit: its files, and the directories they imply.
type files map[string]string

func (f files) File(path string) ([]byte, bool, error) {
	c, ok := f[path]
	return []byte(c), ok, nil
}

func (f files) Dir(path string) (bool, error) {
	for name := range f {
		if strings.HasPrefix(name, path+"/") {
			return true, nil
		}
	}
	return false, nil
}

func ready() files {
	return files{
		".awf/factory.json":                 `{"runtime": {"files": [".awf/stack.compose.yaml"], "image": "` + image + `"}}`,
		".awf/stack.compose.yaml":           "services: {}\n",
		"openspec/config.yaml":              "schema: spec-driven\n",
		"openspec/specs/auth/spec.md":       "# Auth\n",
		"openspec/changes/archive/.gitkeep": "",
		".gitignore":                        "node_modules/\n.awf/status/\n/.awf/workflow-packs\n",
		".awf/languages.yaml":               "go:\n  workflow: tdd-slice-go\n",
	}
}

func check(t *testing.T, r Result, id CheckID) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %s in %+v", id, r.Checks)
	return Check{}
}

func change(r Result, path string) (Change, bool) {
	for _, c := range r.Changes {
		if c.Path == path {
			return c, true
		}
	}
	return Change{}, false
}

func TestReadyRepositoryNeedsNothing(t *testing.T) {
	r, err := Plan(ready(), image)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Ready() || len(r.Changes) != 0 || len(r.Checks) != 5 {
		t.Fatalf("got %+v", r)
	}
}

func TestGoVariantOfTheCurrentImageIsCurrent(t *testing.T) {
	f := ready()
	f[".awf/factory.json"] = `{"runtime": {"files": [".awf/stack.compose.yaml"], "image": "localhost:32000/nexus/nexus-runner-flow-go:20261201-1000-abcdef01"}}`
	r, _ := Plan(f, image)
	if !check(t, r, RuntimeImage).OK {
		t.Fatalf("got %+v", r.Checks)
	}
}

func TestEmptyRepositoryGetsEveryFile(t *testing.T) {
	r, err := Plan(files{}, image)
	if err != nil {
		t.Fatal(err)
	}
	if r.Ready() {
		t.Fatal("an empty repository is not ready")
	}
	want := map[string]Action{
		".awf/factory.json": Create, ".awf/stack.compose.yaml": Create, "openspec/config.yaml": Create,
		"openspec/specs/.gitkeep": Create, "openspec/changes/archive/.gitkeep": Create, ".gitignore": Create,
		".awf/languages.yaml": Create,
	}
	if len(r.Changes) != len(want) {
		t.Fatalf("changes %+v", r.Changes)
	}
	for _, c := range r.Changes {
		if want[c.Path] != c.Action {
			t.Fatalf("%s: %s", c.Path, c.Action)
		}
	}
	// The planned files must give a ready repository.
	after := files{}
	for _, c := range r.Changes {
		after[c.Path] = string(c.Content)
	}
	if again, _ := Plan(after, image); !again.Ready() || len(again.Changes) != 0 {
		t.Fatalf("after the plan: %+v", again)
	}
	if c := check(t, r, FactoryRuntime); c.Problem != NoFactoryFile {
		t.Fatalf("got %+v", c)
	}
}

func TestStaleImageOnlyChangesTheImage(t *testing.T) {
	f := ready()
	f[".awf/factory.json"] = "{\n  \"e2e\": \"bash e2e.sh\",\n  \"runtime\": {\n    \"files\": [\".awf/stack.compose.yaml\"],\n    \"image\": \"localhost:32000/nexus/nexus-runner-flow-go:old\"\n  }\n}\n"
	r, _ := Plan(f, image)
	c := check(t, r, RuntimeImage)
	if c.OK || c.Problem != StaleImage || c.Value != "localhost:32000/nexus/nexus-runner-flow-go:old" {
		t.Fatalf("got %+v", c)
	}
	if !check(t, r, FactoryRuntime).OK {
		t.Fatal("the runtime is there")
	}
	u, ok := change(r, ".awf/factory.json")
	if !ok || u.Action != Update || u.Reason != ImageUpdated || len(r.Changes) != 1 {
		t.Fatalf("got %+v", r.Changes)
	}
	want := strings.Replace(f[".awf/factory.json"], "nexus-runner-flow-go:old", "nexus-runner-flow-go:20261201-1000-abcdef01", 1)
	if string(u.Content) != want {
		t.Fatalf("got\n%s\nwant\n%s", u.Content, want)
	}
}

func TestMissingImageIsAdded(t *testing.T) {
	f := ready()
	f[".awf/factory.json"] = "{\n  \"runtime\": {\n    \"files\": [\".awf/stack.compose.yaml\"]\n  }\n}\n"
	r, _ := Plan(f, image)
	if c := check(t, r, RuntimeImage); c.Problem != NoImage {
		t.Fatalf("got %+v", c)
	}
	u, _ := change(r, ".awf/factory.json")
	want := "{\n  \"runtime\": {\n    \"files\": [\".awf/stack.compose.yaml\"],\n    \"image\": \"" + image + "\"\n  }\n}\n"
	if string(u.Content) != want {
		t.Fatalf("got\n%s", u.Content)
	}
}

func TestFactoryWithoutRuntimeKeepsItsOtherKeys(t *testing.T) {
	f := ready()
	delete(f, ".awf/stack.compose.yaml")
	f[".awf/factory.json"] = "{\n  \"hexagons\": {\"web\": {\"root\": \"dashboard\"}},\n  \"e2e\": \"x\"\n}\n"
	r, _ := Plan(f, image)
	if c := check(t, r, FactoryRuntime); c.Problem != NoRuntime {
		t.Fatalf("got %+v", c)
	}
	u, _ := change(r, ".awf/factory.json")
	if u.Action != Update || u.Reason != RuntimeAdded {
		t.Fatalf("got %+v", u)
	}
	if !strings.HasPrefix(string(u.Content), "{\n  \"hexagons\": {\"web\": {\"root\": \"dashboard\"}},\n  \"e2e\": \"x\",\n  \"runtime\": {") {
		t.Fatalf("got\n%s", u.Content)
	}
	var doc struct {
		Hexagons map[string]any
		Runtime  struct {
			Files []string
			Image string
		}
	}
	if err := json.Unmarshal(u.Content, &doc); err != nil || doc.Hexagons == nil || doc.Runtime.Image != image || doc.Runtime.Files[0] != StackPath {
		t.Fatalf("%v %+v", err, doc)
	}
	if s, ok := change(r, StackPath); !ok || s.Action != Create {
		t.Fatalf("the stack is created: %+v", r.Changes)
	}
}

func TestRuntimeWithoutComposeFileGetsTheStack(t *testing.T) {
	f := ready()
	delete(f, ".awf/stack.compose.yaml")
	f[".awf/factory.json"] = `{"runtime": {"image": "x"}}`
	r, _ := Plan(f, image)
	if c := check(t, r, FactoryRuntime); c.Problem != NoComposeFiles {
		t.Fatalf("got %+v", c)
	}
	u, _ := change(r, ".awf/factory.json")
	after := ready()
	after[".awf/factory.json"] = string(u.Content)
	if again, _ := Plan(after, image); !again.Ready() {
		t.Fatalf("got %s", u.Content)
	}
}

func TestExistingStackFileIsReferencedNotReplaced(t *testing.T) {
	f := ready()
	delete(f, ".awf/factory.json")
	r, _ := Plan(f, image)
	if _, ok := change(r, StackPath); ok {
		t.Fatalf("the stack of the repository is kept: %+v", r.Changes)
	}
}

func TestBrokenFactoryIsLeftToAPerson(t *testing.T) {
	for name, content := range map[string]string{
		"invalid JSON":     `{"runtime": `,
		"files not a list": `{"runtime": {"files": ".awf/stack.compose.yaml"}}`,
		"not an object":    `null`,
		"missing file":     `{"runtime": {"files": ["compose.yaml"], "image": "` + image + `"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := ready()
			f[".awf/factory.json"] = content
			r, err := Plan(f, image)
			if err != nil {
				t.Fatal(err)
			}
			c := check(t, r, FactoryRuntime)
			if c.OK || !c.Manual() {
				t.Fatalf("got %+v", c)
			}
			if _, ok := change(r, ".awf/factory.json"); ok {
				t.Fatalf("a broken file is never rewritten: %+v", r.Changes)
			}
		})
	}
	f := ready()
	f[".awf/factory.json"] = `{"runtime": {"files": ["compose.yaml"], "image": "` + image + `"}}`
	r, _ := Plan(f, image)
	if c := check(t, r, FactoryRuntime); c.Problem != MissingStackFile || c.Value != "compose.yaml" {
		t.Fatalf("got %+v", c)
	}
}

func TestOpenSpecCreatesOnlyWhatLacks(t *testing.T) {
	f := ready()
	delete(f, "openspec/changes/archive/.gitkeep")
	f["openspec/config.yaml"] = "schema: custom\n"
	r, _ := Plan(f, image)
	c := check(t, r, OpenSpec)
	if c.OK || len(c.Missing) != 1 || c.Missing[0] != "openspec/changes/archive/" {
		t.Fatalf("got %+v", c)
	}
	if len(r.Changes) != 1 || r.Changes[0].Path != "openspec/changes/archive/.gitkeep" {
		t.Fatalf("got %+v", r.Changes)
	}
}

func TestGitignoreAppendsMissingLines(t *testing.T) {
	f := ready()
	f[".gitignore"] = "node_modules/\n/.awf/status/*"
	r, _ := Plan(f, image)
	c := check(t, r, Gitignore)
	if c.OK || len(c.Missing) != 1 || c.Missing[0] != "/.awf/workflow-packs/" {
		t.Fatalf("got %+v", c)
	}
	u, _ := change(r, ".gitignore")
	if u.Action != Update || string(u.Content) != "node_modules/\n/.awf/status/*\n/.awf/workflow-packs/\n" {
		t.Fatalf("got %q", u.Content)
	}
}

func TestReadFailureIsReturned(t *testing.T) {
	boom := errors.New("forge down")
	_, err := Plan(failing{boom}, image)
	if !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

func TestEmptyImageIsRefused(t *testing.T) {
	_, err := Plan(ready(), "")
	var unknown *RunnerImageUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("got %v", err)
	}
}

type failing struct{ err error }

func (f failing) File(string) ([]byte, bool, error) { return nil, false, f.err }
func (f failing) Dir(string) (bool, error)          { return false, f.err }

func TestMissingLanguageRegistryGetsTheFreeFamilies(t *testing.T) {
	f := ready()
	delete(f, LanguagesPath)
	r, _ := Plan(f, image)
	if c := check(t, r, Languages); c.OK || c.Problem != NoLanguages {
		t.Fatalf("got %+v", c)
	}
	c, ok := change(r, LanguagesPath)
	if !ok || c.Action != Create || c.Reason != LanguagesCreated || len(r.Changes) != 1 {
		t.Fatalf("got %+v", r.Changes)
	}
	for _, family := range []string{"\ndocs:\n  workflow: free-task\n", "\nstack:\n  workflow: free-task\n"} {
		if !strings.Contains(string(c.Content), family) {
			t.Fatalf("no %q in\n%s", family, c.Content)
		}
	}
}

func TestExistingLanguageRegistryIsNeverChanged(t *testing.T) {
	f := ready()
	f[LanguagesPath] = "# empty on purpose\n"
	r, _ := Plan(f, image)
	if !check(t, r, Languages).OK || len(r.Changes) != 0 {
		t.Fatalf("got %+v", r)
	}
}
