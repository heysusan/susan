package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"
)

var frenchStatuses = []string{"pret", "en-cours", "attend-reponse", "en-revue", "termine"}

func assertNoFrenchStatus(t *testing.T, body []byte) {
	t.Helper()
	for _, v := range frenchStatuses {
		if strings.Contains(string(body), v) {
			t.Errorf("the body carries the French status %q: %s", v, body)
		}
	}
}

func statusOf(t *testing.T, body []byte) any {
	t.Helper()
	var item map[string]any
	if err := json.Unmarshal(body, &item); err != nil {
		t.Fatalf("body is not an item: %s", body)
	}
	return item["status"]
}

// Scenario: French value in a filter (project-items « Computed status »), and « Confirmation » (« Move to ready »).
func TestStatusValuesAreEnglishInResponses(t *testing.T) {
	r := newRig(t)

	status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1", "change": "add-auth"})
	if status != 201 || statusOf(t, body) != "backlog" {
		t.Fatalf("creation: %d %s, want 201 with status backlog", status, body)
	}
	assertNoFrenchStatus(t, body)

	status, body, _ = r.do(t, "POST", "/items/item-1/confirmation", nil)
	if status != 200 || statusOf(t, body) != "ready" {
		t.Fatalf("confirmation: %d %s, want 200 with status ready", status, body)
	}
	assertNoFrenchStatus(t, body)

	status, body, _ = r.do(t, "GET", "/items/item-1", nil)
	if status != 200 || statusOf(t, body) != "ready" {
		t.Fatalf("detail: %d %s, want 200 with status ready", status, body)
	}
	assertNoFrenchStatus(t, body)

	status, body, _ = r.do(t, "GET", "/items?status=ready", nil)
	if status != 200 || !strings.Contains(string(body), `"status":"ready"`) {
		t.Fatalf("list: %d %s, want 200 with the ready item", status, body)
	}
	assertNoFrenchStatus(t, body)
}

// Scenario: French value in a filter (project-items « Computed status »).
func TestStatusFilterOutsideTheEnum(t *testing.T) {
	for name, value := range map[string]string{
		"a French value answers unknown_status":  "pret",
		"any other value answers unknown_status": "bogus",
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})

			status, body, _ := r.do(t, "GET", "/items?status="+value, nil)
			p := problemOf(t, status, body, 400, "unknown_status")
			detail, _ := p["detail"].(string)
			for _, want := range []string{"backlog", "ready", "in-progress", "awaiting-answer", "in-review", "done"} {
				if !strings.Contains(detail, want) {
					t.Errorf("the detail %q does not list %q", detail, want)
				}
			}
			assertNoFrenchStatus(t, body)
		})
	}
}
