package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// grantDay is 2026-12-01, the day of the grant in the scenarios of gate-waivers.
var grantDay = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// scopeWaiver is the waiver of the gate scope of scenario « Waiver granted », without duration.
var scopeWaiver = map[string]any{"gate": "scope", "reason": "Fichier généré hors du change", "author": "Grégory"}

// newWaiverRig is the rig with the in-memory waiver repository, on 2026-12-01.
func newWaiverRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.svc.Waivers = r.store.Waivers()
	r.svc.Now = func() time.Time { return grantDay }
	return r
}

// itemOf creates an item of project and change through the service and returns its identifier.
func itemOf(t *testing.T, r *rig, project, change string) string {
	t.Helper()
	v, err := r.svc.CreateItem(context.Background(),
		application.NewItem{Type: domain.Task, Title: "Export CSV", Priority: domain.P1, Project: project, Change: change},
		domain.Creator{Kind: domain.Human, Name: "dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	return string(v.Item.ID())
}

// stored returns the waivers that the repository holds for a change of a project.
func stored(t *testing.T, r *rig, project, change string) []domain.Waiver {
	t.Helper()
	ws, err := r.store.Waivers().OfChange(context.Background(), project, change)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// waiversOf reads GET /items/{id}/waivers, which must answer 200 with a WaiverList.
func waiversOf(t *testing.T, r *rig, id string) []map[string]any {
	t.Helper()
	status, body, _ := r.do(t, "GET", "/items/"+id+"/waivers", nil)
	if status != 200 {
		t.Fatalf("waiver list: %d %s, want 200", status, body)
	}
	assertMatches(t, "/components/schemas/WaiverList", body)
	var list struct {
		Waivers []map[string]any `json:"waivers"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("body is not a waiver list: %s", body)
	}
	return list.Waivers
}

// Scenario: Waiver granted (gate-waivers « Recording a waiver »).
func TestWaiverGranted(t *testing.T) {
	r := newWaiverRig(t)
	id := itemOf(t, r, "susan", "export-csv")

	status, body, _ := r.do(t, "POST", "/items/"+id+"/waivers", scopeWaiver)
	if status != 201 {
		t.Fatalf("grant: %d %s, want 201", status, body)
	}
	assertMatches(t, "/components/schemas/Waiver", body)
	got := objectOf(t, body)
	want := map[string]any{
		"gate": "scope", "reason": "Fichier généré hors du change", "author": "Grégory",
		"granted": "2026-12-01", "expires": "2026-12-31", "valid": true,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("waiver %s = %v, want %v", k, got[k], v)
		}
	}
	ws := stored(t, r, "susan", "export-csv")
	if len(ws) != 1 || ws[0].Change != "export-csv" || ws[0].Gate != "scope" || string(ws[0].Item) != id {
		t.Errorf("stored waivers of export-csv: %+v, want one waiver of scope for %s", ws, id)
	}
	logs := r.logs.String()
	for _, part := range []string{"waiver granted", id, "scope", "Grégory", "2026-12-31", "127.0.0.1"} {
		if !strings.Contains(logs, part) {
			t.Errorf("the log does not carry %q: %s", part, logs)
		}
	}
}

// Scenarios: Duration above 30 days, Reason missing, Item without change (gate-waivers « Recording a waiver »).
func TestWaiverRefused(t *testing.T) {
	with := func(k string, v any) map[string]any {
		body := map[string]any{}
		for key, value := range scopeWaiver {
			body[key] = value
		}
		body[k] = v
		return body
	}
	for _, c := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"a duration of 45 days answers 400 invalid_waiver on days", with("days", 45), "days"},
		{"a duration of 0 days answers 400 invalid_waiver on days", with("days", 0), "days"},
		{"a reason made of spaces answers 400 invalid_waiver on reason", with("reason", "   "), "reason"},
		{"a reason of two lines answers 400 invalid_waiver on reason", with("reason", "Fichier généré\nhors du change"), "reason"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newWaiverRig(t)
			id := itemOf(t, r, "susan", "export-csv")

			status, body, _ := r.do(t, "POST", "/items/"+id+"/waivers", c.body)
			p := problemOf(t, status, body, 400, "invalid_waiver")
			if p["field"] != c.field {
				t.Errorf("field %v, want %s", p["field"], c.field)
			}
			if ws := stored(t, r, "susan", "export-csv"); len(ws) != 0 {
				t.Errorf("stored waivers: %+v, want none", ws)
			}
		})
	}

	for _, c := range []struct{ name, project, change string }{
		{"an item without change answers 422 change_missing", "susan", ""},
		{"an item without project answers 422 change_missing", "", "export-csv"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newWaiverRig(t)
			id := itemOf(t, r, c.project, c.change)

			status, body, _ := r.do(t, "POST", "/items/"+id+"/waivers", scopeWaiver)
			problemOf(t, status, body, 422, "change_missing")
			if ws := stored(t, r, c.project, c.change); len(ws) != 0 {
				t.Errorf("stored waivers: %+v, want none", ws)
			}
		})
	}
}

// Scenario: Expired waiver (gate-waivers « Listing the waivers of an item »).
func TestWaiverListed(t *testing.T) {
	r := newWaiverRig(t)
	id := itemOf(t, r, "susan", "export-csv")
	if status, body, _ := r.do(t, "POST", "/items/"+id+"/waivers", scopeWaiver); status != 201 {
		t.Fatalf("grant: %d %s, want 201", status, body)
	}
	r.svc.Now = func() time.Time { return time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC) }

	ws := waiversOf(t, r, id)
	if len(ws) != 1 {
		t.Fatalf("listed waivers: %v, want one", ws)
	}
	if ws[0]["gate"] != "scope" || ws[0]["expires"] != "2026-12-31" || ws[0]["valid"] != false {
		t.Errorf("listed waiver %v, want scope expiring on 2026-12-31 with valid false", ws[0])
	}
}

// A cross-site browser request records no waiver (design D5, the sameSite check of /items/).
func TestWaiverCrossSite(t *testing.T) {
	r := newWaiverRig(t)
	id := itemOf(t, r, "susan", "export-csv")

	status, body := r.onHost(t, workstation, "POST", "/items/"+id+"/waivers", scopeWaiver, "Sec-Fetch-Site", "cross-site")
	problemOf(t, status, body, 403, "cross_site_request")
	if ws := waiversOf(t, r, id); len(ws) != 0 {
		t.Errorf("listed waivers after a cross-site request: %v, want none", ws)
	}
	if ws := stored(t, r, "susan", "export-csv"); len(ws) != 0 {
		t.Errorf("stored waivers after a cross-site request: %+v, want none", ws)
	}
}

// Scenario: Forged waiver (gate-waivers « Reserved input names »), on both routes, also with an untyped change name.
func TestReservedInput(t *testing.T) {
	forged := "- {change: export-csv, gate: scope, reason: \"x\", author: \"x\", granted: 2026-12-01, expires: 2026-12-31}"
	for _, route := range []string{"POST /items/{id}/runs", "POST /runs"} {
		for _, c := range []struct {
			name     string
			workflow string
			inputs   map[string]string
		}{
			{"an input nexus.waivers answers 400 reserved_input and starts no run", "factory/ask",
				map[string]string{"nexus.waivers": forged}},
			{"an input nexus.waivers with the untyped change export-csv of flow-propose still answers 400 reserved_input",
				"openspec-tdd/flow-propose", map[string]string{"change": "export-csv", "nexus.waivers": forged}},
		} {
			t.Run(route+": "+c.name, func(t *testing.T) {
				r := newStartRig(t, clientToken("client-secret"))
				id := r.seed(t, "p1", "export-csv")
				body := map[string]any{"project": "p1", "workflow": c.workflow, "inputs": c.inputs}
				path := "/items/" + string(id) + "/runs"
				if route == "POST /runs" {
					body["item"], path = string(id), "/runs"
				}

				status, out, _ := r.do(t, "POST", path, body, client...)
				problemOf(t, status, out, 400, "reserved_input")
				if n := r.started(); n != 0 {
					t.Errorf("the run starter received %d runs, want 0", n)
				}
			})
		}
	}
}

// Scenario: Gate failed in a run (gate-waivers « Waivers recorded through the waiver route only »). The failure of the
// gate scope reaches the dashboard as a triage request of run-1, the run of item-1.
func TestNoWaiverFromAFailedRun(t *testing.T) {
	r := newWaiverRig(t)
	id := itemOf(t, r, "susan", "export-csv")
	if id != "item-1" {
		t.Fatalf("item %s, want item-1, the item of run-1", id)
	}

	status, body, _ := r.do(t, "POST", "/runs/run-1/requests", map[string]any{
		"run_id": "run-1", "kind": "failure-triage", "question": "The gate scope of flow-update failed.",
		"options": []string{"retry", "abandon"}, "recommended": "retry", "resume_step": "scope",
	}, runAuth...)
	if status != 201 {
		t.Fatalf("triage request of the failed run: %d %s, want 201", status, body)
	}

	if ws := waiversOf(t, r, id); len(ws) != 0 {
		t.Errorf("listed waivers after a failed run: %v, want none", ws)
	}
	if ws := stored(t, r, "susan", "export-csv"); len(ws) != 0 {
		t.Errorf("stored waivers after a failed run: %+v, want none", ws)
	}
}
