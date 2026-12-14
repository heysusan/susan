package httpapi_test

import "testing"

func TestAnItemWithoutProjectGetsOneThroughPatch(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "sans projet", "priority": "P1"})

	status, body, _ := r.do(t, "PATCH", "/items/item-1", map[string]any{"project": "  "})
	problemOf(t, status, body, 400, "invalid_item")

	status, body, _ = r.do(t, "PATCH", "/items/item-1", map[string]any{"project": " susan "})
	if status != 200 {
		t.Fatalf("attribution : %d %s, want 200", status, body)
	}
	assertMatches(t, "/components/schemas/Item", body)
	if p := objectOf(t, body)["project"]; p != "susan" {
		t.Errorf("project %v, want susan: %s", p, body)
	}

	status, body, _ = r.do(t, "PATCH", "/items/item-1", map[string]any{"project": "other"})
	problemOf(t, status, body, 409, "project_already_set")
	if _, detail, _ := r.do(t, "GET", "/items/item-1", nil); objectOf(t, detail)["project"] != "susan" {
		t.Errorf("the item lost its project after a 409: %s", detail)
	}
	status, body, _ = r.do(t, "PATCH", "/items/nope", map[string]any{"project": "susan"})
	problemOf(t, status, body, 404, "item_not_found")
	status, body, _ = r.doRaw(t, "PATCH", "/items/item-1", []byte("{"))
	problemOf(t, status, body, 400, "invalid_request")
}

func TestAClosedItemLeavesTheListButStaysReadable(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "test", "priority": "P1"})
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "kept", "priority": "P1"})

	status, body, _ := r.do(t, "POST", "/items/item-1/closure", map[string]any{"reason": "test item"})
	if status != 200 {
		t.Fatalf("fermeture : %d %s, want 200", status, body)
	}
	assertMatches(t, "/components/schemas/Item", body)
	closed := objectOf(t, body)
	if closed["closedAt"] != now.UTC().Format("2006-01-02T15:04:05Z07:00") || closed["closeReason"] != "test item" {
		t.Errorf("closure %v %v: %s", closed["closedAt"], closed["closeReason"], body)
	}

	if n := itemCount(t, r); n != 1 {
		t.Errorf("the list holds %d items, want 1 (the closed one left)", n)
	}
	_, body, _ = r.do(t, "GET", "/items?includeClosed=true", nil)
	if listed := listedItem(t, body, "item-1"); listed["closeReason"] != "test item" {
		t.Errorf("includeClosed lists the item without its reason: %v", listed)
	}
	status, body, _ = r.do(t, "GET", "/items/item-1", nil)
	if status != 200 || objectOf(t, body)["closeReason"] != "test item" {
		t.Errorf("detail: %d %s", status, body)
	}

	status, body, _ = r.do(t, "POST", "/items/item-1/closure", map[string]any{})
	problemOf(t, status, body, 409, "item_closed")
	if _, detail, _ := r.do(t, "GET", "/items/item-1", nil); objectOf(t, detail)["closeReason"] != "test item" || objectOf(t, detail)["closedAt"] != closed["closedAt"] {
		t.Errorf("the closure changed after a 409: %s", detail)
	}
	status, body, _ = r.do(t, "POST", "/items/item-2/closure", map[string]any{})
	if status != 200 {
		t.Errorf("closure without reason: %d %s, want 200", status, body)
	}
	status, body, _ = r.do(t, "POST", "/items/nope/closure", map[string]any{})
	problemOf(t, status, body, 404, "item_not_found")
}

func TestCrossSiteEditsOfAnItemAnswer403(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "sans projet", "priority": "P1"})

	status, body := r.onHost(t, workstation, "PATCH", "/items/item-1", map[string]any{"project": "susan"}, "Origin", "https://example.com")
	problemOf(t, status, body, 403, "cross_site_request")
	status, body = r.onHost(t, workstation, "POST", "/items/item-1/closure", map[string]any{}, "Sec-Fetch-Site", "cross-site")
	problemOf(t, status, body, 403, "cross_site_request")

	_, detail, _ := r.do(t, "GET", "/items/item-1", nil)
	if o := objectOf(t, detail); o["project"] != nil || o["closedAt"] != nil {
		t.Errorf("the item changed after cross-site writes: %s", detail)
	}
}
