package httpapi_test

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const specPath = "../../../../api/operator/openapi.yaml"

func loadSpec(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(specPath)
	must(t, err)
	var spec map[string]any
	must(t, yaml.Unmarshal(data, &spec))
	return spec
}

func TestTheSpecificationDocumentsEveryRouteOfTheHandlerAndNoOther(t *testing.T) {
	var got []string
	for path, item := range loadSpec(t)["paths"].(map[string]any) {
		for method := range item.(map[string]any) {
			got = append(got, method+" "+path)
		}
	}
	sort.Strings(got)

	want := []string{
		"get /v1/budgets", "get /v1/model-credential", "get /v1/projects", "get /v1/projects/{name}/budget", "get /v1/projects/{name}/merge-requests/state", "get /v1/runs", "get /v1/runs/{id}", "get /v1/runs/{id}/events", "get /v1/usage", "post /v1/projects", "post /v1/projects/{name}/credentials", "post /v1/projects/{name}/merge-requests", "post /v1/projects/{name}/merge-requests/{number}/merge", "post /v1/repositories/{owner}/{repo}/preparation", "post /v1/repositories/{owner}/{repo}/project", "post /v1/repositories/{owner}/{repo}/pulls", "post /v1/runs", "post /v1/runs/{id}/cancel", "post /v1/stacks/check", "put /v1/model-credential", "put /v1/projects/{name}/budget",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %v, want %v", got, want)
			break
		}
	}
}

func TestTheSpecificationRequiresTheBearerTokenAndListsTheErrorCodesOfTheContract(t *testing.T) {
	spec := loadSpec(t)

	schemes := spec["components"].(map[string]any)["securitySchemes"].(map[string]any)
	bearer, _ := schemes["bearer"].(map[string]any)
	if bearer["type"] != "http" || bearer["scheme"] != "bearer" || spec["security"] == nil {
		t.Errorf("got %v, security %v", schemes, spec["security"])
	}
	code := spec["components"].(map[string]any)["schemas"].(map[string]any)["Error"].(map[string]any)["properties"].(map[string]any)["error"].(map[string]any)["properties"].(map[string]any)["code"].(map[string]any)
	var codes []string
	for _, c := range code["enum"].([]any) {
		codes = append(codes, c.(string))
	}
	contract := example(t, "error.json") // the example carries one code; the schema file lists them all
	_ = contract
	want := map[string]bool{"unauthorized": true, "project_unknown": true, "input_invalid": true, "run_unknown": true, "run_terminal": true, "stack_invalid": true, "stack_refused": true, "stack_unsupported": true, "credentials_missing": true, "image_missing": true, "image_outside_registry": true, "unreachable": true, "budget_exhausted": true, "budget_unreadable": true, "budget_invalid": true, "branch_not_mergeable": true, "merge_request_not_found": true, "not_fast_forward": true, "head_moved": true, "forge_refused": true, "forge_unavailable": true, "merge_pending": true}
	if len(codes) != len(want) {
		t.Fatalf("got %v", codes)
	}
	for _, c := range codes {
		if !want[c] {
			t.Errorf("the code %q is not one the handler answers", c)
		}
	}
}

func TestTheSpecificationNeverAsksForAnInputValueInAResponse(t *testing.T) {
	run := loadSpec(t)["components"].(map[string]any)["schemas"].(map[string]any)["Run"].(map[string]any)["properties"].(map[string]any)

	inputs := run["inputs"].(map[string]any)
	if inputs["type"] != "array" || inputs["items"].(map[string]any)["type"] != "string" {
		t.Errorf("got %v", inputs)
	}
}

// node walks the spec along keys and fails the test when a key is missing.
func node(t *testing.T, root any, keys ...string) any {
	t.Helper()
	cur := root
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok || m[k] == nil {
			t.Fatalf("the specification has no %v", keys)
		}
		cur = m[k]
	}
	return cur
}

func TestTheSpecificationDocumentsTheListOfProjects(t *testing.T) {
	spec := loadSpec(t)

	list := node(t, spec, "paths", "/v1/projects", "get")
	if got := node(t, list, "operationId"); got != "listProjects" {
		t.Errorf("operationId: got %v", got)
	}
	if got := fmt.Sprint(node(t, list, "security")); got != "[map[bearer:[]]]" {
		t.Errorf("security: got %v", got)
	}
	if got := node(t, list, "responses", "200", "content", "application/json", "schema", "$ref"); got != "#/components/schemas/ProjectList" {
		t.Errorf("200: got %v", got)
	}
	for _, status := range []string{"401", "503"} {
		node(t, list, "responses", status)
	}

	conflict := fmt.Sprint(node(t, spec, "paths", "/v1/projects", "post", "responses", "409", "description"))
	for _, code := range []string{"repository_conflict", "namespace_foreign"} {
		if !strings.Contains(conflict, code) {
			t.Errorf("the 409 of the preparation does not name %s: %q", code, conflict)
		}
	}

	repository := fmt.Sprint(node(t, spec, "components", "schemas", "ProjectPreparation", "properties", "repository", "description"))
	for _, prefix := range []string{"github.com:", "gitlab.com:"} {
		if !strings.Contains(repository, prefix) {
			t.Errorf("the repository of the preparation does not name %s: %q", prefix, repository)
		}
	}

	projectList := node(t, spec, "components", "schemas", "ProjectList")
	if got := fmt.Sprint(node(t, projectList, "required")); got != "[projects]" {
		t.Errorf("ProjectList required: got %v", got)
	}
	item := node(t, projectList, "properties", "projects", "items")
	if node(t, projectList, "properties", "projects", "type") != "array" ||
		node(t, item, "properties", "name", "type") != "string" ||
		node(t, item, "properties", "repository", "type") != "string" ||
		fmt.Sprint(node(t, item, "required")) != "[name]" {
		t.Errorf("ProjectList projects: got %v", node(t, projectList, "properties", "projects"))
	}

	for _, c := range node(t, spec, "components", "schemas", "Error", "properties", "error", "properties", "code", "enum").([]any) {
		if c == "repository_conflict" || c == "project_list_off" {
			t.Errorf("the code %q is documented per response, not in the enum of Error", c)
		}
	}
}

// The key of the model of the cluster is written, never read: only its state comes back, under the admin token.
func TestTheSpecificationDocumentsTheKeyOfTheClusterWithoutItsValue(t *testing.T) {
	spec := loadSpec(t)
	for _, method := range []string{"get", "put"} {
		op := node(t, spec, "paths", "/v1/model-credential", method)
		if got := fmt.Sprint(node(t, op, "security")); got != "[map[admin:[]]]" {
			t.Errorf("%s security: got %v", method, got)
		}
		if got := node(t, op, "responses", "200", "content", "application/json", "schema", "$ref"); got != "#/components/schemas/ModelCredentialState" {
			t.Errorf("%s 200: got %v", method, got)
		}
	}
	value := node(t, spec, "components", "schemas", "ModelCredential", "properties", "value")
	if got := node(t, value, "writeOnly"); got != true {
		t.Errorf("value writeOnly: got %v", got)
	}
	state := node(t, spec, "components", "schemas", "ModelCredentialState", "properties").(map[string]any)
	if len(state) != 3 || state["set"] == nil || state["kind"] == nil || state["updated_at"] == nil {
		t.Errorf("ModelCredentialState properties: got %v, want set, kind and updated_at only", state)
	}
}

// The project of a repository: the token of the runs or the admin token, 200 or 201 with the state of each step, and the
// codes of each refusal in the description of its response, not in the enum of Error.
func TestTheSpecificationDocumentsTheProjectOfARepository(t *testing.T) {
	spec := loadSpec(t)
	op := node(t, spec, "paths", "/v1/repositories/{owner}/{repo}/project", "post")
	if got := node(t, op, "operationId"); got != "prepareRepositoryProject" {
		t.Errorf("operationId: got %v", got)
	}
	if got := fmt.Sprint(node(t, op, "security")); got != "[map[bearer:[]] map[admin:[]]]" {
		t.Errorf("security: got %v", got)
	}
	for _, status := range []string{"200", "201"} {
		if got := node(t, op, "responses", status, "content", "application/json", "schema", "$ref"); got != "#/components/schemas/RepositoryProject" {
			t.Errorf("%s: got %v", status, got)
		}
	}
	for status, code := range map[string]string{"404": "repository_unknown", "422": "repository_external", "409": "project_not_ready", "502": "forge_refused", "503": "admin_disabled"} {
		if d := fmt.Sprint(node(t, op, "responses", status, "description")); !strings.Contains(d, code) {
			t.Errorf("%s does not name %s: %q", status, code, d)
		}
	}
	node(t, op, "responses", "401")
	state := node(t, spec, "components", "schemas", "RepositoryProject")
	if got := fmt.Sprint(node(t, state, "required")); got != "[project repository ready steps]" {
		t.Errorf("RepositoryProject required: got %v", got)
	}
	step := node(t, state, "properties", "steps", "items")
	if got := fmt.Sprint(node(t, step, "required")); got != "[name status]" {
		t.Errorf("step required: got %v", got)
	}
	for _, field := range []string{"project", "step", "cause"} {
		node(t, spec, "components", "schemas", "Error", "properties", "error", "properties", field)
	}
	node(t, spec, "components", "schemas", "ProjectList", "properties", "projects", "items", "properties", "full_name")
	for _, c := range node(t, spec, "components", "schemas", "Error", "properties", "error", "properties", "code", "enum").([]any) {
		if c == "repository_unknown" || c == "repository_external" || c == "project_not_ready" {
			t.Errorf("the code %q is documented per response, not in the enum of Error", c)
		}
	}
}
