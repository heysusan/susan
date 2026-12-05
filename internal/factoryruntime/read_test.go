package factoryruntime

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

// files is a callback that serves the given contents and records the names it is asked for.
type files struct {
	contents map[string]string
	asked    []string
}

func (f *files) file(name string) ([]byte, bool, error) {
	f.asked = append(f.asked, name)
	content, found := f.contents[name]
	return []byte(content), found, nil
}

// forgeDownError stands for a failure of the source the callback reads from.
type forgeDownError struct{}

func (forgeDownError) Error() string { return "The forge does not answer." }

func readError(t *testing.T, err error, problem Problem) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("Read() error = %v, want a factoryruntime.Error", err)
	}
	if e.Problem != problem {
		t.Fatalf("Problem = %q, want %q", e.Problem, problem)
	}
	return e
}

func TestTheListedFilesAreReadOnceInOrderByTheirCleanName(t *testing.T) {
	source := &files{contents: map[string]string{
		"compose.yaml":    "services: {}",
		"docker/ci.yaml":  "services: {ci: {}}",
		"docker/php/.env": "A=1",
	}}
	factory := `{"runtime": {
		"files": ["compose.yaml", "./docker/ci.yaml", "compose.yaml"],
		"include": ["docker/php/../php/.env", "./docker/ci.yaml"]
	}}`

	stack, err := Read([]byte(factory), source.file)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if want := []string{"compose.yaml", "docker/ci.yaml", "docker/php/.env"}; !reflect.DeepEqual(source.asked, want) {
		t.Errorf("asked = %q, want %q", source.asked, want)
	}
	if want := []string{"compose.yaml", "./docker/ci.yaml", "compose.yaml"}; !reflect.DeepEqual(stack.Compose, want) {
		t.Errorf("Compose = %q, want %q", stack.Compose, want)
	}
	if want := []string{"docker/php/../php/.env", "./docker/ci.yaml"}; !reflect.DeepEqual(stack.Include, want) {
		t.Errorf("Include = %q, want %q", stack.Include, want)
	}
	want := map[string]string{
		"compose.yaml":           "services: {}",
		"./docker/ci.yaml":       "services: {ci: {}}",
		"docker/php/../php/.env": "A=1",
	}
	if !reflect.DeepEqual(stack.Files, want) {
		t.Errorf("Files = %q, want %q", stack.Files, want)
	}
}

func TestProfilesAllowRootAndImageAreTakenFromTheRuntimeSection(t *testing.T) {
	source := &files{contents: map[string]string{"compose.yaml": "services: {}"}}
	factory, _ := json.Marshal(map[string]any{"runtime": map[string]any{
		"files": []string{"compose.yaml"}, "profiles": []string{"ci", "debug"}, "allow_root": []string{"tools"},
		"image": "registry.nexus.kube.home/susan/agent:1",
	}})

	stack, err := Read(factory, source.file)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if want := []string{"ci", "debug"}; !reflect.DeepEqual(stack.Profiles, want) {
		t.Errorf("Profiles = %q, want %q", stack.Profiles, want)
	}
	if want := []string{"tools"}; !reflect.DeepEqual(stack.AllowRoot, want) {
		t.Errorf("AllowRoot = %q, want %q", stack.AllowRoot, want)
	}
	if want := "registry.nexus.kube.home/susan/agent:1"; stack.Image != want {
		t.Errorf("Image = %q, want %q", stack.Image, want)
	}
}

func TestInvalidJSONIsAnErrorThatCarriesTheCause(t *testing.T) {
	source := &files{}

	_, err := Read([]byte(`{"runtime": `), source.file)

	e := readError(t, err, InvalidJSON)
	var syntax *json.SyntaxError
	if !errors.As(e, &syntax) {
		t.Errorf("Err = %v, want the json.SyntaxError chained", e.Err)
	}
	if len(source.asked) != 0 {
		t.Errorf("asked = %q, want no file read", source.asked)
	}
}

func TestAFactoryWithoutRuntimeSectionIsNoRuntime(t *testing.T) {
	source := &files{}

	_, err := Read([]byte(`{"workflows": {}}`), source.file)

	readError(t, err, NoRuntime)
}

func TestAnImageWithoutFilesIsAnError(t *testing.T) {
	source := &files{}

	_, err := Read([]byte(`{"runtime": {"image": "registry.nexus.kube.home/susan/agent:1"}}`), source.file)

	readError(t, err, ImageWithoutFiles)
	if len(source.asked) != 0 {
		t.Errorf("asked = %q, want no file read", source.asked)
	}
}

func TestEmptyFilesWithoutImageIsAStackWithoutComposeAndNoRead(t *testing.T) {
	called := false
	file := func(string) ([]byte, bool, error) {
		called = true
		return nil, false, nil
	}

	stack, err := Read([]byte(`{"runtime": {"files": [], "include": ["docker/.env"], "profiles": ["ci"]}}`), file)
	if err != nil {
		t.Fatalf("Read() error = %v, want none", err)
	}
	if len(stack.Compose) != 0 {
		t.Errorf("Compose = %q, want none", stack.Compose)
	}
	if called {
		t.Error("the callback was called, want no file read")
	}
}

func TestAListedFileThatIsNotFoundIsMissingFileWithItsName(t *testing.T) {
	source := &files{contents: map[string]string{"compose.yaml": "services: {}"}}

	_, err := Read([]byte(`{"runtime": {"files": ["compose.yaml"], "include": ["./docker/.env"]}}`), source.file)

	e := readError(t, err, MissingFile)
	if e.File != "./docker/.env" {
		t.Errorf("File = %q, want %q", e.File, "./docker/.env")
	}
}

func TestAnErrorOfTheCallbackIsReturnedAsIs(t *testing.T) {
	down := forgeDownError{}
	file := func(string) ([]byte, bool, error) { return nil, false, down }

	_, err := Read([]byte(`{"runtime": {"files": ["compose.yaml"]}}`), file)

	if err != error(down) {
		t.Errorf("Read() error = %#v, want the error of the callback as is", err)
	}
}
