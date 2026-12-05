package awfserve

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/runs/application"
)

const maxDefinition = 5 << 20 // bytes read from the definition of a workflow

// Definitions reads the definition of a workflow from the awf serve of a project, and translates it.
//
// What a server says of a workflow is for the server: the folder it runs from, its environment, its plugins and the
// values of anything that looks like a secret. None of it leaves this adapter. What stays is the flow of the
// workflow, translated from AWF's model into the shape of the YAML an author writes, so that an editor can show it.
type Definitions struct {
	directory application.ServeDirectory
	client    *http.Client
	now       func() time.Time
}

// DefinitionsOption configures Definitions.
type DefinitionsOption func(*Definitions)

// DefinitionsWithTLS is WithTLS for the reading of workflow definitions.
func DefinitionsWithTLS(cfg *tls.Config) DefinitionsOption {
	return func(d *Definitions) { d.client = newClient(cfg) }
}

func NewDefinitions(directory application.ServeDirectory, opts ...DefinitionsOption) *Definitions {
	d := &Definitions{directory: directory, client: newClient(nil), now: time.Now}
	for _, o := range opts {
		o(d)
	}
	return d
}

// Definition reads the workflow of a run from the server registered under this project. A workflow of a pack is
// named `pack/workflow`; a plain name is a workflow of the project.
func (d *Definitions) Definition(ctx context.Context, project, workflow string) (application.WorkflowDefinition, error) {
	targets, err := d.directory.Targets(ctx)
	if err != nil {
		return application.WorkflowDefinition{}, &application.WorkflowSourceUnavailableError{Project: project, Cause: err}
	}
	address := ""
	for _, t := range targets {
		if t.Project == project { // the exact string the source stamped on the run
			address = t.Address
			break
		}
	}
	if address == "" {
		return application.WorkflowDefinition{}, &application.ServerNotRegisteredError{Project: project}
	}

	scope, name := scopeAndName(workflow)
	body, err := d.fetch(ctx, address, "/api/workflows/"+url.PathEscape(scope)+"/"+url.PathEscape(name))
	if err != nil {
		var missing *notFound
		if errors.As(err, &missing) {
			return application.WorkflowDefinition{}, &application.WorkflowNotFoundError{Project: project, Workflow: workflow}
		}
		return application.WorkflowDefinition{}, &application.WorkflowSourceUnavailableError{Project: project, Cause: err}
	}
	definition, err := translate(body)
	if err != nil {
		return application.WorkflowDefinition{}, &application.WorkflowSourceUnavailableError{Project: project, Cause: err}
	}
	definition.RetrievedAt = d.now()
	return definition, nil
}

// scopeAndName splits `pack/workflow`; a name without a pack is a workflow of the project, scope `local`.
func scopeAndName(workflow string) (scope, name string) {
	if pack, rest, ok := strings.Cut(workflow, "/"); ok && pack != "" && rest != "" {
		return pack, rest
	}
	return "local", workflow
}

type notFound struct{}

func (*notFound) Error() string { return "The server does not know this workflow." }

func (d *Definitions) fetch(ctx context.Context, address, path string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+path, nil)
	if err != nil {
		return nil, &UnreachableError{Address: address, Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, &UnreachableError{Address: address, Cause: err}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, &notFound{}
	case resp.StatusCode != http.StatusOK:
		return nil, &NotAWFError{Address: address}
	}
	// awf serve wraps its answers: {"body": {...the workflow...}}.
	var answer struct {
		Body map[string]any `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxDefinition)).Decode(&answer); err != nil || answer.Body == nil {
		return nil, &NotAWFError{Address: address}
	}
	return answer.Body, nil
}

// empty is true for what AWF's model leaves at its zero value: nothing was written in the workflow.
func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case bool:
		return !x
	case float64:
		return x == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		for _, nested := range x {
			if !empty(nested) {
				return false
			}
		}
		return true
	}
	return false
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func object(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)
	return o
}

func items(m map[string]any, key string) []any {
	l, _ := m[key].([]any)
	return l
}

// duration writes milliseconds the way a workflow does: 2s, 500ms, 1m.
func duration(ms float64) string {
	n := int64(ms)
	switch {
	case n%60000 == 0:
		return fmt.Sprintf("%dm", n/60000)
	case n%1000 == 0:
		return fmt.Sprintf("%ds", n/1000)
	}
	return fmt.Sprintf("%dms", n)
}

// translate puts the model of awf serve in the shape of the YAML of a workflow.
func translate(body map[string]any) (application.WorkflowDefinition, error) {
	omitted := map[string]bool{}
	for _, field := range []string{"Hooks", "Env"} { // workflow-level: never forwarded
		if v, ok := body[field]; ok && !empty(v) {
			omitted[strings.ToLower(field)] = true
		}
	}

	rawSteps, _ := body["Steps"].(map[string]any)
	steps := map[string]map[string]any{}
	for name, v := range rawSteps {
		if raw, ok := v.(map[string]any); ok {
			steps[name] = translateStep(name, raw, omitted)
		}
	}
	initial := str(body, "Initial")
	if initial == "" || steps[initial] == nil {
		return application.WorkflowDefinition{}, &NotAWFError{}
	}
	ordered := make([]map[string]any, 0, len(steps))
	for _, name := range application.OrderSteps(initial, steps) {
		ordered = append(ordered, steps[name])
	}

	var inputs []map[string]any
	for _, v := range items(body, "Inputs") {
		if in, ok := v.(map[string]any); ok {
			inputs = append(inputs, translateInput(in))
		}
	}
	if inputs == nil {
		inputs = []map[string]any{}
	}
	fields := make([]string, 0, len(omitted))
	for f := range omitted {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	return application.WorkflowDefinition{
		Name: str(body, "Name"), Version: str(body, "Version"), Description: str(body, "Description"),
		Inputs: inputs, Initial: initial, Steps: ordered, OmittedFields: fields,
	}, nil
}

func translateInput(in map[string]any) map[string]any {
	out := map[string]any{"name": str(in, "Name")}
	if t := str(in, "Type"); t != "" {
		out["type"] = t
	}
	if d := str(in, "Description"); d != "" {
		out["description"] = d
	}
	if r, _ := in["Required"].(bool); r {
		out["required"] = true
	}
	if v, ok := in["Default"]; ok && !empty(v) {
		if application.LooksLikeASecret(str(in, "Name")) {
			v = application.Masked
		}
		out["default"] = v
	}
	if validation := object(in, "Validation"); validation != nil && !empty(validation) {
		rules := map[string]any{}
		for from, to := range map[string]string{"Pattern": "pattern", "Enum": "enum", "Min": "min", "Max": "max", "FileExists": "file_exists", "FileExtension": "file_extension"} {
			if v, ok := validation[from]; ok && !empty(v) {
				rules[to] = v
			}
		}
		if len(rules) > 0 {
			out["validation"] = rules
		}
	}
	return out
}

// knownStepFields are the keys of a step of awf serve that translateStep handles or leaves out on purpose.
var knownStepFields = map[string]bool{
	"Name": true, "Type": true, "Description": true, "Command": true, "ScriptFile": true, "Dir": true, "Operation": true,
	"OperationInputs": true, "Branches": true, "Strategy": true, "MaxConcurrent": true, "Timeout": true, "OnSuccess": true,
	"OnFailure": true, "Transitions": true, "DependsOn": true, "Retry": true, "ContinueOnError": true, "Status": true,
	"Message": true, "ExitCode": true, "Loop": true, "CallWorkflow": true, "Agent": true,
	// translated into nothing: the editor has no field for them, and they are reported as omitted when present
	"Capture": true, "Hooks": true, "Skills": true, "Config": true, "MCPProxy": true, "TemplateRef": true,
}

var omittedStepFields = map[string]string{
	"Capture": "capture", "Hooks": "hooks", "Skills": "skills", "Config": "config", "MCPProxy": "mcp_proxy", "TemplateRef": "template_ref",
}

func translateStep(name string, raw map[string]any, omitted map[string]bool) map[string]any {
	out := map[string]any{"name": name, "type": yamlType(str(raw, "Type"))}
	copyNonEmpty := func(from, to string) {
		if v, ok := raw[from]; ok && !empty(v) {
			out[to] = v
		}
	}
	for from, to := range map[string]string{
		"Description": "description", "Command": "command", "ScriptFile": "script_file", "Dir": "dir", "Operation": "operation",
		"Strategy": "strategy", "MaxConcurrent": "max_concurrent", "Timeout": "timeout", "OnSuccess": "on_success",
		"OnFailure": "on_failure", "DependsOn": "depends_on", "ContinueOnError": "continue_on_error", "Status": "status",
		"Message": "message", "ExitCode": "exit_code", "Branches": "parallel",
	} {
		copyNonEmpty(from, to)
	}
	if inputs := object(raw, "OperationInputs"); inputs != nil && !empty(inputs) {
		out["inputs"] = application.MaskSecrets(inputs)
	}
	if list := items(raw, "Transitions"); len(list) > 0 {
		transitions := make([]map[string]any, 0, len(list))
		for _, v := range list {
			if t, ok := v.(map[string]any); ok {
				tr := map[string]any{"goto": str(t, "Goto")}
				if w := str(t, "When"); w != "" {
					tr["when"] = w
				}
				transitions = append(transitions, tr)
			}
		}
		out["transitions"] = transitions
	}
	if retry := object(raw, "Retry"); retry != nil && !empty(retry) {
		out["retry"] = translateRetry(retry)
	}
	if loop := object(raw, "Loop"); loop != nil && !empty(loop) {
		translateLoop(out, loop)
	}
	if call := object(raw, "CallWorkflow"); call != nil && !empty(call) {
		out["workflow"] = str(call, "Workflow")
		if inputs := object(call, "Inputs"); inputs != nil && !empty(inputs) {
			out["inputs"] = application.MaskSecrets(inputs)
		}
		if outputs := object(call, "Outputs"); outputs != nil && !empty(outputs) {
			out["outputs"] = outputs
		}
		if _, set := out["timeout"]; !set && !empty(call["Timeout"]) {
			out["timeout"] = call["Timeout"]
		}
	}
	if agent := object(raw, "Agent"); agent != nil && !empty(agent) {
		translateAgent(out, agent, omitted)
	}
	for from, to := range omittedStepFields {
		if v, ok := raw[from]; ok && !empty(v) {
			omitted[to] = true
		}
	}
	for key, v := range raw { // a field of a later AWF that this does not know: reported, never guessed
		if !knownStepFields[key] && !empty(v) {
			omitted[snake(key)] = true
		}
	}
	return out
}

// yamlType is the name a workflow gives a type of step: awf serve calls a step of command `command`.
func yamlType(t string) string {
	if t == "" || t == "command" {
		return "step"
	}
	return t
}

func translateRetry(retry map[string]any) map[string]any {
	out := map[string]any{}
	if v, ok := retry["MaxAttempts"]; ok && !empty(v) {
		out["max_attempts"] = v
	}
	if ms, _ := retry["InitialDelayMs"].(float64); ms > 0 {
		out["initial_delay"] = duration(ms)
	}
	if ms, _ := retry["MaxDelayMs"].(float64); ms > 0 {
		out["max_delay"] = duration(ms)
	}
	if b := str(retry, "Backoff"); b != "" {
		out["backoff"] = b
	}
	if m, _ := retry["Multiplier"].(float64); m > 0 && m != 2 { // 2 is the default of a workflow: not worth writing
		out["multiplier"] = m
	}
	if j, _ := retry["Jitter"].(float64); j > 0 {
		out["jitter"] = j
	}
	if codes := items(retry, "RetryableExitCodes"); len(codes) > 0 {
		out["retryable_exit_codes"] = codes
	}
	return out
}

func translateLoop(out, loop map[string]any) {
	if str(loop, "Type") == "while" {
		out["while"] = str(loop, "Condition")
	} else if v := str(loop, "Items"); v != "" {
		out["items"] = v
	}
	// A bound the author did not write is the default of AWF, not a value to show.
	if expr := str(loop, "MaxIterationsExpr"); expr != "" {
		out["max_iterations"] = expr
	} else if set, _ := loop["MaxIterationsExplicitlySet"].(bool); set {
		out["max_iterations"] = loop["MaxIterations"]
	}
	if v := str(loop, "BreakCondition"); v != "" {
		out["break_when"] = v
	}
	if body := items(loop, "Body"); len(body) > 0 {
		out["body"] = body
	}
	if v := str(loop, "OnComplete"); v != "" {
		out["on_complete"] = v
	}
}

func translateAgent(out, agent map[string]any, omitted map[string]bool) {
	for from, to := range map[string]string{"Provider": "provider", "Prompt": "prompt", "PromptFile": "prompt_file", "SystemPrompt": "system_prompt", "Role": "role", "OutputFormat": "output_format"} {
		if v := str(agent, from); v != "" {
			out[to] = v
		}
	}
	if mode := str(agent, "Mode"); mode != "" && mode != "single" { // single is the default
		out["mode"] = mode
	}
	if options := object(agent, "Options"); options != nil && !empty(options) {
		out["options"] = application.MaskSecrets(options)
	}
	if _, set := out["timeout"]; !set && !empty(agent["Timeout"]) {
		out["timeout"] = agent["Timeout"]
	}
	if v, ok := agent["Conversation"]; ok && !empty(v) {
		omitted["conversation"] = true
	}
}

func snake(s string) string {
	var sb strings.Builder
	for i, r := range s {
		if i > 0 && r >= 'A' && r <= 'Z' {
			sb.WriteByte('_')
		}
		sb.WriteRune(r)
	}
	return strings.ToLower(sb.String())
}
