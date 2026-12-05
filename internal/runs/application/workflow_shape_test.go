package application_test

import (
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/runs/application"
)

func TestTheStepsFollowTheFlowFromTheInitialStepThenTheUnreachedOnesByName(t *testing.T) {
	steps := map[string]map[string]any{
		"before": {"on_success": "check"},
		"check":  {"on_success": "use", "on_failure": "ask"},
		"ask":    {"on_success": "check"},
		"use":    {"on_success": "done"},
		"done":   {},
		"orphan": {},
		"alone":  {},
	}

	got := application.OrderSteps("before", steps)

	want := []string{"before", "check", "use", "ask", "done", "alone", "orphan"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

func TestTheTransitionsAndTheBranchesAreLinksToo(t *testing.T) {
	steps := map[string]map[string]any{
		"a": {"transitions": []map[string]any{{"goto": "b"}, {"goto": "c"}}},
		"b": {"parallel": []any{"d"}},
		"c": {"on_complete": "e"},
		"d": {}, "e": {},
	}

	got := application.OrderSteps("a", steps)

	want := []string{"a", "b", "c", "d", "e"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

func TestTheValueOfAKeyThatLooksLikeASecretIsMaskedAtAnyDepth(t *testing.T) {
	in := map[string]any{
		"url":     "https://x.example",
		"token":   "abc",
		"headers": map[string]any{"Authorization": "Bearer abc", "X-Api-Key": "k"},
		"nested":  map[string]any{"password": "p", "keep": "yes"},
	}

	got := application.MaskSecrets(in)

	want := map[string]any{
		"url":     "https://x.example",
		"token":   application.Masked,
		"headers": map[string]any{"Authorization": "Bearer abc", "X-Api-Key": application.Masked},
		"nested":  map[string]any{"password": application.Masked, "keep": "yes"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("masked %v, want %v", got, want)
	}
	if in["token"] != "abc" {
		t.Error("the input map was modified")
	}
}
