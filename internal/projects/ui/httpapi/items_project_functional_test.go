package httpapi_test

import (
	"encoding/json"
	"testing"
)

// Spec dashboard-api « Item créé par l'API avec un projet ».
func TestAnItemCreatedWithAProjectAnswersItAndReadsItBack(t *testing.T) {
	r := newRig(t)

	status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1", "project": "p1"})
	if status != 201 {
		t.Fatalf("création : %d %s", status, body)
	}
	var created map[string]any
	_ = json.Unmarshal(body, &created)
	if created["project"] != "p1" {
		t.Errorf("project de la réponse 201 = %v : %s", created["project"], body)
	}
	assertMatches(t, "/components/schemas/Item", body)

	status, body, _ = r.do(t, "GET", "/items/item-1", nil)
	var read map[string]any
	_ = json.Unmarshal(body, &read)
	if status != 200 || read["project"] != "p1" {
		t.Errorf("relecture : %d project = %v : %s", status, read["project"], body)
	}
}

// Spec dashboard-api « Item sans projet ».
func TestAnItemWithoutProjectReadsWithoutTheProjectField(t *testing.T) {
	r := newRig(t)
	_, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})
	var created map[string]any
	_ = json.Unmarshal(body, &created)

	status, body, _ := r.do(t, "GET", "/items", nil)
	var list struct{ Items []map[string]any }
	_ = json.Unmarshal(body, &list)
	if status != 200 || len(list.Items) != 1 {
		t.Fatalf("liste : %d %s", status, body)
	}
	item := list.Items[0]
	if _, ok := item["project"]; ok {
		t.Errorf("un item sans projet porte le champ project : %v", item)
	}
	for k, v := range created {
		if got, _ := json.Marshal(item[k]); string(got) != mustJSON(v) {
			t.Errorf("champ %s : %s, attendu %s", k, got, mustJSON(v))
		}
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
