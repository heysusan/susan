// Package workflowfiles is the driven adapter that reads the definition of a workflow from the files of declared folders.
//
// It serves the runs of the operator, which keeps no definition: the workflow of such a run is a file `<name>.yaml` that the
// dashboard holds. What a workflow keeps for itself (hooks, environment, the working folder of a step, the value of a key that
// looks like a secret) never leaves this adapter. Only the folders declared at assembly are read, and a name that could leave
// them is an unknown workflow.
package workflowfiles

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/gplanchat/susan/internal/runs/application"
)

const maxFile = 1 << 20 // bytes read from the file of a workflow

// name is what a workflow may be called to have a file: letters, digits, dots, dashes and underscores, not starting with a dot.
var name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// InvalidWorkflowFileError means a file is not the definition of a workflow. It carries no path and no content.
type InvalidWorkflowFileError struct{ Cause error }

func (*InvalidWorkflowFileError) Error() string {
	return "A workflow file is not the definition of a workflow."
}
func (e *InvalidWorkflowFileError) Unwrap() error { return e.Cause }

// Files reads workflow definitions from folders.
type Files struct {
	dirs []string
	now  func() time.Time
}

// New reads from the given folders, the first one that holds a file winning.
func New(dirs ...string) *Files { return &Files{dirs: dirs, now: time.Now} }

// path gives the file of a workflow in a folder, or false when the name could not be a file of it. A workflow of a pack,
// "<pack>/<name>" as awf names it, is <folder>/<pack>/workflows/<name>.yaml, the layout of an awf pack.
func path(dir, workflow string) (string, bool) {
	valid := func(part string) bool { return name.MatchString(part) && !strings.Contains(part, "..") }
	if pack, wf, inPack := strings.Cut(workflow, "/"); inPack {
		if !valid(pack) || !valid(wf) {
			return "", false
		}
		return filepath.Join(dir, pack, "workflows", wf+".yaml"), true
	}
	if !valid(workflow) {
		return "", false
	}
	return filepath.Join(dir, workflow+".yaml"), true
}

// Known tells whether a declared folder holds the file of the workflow.
func (f *Files) Known(workflow string) bool {
	for _, dir := range f.dirs {
		if p, ok := path(dir, workflow); ok {
			if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
				return true
			}
		}
	}
	return false
}

// Definition reads the workflow from the first declared folder that holds its file. It returns *application.WorkflowNotFoundError
// when none does, and *application.WorkflowSourceUnavailableError when the file cannot be read or is not a workflow.
func (f *Files) Definition(_ context.Context, project, workflow string) (application.WorkflowDefinition, error) {
	for _, dir := range f.dirs {
		p, ok := path(dir, workflow)
		if !ok {
			break
		}
		raw, err := read(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return application.WorkflowDefinition{}, &application.WorkflowSourceUnavailableError{Project: project, Cause: &InvalidWorkflowFileError{Cause: err}}
		}
		def, err := f.translate(raw)
		if err != nil {
			return application.WorkflowDefinition{}, &application.WorkflowSourceUnavailableError{Project: project, Cause: &InvalidWorkflowFileError{Cause: err}}
		}
		return def, nil
	}
	return application.WorkflowDefinition{}, &application.WorkflowNotFoundError{Project: project, Workflow: workflow}
}

func read(p string) ([]byte, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, errNotUsable
	}
	return os.ReadFile(p)
}

var (
	errNotUsable = errors.New("not a regular file, or too large")
	errNoInitial = errors.New("no initial step, or an initial step that is not defined")
)

// private are the fields of a workflow and of a step that never leave the adapter.
var private = []string{"dir", "env", "hooks"}

func (f *Files) translate(raw []byte) (application.WorkflowDefinition, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return application.WorkflowDefinition{}, err
	}
	omitted := map[string]bool{}
	for _, field := range private {
		if v, ok := doc[field]; ok && v != nil {
			omitted[field] = true
		}
	}
	states, _ := doc["states"].(map[string]any)
	initial, _ := states["initial"].(string)
	steps := map[string]map[string]any{}
	for stepName, v := range states {
		fields, ok := v.(map[string]any)
		if !ok {
			continue // `initial` and anything that is not a step
		}
		steps[stepName] = translateStep(stepName, fields, omitted)
	}
	if initial == "" || steps[initial] == nil {
		return application.WorkflowDefinition{}, errNoInitial
	}
	ordered := make([]map[string]any, 0, len(steps))
	for _, n := range application.OrderSteps(initial, steps) {
		ordered = append(ordered, steps[n])
	}
	inputs := []map[string]any{}
	if list, ok := doc["inputs"].([]any); ok {
		for _, v := range list {
			if in, ok := v.(map[string]any); ok {
				inputs = append(inputs, translateInput(in))
			}
		}
	}
	fields := make([]string, 0, len(omitted))
	for field := range omitted {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	return application.WorkflowDefinition{
		Name: text(doc, "name"), Version: text(doc, "version"), Description: text(doc, "description"),
		Inputs: inputs, Initial: initial, Steps: ordered, OmittedFields: fields, RetrievedAt: f.now(),
	}, nil
}

func translateStep(stepName string, fields map[string]any, omitted map[string]bool) map[string]any {
	out := make(map[string]any, len(fields)+2)
	for key, v := range fields {
		if isPrivate(key) {
			if v != nil {
				omitted[key] = true
			}
			continue
		}
		out[key] = v
	}
	if inputs, ok := out["inputs"].(map[string]any); ok {
		out["inputs"] = application.MaskSecrets(inputs)
	}
	out["name"] = stepName
	if _, ok := out["type"].(string); !ok {
		out["type"] = "step"
	}
	return out
}

func translateInput(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, v := range in {
		out[key] = v
	}
	if n, _ := in["name"].(string); application.LooksLikeASecret(n) {
		if _, has := out["default"]; has {
			out["default"] = application.Masked
		}
	}
	return out
}

func isPrivate(key string) bool {
	for _, p := range private {
		if key == p {
			return true
		}
	}
	return false
}

func text(doc map[string]any, key string) string {
	s, _ := doc[key].(string)
	return s
}
