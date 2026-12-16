package wiring_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/factoryruntime"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
)

type fakeFiles struct {
	head    map[string]string            // "repository@branch" -> commit
	files   map[string]map[string]string // commit -> path -> content
	read    []string
	commits int
	headErr error
	fileErr error
	errOn   string // the path whose read fails with fileErr; empty: every path
}

// directory is the directory of projects in memory, loaded: project -> repository.
type directory map[string]string

func (directory) Loaded() bool { return true }

// unloaded is a directory that has not read the projects yet, as right after a restart.
type unloaded struct{}

func (unloaded) Repository(string) (string, bool) { return "", false }
func (unloaded) Loaded() bool                     { return false }

func (d directory) Repository(project string) (string, bool) {
	repository, ok := d[project]
	return repository, ok
}

func (f *fakeFiles) Commit(_ context.Context, repository, branch string) (string, bool, error) {
	f.commits++
	if f.headErr != nil {
		return "", false, f.headErr
	}
	sha, ok := f.head[repository+"@"+branch]
	return sha, ok, nil
}

func (f *fakeFiles) File(_ context.Context, repository, ref, path string) ([]byte, bool, error) {
	f.read = append(f.read, ref+":"+path)
	if f.fileErr != nil && (f.errOn == "" || f.errOn == path) {
		return nil, false, f.fileErr
	}
	content, ok := f.files[ref][path]
	return []byte(content), ok, nil
}

func (f *fakeFiles) CloneURL(repository string) string {
	return "https://forge.test/" + repository + ".git"
}

func parkFiles() *fakeFiles {
	return &fakeFiles{
		head: map[string]string{"gplanchat/park@main": "ab12cd3", "gplanchat/park@trunk": "ee99"},
		files: map[string]map[string]string{"ab12cd3": {
			".awf/factory.json": `{"runtime":{"files":["compose.yaml","compose.ci.yaml"],"include":[".env"],"profiles":["ci"],"allow_root":["db"],"image":"localhost:32000/park/runner-php:3"}}`,
			"compose.yaml":      "services: {}",
			"compose.ci.yaml":   "services: {}",
			".env":              "A=1",
		}, "ee99": {".awf/factory.json": `{"runtime":{"files":["compose.yaml"]}}`, "compose.yaml": "services: {}"}},
	}
}

func TestTheStackIsReadAtTheCommitOfTheRunWithItsFiles(t *testing.T) {
	forge := parkFiles()
	stack, err := wiring.StackReader{Files: forge, Directory: directory{"other": "gplanchat/other", "park": "gplanchat/park"}}.Stack(context.Background(), "park")
	if err != nil || stack == nil {
		t.Fatalf("stack = %v, err = %v", stack, err)
	}
	if stack.Repository.Ref != "ab12cd3" || stack.Repository.URL != "https://forge.test/gplanchat/park.git" {
		t.Errorf("repository = %+v, want the commit that the files were read at", stack.Repository)
	}
	if len(stack.Compose) != 2 || stack.Compose[1] != "compose.ci.yaml" || stack.Profiles[0] != "ci" || stack.AllowRoot[0] != "db" || stack.Image != "localhost:32000/park/runner-php:3" {
		t.Errorf("stack = %+v", stack)
	}
	if len(stack.Files) != 3 || stack.Files[".env"] != "A=1" {
		t.Errorf("files = %v, want the two Compose files and the included .env", stack.Files)
	}
	for _, read := range forge.read {
		if read[:8] != "ab12cd3:" {
			t.Errorf("%s was read at another ref than the commit of the run", read)
		}
	}
}

// Spec branch-merge « Merge check run in the project image »: the stack of a verification is read at the commit of its base,
// with no read of a branch head, and the run clones that commit whatever branch the reader follows.
func TestStackAt(t *testing.T) {
	forge := parkFiles()
	reader := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}, Branch: "trunk"}

	stack, err := reader.StackAt(context.Background(), "park", "ab12cd3")

	if err != nil || stack == nil {
		t.Fatalf("stack = %v, err = %v", stack, err)
	}
	if forge.commits != 0 {
		t.Errorf("Commit called %d times, want none: the commit is given", forge.commits)
	}
	if stack.Repository.Ref != "ab12cd3" || stack.Repository.URL != "https://forge.test/gplanchat/park.git" {
		t.Errorf("repository = %+v, want the given commit, not the head of trunk", stack.Repository)
	}
	if stack.Image != "localhost:32000/park/runner-php:3" || len(stack.Compose) != 2 || stack.Files[".env"] != "A=1" {
		t.Errorf("stack = %+v, want the runtime of the given commit", stack)
	}
	for _, read := range forge.read {
		if !strings.HasPrefix(read, "ab12cd3:") {
			t.Errorf("%s was read at another ref than the given commit", read)
		}
	}
}

func TestAProjectWithoutRepositoryHasNoStack(t *testing.T) {
	reader := wiring.StackReader{Files: parkFiles(), Directory: directory{"park": "gplanchat/park"}}
	if stack, err := reader.Stack(context.Background(), "unknown"); stack != nil || err != nil {
		t.Errorf("a project of no repository: stack = %v, err = %v", stack, err)
	}
}

func TestARunIsRefusedWhileTheDirectoryOfProjectsIsNotLoaded(t *testing.T) {
	forge := parkFiles()
	stack, err := wiring.StackReader{Files: forge, Directory: unloaded{}}.Stack(context.Background(), "park")
	var notLoaded *wiring.ProjectDirectoryNotLoadedError
	if stack != nil || !errors.As(err, &notLoaded) || notLoaded.Project != "park" {
		t.Fatalf("stack = %v, err = %v, want a ProjectDirectoryNotLoadedError", stack, err)
	}
	refusal(t, err, "project_directory_not_loaded")
	if forge.commits != 0 {
		t.Errorf("the forge received %d commit reads, want none", forge.commits)
	}
}

// refusal asserts that err carries a refusal for the person with the code want, and a French title and hint.
func refusal(t *testing.T, err error, want string) {
	t.Helper()
	var refused projapp.OperatorRefusal
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want a refusal with the code %s", err, want)
	}
	code, title, hint := refused.Refusal()
	if code != want || title == "" || hint == "" {
		t.Errorf("refusal = %q, %q, %q; want the code %s with a title and a hint", code, title, hint, want)
	}
}

// A run of a project with a repository never starts without its clone: a factory without runtime section is refused.
func TestAFactoryWithoutRuntimeIsRefusedNotStartedWithoutClone(t *testing.T) {
	cases := map[string]struct {
		edit    func(files map[string]string)
		problem wiring.FactoryProblem
	}{
		"no factory.json":     {func(f map[string]string) { delete(f, ".awf/factory.json") }, wiring.NoFactoryFile},
		"no runtime section":  {func(f map[string]string) { f[".awf/factory.json"] = `{"requests":{}}` }, wiring.NoRuntimeSection},
		"empty runtime files": {func(f map[string]string) { f[".awf/factory.json"] = `{"runtime":{"files":[]}}` }, wiring.NoComposeFiles},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			forge := parkFiles()
			c.edit(forge.files["ab12cd3"])
			stack, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
			var missing *wiring.FactoryRuntimeMissingError
			if stack != nil || !errors.As(err, &missing) {
				t.Fatalf("stack = %v, err = %v, want a FactoryRuntimeMissingError", stack, err)
			}
			if missing.Repository != "gplanchat/park" || missing.Problem != c.problem {
				t.Errorf("error = %+v", missing)
			}
			refusal(t, err, "factory_runtime_missing")
		})
	}
}

// A branch the forge answers 404 for is a repository the account of the dashboard cannot read, or a branch that does not exist.
func TestABranchTheForgeDoesNotShowIsRefused(t *testing.T) {
	forge := parkFiles()
	delete(forge.head, "gplanchat/park@main")
	stack, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var unreadable *wiring.RepositoryUnreadableError
	if stack != nil || !errors.As(err, &unreadable) {
		t.Fatalf("stack = %v, err = %v, want a RepositoryUnreadableError", stack, err)
	}
	if unreadable.Repository != "gplanchat/park" || unreadable.Branch != "main" {
		t.Errorf("error = %+v", unreadable)
	}
	refusal(t, err, "repository_unreadable")
}

func TestAForgeThatDeniesTheAccountIsRefusedWithTheCause(t *testing.T) {
	for _, status := range []int{401, 403} {
		cause := &forgejo.StatusError{Status: status}
		forge := parkFiles()
		forge.headErr = cause
		_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
		var denied *wiring.ForgeAccessDeniedError
		if !errors.As(err, &denied) || denied.Repository != "gplanchat/park" || denied.Status != status || !errors.Is(err, cause) {
			t.Fatalf("status %d: err = %v, want a ForgeAccessDeniedError chaining the cause", status, err)
		}
		refusal(t, err, "forge_access_denied")
	}
	forge := parkFiles()
	cause := &forgejo.StatusError{Status: 403}
	forge.fileErr = cause
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var denied *wiring.ForgeAccessDeniedError
	if !errors.As(err, &denied) || !errors.Is(err, cause) {
		t.Fatalf("file read: err = %v, want a ForgeAccessDeniedError chaining the cause", err)
	}
	forge.errOn = "compose.ci.yaml"
	_, err = wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	if !errors.As(err, &denied) || !errors.Is(err, cause) {
		t.Fatalf("read of a listed file: err = %v, want a ForgeAccessDeniedError chaining the cause", err)
	}
}

func TestAFileTooLargeIsRefusedWithItsOwnCode(t *testing.T) {
	forge := parkFiles()
	cause := &forgejo.FileTooLargeError{Path: "compose.ci.yaml"}
	forge.fileErr, forge.errOn = cause, "compose.ci.yaml"
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var large *wiring.StackFileTooLargeError
	if !errors.As(err, &large) || large.Repository != "gplanchat/park" || large.File != "compose.ci.yaml" || !errors.Is(err, cause) {
		t.Fatalf("err = %v, want a StackFileTooLargeError chaining the cause", err)
	}
	refusal(t, err, "factory_runtime_file_too_large")
}

func TestAForgeThatDoesNotAnswerIsRefusedWithTheCause(t *testing.T) {
	forge := parkFiles()
	cause := errors.New("connection refused")
	forge.headErr = cause
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var down *wiring.ForgeUnreachableError
	if !errors.As(err, &down) || down.Repository != "gplanchat/park" || !errors.Is(err, cause) {
		t.Fatalf("err = %v, want a ForgeUnreachableError chaining the cause", err)
	}
	refusal(t, err, "forge_unreachable")
}

func TestTheErrorsOfTheRuntimeSectionAreRefusalsForThePerson(t *testing.T) {
	forge := parkFiles()
	delete(forge.files["ab12cd3"], "compose.ci.yaml")
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	refusal(t, err, "factory_runtime_file_missing")

	forge = parkFiles()
	forge.files["ab12cd3"][".awf/factory.json"] = `{"runtime":`
	_, err = wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	refusal(t, err, "factory_runtime_invalid")

	forge = parkFiles()
	forge.files["ab12cd3"][".awf/factory.json"] = `{"runtime":{"image":"localhost:32000/park/runner-php:3"}}`
	_, err = wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	refusal(t, err, "factory_runtime_image_without_files")
}

func TestTheBranchOfTheStackIsConfigurable(t *testing.T) {
	stack, err := wiring.StackReader{Files: parkFiles(), Directory: directory{"park": "gplanchat/park"}, Branch: "trunk"}.Stack(context.Background(), "park")
	if err != nil || stack == nil || stack.Repository.Ref != "ee99" {
		t.Fatalf("stack = %+v, err = %v", stack, err)
	}
}

func TestAListedFileThatIsNotInTheRepositoryIsAnError(t *testing.T) {
	forge := parkFiles()
	delete(forge.files["ab12cd3"], "compose.ci.yaml")
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var missing *wiring.MissingStackFileError
	if !errors.As(err, &missing) || missing.File != "compose.ci.yaml" {
		t.Fatalf("err = %v, want the missing file named", err)
	}
}

func TestARuntimeSectionThatIsNotJSONCarriesTheCause(t *testing.T) {
	forge := parkFiles()
	forge.files["ab12cd3"][".awf/factory.json"] = `{"runtime":`
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var invalid *wiring.InvalidRuntimeError
	if !errors.As(err, &invalid) || errors.Unwrap(err) == nil {
		t.Fatalf("err = %v", err)
	}
}

type fixedStack struct {
	stack *wiring.Stack
	err   error
	calls *[]string // nil: calls are not recorded
}

func (f fixedStack) Stack(context.Context, string) (*wiring.Stack, error) {
	f.record("stack")
	return f.stack, f.err
}

func (f fixedStack) StackAt(_ context.Context, _, ref string) (*wiring.Stack, error) {
	f.record("stack at " + ref)
	return f.stack, f.err
}

func (f fixedStack) record(call string) {
	if f.calls != nil {
		*f.calls = append(*f.calls, call)
	}
}

func TestTheStarterSendsTheStackOfTheProjectWithTheRun(t *testing.T) {
	op := newOp()
	stack := &wiring.Stack{Compose: []string{"compose.yaml"}, Repository: wiring.StackRepository{URL: "u", Ref: "r"}}
	_, err := wiring.Starter{Op: op, Stacks: fixedStack{stack: stack}}.Start(context.Background(), projapp.StartSpec{Project: "park", Workflow: "w"})
	if err != nil || len(op.submitted) != 1 || op.submitted[0].Stack != stack {
		t.Fatalf("err = %v, submitted = %+v", err, op.submitted)
	}
}

func TestARunIsNotStartedWhenItsStackCannotBeRead(t *testing.T) {
	op := newOp()
	cause := errors.New("forge down")
	_, err := wiring.Starter{Op: op, Stacks: fixedStack{err: cause}}.Start(context.Background(), projapp.StartSpec{Project: "park", Workflow: "w"})
	if !errors.Is(err, cause) || len(op.submitted) != 0 {
		t.Fatalf("err = %v, submitted = %d: a run without its services must not start", err, len(op.submitted))
	}
}

// Avertissements, jamais d'échec silencieux : une image déclarée sans stack serait ignorée.
func TestAnImageWithoutComposeFilesIsAnErrorNotIgnored(t *testing.T) {
	forge := &fakeFiles{
		head:  map[string]string{"gplanchat/park@main": "ab12cd3"},
		files: map[string]map[string]string{"ab12cd3": {".awf/factory.json": `{"runtime":{"image":"localhost:32000/park/runner-php:3"}}`}},
	}
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var alone *wiring.ImageWithoutStackError
	if !errors.As(err, &alone) || alone.Repository != "gplanchat/park" {
		t.Fatalf("err = %v", err)
	}
}

func TestAMissingStackFileErrorChainsTheFactoryRuntimeError(t *testing.T) {
	forge := parkFiles()
	delete(forge.files["ab12cd3"], "compose.ci.yaml")
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var missing *wiring.MissingStackFileError
	if !errors.As(err, &missing) {
		t.Fatalf("err = %v, want a MissingStackFileError", err)
	}
	var cause *factoryruntime.Error
	if !errors.As(err, &cause) || cause.Problem != factoryruntime.MissingFile || cause.File != "compose.ci.yaml" {
		t.Fatalf("err = %v, want a chained factoryruntime.Error with the missing file", err)
	}
}

func TestAnImageWithoutStackErrorChainsTheFactoryRuntimeError(t *testing.T) {
	forge := &fakeFiles{
		head:  map[string]string{"gplanchat/park@main": "ab12cd3"},
		files: map[string]map[string]string{"ab12cd3": {".awf/factory.json": `{"runtime":{"image":"localhost:32000/park/runner-php:3"}}`}},
	}
	_, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "park")
	var alone *wiring.ImageWithoutStackError
	if !errors.As(err, &alone) {
		t.Fatalf("err = %v, want an ImageWithoutStackError", err)
	}
	var cause *factoryruntime.Error
	if !errors.As(err, &cause) || cause.Problem != factoryruntime.ImageWithoutFiles {
		t.Fatalf("err = %v, want a chained factoryruntime.Error", err)
	}
}

func TestStackOfARepositoryWithAnotherName(t *testing.T) {
	forge := parkFiles()
	forge.head["gplanchat/park-app@main"] = "ab12cd3"
	delete(forge.head, "gplanchat/park@main")
	stack, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park-app"}}.Stack(context.Background(), "park")
	if err != nil || stack == nil {
		t.Fatalf("stack = %v, err = %v", stack, err)
	}
	if stack.Repository.URL != "https://forge.test/gplanchat/park-app.git" || stack.Repository.Ref != "ab12cd3" {
		t.Errorf("repository = %+v, want the files read in gplanchat/park-app", stack.Repository)
	}
}

func TestStackOfAnExternalRepositoryIsNoneAndWarns(t *testing.T) {
	forge := parkFiles()
	var logs bytes.Buffer
	reader := wiring.StackReader{
		Files:     forge,
		Directory: directory{"app": "github.com:org/app"},
		Log:       slog.New(slog.NewTextHandler(&logs, nil)),
	}
	stack, err := reader.Stack(context.Background(), "app")
	if stack != nil || err != nil {
		t.Fatalf("stack = %v, err = %v, want no stack and no error", stack, err)
	}
	if forge.commits != 0 || len(forge.read) != 0 {
		t.Errorf("the forge received %d commit reads and the file reads %v, want no call", forge.commits, forge.read)
	}
	entry := logs.String()
	for _, want := range []string{
		"the repository of the project is on an external forge: the run starts without stack and without clone",
		"project=app",
		"repository=github.com:org/app",
	} {
		if !strings.Contains(entry, want) {
			t.Errorf("log = %q, want it to hold %q", entry, want)
		}
	}
}

func TestStackOfAnUnlistedProjectIsNone(t *testing.T) {
	forge := parkFiles()
	stack, err := wiring.StackReader{Files: forge, Directory: directory{"park": "gplanchat/park"}}.Stack(context.Background(), "unknown")
	if stack != nil || err != nil {
		t.Fatalf("stack = %v, err = %v, want no stack and no error", stack, err)
	}
	if forge.commits != 0 || len(forge.read) != 0 {
		t.Errorf("the forge received %d commit reads and the file reads %v, want no call", forge.commits, forge.read)
	}
}

// The stack of the suspended run is released at its end: the resume reads the stack of the project again, as a first run does.
func TestTheResumerSendsTheStackOfTheProjectWithTheResume(t *testing.T) {
	store, op := linked(t)
	stack := &wiring.Stack{Compose: []string{"compose.yaml"}, Repository: wiring.StackRepository{URL: "u", Ref: "r"}}
	err := wiring.Resumer{Links: store.Links(), Op: op, Stacks: fixedStack{stack: stack}}.Resume(context.Background(),
		projapp.ResumeOrder{Run: "run-1", Step: "decide", Inputs: map[string]string{"reponse_1": "A"}})
	if err != nil || len(op.resumed) != 1 || op.resumed[0].Stack != stack {
		t.Fatalf("err = %v, resumed = %+v", err, op.resumed)
	}
}

func TestARunIsNotResumedWhenItsStackCannotBeRead(t *testing.T) {
	store, op := linked(t)
	cause := errors.New("forge down")
	err := wiring.Resumer{Links: store.Links(), Op: op, Stacks: fixedStack{err: cause}}.Resume(context.Background(),
		projapp.ResumeOrder{Run: "run-1", Step: "decide"})
	if !errors.Is(err, cause) || len(op.resumed) != 0 {
		t.Fatalf("err = %v, resumed = %d: a resumed run without its clone must not start", err, len(op.resumed))
	}
}
