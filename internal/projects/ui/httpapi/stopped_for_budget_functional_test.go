package httpapi_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// budgetFacts is a Facts whose item has its last run cancelled for budget, and no run that left the queue.
type budgetFacts struct{}

func (budgetFacts) Facts(context.Context, *domain.Item) (domain.Evidence, error) {
	return domain.Evidence{StoppedForBudget: true}, nil
}

// Scenario: Run of a confirmed item stopped for budget (project-items « Item of a run stopped for budget »).
func TestItemStoppedForBudgetReadsReady(t *testing.T) {
	r := newRig(t)
	r.svc.Facts = application.CombineFacts{budgetFacts{}, application.ConfirmationFacts{Confirmations: r.store.Confirmations()}}

	if status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1", "change": "add-auth"}); status != 201 {
		t.Fatalf("creation: %d %s, want 201", status, body)
	}
	if status, body, _ := r.do(t, "POST", "/items/item-1/confirmation", nil); status != 200 {
		t.Fatalf("confirmation: %d %s, want 200", status, body)
	}

	status, body, _ := r.do(t, "GET", "/items/item-1", nil)
	if status != 200 {
		t.Fatalf("detail: %d %s, want 200", status, body)
	}
	var item map[string]any
	if err := json.Unmarshal(body, &item); err != nil {
		t.Fatalf("body is not an item: %s", body)
	}
	if item["status"] != "ready" {
		t.Errorf("status = %v, want ready: %s", item["status"], body)
	}
	if item["stopped_for_budget"] != true {
		t.Errorf("stopped_for_budget = %v, want true: %s", item["stopped_for_budget"], body)
	}
	assertMatches(t, "/components/schemas/Item", body)
}
