package httpapi_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// progressReader is an in-memory ChangeProgressReader: it returns progress, or fails with err when err is set.
type progressReader struct {
	progress application.ChangeProgress
	err      error
}

func (p *progressReader) Progress(context.Context, string, string) (application.ChangeProgress, error) {
	if p.err != nil {
		return application.ChangeProgress{}, p.err
	}
	return p.progress, nil
}

func (p *progressReader) Retain([]application.ChangeRef) {}

type forgeDown struct{}

func (forgeDown) Error() string { return "The forge does not answer." }

const (
	draftingURL     = "https://forge.example/gplanchat/susan/src/branch/docs/propose-add-auth"
	changeBranchURL = "https://forge.example/gplanchat/susan/src/branch/feat/export"
)

// createItem creates an item of change add-auth, of project when it is not empty, and returns its identifier.
func createItem(t *testing.T, r *rig, project string) string {
	t.Helper()
	body := map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1", "change": "add-auth"}
	if project != "" {
		body["project"] = project
	}
	status, out, _ := r.do(t, "POST", "/items", body)
	if status != 201 {
		t.Fatalf("creation: %d %s, want 201", status, out)
	}
	id, _ := objectOf(t, out)["id"].(string)
	return id
}

// reads returns the item id as GET /items/{id} and as GET /items return it, by read name.
func reads(t *testing.T, r *rig, id string) map[string]map[string]any {
	t.Helper()
	status, detail, _ := r.do(t, "GET", "/items/"+id, nil)
	if status != 200 {
		t.Fatalf("detail: %d %s, want 200", status, detail)
	}
	assertMatches(t, "/components/schemas/Item", detail)
	status, list, _ := r.do(t, "GET", "/items", nil)
	if status != 200 {
		t.Fatalf("list: %d %s, want 200", status, list)
	}
	return map[string]map[string]any{"GET /items/{id}": objectOf(t, detail), "GET /items": listedItem(t, list, id)}
}

// Scenarios: Change drafted, not accepted; Accepted in a run, not merged; Item without project
// (project-items « Change progress of an item », « Freshness of the change progress »); Typed change being applied,
// Change not yet applied (project-items « Change branch of the progress »); Reviewed change, Change not reviewed
// (review-record « Review counts of a change »).
func TestItemProgressInReads(t *testing.T) {
	t.Run("an item with a change and a project returns the progress of the forge in every read", func(t *testing.T) {
		r := newRig(t)
		r.svc.Progress = &progressReader{progress: application.ChangeProgress{
			Known: true, DraftingBranch: true, Accepted: application.PlaceBranch, Archived: application.PlaceNone,
			Tasks: &application.TaskCount{Done: 0, Total: 12}, DraftingBranchURL: draftingURL,
		}}
		id := createItem(t, r, "susan")

		want := map[string]any{
			"known": true, "reason": nil, "draftingBranch": true, "accepted": "branch", "archived": "none",
			"tasks":             map[string]any{"done": float64(0), "total": float64(12)},
			"draftingBranchUrl": draftingURL, "changeBranchUrl": nil, "changeBranch": nil, "review": nil,
		}
		for read, item := range reads(t, r, id) {
			if got := item["progress"]; !reflect.DeepEqual(got, want) {
				t.Errorf("%s returns the progress %v, want %v", read, got, want)
			}
		}
	})

	t.Run("a typed change branch and its review counts reach every read", func(t *testing.T) {
		r := newRig(t)
		r.svc.Progress = &progressReader{progress: application.ChangeProgress{
			Known: true, DraftingBranch: true, Accepted: application.PlaceBranch, Archived: application.PlaceNone,
			Tasks: &application.TaskCount{Done: 5, Total: 12}, DraftingBranchURL: draftingURL,
			ChangeBranch: "feat/export", ChangeBranchURL: changeBranchURL,
			Review: &domain.ReviewCounts{Blocking: 2, NonBlocking: 1, Nitpick: 3},
		}}
		id := createItem(t, r, "susan")

		want := map[string]any{
			"known": true, "reason": nil, "draftingBranch": true, "accepted": "branch", "archived": "none",
			"tasks":             map[string]any{"done": float64(5), "total": float64(12)},
			"draftingBranchUrl": draftingURL, "changeBranchUrl": changeBranchURL, "changeBranch": "feat/export",
			"review": map[string]any{"blocking": float64(2), "nonBlocking": float64(1), "nitpick": float64(3), "status": nil},
		}
		for read, item := range reads(t, r, id) {
			if got := item["progress"]; !reflect.DeepEqual(got, want) {
				t.Errorf("%s returns the progress %v, want %v", read, got, want)
			}
		}
	})

	t.Run("the progress names the build branch found on the forge", func(t *testing.T) {
		r := newRig(t)
		const changeURL = "https://forge.example/gplanchat/susan/src/branch/feat/add-auth"
		r.svc.Progress = &progressReader{progress: application.ChangeProgress{
			Known: true, Accepted: application.PlaceMain, Archived: application.PlaceNone, ChangeBranch: "feat/add-auth", ChangeBranchURL: changeURL,
		}}
		id := createItem(t, r, "susan")

		for read, item := range reads(t, r, id) {
			progress, _ := item["progress"].(map[string]any)
			if progress["changeBranch"] != "feat/add-auth" || progress["changeBranchUrl"] != changeURL {
				t.Errorf("%s returns the progress %v, want changeBranch feat/add-auth and its link", read, progress)
			}
		}
	})

	t.Run("an item without project has no progress key", func(t *testing.T) {
		r := newRig(t)
		r.svc.Progress = &progressReader{progress: application.ChangeProgress{Known: true, Accepted: application.PlaceNone, Archived: application.PlaceNone}}
		id := createItem(t, r, "")

		for read, item := range reads(t, r, id) {
			if p, ok := item["progress"]; ok {
				t.Errorf("%s returns a progress key %v for an item without project", read, p)
			}
		}
	})
}

// Scenario: Forge unavailable (project-items « Change progress of an item »).
func TestItemProgressForgeUnavailable(t *testing.T) {
	r := newRig(t)
	r.svc.Progress = &progressReader{err: forgeDown{}}
	id := createItem(t, r, "susan")

	want := map[string]any{
		"known": false, "reason": "forge-unavailable", "draftingBranch": nil, "accepted": nil, "archived": nil,
		"tasks": nil, "draftingBranchUrl": nil, "changeBranchUrl": nil, "changeBranch": nil, "review": nil,
	}
	for read, item := range reads(t, r, id) {
		if got := item["progress"]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s returns the progress %v, want %v", read, got, want)
		}
	}
}
