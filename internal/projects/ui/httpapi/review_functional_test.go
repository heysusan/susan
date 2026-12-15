package httpapi_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// reviewReader is an in-memory ReviewRecordReader: it returns record and found, or fails with err when err is set. It
// keeps the project and the change it was asked for.
type reviewReader struct {
	record          domain.ReviewRecord
	found           bool
	err             error
	project, change string
}

func (f *reviewReader) ReviewRecord(_ context.Context, project, change string) (domain.ReviewRecord, bool, error) {
	f.project, f.change = project, change
	if f.err != nil {
		return domain.ReviewRecord{}, false, f.err
	}
	return f.record, f.found, nil
}

// finding builds a finding as ParseReviewRecord gives it: the severity comes from the label and the raw severity.
func finding(reviewer, label, rawSeverity string) domain.ReviewFinding {
	return domain.ReviewFinding{
		Reviewer: reviewer, Label: label, Scope: "design.md", Finding: "The cache has no bound.",
		Recommendation: "Bound the cache.", RawSeverity: rawSeverity, Severity: domain.SeverityOf(label, rawSeverity),
	}
}

// Scenario: Findings in both vocabularies (change-reviews « Review of an item »).
func TestItemReviewBothVocabularies(t *testing.T) {
	r := newRig(t)
	reviews := &reviewReader{found: true, record: domain.ReviewRecord{
		Run: "run-42", Commit: "7b164e03", Status: "waiting",
		Findings: []domain.ReviewFinding{finding("egm-design", "issue (blocking)", ""), finding("egm-style", "", "Blocker")},
	}}
	r.svc.Reviews = reviews
	id := createItem(t, r, "susan")

	status, body, _ := r.do(t, "GET", "/items/"+id+"/review", nil)
	if status != 200 {
		t.Fatalf("review: %d %s, want 200", status, body)
	}
	assertMatches(t, "/components/schemas/ReviewRecord", body)
	if reviews.project != "susan" || reviews.change != "add-auth" {
		t.Errorf("the reader is asked for %q %q, want susan add-auth", reviews.project, reviews.change)
	}
	got := objectOf(t, body)
	want := map[string]any{
		"run": "run-42", "commit": "7b164e03", "status": "waiting",
		"counts": map[string]any{"blocking": float64(2), "nonBlocking": float64(0), "nitpick": float64(0)},
		"findings": []any{
			map[string]any{
				"reviewer": "egm-design", "label": "issue (blocking)", "scope": "design.md", "finding": "The cache has no bound.",
				"recommendation": "Bound the cache.", "rawSeverity": "", "severity": "blocking",
			},
			map[string]any{
				"reviewer": "egm-style", "label": "", "scope": "design.md", "finding": "The cache has no bound.",
				"recommendation": "Bound the cache.", "rawSeverity": "Blocker", "severity": "blocking",
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("review %v, want %v", got, want)
	}
}

// Scenario: Unclassified finding (change-reviews « Review of an item »). Empty run, commit and status read as null.
func TestItemReviewUnclassified(t *testing.T) {
	r := newRig(t)
	r.svc.Reviews = &reviewReader{found: true, record: domain.ReviewRecord{
		Findings: []domain.ReviewFinding{finding("egm-comprehension", "praise", "info")},
	}}
	id := createItem(t, r, "susan")

	status, body, _ := r.do(t, "GET", "/items/"+id+"/review", nil)
	if status != 200 {
		t.Fatalf("review: %d %s, want 200", status, body)
	}
	assertMatches(t, "/components/schemas/ReviewRecord", body)
	got := objectOf(t, body)
	want := map[string]any{
		"run": nil, "commit": nil, "status": nil,
		"counts": map[string]any{"blocking": float64(0), "nonBlocking": float64(0), "nitpick": float64(0)},
		"findings": []any{map[string]any{
			"reviewer": "egm-comprehension", "label": "praise", "scope": "design.md", "finding": "The cache has no bound.",
			"recommendation": "Bound the cache.", "rawSeverity": "info", "severity": nil,
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("review %v, want %v", got, want)
	}
}

// Scenario: No review yet (change-reviews « Review of an item »), with an item without change and an unknown item.
func TestItemReviewNotFound(t *testing.T) {
	t.Run("a change without review record answers 404 review_not_found", func(t *testing.T) {
		r := newRig(t)
		r.svc.Reviews = &reviewReader{found: false}
		id := createItem(t, r, "susan")

		status, body, _ := r.do(t, "GET", "/items/"+id+"/review", nil)
		problemOf(t, status, body, 404, "review_not_found")
	})

	t.Run("an item without change answers 404 review_not_found without reading the forge", func(t *testing.T) {
		r := newRig(t)
		reviews := &reviewReader{found: true}
		r.svc.Reviews = reviews
		status, out, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Sort the backlog", "priority": "P2"})
		if status != 201 {
			t.Fatalf("creation: %d %s, want 201", status, out)
		}
		id, _ := objectOf(t, out)["id"].(string)

		status, body, _ := r.do(t, "GET", "/items/"+id+"/review", nil)
		problemOf(t, status, body, 404, "review_not_found")
		if reviews.change != "" {
			t.Errorf("the reader is asked for the change %q of an item without change", reviews.change)
		}
	})

	t.Run("an unknown item answers 404 item_not_found", func(t *testing.T) {
		r := newRig(t)
		r.svc.Reviews = &reviewReader{found: true}

		status, body, _ := r.do(t, "GET", "/items/item-404/review", nil)
		problemOf(t, status, body, 404, "item_not_found")
	})
}

// Scenario: Unreadable review (change-reviews « Review of an item »).
func TestItemReviewUnreadable(t *testing.T) {
	r := newRig(t)
	r.svc.Reviews = &reviewReader{err: &domain.InvalidReviewRecordError{}}
	id := createItem(t, r, "susan")

	status, body, _ := r.do(t, "GET", "/items/"+id+"/review", nil)
	problemOf(t, status, body, 422, "review_unreadable")
}

// Scenario: Review waiting for a decision (change-reviews « Review read from the drafting branch »).
func TestItemsCarryReviewStatus(t *testing.T) {
	r := newRig(t)
	r.svc.Progress = &progressReader{progress: application.ChangeProgress{
		Known: true, DraftingBranch: true, Accepted: application.PlaceNone, Archived: application.PlaceNone,
		DraftingBranchURL: draftingURL, ReviewStatus: "waiting",
		Review: &domain.ReviewCounts{Blocking: 1, NonBlocking: 1, Nitpick: 0},
	}}
	id := createItem(t, r, "susan")

	status, list, _ := r.do(t, "GET", "/items", nil)
	if status != 200 {
		t.Fatalf("list: %d %s, want 200", status, list)
	}
	progress, _ := listedItem(t, list, id)["progress"].(map[string]any)
	want := map[string]any{"status": "waiting", "blocking": float64(1), "nonBlocking": float64(1), "nitpick": float64(0)}
	if got := progress["review"]; !reflect.DeepEqual(got, want) {
		t.Errorf("GET /items returns the review %v, want %v", got, want)
	}
}
