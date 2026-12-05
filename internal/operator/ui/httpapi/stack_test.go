package httpapi_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

const stackBody = `{"project":"demo","workflow":"w","stack":{"compose":["compose.yaml"],"files":{"compose.yaml":"services: {}"},"profiles":["e2e"],"allow_root":["db"],"repository":{"url":"https://forge.test/demo.git","ref":"ab12cd3"},"image":"localhost:32000/demo/runner-php:1"}}`

func TestASubmissionCarriesTheStackToTheOperator(t *testing.T) {
	r := newRig(t)
	rec := r.do("POST", "/v1/runs", stackBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	stack := r.op.requested[0].Stack
	if stack == nil || stack.Compose[0] != "compose.yaml" || stack.Files["compose.yaml"] != "services: {}" || stack.Profiles[0] != "e2e" ||
		stack.AllowRoot[0] != "db" || stack.Repository.URL != "https://forge.test/demo.git" || stack.Repository.Ref != "ab12cd3" || stack.Image != "localhost:32000/demo/runner-php:1" {
		t.Errorf("stack = %+v", stack)
	}
}

func TestASubmissionWithoutStackCarriesNone(t *testing.T) {
	r := newRig(t)
	r.do("POST", "/v1/runs", `{"project":"demo","workflow":"w"}`)
	if r.op.requested[0].Stack != nil {
		t.Error("a stack appeared from nothing")
	}
}

func TestTheRefusalsOfAStackAnswerUnprocessableWithAReadableCause(t *testing.T) {
	cases := map[string]struct {
		err  error
		code string
	}{
		"invalid":     {&domain.InvalidStackError{Problem: domain.MissingFile, File: "b.yaml"}, "stack_invalid"},
		"not loading": {&application.StackConversionError{Err: errors.New("yaml: line 3")}, "stack_invalid"},
		"refused":     {&application.StackRefusedError{Warnings: []domain.Warning{{Service: "api", Feature: domain.FeaturePrivileged, Reason: "no"}}}, "stack_refused"},
		"unsupported": {&application.StackUnsupportedError{}, "stack_unsupported"},
		"credentials": {&application.CredentialsMissingError{Project: "demo", Secret: "nexus-agent-credentials", Keys: []string{"forge-token"}}, "credentials_missing"},
		"image":       {&application.ImageMissingError{Image: "localhost:32000/demo/runner-php:1"}, "image_missing"},
		"elsewhere":   {&application.ImageOutsideRegistryError{Image: "php:8.4", Registry: "localhost:32000"}, "image_outside_registry"},
	}
	for name, c := range cases {
		r := newRig(t)
		r.op.err = c.err
		rec := r.do("POST", "/v1/runs", stackBody)
		if rec.Code != http.StatusUnprocessableEntity || errorCode(t, rec) != c.code {
			t.Errorf("%s: status = %d, code = %q: %s", name, rec.Code, errorCode(t, rec), rec.Body)
		}
	}
	r := newRig(t)
	r.op.err = &application.StackRefusedError{Warnings: []domain.Warning{{Service: "api", Feature: domain.FeaturePrivileged, Reason: "no"}}}
	body := decode(t, r.do("POST", "/v1/runs", stackBody))["error"].(map[string]any)
	if hint, _ := body["hint"].(string); hint == "" || !contains(hint, "api") {
		t.Errorf("the hint must name the service: %q", hint)
	}
}

func TestTheWarningsOfTheStackAreOnTheRun(t *testing.T) {
	r := newRig(t)
	run, _ := domain.Request("wr-9", "demo", "w", nil, t0)
	r.op.details["wr-9"] = application.Detail{View: application.View{Run: run, Warnings: []domain.Warning{
		{Severity: domain.WarningSeverity, Service: "api", Feature: domain.FeaturePublishedPort, Reason: "r", Detail: "8000:8000"},
	}}}
	got := decode(t, r.do("GET", "/v1/runs/wr-9", ""))
	list, _ := got["warnings"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["feature"] != "ports.published" || list[0].(map[string]any)["service"] != "api" {
		t.Fatalf("warnings = %v", got["warnings"])
	}
	run2, _ := domain.Request("wr-8", "demo", "w", nil, t0)
	r.op.details["wr-8"] = application.Detail{View: application.View{Run: run2}}
	if _, present := decode(t, r.do("GET", "/v1/runs/wr-8", ""))["warnings"]; present {
		t.Error("a run without a stack has no warnings field")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestARunThatFailedBeforeAwfCarriesItsCause(t *testing.T) {
	r := newRig(t)
	run, _ := domain.Request("wr-7", "demo", "w", nil, t0)
	_ = run.Admit(t0)
	_ = run.Hello(t0)
	_ = run.Finish(domain.Outcome{ExitCode: 1, Cause: &domain.Cause{Reason: domain.ReasonWorkspaceClone, Message: "The clone of https://forge.test/p.git at ab12cd3 failed"}}, t0)
	r.op.details["wr-7"] = application.Detail{View: application.View{Run: run}}

	got := decode(t, r.do("GET", "/v1/runs/wr-7", ""))
	failure, _ := got["failure"].(map[string]any)
	if failure["reason"] != "WorkspaceCloneFailed" || failure["message"] != "The clone of https://forge.test/p.git at ab12cd3 failed" {
		t.Fatalf("failure = %v", got["failure"])
	}
	if _, present := decode(t, r.do("GET", "/v1/runs/wr-9-absent", ""))["failure"]; present {
		t.Error("an unknown run has a failure field")
	}
}

// Scénario « Secret manquant » : l'erreur nomme le Secret et la commande nexusadm qui fournit chaque clé manquante, jamais
// une écriture du Secret à la main.
func TestAMissingCredentialsSecretIsNamedWithTheCommandsThatFillIt(t *testing.T) {
	for keys, wants := range map[string][]string{
		"anthropic-api-key":             {"nexusadm model-key set"},
		"forge-user,forge-token":        {"nexusadm project create demo"},
		"anthropic-api-key,forge-token": {"nexusadm model-key set", "nexusadm project create demo"},
	} {
		r := newRig(t)
		r.op.err = &application.CredentialsMissingError{Project: "demo", Secret: "nexus-agent-credentials", Keys: strings.Split(keys, ",")}
		body := decode(t, r.do("POST", "/v1/runs", stackBody))["error"].(map[string]any)
		title, _ := body["title"].(string)
		hint, _ := body["hint"].(string)
		for _, want := range append([]string{"nexus-agent-credentials", "demo"}, wants...) {
			if !contains(title+" "+hint, want) {
				t.Errorf("%s: title %q, hint %q: %s is missing", keys, title, hint, want)
			}
		}
		if contains(hint, "create secret") || (!strings.Contains(keys, "anthropic") && contains(hint, "model-key")) {
			t.Errorf("%s: hint %q asks for what is not missing, or for a Secret written by hand", keys, hint)
		}
	}
}

// With the docker engine, the credentials are files: the error names the directory and how to create them, not a Secret.
func TestMissingCredentialFilesAreNamedWithTheirDirectory(t *testing.T) {
	r := newRig(t)
	r.op.err = &application.CredentialsMissingError{Project: "demo", Directory: "/credentials/demo", Keys: []string{"forge-token"}}
	body := decode(t, r.do("POST", "/v1/runs", stackBody))["error"].(map[string]any)
	title, _ := body["title"].(string)
	hint, _ := body["hint"].(string)
	for _, want := range []string{"/credentials/demo", "demo", "forge-token", "chmod 600"} {
		if !contains(title+" "+hint, want) {
			t.Errorf("title %q, hint %q: %s is missing", title, hint, want)
		}
	}
	if contains(title+" "+hint, "Secret") {
		t.Errorf("title %q, hint %q: a Secret is named for files", title, hint)
	}
}

func TestAMissingImageIsNamedWithHowToPushIt(t *testing.T) {
	r := newRig(t)
	r.op.err = &application.ImageMissingError{Image: "localhost:32000/demo/runner-php:1"}
	body := decode(t, r.do("POST", "/v1/runs", stackBody))["error"].(map[string]any)
	if title := body["title"].(string); !strings.Contains(title, "localhost:32000/demo/runner-php:1") {
		t.Errorf("title = %q", title)
	}
	if hint := body["hint"].(string); !strings.Contains(hint, "runtime.image") || !strings.Contains(hint, "docker push") || !strings.Contains(hint, "docker tag") {
		t.Errorf("hint = %q", hint)
	}
}
