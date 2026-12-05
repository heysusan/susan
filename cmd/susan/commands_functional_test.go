package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

func example(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "susan", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func decodeRun(t *testing.T, name string) domain.Run {
	t.Helper()
	var run domain.Run
	if err := json.Unmarshal(example(t, name), &run); err != nil {
		t.Fatal(err)
	}
	return run
}

// fake is the operator of the tests: it records what the commands ask and answers with fixed values.
type fake struct {
	run     domain.Run
	item    string
	created bool
	runs    []domain.Run
	err     error
	called  string
	submit  application.Submission
	id      string
	filters application.ListFilter
	report  domain.StackReport
	check   domain.StackCheck
}

func (f *fake) Submit(_ context.Context, s application.Submission) (domain.Submitted, error) {
	f.called, f.submit = "submit", s
	return domain.Submitted{Run: f.run, Item: f.item, ItemCreated: f.created}, f.err
}
func (f *fake) Get(_ context.Context, id string) (domain.Run, error) {
	f.called, f.id = "get", id
	return f.run, f.err
}
func (f *fake) List(_ context.Context, filter application.ListFilter) ([]domain.Run, error) {
	f.called, f.filters = "list", filter
	return f.runs, f.err
}
func (f *fake) Cancel(_ context.Context, id string) (domain.Run, error) {
	f.called, f.id = "cancel", id
	return f.run, f.err
}

func (f *fake) CheckStack(_ context.Context, c domain.StackCheck) (domain.StackReport, error) {
	f.called, f.check = "check", c
	return f.report, f.err
}

// run executes a command line against the fake and returns the exit code and both outputs.
func run(t *testing.T, f *fake, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), args, Deps{
		Open:      func() (Session, error) { return Session{Dashboard: f, Endpoint: testEndpoint}, nil },
		Requester: func() string { return "alice" },
		Stdout:    &out, Stderr: &errOut,
	})
	return code, out.String(), errOut.String()
}

func decodeRuns(t *testing.T, name string) []domain.Run {
	t.Helper()
	var list struct {
		Runs []domain.Run `json:"runs"`
	}
	if err := json.Unmarshal(example(t, name), &list); err != nil {
		t.Fatal(err)
	}
	return list.Runs
}

func sameJSON(t *testing.T, got string, want []byte) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("not JSON: %v: %q", err, got)
	}
	_ = json.Unmarshal(want, &w)
	if !reflect.DeepEqual(g, w) {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

// Scenarios "Soumission" and "Run en file d'attente": the run, its state, its place in the queue and its item.
func TestSubmitPrintsTheRunItsQueuePositionAndItsItem(t *testing.T) {
	f := &fake{run: decodeRun(t, "run.json"), item: "item-abc", created: true}
	code, out, errOut := run(t, f, "submit", "--project", "nexus-dashboard", "--workflow", "factory/apply-change", "--input", "change=x", "--input", "max_tasks=3")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, "wr-7f3a") || !strings.Contains(out, "queued (position 2)") {
		t.Errorf("stdout = %q", out)
	}
	if line := itemLine(out); !strings.HasPrefix(line, "Item : item-abc") || !strings.Contains(line, "(créé)") {
		t.Errorf("item line %q in stdout %q", line, out)
	}
	want := application.Submission{
		Project: "nexus-dashboard", Workflow: "factory/apply-change", Inputs: map[string]string{"change": "x", "max_tasks": "3"}, Requester: "alice",
	}
	if !reflect.DeepEqual(f.submit, want) {
		t.Errorf("submission = %+v", f.submit)
	}
}

// itemLine is the line of the output that names the item of the run, or an empty string.
func itemLine(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Item : ") {
			return line
		}
	}
	return ""
}

// An item the dashboard found, and did not create, is not marked as created.
func TestSubmitOfAFoundItemDoesNotSayCreated(t *testing.T) {
	f := &fake{run: decodeRun(t, "run.json"), item: "item-abc"}
	code, out, _ := run(t, f, "submit", "--project", "p", "--workflow", "w")
	if line := itemLine(out); code != 0 || !strings.HasPrefix(line, "Item : item-abc") || strings.Contains(line, "(créé)") {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

// Scenario "Soumission pour un item donné": --item and the requester reach the submission.
func TestSubmitForAGivenItem(t *testing.T) {
	f := &fake{run: decodeRun(t, "run.json"), item: "item-abc"}
	code, out, errOut := run(t, f, "submit", "--project", "p", "--workflow", "w", "--item", "item-abc", "--output", "json")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	want := application.Submission{Project: "p", Workflow: "w", Item: "item-abc", Requester: "alice"}
	if !reflect.DeepEqual(f.submit, want) {
		t.Errorf("submission = %+v", f.submit)
	}
	sameJSON(t, out, submissionJSON(t, "item-abc", false))
}

// submissionJSON is the submission shape of design D2: the run as the operator returned it, the item, item_created.
func submissionJSON(t *testing.T, item string, created bool) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"run": json.RawMessage(example(t, "run.json")), "item": item, "item_created": created})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestInputValueMayContainEquals(t *testing.T) {
	f := &fake{run: decodeRun(t, "run.json")}
	if code, _, _ := run(t, f, "submit", "--project", "p", "--workflow", "w", "--input", "query=a=b"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if f.submit.Inputs["query"] != "a=b" {
		t.Errorf("inputs = %v", f.submit.Inputs)
	}
}

func TestJSONOutputIsTheContractShape(t *testing.T) {
	failed := decodeRun(t, "run-failed.json")
	cases := []struct {
		args []string
		file string
		fake *fake
	}{
		{[]string{"get", "wr-7f3b", "--output", "json"}, "run-failed.json", &fake{run: failed}},
		{[]string{"cancel", "wr-7f3b", "--output", "json"}, "run-failed.json", &fake{run: failed}},
		{[]string{"list", "--output", "json"}, "runs.json", &fake{runs: decodeRuns(t, "runs.json")}},
	}
	for _, c := range cases {
		code, out, errOut := run(t, c.fake, c.args...)
		if code != 0 || errOut != "" {
			t.Errorf("%v: exit %d, stderr %q", c.args, code, errOut)
			continue
		}
		sameJSON(t, out, example(t, c.file))
	}
}

func TestGetAndCancelNameTheRun(t *testing.T) {
	f := &fake{run: decodeRun(t, "run-failed.json")}
	for _, cmd := range []string{"get", "cancel"} {
		code, out, _ := run(t, f, cmd, "wr-7f3b")
		if code != 0 || f.called != cmd || f.id != "wr-7f3b" || !strings.Contains(out, "wr-7f3b") || !strings.Contains(out, "failed") {
			t.Errorf("%s: exit %d, called %q, id %q, stdout %q", cmd, code, f.called, f.id, out)
		}
	}
}

func TestListFiltersAndPrintsOneLinePerRun(t *testing.T) {
	f := &fake{runs: decodeRuns(t, "runs.json")}
	code, out, _ := run(t, f, "list", "--project", "nexus-dashboard", "--state", "running")
	if code != 0 || !reflect.DeepEqual(f.filters, application.ListFilter{Project: "nexus-dashboard", State: "running"}) {
		t.Fatalf("exit %d, filters %+v", code, f.filters)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "wr-7f3a") || !strings.Contains(lines[0], "running") {
		t.Errorf("stdout = %q", out)
	}
}

func TestEmptyList(t *testing.T) {
	f := &fake{}
	code, out, _ := run(t, f, "list")
	if code != 0 || strings.TrimSpace(out) == "" {
		t.Errorf("text: exit %d, stdout %q (say that there is no run)", code, out)
	}
	_, out, _ = run(t, f, "list", "--output", "json")
	sameJSON(t, out, []byte(`{"runs":[]}`))
}

func TestUsageErrorsExitWithTwoAndNeverReachTheOperator(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"frobnicate"},
		{"submit", "--workflow", "w"},
		{"submit", "--project", "p"},
		{"submit", "--project", "p", "--workflow", "w", "--input", "no-equals"},
		{"submit", "--project", "p", "--workflow", "w", "--input", "=value"},
		{"submit", "--project", "p", "--workflow", "w", "--input", "a=1", "--input", "a=2"},
		{"submit", "--project", "p", "--workflow", "w", "--unknown"},
		{"submit", "--project", "p", "--workflow", "w", "extra"},
		{"submit", "--project", "p", "--workflow", "w", "--item"},
		{"get"},
		{"get", "a", "b"},
		{"cancel"},
		{"list", "extra"},
		{"list", "--output", "yaml"},
	} {
		f := &fake{}
		code, out, errOut := run(t, f, args...)
		if code != 2 || f.called != "" || out != "" || strings.TrimSpace(errOut) == "" {
			t.Errorf("%v: exit %d, called %q, stdout %q, stderr %q", args, code, f.called, out, errOut)
		}
	}
}

func TestHelpListsTheCommands(t *testing.T) {
	code, out, _ := run(t, &fake{}, "--help")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, name := range []string{"susan submit", "susan list", "susan get", "susan cancel", "SUSAN_ENDPOINT", "SUSAN_TOKEN"} {
		if !strings.Contains(out, name) {
			t.Errorf("help misses %s: %q", name, out)
		}
	}
}

func TestConfigurationFailureStopsBeforeTheOperator(t *testing.T) {
	var out, errOut bytes.Buffer
	deps := Deps{Open: func() (Session, error) { return Session{}, &ConfigMissingError{} }, Stdout: &out, Stderr: &errOut}

	if code := Execute(context.Background(), []string{"get", "wr-1"}, deps); code != 2 || out.Len() != 0 || errOut.Len() == 0 {
		t.Errorf("text: exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	errOut.Reset()
	if code := Execute(context.Background(), []string{"get", "wr-1", "--output", "json"}, deps); code != 2 {
		t.Errorf("json: exit %d", code)
	}
	var got struct{ Error struct{ Code string } }
	if err := json.Unmarshal(errOut.Bytes(), &got); err != nil || got.Error.Code != "config_missing" {
		t.Errorf("stderr = %q (%v)", errOut.String(), err)
	}
}

func TestOperatorErrorsBecomeFailuresWithTheContractExitCodes(t *testing.T) {
	cases := []struct {
		code string
		exit int
	}{
		{"unauthorized", 2}, {"unreachable", 2}, {"operator_unreachable", 2}, {"operator_unauthorized", 2},
		{"project_unknown", 2}, {"input_invalid", 2}, {"run_unknown", 2}, {"run_terminal", 2},
		{"item_unknown", 2}, {"item_ambiguous", 2}, {"item_mismatch", 2}, {"run_not_started", 2},
	}
	for _, c := range cases {
		f := &fake{err: &application.DashboardError{Code: c.code, Subject: "demo", Err: errors.New("boom")}}
		code, out, errOut := run(t, f, "get", "demo", "--output", "json")
		var got struct {
			Error struct{ Code, Title, Hint string }
		}
		if err := json.Unmarshal([]byte(errOut), &got); err != nil {
			t.Errorf("%s: stderr %q", c.code, errOut)
			continue
		}
		if code != c.exit || out != "" || got.Error.Code != c.code || got.Error.Title == "" || got.Error.Hint == "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", c.code, code, out, errOut)
		}
		if strings.Contains(errOut, "boom") {
			t.Errorf("%s: the cause leaks: %q", c.code, errOut)
		}
	}
}

func TestFailureNamesTheProjectOrTheRun(t *testing.T) {
	for code, subject := range map[string]string{"project_unknown": "demo", "run_unknown": "wr-9"} {
		f := &fake{err: &application.DashboardError{Code: code, Subject: subject}}
		_, _, errOut := run(t, f, "get", "x")
		if !strings.Contains(errOut, subject) {
			t.Errorf("%s: stderr %q", code, errOut)
		}
	}
}

// The values go to the operator and nowhere else: not in the output of a success, not in the output of a failure.
func TestInputValuesNeverReachTheOutput(t *testing.T) {
	const value = "s3cret-value-42"
	for _, args := range [][]string{
		{"submit", "--project", "p", "--workflow", "w", "--input", "api_key=" + value},
		{"submit", "--project", "p", "--workflow", "w", "--input", "api_key=" + value, "--output", "json"},
		{"submit", "--project", "p", "--workflow", "w", "--input", "api_key=" + value, "--unknown"},
		{"submit", "--project", "p", "--workflow", "w", "--input", "api_key=" + value, "--input", "api_key=" + value},
	} {
		for _, f := range []*fake{
			{run: decodeRun(t, "run.json")},
			{err: &application.DashboardError{Code: "input_invalid", Subject: "p", Err: errors.New("rejected " + value)}},
		} {
			_, out, errOut := run(t, f, args...)
			if strings.Contains(out, value) || strings.Contains(errOut, value) {
				t.Errorf("%v: the value leaks: stdout %q, stderr %q", args, out, errOut)
			}
		}
	}
}

// Follow and Usage are covered against the fake dashboard in dashboard_functional_test.go; the fake only has to satisfy the port.
func (f *fake) Follow(context.Context, string, func(domain.Event) error) error { return f.err }
func (f *fake) Usage(context.Context, application.UsageQuery) (domain.Usage, error) {
	return domain.Usage{}, f.err
}

// stacks is the in-memory StackSource of the unit tests: it returns a fixed stack and records the folders it reads.
type stacks struct {
	stack domain.LocalStack
	err   error
	dirs  []string
}

func (s *stacks) Read(dir string) (domain.LocalStack, error) {
	s.dirs = append(s.dirs, dir)
	return s.stack, s.err
}

// stackRun executes a command line against the fake operator and the in-memory stack source.
func stackRun(t *testing.T, f *fake, s *stacks, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), args, Deps{
		Open:   func() (Session, error) { return Session{Dashboard: f}, nil },
		Stdout: &out, Stderr: &errOut,
		Stacks: s,
	})
	return code, out.String(), errOut.String()
}

func TestStackCheckSendsTheLocalStackToTheOperatorAndReturnsItsReport(t *testing.T) {
	local := domain.LocalStack{Compose: []string{"compose.yaml"}, Files: map[string]string{"compose.yaml": "services: {}\n"}}
	s := &stacks{stack: local}
	f := &fake{report: domain.StackReport{Verdict: "accepted", Warnings: []domain.StackWarning{}}}
	code, out, errOut := stackRun(t, f, s, "stack", "check", "--project", "p", "--dir", "some/dir", "--output", "json")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !reflect.DeepEqual(s.dirs, []string{"some/dir"}) {
		t.Errorf("folders read = %v", s.dirs)
	}
	want := domain.StackCheck{Project: "p", Stack: local}
	if f.called != "check" || !reflect.DeepEqual(f.check, want) {
		t.Errorf("operator got %q %+v", f.called, f.check)
	}
	sameJSON(t, out, []byte(`{"verdict":"accepted","warnings":[]}`))
}

func TestStackCheckReadsTheCurrentFolderByDefault(t *testing.T) {
	s := &stacks{stack: domain.LocalStack{Compose: []string{"compose.yaml"}}}
	f := &fake{report: domain.StackReport{Verdict: "accepted", Warnings: []domain.StackWarning{}}}
	if code, _, errOut := stackRun(t, f, s, "stack", "check", "--project", "p"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !reflect.DeepEqual(s.dirs, []string{"."}) {
		t.Errorf("folders read = %v", s.dirs)
	}
}

func TestStackCheckUsageErrorsExitWithTwoBeforeAnyRead(t *testing.T) {
	for _, c := range []struct {
		name  string
		args  []string
		title string
	}{
		{"stack alone exits with 2", []string{"stack"}, ""},
		{"stack followed by another word exits with 2", []string{"stack", "autre", "--project", "p"}, ""},
		{"stack check without --project exits with 2", []string{"stack", "check"}, "L'option --project est obligatoire."},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, s := &fake{}, &stacks{}
			code, out, errOut := stackRun(t, f, s, append(c.args, "--output", "json")...)
			if code != 2 || f.called != "" || out != "" || len(s.dirs) != 0 {
				t.Fatalf("exit %d, operator call %q, folders read %v, stdout %q", code, f.called, s.dirs, out)
			}
			var body struct {
				Error Failure `json:"error"`
			}
			if err := json.Unmarshal([]byte(errOut), &body); err != nil {
				t.Fatalf("stderr is not a JSON error: %v: %q", err, errOut)
			}
			if body.Error.Code != "usage" {
				t.Errorf("error code = %q", body.Error.Code)
			}
			// stack is a command: its usage errors do not say that the command does not exist.
			if body.Error.Title == "Cette commande n'existe pas." {
				t.Errorf("title = %q", body.Error.Title)
			}
			if c.title != "" && body.Error.Title != c.title {
				t.Errorf("title = %q, want %q", body.Error.Title, c.title)
			}
		})
	}
}
