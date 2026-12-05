package awfserve_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/infrastructure/awfserve"
)

// richJSON is what awf serve answered for demo-rich.yaml (testdata/demo-rich.yaml), with a few fields added that a
// server must keep to itself: the folder it runs from, its environment, its plugins, an API key in the options of an agent.
func richJSON(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/demo-rich.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// serving answers like awf serve: each path of `answers` with its body, anything else with 404.
func serving(t *testing.T, answers map[string]string) (*httptest.Server, *atomic.Value) {
	t.Helper()
	var last atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last.Store(r.URL.EscapedPath())
		body, ok := answers[r.URL.EscapedPath()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &last
}

func definitionOf(t *testing.T, workflow string, answers map[string]string) (application.WorkflowDefinition, error) {
	t.Helper()
	srv, _ := serving(t, answers)
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: srv.URL})
	return awfserve.NewDefinitions(d).Definition(context.Background(), "park", workflow)
}

// normalized brings a value to what JSON makes of it (numbers as float64, lists as []any), so that a value read
// from YAML and one read from awf serve compare.
func normalized(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheTranslationGivesWhatTheFileOnDiskSays(t *testing.T) {
	got, err := definitionOf(t, "demo-rich", map[string]string{"/api/workflows/local/demo-rich": richJSON(t)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/demo-rich.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Name        string           `yaml:"name"`
		Version     string           `yaml:"version"`
		Description string           `yaml:"description"`
		Inputs      []map[string]any `yaml:"inputs"`
		States      map[string]any   `yaml:"states"`
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if got.Name != file.Name || got.Version != file.Version || got.Description != file.Description || got.Initial != file.States["initial"] {
		t.Fatalf("header = %q %q %q %q", got.Name, got.Version, got.Description, got.Initial)
	}
	if !reflect.DeepEqual(normalized(t, got.Inputs), normalized(t, file.Inputs)) {
		t.Fatalf("inputs:\n got  %v\n want %v", got.Inputs, file.Inputs)
	}

	byName := map[string]map[string]any{}
	for _, s := range got.Steps {
		byName[s["name"].(string)] = s
	}
	for name, v := range file.States {
		if name == "initial" {
			continue
		}
		want := v.(map[string]any)
		step := byName[name]
		if step == nil {
			t.Errorf("step %s is missing", name)
			continue
		}
		if options, ok := step["options"].(map[string]any); ok && options["api_key"] != nil {
			// The test data adds a key the file does not have, to prove that it is masked: set it aside to compare the rest.
			if options["api_key"] != "***" {
				t.Errorf("%s: the key is not masked: %v", name, options["api_key"])
			}
			rest := map[string]any{}
			for k, v := range options {
				if k != "api_key" {
					rest[k] = v
				}
			}
			step["options"] = rest
		}
		for field, wantValue := range want {
			gotValue, present := step[field]
			if !present {
				t.Errorf("%s.%s is missing, the file says %v", name, field, wantValue)
				continue
			}
			if !reflect.DeepEqual(normalized(t, gotValue), normalized(t, wantValue)) {
				t.Errorf("%s.%s = %v, the file says %v", name, field, gotValue, wantValue)
			}
		}
		for field := range step { // nothing is invented: every field is in the file, apart from the name
			if _, inFile := want[field]; !inFile && field != "name" {
				t.Errorf("%s.%s = %v is not in the file", name, field, step[field])
			}
		}
	}
	if len(got.Steps) != len(file.States)-1 {
		t.Errorf("%d steps, the file has %d", len(got.Steps), len(file.States)-1)
	}
}

func TestNothingThatMustStayWithTheServerLeavesTheAdapter(t *testing.T) {
	got, err := definitionOf(t, "demo-rich", map[string]string{"/api/workflows/local/demo-rich": richJSON(t)})
	if err != nil {
		t.Fatal(err)
	}
	everything := fmt.Sprintf("%#v", got)
	for _, secret := range []string{"fake-park", "FAKE_SECRET_ACCESS_KEY", "internal-plugin", "sk-live-123456", "SourceDir"} {
		if strings.Contains(everything, secret) {
			t.Errorf("%q reaches the caller: %s", secret, everything)
		}
	}
	ask := stepNamed(t, got, "ask")
	options := ask["options"].(map[string]any)
	if options["api_key"] != "***" || options["model"] != "sonnet" {
		t.Fatalf("options = %v: the key must be masked and the rest kept", options)
	}
}

func stepNamed(t *testing.T, d application.WorkflowDefinition, name string) map[string]any {
	t.Helper()
	for _, s := range d.Steps {
		if s["name"] == name {
			return s
		}
	}
	t.Fatalf("no step %q in %v", name, d.Steps)
	return nil
}

func TestWhatTheEditorCannotShowIsReportedAndNothingIsGuessed(t *testing.T) {
	got, err := definitionOf(t, "demo-rich", map[string]string{"/api/workflows/local/demo-rich": richJSON(t)})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.OmittedFields, []string{"capture", "env"}) {
		t.Fatalf("omitted = %v", got.OmittedFields)
	}
	if _, present := stepNamed(t, got, "prepare")["capture"]; present {
		t.Fatal("a field that is not translated must not appear half translated")
	}
}

func TestTheStepsFollowTheFlowFromTheInitialStepThenTheUnreachableOnesByName(t *testing.T) {
	got, err := definitionOf(t, "demo-rich", map[string]string{"/api/workflows/local/demo-rich": richJSON(t)})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range got.Steps {
		order = append(order, s["name"].(string))
	}
	// From prepare: fanout, failed (on_success, on_failure); then fanout's each, lint, test; each's work, poll; lint's done;
	// poll's probe, sub; sub's ask.
	want := []string{"prepare", "fanout", "failed", "each", "lint", "test", "work", "poll", "done", "probe", "sub", "ask"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v\n want %v", order, want)
	}
	again, _ := definitionOf(t, "demo-rich", map[string]string{"/api/workflows/local/demo-rich": richJSON(t)})
	for i := range again.Steps {
		if again.Steps[i]["name"] != got.Steps[i]["name"] {
			t.Fatal("the order changes from one read to the next")
		}
	}
}

func TestAStepNoLinkReachesComesLastByName(t *testing.T) {
	body := `{"body":{"Name":"w","Initial":"a","Steps":{
		"a":{"Name":"a","Type":"command","Command":"x","OnSuccess":"b"},
		"b":{"Name":"b","Type":"terminal","Status":"success"},
		"zz":{"Name":"zz","Type":"terminal","Status":"success"},
		"orphan":{"Name":"orphan","Type":"terminal","Status":"success"}}}}`
	got, err := definitionOf(t, "w", map[string]string{"/api/workflows/local/w": body})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range got.Steps {
		order = append(order, s["name"].(string))
	}
	if !reflect.DeepEqual(order, []string{"a", "b", "orphan", "zz"}) {
		t.Fatalf("order = %v", order)
	}
}

func TestTheScopeComesFromTheNameOfTheWorkflowAndEachSegmentIsEscaped(t *testing.T) {
	body := `{"body":{"Name":"w","Initial":"a","Steps":{"a":{"Name":"a","Type":"terminal","Status":"success"}}}}`
	srv, last := serving(t, map[string]string{
		"/api/workflows/local/plain":        body,
		"/api/workflows/speckit/helper":     body,
		"/api/workflows/local/with%20space": body,
	})
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: srv.URL})
	source := awfserve.NewDefinitions(d)
	for workflow, wantPath := range map[string]string{
		"plain": "/api/workflows/local/plain", "speckit/helper": "/api/workflows/speckit/helper", "with space": "/api/workflows/local/with%20space",
	} {
		if _, err := source.Definition(context.Background(), "park", workflow); err != nil {
			t.Fatalf("%s: %v", workflow, err)
		}
		if last.Load() != wantPath {
			t.Errorf("%s asked %v, want %s", workflow, last.Load(), wantPath)
		}
	}
}

func TestAServerThatDoesNotKnowTheWorkflowIsNotFound(t *testing.T) {
	_, err := definitionOf(t, "gone", map[string]string{})
	var missing *application.WorkflowNotFoundError
	if !errors.As(err, &missing) || missing.Project != "park" || missing.Workflow != "gone" {
		t.Fatalf("err = %v", err)
	}
}

func TestTheProjectIsMatchedOnTheExactStringTheSourceStamped(t *testing.T) {
	srv, _ := serving(t, map[string]string{})
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: srv.URL})
	source := awfserve.NewDefinitions(d)
	for _, project := range []string{"Park", "other", ""} {
		_, err := source.Definition(context.Background(), project, "w")
		var unknown *application.ServerNotRegisteredError
		if !errors.As(err, &unknown) || unknown.Project != project {
			t.Errorf("%q: err = %v", project, err)
		}
	}
}

func TestAServerThatDoesNotAnswerOrAnswersWrongIsUnavailableWithItsCause(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()
	cases := map[string]func(t *testing.T) application.WorkflowDefinition{}
	_ = cases
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: downURL})
	_, err := awfserve.NewDefinitions(d).Definition(context.Background(), "park", "w")
	var unavailable *application.WorkflowSourceUnavailableError
	var unreachable *awfserve.UnreachableError
	if !errors.As(err, &unavailable) || !errors.As(err, &unreachable) || unavailable.Project != "park" {
		t.Fatalf("stopped server: err = %v", err)
	}

	for label, body := range map[string]string{
		"not wrapped":     `{"Name":"w","Initial":"a","Steps":{}}`,
		"not json":        `<html>`,
		"no initial step": `{"body":{"Name":"w","Initial":"missing","Steps":{"a":{"Name":"a","Type":"terminal"}}}}`,
	} {
		_, err := definitionOf(t, "w", map[string]string{"/api/workflows/local/w": body})
		var notAWF *awfserve.NotAWFError
		if !errors.As(err, &unavailable) || !errors.As(err, &notAWF) {
			t.Errorf("%s: err = %v", label, err)
		}
	}
}

func TestAnUnreadableDirectoryMakesTheSourceUnavailable(t *testing.T) {
	boom := errors.New("registry unreadable")
	_, err := awfserve.NewDefinitions(&directory{err: boom}).Definition(context.Background(), "park", "w")
	var unavailable *application.WorkflowSourceUnavailableError
	if !errors.As(err, &unavailable) || !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestSecretsAreMaskedInInputsDefaultsAndCallsButTheRestIsKept(t *testing.T) {
	body := `{"body":{"Name":"w","Initial":"a",
		"Inputs":[{"Name":"GITHUB_TOKEN","Type":"string","Default":"ghp_abc","Required":false},{"Name":"env","Type":"string","Default":"dev"}],
		"Steps":{
			"a":{"Name":"a","Type":"call_workflow","OnSuccess":"b","CallWorkflow":{"Workflow":"child","Inputs":{"password":"hunter2","region":"eu"},"Outputs":{"r":"x"}}},
			"b":{"Name":"b","Type":"operation","Operation":"github.get_issue","OnSuccess":"c","OperationInputs":{"auth":{"API_KEY":"k","scope":"read"}}},
			"c":{"Name":"c","Type":"terminal","Status":"success"}}}}`
	got, err := definitionOf(t, "w", map[string]string{"/api/workflows/local/w": body})
	if err != nil {
		t.Fatal(err)
	}
	if got.Inputs[0]["default"] != "***" || got.Inputs[1]["default"] != "dev" {
		t.Fatalf("inputs = %v", got.Inputs)
	}
	call := stepNamed(t, got, "a")["inputs"].(map[string]any)
	if call["password"] != "***" || call["region"] != "eu" {
		t.Fatalf("call inputs = %v", call)
	}
	op := stepNamed(t, got, "b")["inputs"].(map[string]any)["auth"].(map[string]any)
	if op["API_KEY"] != "***" || op["scope"] != "read" {
		t.Fatalf("operation inputs = %v", op)
	}
	if strings.Contains(fmt.Sprintf("%v", got), "hunter2") || strings.Contains(fmt.Sprintf("%v", got), "ghp_abc") {
		t.Fatal("a secret reaches the caller")
	}
}

func TestRetryDelaysAreWrittenAsDurationsAndDefaultsAreLeftOut(t *testing.T) {
	body := `{"body":{"Name":"w","Initial":"a","Steps":{"a":{"Name":"a","Type":"command","Command":"x","OnSuccess":"b",
		"Retry":{"MaxAttempts":4,"InitialDelayMs":1500,"MaxDelayMs":60000,"Backoff":"linear","Multiplier":2,"Jitter":0.1,"RetryableExitCodes":[1,22]}},
		"b":{"Name":"b","Type":"terminal","Status":"success"}}}}`
	got, err := definitionOf(t, "w", map[string]string{"/api/workflows/local/w": body})
	if err != nil {
		t.Fatal(err)
	}
	retry := stepNamed(t, got, "a")["retry"].(map[string]any)
	want := map[string]any{"max_attempts": float64(4), "initial_delay": "1500ms", "max_delay": "1m", "backoff": "linear", "jitter": 0.1, "retryable_exit_codes": []any{float64(1), float64(22)}}
	if !reflect.DeepEqual(retry, want) {
		t.Fatalf("retry = %v\n want %v", retry, want)
	}
}

func TestALoopBoundTheAuthorDidNotWriteIsNotShownAndATypeOfStepIsNamedAsInAWorkflow(t *testing.T) {
	body := `{"body":{"Name":"w","Initial":"loop","Steps":{
		"loop":{"Name":"loop","Type":"for_each","Loop":{"Type":"for_each","Items":"[1]","Body":["a"],"MaxIterations":100,"MaxIterationsExplicitlySet":false,"OnComplete":"end"}},
		"a":{"Name":"a","Type":"command","Command":"x","OnSuccess":"end"},
		"end":{"Name":"end","Type":"terminal","Status":"success"}}}}`
	got, err := definitionOf(t, "w", map[string]string{"/api/workflows/local/w": body})
	if err != nil {
		t.Fatal(err)
	}
	if _, present := stepNamed(t, got, "loop")["max_iterations"]; present {
		t.Fatal("the default bound of AWF was shown as if the author wrote it")
	}
	if stepNamed(t, got, "a")["type"] != "step" {
		t.Fatalf("a step of command is a `step` in a workflow: %v", stepNamed(t, got, "a"))
	}
}

func TestAFieldOfALaterAWFIsReportedAsOmittedAndNotGuessed(t *testing.T) {
	body := `{"body":{"Name":"w","Initial":"a","Steps":{"a":{"Name":"a","Type":"terminal","Status":"success","FutureThing":{"x":1}}}}}`
	got, err := definitionOf(t, "w", map[string]string{"/api/workflows/local/w": body})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.OmittedFields, []string{"future_thing"}) {
		t.Fatalf("omitted = %v", got.OmittedFields)
	}
	if _, present := stepNamed(t, got, "a")["future_thing"]; present {
		t.Fatal("an unknown field must not be forwarded")
	}
}
