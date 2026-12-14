package domain_test

import (
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
)

var t0 = time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func TestFirstSightOfARunningStepEmitsRunning(t *testing.T) {
	cur := domain.Snapshot{Key: "a", Running: true, Current: "init", StartedAt: at(0)}

	events := domain.Diff(domain.NewMemory(), cur)

	if len(events) != 1 || events[0].Step != "init" || events[0].Status != domain.StepRunning || !events[0].StartedAt.Equal(at(0)) {
		t.Fatalf("attendu init en cours, reçu %+v", events)
	}
}

func TestFinishedStepsEmitOnceWithTheirTimestamps(t *testing.T) {
	memory := domain.NewMemory()
	cur := domain.Snapshot{Key: "a", Running: true, Current: "green", StartedAt: at(0), Steps: []domain.Step{
		{Name: "red", Status: domain.StepCompleted, StartedAt: at(1), CompletedAt: at(5)},
	}}

	first := domain.Diff(memory, cur)
	second := domain.Diff(memory, cur)

	if len(first) != 2 || first[0].Step != "red" || first[0].Status != domain.StepCompleted || !first[0].CompletedAt.Equal(at(5)) {
		t.Fatalf("attendu red terminé puis green en cours, reçu %+v", first)
	}
	if first[1].Step != "green" || first[1].Status != domain.StepRunning || !first[1].StartedAt.Equal(at(5)) {
		t.Fatalf("green démarre à la fin de red, reçu %+v", first[1])
	}
	if len(second) != 0 {
		t.Fatalf("aucun événement répété sans changement, reçu %+v", second)
	}
}

func TestStepChangingFromRunningToCompletedEmitsAgain(t *testing.T) {
	memory := domain.NewMemory()
	domain.Diff(memory, domain.Snapshot{Key: "a", Running: true, Current: "red", StartedAt: at(0)})

	events := domain.Diff(memory, domain.Snapshot{Key: "a", Running: true, Current: "green", StartedAt: at(0), Steps: []domain.Step{
		{Name: "red", Status: domain.StepCompleted, StartedAt: at(0), CompletedAt: at(4)},
	}})

	if len(events) != 2 || events[0].Step != "red" || events[0].Status != domain.StepCompleted {
		t.Fatalf("attendu red terminé puis green, reçu %+v", events)
	}
}

func TestSubWorkflowStepsAreQualifiedByTheirWorkflow(t *testing.T) {
	cur := domain.Snapshot{Key: "child", Workflow: "tdd-slice", Child: true, Steps: []domain.Step{{Name: "red", Status: domain.StepCompleted, StartedAt: at(1), CompletedAt: at(2)}}}

	events := domain.Diff(domain.NewMemory(), cur)

	if len(events) != 1 || events[0].Step != "tdd-slice/red" {
		t.Fatalf("attendu tdd-slice/red, reçu %+v", events)
	}
}

func TestUsageComesFromAnAgentStepAndKeepsTheBreakdownUnknownForATotalOnly(t *testing.T) {
	cur := domain.Snapshot{Key: "a", Steps: []domain.Step{
		{Name: "red", Status: domain.StepCompleted, StartedAt: at(1), CompletedAt: at(2), TokensUsed: 123307},
		{Name: "split", Status: domain.StepCompleted, StartedAt: at(2), CompletedAt: at(3), TokensUsed: 100, TokensInput: 60, TokensOutput: 40},
		{Name: "shell", Status: domain.StepCompleted, StartedAt: at(3), CompletedAt: at(4)},
	}}

	events := domain.Diff(domain.NewMemory(), cur)

	if u := events[0].Usage; u == nil || u.TotalTokens != 123307 || u.BreakdownKnown {
		t.Fatalf("total seul : répartition inconnue attendue, reçu %+v", events[0].Usage)
	}
	if u := events[1].Usage; u == nil || !u.BreakdownKnown || u.InputTokens != 60 || u.OutputTokens != 40 {
		t.Fatalf("répartition connue attendue, reçu %+v", events[1].Usage)
	}
	if events[2].Usage != nil {
		t.Fatalf("une étape sans jetons n'a pas d'usage, reçu %+v", events[2].Usage)
	}
}

// awf records the model of an agent step (StepState.Model, from v0.13.2-susan.1): the usage carries it, and a model of
// Claude names the provider anthropic. Without a model, both stay empty and the operator records "unknown".
func TestUsageCarriesTheModelOfTheStep(t *testing.T) {
	cur := domain.Snapshot{Key: "a", Steps: []domain.Step{
		{Name: "red", Status: domain.StepCompleted, StartedAt: at(1), CompletedAt: at(2), TokensUsed: 100, Model: "claude-opus-4-5"},
		{Name: "old", Status: domain.StepCompleted, StartedAt: at(2), CompletedAt: at(3), TokensUsed: 100},
	}}

	events := domain.Diff(domain.NewMemory(), cur)

	if u := events[0].Usage; u == nil || u.Model != "claude-opus-4-5" || u.Provider != "anthropic" {
		t.Fatalf("usage = %+v, want model claude-opus-4-5 of provider anthropic", events[0].Usage)
	}
	if u := events[1].Usage; u == nil || u.Model != "" || u.Provider != "" {
		t.Fatalf("usage = %+v, want no model and no provider", events[1].Usage)
	}
}
