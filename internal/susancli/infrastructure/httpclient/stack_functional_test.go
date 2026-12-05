package httpclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

var checked = domain.StackCheck{
	Project: "nexus-dashboard",
	Stack: domain.LocalStack{
		Compose: []string{"compose.yaml"},
		Files:   map[string]string{"compose.yaml": "services:\n  api:\n    image: nginx\n"},
	},
}

func checkStack(t *testing.T, status int, body string) (*dashboard, domain.StackReport, error) {
	t.Helper()
	op, client := serve(t, status, body)
	report, err := client.CheckStack(context.Background(), checked)
	return op, report, err
}

func stackError(t *testing.T, err error) *application.DashboardError {
	t.Helper()
	var got *application.DashboardError
	if !errors.As(err, &got) {
		t.Fatalf("got %v, want an *DashboardError", err)
	}
	return got
}

func TestCheckStackSendsTheStackWithoutRepository(t *testing.T) {
	op, _, err := checkStack(t, 200, `{"verdict":"accepted","warnings":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	if op.method != "POST" || op.path != "/api/operator/v1/stacks/check" {
		t.Errorf("request: %s %s", op.method, op.path)
	}
	if op.header.Get("Authorization") != "Bearer "+token || op.header.Get("Content-Type") != "application/json" {
		t.Errorf("headers: %v", op.header)
	}
	var sent map[string]any
	if err := json.Unmarshal(op.sent, &sent); err != nil {
		t.Fatalf("body %q: %v", op.sent, err)
	}
	want := map[string]any{
		"project": "nexus-dashboard",
		"stack": map[string]any{
			"compose": []any{"compose.yaml"},
			"files":   map[string]any{"compose.yaml": "services:\n  api:\n    image: nginx\n"},
		},
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("body = %s", op.sent)
	}
	if strings.Contains(string(op.sent), "repository") {
		t.Errorf("the body carries a repository: %s", op.sent)
	}
}

func TestCheckStackDecodesARefusedReportWithItsFindings(t *testing.T) {
	_, report, err := checkStack(t, 200, `{"verdict":"refused","warnings":[`+
		`{"severity":"error","service":"db","feature":"privileged","reason":"r1"},`+
		`{"severity":"warning","service":"api","feature":"ports.published","reason":"r2","detail":"8080:80"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.StackReport{Verdict: "refused", Warnings: []domain.StackWarning{
		{Severity: "error", Service: "db", Feature: "privileged", Reason: "r1"},
		{Severity: "warning", Service: "api", Feature: "ports.published", Reason: "r2", Detail: "8080:80"},
	}}
	if !reflect.DeepEqual(report, want) {
		t.Errorf("report = %+v", report)
	}
}

func TestStackUnsupportedBecomesACodedErrorForTheProject(t *testing.T) {
	_, _, err := checkStack(t, 422, rejection("stack_unsupported"))
	got := stackError(t, err)
	if got.Code != "stack_unsupported" || got.Subject != "nexus-dashboard" {
		t.Errorf("got %+v", got)
	}
}

func TestStackInvalidCarriesItsProblemAndFile(t *testing.T) {
	_, _, err := checkStack(t, 422, `{"error":{"code":"stack_invalid","title":"t","hint":"h","problem":"missing-file","file":"compose.override.yaml"}}`)
	got := stackError(t, err)
	if got.Code != "stack_invalid" || got.Problem != "missing-file" || got.File != "compose.override.yaml" {
		t.Errorf("got %+v", got)
	}
}

func TestStackInvalidOfAComposeThatDoesNotLoadCarriesNeitherTheLoaderMessageNorAnOperatorPath(t *testing.T) {
	const loader = "yaml: line 3: mapping values are not allowed in this context"
	const path = "/var/lib/nexus-operator/stacks/wr-7f3a/compose.yaml"
	_, _, err := checkStack(t, 422, `{"error":{"code":"stack_invalid","title":"t","hint":"`+loader+` in `+path+`"}}`)
	got := stackError(t, err)
	if got.Code != "stack_invalid" || got.Problem != "" {
		t.Errorf("got %+v", got)
	}
	for _, text := range []string{got.Error(), got.Code, got.Subject, got.Problem, got.File} {
		if strings.Contains(text, "mapping values") || strings.Contains(text, "/var/lib") {
			t.Errorf("leak: %q", text)
		}
	}
	if got.Err != nil && (strings.Contains(got.Err.Error(), "mapping values") || strings.Contains(got.Err.Error(), "/var/lib")) {
		t.Errorf("leak in the cause: %v", got.Err)
	}
}

func TestA404WithoutBodyOnStackCheckReadsAsUnreachable(t *testing.T) {
	op, _, err := checkStack(t, 404, "")
	if op.path != "/api/operator/v1/stacks/check" {
		t.Errorf("path = %s", op.path)
	}
	if got := stackError(t, err); got.Code != "unreachable" {
		t.Errorf("got %+v", got)
	}
}

func TestProjectUnknownOnStackCheckStaysProjectUnknown(t *testing.T) {
	_, _, err := checkStack(t, 404, rejection("project_unknown"))
	got := stackError(t, err)
	if got.Code != "project_unknown" || got.Subject != "nexus-dashboard" {
		t.Errorf("got %+v", got)
	}
}
