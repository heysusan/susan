// Package repoprep tells what a repository lacks to follow the change cycle from the board, and the files that give it: the
// runtime section of .awf/factory.json with a current runner image, OpenSpec initialised, and the lines of .gitignore that
// keep the workflow state out of the scope gate. It is a shared contract with no layer: the dashboard plans from the files it
// reads with its read-only token, the operator plans again from the files it reads before it commits, with the same rules.
package repoprep

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/gplanchat/susan/internal/factoryruntime"
)

// The paths the plan reads and writes.
const (
	FactoryPath    = ".awf/factory.json"
	StackPath      = ".awf/stack.compose.yaml"
	OpenSpecConfig = "openspec/config.yaml"
	SpecsDir       = "openspec/specs"
	ArchiveDir     = "openspec/changes/archive"
	GitignorePath  = ".gitignore"
	LanguagesPath  = ".awf/languages.yaml"
)

// IgnoredPaths are the lines .gitignore must hold: the state files of awf, which the scope gate of the openspec-tdd pack
// would otherwise see as changes outside the change, and the packs awf installs in the project.
var IgnoredPaths = []string{"/.awf/status/", "/.awf/workflow-packs/"}

// CheckID names a prerequisite.
type CheckID string

const (
	FactoryRuntime CheckID = "factory_runtime"
	RuntimeImage   CheckID = "runtime_image"
	OpenSpec       CheckID = "openspec"
	Languages      CheckID = "languages"
	Gitignore      CheckID = "gitignore"
)

// Problem says why a check fails.
type Problem string

const (
	NoFactoryFile    Problem = "no_factory_file"
	InvalidFactory   Problem = "invalid_factory"    // not JSON: left to a person
	MissingStackFile Problem = "missing_stack_file" // a listed file is not in the repository: left to a person
	NoRuntime        Problem = "no_runtime"
	NoComposeFiles   Problem = "no_compose_files"
	NoImage          Problem = "no_image"
	StaleImage       Problem = "stale_image"
	MissingEntries   Problem = "missing_entries" // OpenSpec files or .gitignore lines, listed in Missing
	NoLanguages      Problem = "no_languages"    // no .awf/languages.yaml: flow-apply cannot classify a task
)

// Check is one prerequisite. Value is the listed file of MissingStackFile or the image found for StaleImage; Missing lists
// the OpenSpec paths or the .gitignore lines that lack.
type Check struct {
	ID      CheckID
	OK      bool
	Problem Problem
	Value   string
	Missing []string
}

// Manual tells a failed check that no planned file fixes: the person corrects the repository.
func (c Check) Manual() bool { return c.Problem == InvalidFactory || c.Problem == MissingStackFile }

// Action is what a commit does to a file.
type Action string

const (
	Create Action = "create"
	Update Action = "update"
)

// Reason says why a file is in the plan.
type Reason string

const (
	FactoryCreated     Reason = "factory_created"
	RuntimeAdded       Reason = "runtime_added"
	ImageUpdated       Reason = "image_updated"
	StackCreated       Reason = "stack_created"
	OpenSpecConfigured Reason = "openspec_config_created"
	DirectoryKept      Reason = "directory_kept"
	GitignoreCreated   Reason = "gitignore_created"
	GitignoreAdded     Reason = "gitignore_appended"
	LanguagesCreated   Reason = "languages_created"
)

// Change is a file of the plan with its full new content.
type Change struct {
	Path    string
	Action  Action
	Reason  Reason
	Content []byte
}

// Result is the checks, in the order of CheckID, and the files that fix the failed ones.
type Result struct {
	Checks  []Check
	Changes []Change
}

// Ready tells a repository whose every check passes.
func (r Result) Ready() bool {
	for _, c := range r.Checks {
		if !c.OK {
			return false
		}
	}
	return true
}

// Source reads the repository at one commit. Dir is true for a directory that holds at least one file: git keeps no empty
// directory.
type Source interface {
	File(path string) (content []byte, found bool, err error)
	Dir(path string) (found bool, err error)
}

// RunnerImageUnknownError means the plan was asked without the current runner image of the cluster.
type RunnerImageUnknownError struct{}

func (*RunnerImageUnknownError) Error() string {
	return "The current runner image of the cluster is not configured."
}

// StackCompose is the smallest stack the operator accepts: one service, as a stack needs one, under a numeric user other
// than root, that stops at SIGTERM (a plain sleep as PID 1 ignores it and holds the pod for its grace period). busybox:1.36
// is the image the stack of susan itself runs on the cluster.
const StackCompose = `# Stack of the runs of this repository on the cluster. A stack needs one service: tools stays idle until a step runs
# nexus-exec tools -- sh. Add the services your tests need (database, broker) here.
services:
  tools:
    image: busybox:1.36
    user: "65534:65534"
    command: ["sh", "-c", "trap 'exit 0' TERM; sleep infinity & wait"]
    labels:
      nexus.exec: "sh"
`

// OpenSpecConfigContent is what openspec init writes, with the optional context left for the person.
const OpenSpecConfigContent = `schema: spec-driven

# context: |
#   What the agents should know of this project: stack, conventions, domain.
`

// LanguagesContent is the language registry of the openspec-tdd pack with its free families only, docs and stack, as
// examples/languages.yaml of the pack v0.11.0 writes them: the tasks of a change without code slices classify, and the
// person adds the languages of the project.
const LanguagesContent = `# Language registry of the openspec-tdd pack, read by flow-apply to classify each task of a change. It holds the free
# families only: add an entry per language of the project (see examples/languages.yaml of the pack) before a change has
# code slices.
docs:
  workflow: free-task
  keywords:
    - '^\W*(readme|documentation|adr)\b'
stack:
  workflow: free-task
  keywords:
    - '\bdocker\b'
    - '\bcompose\b'
    - '\bworktree\b'
    - '\.awf/'
`

// Plan checks the repository against the current runner image and plans the files that fix what it lacks.
func Plan(src Source, image string) (Result, error) {
	if image == "" {
		return Result{}, &RunnerImageUnknownError{}
	}
	var r Result
	if err := planRuntime(src, image, &r); err != nil {
		return Result{}, err
	}
	if err := planOpenSpec(src, &r); err != nil {
		return Result{}, err
	}
	if err := planLanguages(src, &r); err != nil {
		return Result{}, err
	}
	if err := planGitignore(src, &r); err != nil {
		return Result{}, err
	}
	return r, nil
}

func planRuntime(src Source, image string, r *Result) error {
	raw, found, err := src.File(FactoryPath)
	if err != nil {
		return err
	}
	runtime := Check{ID: FactoryRuntime, OK: true}
	img := Check{ID: RuntimeImage, OK: true}
	var factory []byte
	var reason Reason
	var needStack bool
	if !found {
		runtime, img = failed(FactoryRuntime, NoFactoryFile, ""), failed(RuntimeImage, NoImage, "")
		factory, reason, needStack = mustIndent(map[string]any{"runtime": newRuntime(image)}), FactoryCreated, true
	} else {
		var doc struct {
			Runtime *struct {
				Image string `json:"image"`
			} `json:"runtime"`
		}
		if json.Unmarshal(raw, &doc) != nil || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
			r.Checks = append(r.Checks, failed(FactoryRuntime, InvalidFactory, ""), failed(RuntimeImage, InvalidFactory, ""))
			return nil
		}
		section, err := factoryruntime.Read(raw, src.File)
		var problem *factoryruntime.Error
		switch {
		case errors.As(err, &problem) && problem.Problem == factoryruntime.InvalidJSON:
			// valid JSON whose runtime section has another shape ("files" as a string): left to a person
			r.Checks = append(r.Checks, failed(FactoryRuntime, InvalidFactory, ""), failed(RuntimeImage, InvalidFactory, ""))
			return nil
		case errors.As(err, &problem) && problem.Problem == factoryruntime.MissingFile:
			runtime = failed(FactoryRuntime, MissingStackFile, problem.File)
		case errors.As(err, &problem) && problem.Problem == factoryruntime.NoRuntime:
			runtime, reason, needStack = failed(FactoryRuntime, NoRuntime, ""), RuntimeAdded, true
		case errors.As(err, &problem) && problem.Problem == factoryruntime.ImageWithoutFiles, err == nil && len(section.Compose) == 0:
			runtime, reason, needStack = failed(FactoryRuntime, NoComposeFiles, ""), RuntimeAdded, true
		case err != nil:
			return err
		}
		err = nil // the problems of the section are in the check
		found := ""
		if doc.Runtime != nil {
			found = doc.Runtime.Image
		}
		switch {
		case found == "":
			img = failed(RuntimeImage, NoImage, "")
		case !Current(found, image):
			img = failed(RuntimeImage, StaleImage, found)
		}
		switch {
		case reason == RuntimeAdded && doc.Runtime == nil:
			factory, err = setMember(raw, nil, "runtime", newRuntime(image))
		case reason == RuntimeAdded:
			factory, err = setMember(raw, []string{"runtime"}, "files", []string{StackPath})
			if err == nil {
				factory, err = setMember(factory, []string{"runtime"}, "image", Updated(found, image))
			}
		case !img.OK:
			reason = ImageUpdated
			factory, err = setMember(raw, []string{"runtime"}, "image", Updated(found, image))
		}
		if err != nil {
			return err
		}
	}
	r.Checks = append(r.Checks, runtime, img)
	if factory != nil {
		action := Update
		if !found {
			action = Create
		}
		r.Changes = append(r.Changes, Change{Path: FactoryPath, Action: action, Reason: reason, Content: factory})
	}
	if needStack {
		if _, exists, err := src.File(StackPath); err != nil {
			return err
		} else if !exists {
			r.Changes = append(r.Changes, Change{Path: StackPath, Action: Create, Reason: StackCreated, Content: []byte(StackCompose)})
		}
	}
	return nil
}

func failed(id CheckID, p Problem, value string) Check {
	return Check{ID: id, Problem: p, Value: value}
}

func newRuntime(image string) map[string]any {
	return map[string]any{"files": []string{StackPath}, "image": image}
}

func mustIndent(v any) []byte {
	out, _ := json.MarshalIndent(v, "", "  ") // ponytail: a map of strings always encodes
	return append(out, '\n')
}

func planOpenSpec(src Source, r *Result) error {
	c := Check{ID: OpenSpec, OK: true}
	add := func(missing, path string, reason Reason, content string) {
		c.OK, c.Problem = false, MissingEntries
		c.Missing = append(c.Missing, missing)
		r.Changes = append(r.Changes, Change{Path: path, Action: Create, Reason: reason, Content: []byte(content)})
	}
	if _, found, err := src.File(OpenSpecConfig); err != nil {
		return err
	} else if !found {
		add(OpenSpecConfig, OpenSpecConfig, OpenSpecConfigured, OpenSpecConfigContent)
	}
	for _, dir := range []string{SpecsDir, ArchiveDir} {
		found, err := src.Dir(dir)
		if err != nil {
			return err
		}
		if !found {
			add(dir+"/", dir+"/.gitkeep", DirectoryKept, "")
		}
	}
	r.Checks = append(r.Checks, c)
	return nil
}

// planLanguages creates the registry when the repository has none, and never changes an existing one.
func planLanguages(src Source, r *Result) error {
	_, found, err := src.File(LanguagesPath)
	if err != nil {
		return err
	}
	if found {
		r.Checks = append(r.Checks, Check{ID: Languages, OK: true})
		return nil
	}
	r.Checks = append(r.Checks, failed(Languages, NoLanguages, ""))
	r.Changes = append(r.Changes, Change{Path: LanguagesPath, Action: Create, Reason: LanguagesCreated, Content: []byte(LanguagesContent)})
	return nil
}

func planGitignore(src Source, r *Result) error {
	raw, found, err := src.File(GitignorePath)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		have[ignoreKey(line)] = true
	}
	c := Check{ID: Gitignore, OK: true}
	for _, p := range IgnoredPaths {
		if !have[ignoreKey(p)] {
			c.OK, c.Problem = false, MissingEntries
			c.Missing = append(c.Missing, p)
		}
	}
	r.Checks = append(r.Checks, c)
	if c.OK {
		return nil
	}
	content := slices.Clone(raw)
	if len(content) > 0 && content[len(content)-1] != '\n' {
		content = append(content, '\n')
	}
	content = append(content, strings.Join(c.Missing, "\n")+"\n"...)
	if !found {
		r.Changes = append(r.Changes, Change{Path: GitignorePath, Action: Create, Reason: GitignoreCreated, Content: content})
	} else {
		r.Changes = append(r.Changes, Change{Path: GitignorePath, Action: Update, Reason: GitignoreAdded, Content: content})
	}
	return nil
}

// ignoreKey is a line of .gitignore without what does not change the directory it ignores at the root: a leading slash, a
// trailing slash or /*, the spaces around.
func ignoreKey(line string) string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "/")
	line = strings.TrimSuffix(line, "/**")
	line = strings.TrimSuffix(line, "/*")
	return strings.TrimSuffix(line, "/")
}

// Current tells an image of the current release of the runner: the image itself, or its Go variant, which the same release
// builds from it.
func Current(found, image string) bool { return found == image || found == goVariant(image) }

// Updated is the current image to write in place of found: the Go variant for a project on the Go variant, so that an update
// keeps its toolchain, the image itself otherwise.
func Updated(found, image string) string {
	if name, _, _ := strings.Cut(found[strings.LastIndex(found, "/")+1:], ":"); name == "nexus-runner-flow-go" {
		return goVariant(image)
	}
	return image
}

func goVariant(image string) string {
	return strings.Replace(image, "/nexus-runner-flow:", "/nexus-runner-flow-go:", 1)
}

// setMember sets key to value in the object at path (keys from the root) of the JSON document, and keeps every other byte:
// an existing value is replaced in place, a new member goes after the last one with its indentation.
func setMember(doc []byte, path []string, key string, value any) ([]byte, error) {
	start := 0
	for _, k := range path {
		members, _, err := objectAt(doc, start)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(members, func(m member) bool { return m.key == k })
		if i < 0 {
			return nil, &json.UnmarshalTypeError{Value: "missing " + k}
		}
		start = members[i].start
	}
	members, end, err := objectAt(doc, start)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(members, func(m member) bool { return m.key == key }); i >= 0 {
		indent := lineIndent(doc, members[i].start)
		v, _ := json.MarshalIndent(value, indent, "  ")
		return slices.Concat(doc[:members[i].start], v, doc[members[i].end:]), nil
	}
	encodedKey, _ := json.Marshal(key)
	if len(members) == 0 {
		indent := lineIndent(doc, start) + "  "
		v, _ := json.MarshalIndent(value, indent, "  ")
		body := "\n" + indent + string(encodedKey) + ": " + string(v) + "\n" + lineIndent(doc, start)
		return slices.Concat(doc[:end-1], []byte(body), doc[end-1:]), nil
	}
	last := members[len(members)-1]
	indent := lineIndent(doc, last.start)
	sep := "\n" + indent
	if !bytes.Contains(doc[start:last.start], []byte("\n")) {
		sep = " " // an object on one line stays on one line
	}
	v, _ := json.MarshalIndent(value, indent, "  ")
	if sep == " " {
		v, _ = json.Marshal(value)
	}
	return slices.Concat(doc[:last.end], []byte(","+sep+string(encodedKey)+": "), v, doc[last.end:]), nil
}

type member struct {
	key        string
	start, end int // the bytes of the value
}

// objectAt reads the members of the object that starts at offset start (after spaces) and returns its end, after "}".
func objectAt(doc []byte, start int) ([]member, int, error) {
	dec := json.NewDecoder(bytes.NewReader(doc[start:]))
	if t, err := dec.Token(); err != nil {
		return nil, 0, err
	} else if t != json.Delim('{') {
		return nil, 0, &json.UnmarshalTypeError{Value: "not an object"}
	}
	var out []member
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, 0, err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, 0, err
		}
		end := start + int(dec.InputOffset())
		out = append(out, member{key: t.(string), start: end - len(raw), end: end})
	}
	if _, err := dec.Token(); err != nil {
		return nil, 0, err
	}
	return out, start + int(dec.InputOffset()), nil
}

// lineIndent is the leading space of the line of offset at; the indentation of a member that starts a line.
func lineIndent(doc []byte, at int) string {
	lineStart := bytes.LastIndexByte(doc[:at], '\n') + 1
	i := lineStart
	for i < len(doc) && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	return string(doc[lineStart:i])
}
