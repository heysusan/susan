package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
	"github.com/gplanchat/susan/internal/susancli/infrastructure/projectdir"
)

const reminder = "Vérifié sur le dossier local ; le run lira le commit de la forge."

// project writes .awf/factory.json and the given files into a temporary folder and returns the folder.
func project(t *testing.T, factory string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files[".awf/factory.json"] = factory
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// validProject is a folder whose stack the local reader accepts.
func validProject(t *testing.T) string {
	t.Helper()
	return project(t, `{"runtime":{"files":["compose.yaml"]}}`, map[string]string{"compose.yaml": "services:\n  api:\n    image: nginx\n"})
}

// stackCheck runs susan stack check on a folder with the real local reader and the fake operator. opens counts the
// calls to Open.
func stackCheck(t *testing.T, f *fake, dir string, extra ...string) (code int, out, errOut string, opens int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	args := append([]string{"stack", "check", "--project", "p", "--dir", dir}, extra...)
	code = Execute(context.Background(), args, Deps{
		Open:   func() (Session, error) { opens++; return Session{Dashboard: f}, nil },
		Stdout: &stdout, Stderr: &stderr,
		Stacks: projectdir.New(),
	})
	return code, stdout.String(), stderr.String(), opens
}

func stackFailure(t *testing.T, errOut string) Failure {
	t.Helper()
	var body struct {
		Error Failure `json:"error"`
	}
	if err := json.Unmarshal([]byte(errOut), &body); err != nil {
		t.Fatalf("stderr is not a JSON error: %v: %q", err, errOut)
	}
	return body.Error
}

func lines(out string) []string { return strings.Split(strings.TrimRight(out, "\n"), "\n") }

func TestEssaiABlancDUneStackAcceptedPrintsTheVerdictTheReminderAndEachWarningAndExitsWithZero(t *testing.T) {
	f := &fake{report: domain.StackReport{Verdict: "accepted", Warnings: []domain.StackWarning{
		{Severity: "warning", Service: "api", Feature: "ports.published", Reason: "the port is not published outside the pod"},
		{Severity: "warning", Feature: "profiles", Reason: "no profile is active"},
	}}}
	code, out, errOut, _ := stackCheck(t, f, validProject(t))
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	want := []string{
		"Stack acceptée",
		reminder,
		"warning  api  ports.published  the port is not published outside the pod",
		"warning  -  profiles  no profile is active",
	}
	if got := lines(out); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("stdout =\n%s\nwant\n%s", out, strings.Join(want, "\n"))
	}
	if f.check.Stack.Files["compose.yaml"] == "" || len(f.check.Stack.Compose) != 1 || f.check.Stack.Compose[0] != "compose.yaml" {
		t.Errorf("operator got %+v", f.check)
	}
}

func TestStackRefuseePrintsTheErrorFindingOfThePrivilegedServiceAndExitsWithOne(t *testing.T) {
	f := &fake{report: domain.StackReport{Verdict: "refused", Warnings: []domain.StackWarning{
		{Severity: "error", Service: "db", Feature: "privileged", Reason: "a privileged container is not allowed"},
	}}}
	code, out, errOut, _ := stackCheck(t, f, validProject(t))
	if code != 1 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want nothing after the report", errOut)
	}
	want := []string{"Stack refusée", reminder, "error  db  privileged  a privileged container is not allowed"}
	if got := lines(out); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("stdout =\n%s\nwant\n%s", out, strings.Join(want, "\n"))
	}
}

func TestConstatAvecDetailEndsTheLineWithTheDetailInParentheses(t *testing.T) {
	reason := "the port is not published outside the pod; reach it by the name of the service, inside the pod"
	f := &fake{report: domain.StackReport{Verdict: "accepted", Warnings: []domain.StackWarning{
		{Severity: "warning", Service: "api", Feature: "ports.published", Reason: reason, Detail: "8080:80"},
	}}}
	code, out, errOut, _ := stackCheck(t, f, validProject(t))
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	want := "warning  api  ports.published  " + reason + "  (8080:80)"
	for _, l := range lines(out) {
		if l == want {
			return
		}
	}
	t.Errorf("stdout = %q, want the line %q", out, want)
}

func TestOperateurSansStackExitsWithTwo(t *testing.T) {
	f := &fake{err: &application.DashboardError{Code: "stack_unsupported", Subject: "p"}}
	code, out, errOut, _ := stackCheck(t, f, validProject(t), "--output", "json")
	if code != 2 || out != "" {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
	if got := stackFailure(t, errOut); got.Code != "stack_unsupported" || got.Title != "L'opérateur derrière ce tableau de bord ne lance pas de stack." {
		t.Errorf("error = %+v", got)
	}
}

func TestFichierListeAbsentExitsWithTwoWithoutCallingTheOperator(t *testing.T) {
	dir := project(t, `{"runtime":{"files":["compose.yaml","compose.override.yaml"]}}`, map[string]string{"compose.yaml": "services: {}\n"})
	f := &fake{}
	code, out, errOut, opens := stackCheck(t, f, dir, "--output", "json")
	if code != 2 || out != "" || f.called != "" || opens != 0 {
		t.Fatalf("exit %d, stdout %q, operator call %q, opens %d", code, out, f.called, opens)
	}
	got := stackFailure(t, errOut)
	if got.Code != "stack_config_invalid" || !strings.Contains(got.Title, "compose.override.yaml") {
		t.Errorf("error = %+v", got)
	}
}

func TestStackInvalideSansOperateurConfigureFailsWithStackConfigInvalidBeforeOpen(t *testing.T) {
	t.Setenv("SUSAN_ENDPOINT", "")
	t.Setenv("SUSAN_TOKEN", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := project(t, `{"runtime":{"files":["compose.yaml"]}}`, map[string]string{})
	var stdout, stderr bytes.Buffer
	opens := 0
	code := Execute(context.Background(), []string{"stack", "check", "--project", "p", "--dir", dir, "--output", "json"}, Deps{
		Open:   func() (Session, error) { opens++; return openSession(os.UserConfigDir) },
		Stdout: &stdout, Stderr: &stderr,
		Stacks: projectdir.New(),
	})
	if code != 2 || opens != 0 || stdout.Len() != 0 {
		t.Fatalf("exit %d, opens %d, stdout %q", code, opens, stdout.String())
	}
	if got := stackFailure(t, stderr.String()); got.Code != "stack_config_invalid" {
		t.Errorf("error = %+v", got)
	}
}

func TestSectionRuntimeAbsenteExitsWithTwoWithoutCallingTheOperator(t *testing.T) {
	dir := project(t, `{"workflows":{}}`, map[string]string{})
	f := &fake{}
	code, out, errOut, opens := stackCheck(t, f, dir, "--output", "json")
	if code != 2 || out != "" || f.called != "" || opens != 0 {
		t.Fatalf("exit %d, stdout %q, operator call %q, opens %d", code, out, f.called, opens)
	}
	if got := stackFailure(t, errOut); got.Code != "stack_config_invalid" || got.Title != "Le fichier .awf/factory.json n'a pas de section runtime." {
		t.Errorf("error = %+v", got)
	}
}

func TestSortieJSONIsTheAnswerOfTheOperatorWithoutTheReminder(t *testing.T) {
	answer := []byte(`{"verdict":"refused","warnings":[{"severity":"error","service":"db","feature":"privileged","reason":"a privileged container is not allowed"},{"severity":"warning","service":"api","feature":"ports.published","reason":"not published","detail":"8080:80"}]}`)
	var report domain.StackReport
	if err := json.Unmarshal(answer, &report); err != nil {
		t.Fatal(err)
	}
	f := &fake{report: report}
	code, out, errOut, _ := stackCheck(t, f, validProject(t), "--output", "json")
	if code != 1 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if strings.Contains(out, reminder) {
		t.Errorf("stdout carries the reminder: %q", out)
	}
	sameJSON(t, out, answer)
}
