package httpapi_test

import (
	"encoding/json"
	"testing"
)

func objectOf(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var o map[string]any
	if err := json.Unmarshal(body, &o); err != nil {
		t.Fatalf("body is not a JSON object: %s", body)
	}
	return o
}

func listedItem(t *testing.T, body []byte, id string) map[string]any {
	t.Helper()
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("body is not an item list: %s", body)
	}
	for _, i := range list.Items {
		if i["id"] == id {
			return i
		}
	}
	t.Fatalf("the list does not hold %s: %s", id, body)
	return nil
}

// Scenario: Item created with a project (project-items « Project of an item »).
func TestItemProjectRoundTrip(t *testing.T) {
	t.Run("an item created with a project returns it in every read", func(t *testing.T) {
		r := newRig(t)

		status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1", "project": "susan"})
		if status != 201 {
			t.Fatalf("creation: %d %s, want 201", status, body)
		}
		created := objectOf(t, body)
		if created["project"] != "susan" {
			t.Errorf("creation returns the project %v, want susan: %s", created["project"], body)
		}
		id, _ := created["id"].(string)

		status, body, _ = r.do(t, "GET", "/items/"+id, nil)
		if status != 200 {
			t.Fatalf("detail: %d %s, want 200", status, body)
		}
		if p := objectOf(t, body)["project"]; p != "susan" {
			t.Errorf("detail returns the project %v, want susan: %s", p, body)
		}

		status, body, _ = r.do(t, "GET", "/items", nil)
		if status != 200 {
			t.Fatalf("list: %d %s, want 200", status, body)
		}
		if p := listedItem(t, body, id)["project"]; p != "susan" {
			t.Errorf("list returns the project %v, want susan: %s", p, body)
		}
	})

	t.Run("an item created without a project has no project key", func(t *testing.T) {
		r := newRig(t)

		status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1"})
		if status != 201 {
			t.Fatalf("creation: %d %s, want 201", status, body)
		}
		created := objectOf(t, body)
		if _, ok := created["project"]; ok {
			t.Errorf("creation returns a project key: %s", body)
		}
		id, _ := created["id"].(string)

		_, body, _ = r.do(t, "GET", "/items/"+id, nil)
		if _, ok := objectOf(t, body)["project"]; ok {
			t.Errorf("detail returns a project key: %s", body)
		}

		_, body, _ = r.do(t, "GET", "/items", nil)
		if _, ok := listedItem(t, body, id)["project"]; ok {
			t.Errorf("list returns a project key: %s", body)
		}
	})
}
