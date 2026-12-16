package httpapi_test

import (
	"context"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// mergeLink links the merge run run to the item of r, begins its merge on branch, and records outcome with commit when
// outcome is set.
func (r *mergeRig) mergeLink(t *testing.T, run domain.RunID, branch string, outcome domain.MergeOutcome, commit string) {
	t.Helper()
	ctx, links := context.Background(), r.store.Links()
	if err := links.Link(ctx, run, domain.ItemID(r.item), run, domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if err := links.BeginMerge(ctx, run, branch, "0ld0001", "ba5e001", "", 0, domain.GateEvent{}); err != nil {
		t.Fatal(err)
	}
	if outcome == "" {
		return
	}
	if _, err := links.RecordMerge(ctx, run, application.MergeRecord{Outcome: outcome, Commit: commit}, domain.GateEvent{}); err != nil {
		t.Fatal(err)
	}
}

// lastMergeOf gives the lastMerge object of GET /items/{id} of the item of r.
func (r *mergeRig) lastMergeOf(t *testing.T) map[string]any {
	t.Helper()
	status, body, _ := r.do(t, "GET", "/items/"+r.item, nil)
	if status != 200 {
		t.Fatalf("GET /items/%s: %d %s, want 200", r.item, status, body)
	}
	assertMatches(t, "/components/schemas/Item", body)
	last, ok := objectOf(t, body)["lastMerge"].(map[string]any)
	if !ok {
		t.Fatalf("GET /items/%s carries no lastMerge object: %s", r.item, body)
	}
	return last
}

// Spec dashboard-api « Gate of an item », « Last merge of an item ».
func TestGateRoute(t *testing.T) {
	inReview := mergeProgress(12, 12, application.PlaceBranch, application.PlaceNone)
	started := domain.Evidence{Started: true, PROpen: true}

	t.Run("History of a change: 200 with verification_requested, verification_passed and forge_refused with the status 405", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)
		r.svc.Gated = func(project string) bool { return project == "susan" }
		stream, at := domain.GateStream("susan", "export-csv"), time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
		for _, e := range []domain.GateEvent{
			{Stream: stream, Type: domain.VerificationRequested, At: at, Run: "wr-1", Branch: "change/export-csv", Author: "alice"},
			{Stream: stream, Type: domain.VerificationPassed, At: at.Add(time.Minute), Run: "wr-1", Branch: "change/export-csv", Commit: "m1"},
			{Stream: stream, Type: domain.ForgeRefused, At: at.Add(2 * time.Minute), Run: "wr-1", Commit: "m1", Status: 405},
		} {
			if err := r.store.Links().Append(context.Background(), e); err != nil {
				t.Fatal(err)
			}
		}

		status, body, _ := r.do(t, "GET", "/items/"+r.item+"/gate", nil)

		if status != 200 {
			t.Fatalf("GET /items/%s/gate: %d %s, want 200", r.item, status, body)
		}
		assertMatches(t, "/components/schemas/Gate", body)
		gate := objectOf(t, body)
		if gate["gated"] != true {
			t.Errorf("gated = %v, want true: %s", gate["gated"], body)
		}
		events, _ := gate["events"].([]any)
		want := []string{"verification_requested", "verification_passed", "forge_refused"}
		if len(events) != len(want) {
			t.Fatalf("events = %v, want %v in that order: %s", events, want, body)
		}
		for i, w := range want {
			e, _ := events[i].(map[string]any)
			if e["type"] != w {
				t.Errorf("event %d has the type %v, want %s: %s", i, e["type"], w, body)
			}
			if e["at"] == nil || e["at"] == "" {
				t.Errorf("event %d carries no time: %s", i, body)
			}
		}
		if last, _ := events[2].(map[string]any); last["status"] != float64(405) {
			t.Errorf("forge_refused carries the status %v, want 405: %s", last["status"], body)
		}
	})

	t.Run("Item without a change: 200 with no event", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)
		v, err := r.svc.CreateItem(context.Background(), application.NewItem{Type: domain.Task, Title: "Tidy the board", Priority: domain.P2, Project: "susan"},
			domain.Creator{Kind: domain.Human, Name: "dashboard"})
		if err != nil {
			t.Fatal(err)
		}

		status, body, _ := r.do(t, "GET", "/items/"+string(v.Item.ID())+"/gate", nil)

		if status != 200 {
			t.Fatalf("GET /items/%s/gate: %d %s, want 200", v.Item.ID(), status, body)
		}
		assertMatches(t, "/components/schemas/Gate", body)
		events, ok := objectOf(t, body)["events"].([]any)
		if !ok || len(events) != 0 {
			t.Errorf("events = %v, want an empty list: %s", objectOf(t, body)["events"], body)
		}
	})

	t.Run("Gated project: GET /items/{id} of an item of susan returns gated true", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)
		r.svc.Gated = func(project string) bool { return project == "susan" }

		status, body, _ := r.do(t, "GET", "/items/"+r.item, nil)

		if status != 200 {
			t.Fatalf("GET /items/%s: %d %s, want 200", r.item, status, body)
		}
		if g := objectOf(t, body)["gated"]; g != true {
			t.Errorf("gated = %v, want true: %s", g, body)
		}
	})

	t.Run("Project not gated: GET /items/{id} returns gated false", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)

		status, body, _ := r.do(t, "GET", "/items/"+r.item, nil)

		if status != 200 {
			t.Fatalf("GET /items/%s: %d %s, want 200", r.item, status, body)
		}
		if g := objectOf(t, body)["gated"]; g != false {
			t.Errorf("gated = %v, want false: %s", g, body)
		}
	})

	t.Run("Verified commit waiting for its advance: a verified link on feat/export-csv gives that branch, verified and its commit", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)
		r.mergeLink(t, "r0", "feat/export-csv", domain.MergeVerified, "m1")

		last := r.lastMergeOf(t)

		if last["run"] != "r0" || last["branch"] != "feat/export-csv" || last["outcome"] != "verified" || last["commit"] != "m1" {
			t.Errorf("lastMerge = %v, want r0, feat/export-csv, verified and the commit m1", last)
		}
		if a, set := last["after"]; !set || a != nil {
			t.Errorf("lastMerge.after = %v (present: %v), want a null after", a, set)
		}
	})

	t.Run("A verified link on docs/propose-export-csv gives that branch and verified", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)
		r.mergeLink(t, "r0", "docs/propose-export-csv", domain.MergeVerified, "d1")

		last := r.lastMergeOf(t)

		if last["branch"] != "docs/propose-export-csv" || last["outcome"] != "verified" || last["commit"] != "d1" {
			t.Errorf("lastMerge = %v, want docs/propose-export-csv, verified and the commit d1", last)
		}
	})

	t.Run("Verification again after main moved: a link without outcome after main_moved on feat/export-csv gives after main_moved", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)
		r.mergeLink(t, "r0", "feat/export-csv", domain.MergeMainMoved, "m1")
		r.mergeLink(t, "r1", "feat/export-csv", "", "")

		last := r.lastMergeOf(t)

		if last["run"] != "r1" || last["branch"] != "feat/export-csv" || last["outcome"] != nil || last["after"] != "main_moved" {
			t.Errorf("lastMerge = %v, want r1 on feat/export-csv, no outcome, and after main_moved", last)
		}
	})

	t.Run("Drafting branch verified again after main moved: a link without outcome after main_moved on docs/propose-export-csv gives after main_moved", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)
		r.mergeLink(t, "r0", "docs/propose-export-csv", domain.MergeMainMoved, "d1")
		r.mergeLink(t, "r1", "docs/propose-export-csv", "", "")

		last := r.lastMergeOf(t)

		if last["run"] != "r1" || last["branch"] != "docs/propose-export-csv" || last["outcome"] != nil || last["after"] != "main_moved" {
			t.Errorf("lastMerge = %v, want r1 on docs/propose-export-csv, no outcome, and after main_moved", last)
		}
	})

	t.Run("A link without outcome on feat/export-csv after main_moved on docs/propose-export-csv gives no after", func(t *testing.T) {
		r := newMergeRig(t, started, inReview, nil)
		r.mergeLink(t, "r0", "docs/propose-export-csv", domain.MergeMainMoved, "d1")
		r.mergeLink(t, "r1", "feat/export-csv", "", "")

		last := r.lastMergeOf(t)

		if last["run"] != "r1" || last["branch"] != "feat/export-csv" || last["outcome"] != nil {
			t.Errorf("lastMerge = %v, want r1 on feat/export-csv with no outcome", last)
		}
		if a, set := last["after"]; !set || a != nil {
			t.Errorf("lastMerge.after = %v (present: %v), want a null after: the main_moved link is on another branch", a, set)
		}
	})
}
