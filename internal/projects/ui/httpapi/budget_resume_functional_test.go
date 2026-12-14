package httpapi_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

const (
	exhaustedTitle = "Plafond du projet atteint"
	exhaustedHint  = "Le plafond de 50,00 € est atteint (52,00 € dépensés) : relevez-le sur /budget?project=p1."
)

// Spec dashboard-api « Run of a project over its cap ».
func TestBudgetStartOverTheCap(t *testing.T) {
	r := newStartRig(t, nil)
	id := r.seed(t, "p1", "")
	r.op.err = refusedWith(409, "budget_exhausted", exhaustedTitle, exhaustedHint)

	status, body, _ := r.do(t, "POST", "/items/"+string(id)+"/runs", map[string]any{"project": "p1", "workflow": "factory/ask"})

	p := problemOf(t, status, body, 409, "budget_exhausted")
	want := map[string]any{"code": "budget_exhausted", "title": exhaustedTitle, "hint": exhaustedHint}
	if !reflect.DeepEqual(p["refusal"], want) {
		t.Errorf("refusal = %v, want %v", p["refusal"], want)
	}
}

// Spec dashboard-api « Spend that cannot be read ».
func TestBudgetStartWhenSpendIsUnreadable(t *testing.T) {
	r := newStartRig(t, nil)
	id := r.seed(t, "p1", "")
	title, hint := "Dépense du projet illisible", "Réessayez dans une minute ; si l'échec dure, vérifiez le stockage de consommation de l'opérateur."
	r.op.err = refusedWith(503, "budget_unreadable", title, hint)

	status, body, _ := r.do(t, "POST", "/items/"+string(id)+"/runs", map[string]any{"project": "p1", "workflow": "factory/ask"})

	p := problemOf(t, status, body, 503, "budget_unreadable")
	want := map[string]any{"code": "budget_unreadable", "title": title, "hint": hint}
	if !reflect.DeepEqual(p["refusal"], want) {
		t.Errorf("refusal = %v, want %v", p["refusal"], want)
	}
}

// Spec project-budget « Answer during an overrun » and « Resumption retried after a change of the cap »; spec
// dashboard-api « Resumption during an overrun ».
func TestBudgetResumeAnswerDuringOverrun(t *testing.T) {
	r := newStartRig(t, nil)
	ctx := context.Background()
	id := r.seed(t, "p1", "")
	if status, body, _ := r.do(t, "POST", "/items/"+string(id)+"/runs", map[string]any{"project": "p1", "workflow": "factory/ask"}); status != 201 {
		t.Fatalf("start: %d %s", status, body)
	}
	if _, _, err := r.svc.Deposit(ctx, application.DepositCommand{
		Run: "wr-1", QuestionID: "check", Kind: domain.Decision, Question: "?", ResumeStep: "x", State: []byte(`{"id":"x"}`),
	}); err != nil {
		t.Fatal(err)
	}
	res := r.svc.Resumer.(*resumer)
	res.err = fmt.Errorf("resume: %w", refusedWith(409, "budget_exhausted", exhaustedTitle, exhaustedHint))

	status, body, _ := r.do(t, "POST", "/requests/wr-1%2Fcheck/answer", map[string]any{"answer": "A"})

	p := problemOf(t, status, body, 409, "budget_exhausted")
	if refusal, _ := p["refusal"].(map[string]any); refusal["code"] != "budget_exhausted" {
		t.Errorf("refusal = %v", p["refusal"])
	}
	request, found, err := r.store.Requests().Find(ctx, "wr-1/check")
	if err != nil || !found {
		t.Fatalf("request found=%v err=%v", found, err)
	}
	if request.State() != domain.RequestAnswered {
		t.Errorf("request state = %v, want answered", request.State())
	}
	if n := r.started(); n != 1 {
		t.Errorf("%d runs started, want only the first one", n)
	}

	status, body, _ = r.do(t, "POST", "/requests/wr-1%2Fcheck/resumption", nil)
	problemOf(t, status, body, 409, "budget_exhausted")

	res.err = nil
	if status, body, _ = r.do(t, "POST", "/requests/wr-1%2Fcheck/resumption", nil); status != 202 {
		t.Errorf("resumption after the cap was raised: %d %s", status, body)
	}
}
