package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/awf-project/cli/pkg/plugin/sdk"
)

type recorder struct {
	got    []Message
	asks   []AskMessage
	usages []UsageMessage
	err    error
}

func (r *recorder) Send(_ context.Context, m Message) error { r.got = append(r.got, m); return nil }
func (r *recorder) Ask(_ context.Context, m AskMessage) error {
	r.asks = append(r.asks, m)
	return r.err
}
func (r *recorder) Report(_ context.Context, m UsageMessage) error {
	r.usages = append(r.usages, m)
	return r.err
}

var at = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

func stepEvent() sdk.Event {
	return sdk.Event{
		Type: "step.completed", Timestamp: at, Payload: []byte(`{"command":"rm -rf /"}`),
		Metadata: map[string]string{
			"workflow_id": "run-1", "workflow_name": "apply-change", "step_name": "green", "attempt": "2",
			"command": "claude -p 'secret prompt'", "env": "TOKEN=abc",
		},
	}
}

func TestAStepEventReachesTheSenderWithRunWorkflowAndStep(t *testing.T) {
	r := &recorder{}
	p := &Dashboard{sender: r}

	_, err := p.HandleEvent(context.Background(), stepEvent())
	_ = p.Shutdown(context.Background())

	if err != nil || len(r.got) != 1 {
		t.Fatalf("envoyés %d, erreur %v", len(r.got), err)
	}
	m := r.got[0]
	if m.RunID != "run-1" || m.Workflow != "apply-change" || m.Step != "green" || m.Type != "step.completed" || m.Attempt != 2 || !m.At.Equal(at) {
		t.Errorf("message : %+v", m)
	}
	if m.Key != "run-1/step.completed/green/2" || m.Seq != 1 {
		t.Errorf("clé %q, rang %d", m.Key, m.Seq)
	}
}

func TestEventsAreNumberedInOrderAndAnEventWithoutRunIsDropped(t *testing.T) {
	r := &recorder{}
	p := &Dashboard{sender: r}
	_, _ = p.HandleEvent(context.Background(), sdk.Event{Type: "workflow.started", Metadata: map[string]string{"workflow_id": "run-1"}})
	_, _ = p.HandleEvent(context.Background(), sdk.Event{Type: "step.started"})
	_, _ = p.HandleEvent(context.Background(), stepEvent())
	_ = p.Shutdown(context.Background())

	if len(r.got) != 2 || r.got[0].Seq != 1 || r.got[1].Seq != 3 {
		t.Fatalf("messages : %+v", r.got)
	}
}

func TestAskDepositsTheQuestionWithItsResumeStep(t *testing.T) {
	r := &recorder{}
	p := &Dashboard{sender: r}

	res, err := p.HandleOperation(context.Background(), "ask", map[string]any{
		"run_id": "run-1", "kind": "decision", "question": "A ou B ?", "options": "A,B", "recommended": "A", "resume_step": "use",
	})

	if err != nil || res == nil || !res.Success {
		t.Fatalf("résultat %+v, erreur %v", res, err)
	}
	m := r.asks[0]
	if m.RunID != "run-1" || m.Kind != "decision" || m.ResumeStep != "use" || m.QuestionID != "use" || len(m.Options) != 2 || m.Recommended != "A" {
		t.Errorf("demande : %+v", m)
	}
}

func TestAskTakesTheRunFromTheFirstEventWhenNoneIsGiven(t *testing.T) {
	r := &recorder{}
	p := &Dashboard{sender: r}
	_, _ = p.HandleEvent(context.Background(), stepEvent())

	_, err := p.HandleOperation(context.Background(), "ask", map[string]any{"kind": "validation", "question": "Fusionner ?", "resume_step": "merge", "question_id": "q7"})

	if err != nil || r.asks[0].RunID != "run-1" || r.asks[0].QuestionID != "q7" {
		t.Fatalf("demande %+v, erreur %v", r.asks, err)
	}
}

func TestAskRefusesWhatCannotBeResumed(t *testing.T) {
	for field, in := range map[string]map[string]any{
		"resume_step": {"run_id": "r", "kind": "decision", "question": "?"},
		"question":    {"run_id": "r", "kind": "decision", "resume_step": "x"},
		"kind":        {"run_id": "r", "question": "?", "resume_step": "x"},
		"run_id":      {"kind": "decision", "question": "?", "resume_step": "x"},
	} {
		r := &recorder{}
		_, err := (&Dashboard{sender: r}).HandleOperation(context.Background(), "ask", in)

		var missing *MissingInputError
		if !errors.As(err, &missing) || missing.Input != field || len(r.asks) != 0 {
			t.Errorf("%s : %v", field, err)
		}
	}
}

func TestAFailedDepositFailsTheOperationSoTheWorkflowGoesToItsErrorState(t *testing.T) {
	cause := &NotAcknowledgedError{Err: context.DeadlineExceeded}
	r := &recorder{err: cause}

	res, err := (&Dashboard{sender: r}).HandleOperation(context.Background(), "ask", map[string]any{"run_id": "r", "kind": "decision", "question": "?", "resume_step": "x"})

	if res != nil || !errors.Is(err, cause) {
		t.Fatalf("résultat %+v, erreur %v", res, err)
	}
}

func TestReportSendsTheTokensOfAStep(t *testing.T) {
	r := &recorder{}

	_, err := (&Dashboard{sender: r}).HandleOperation(context.Background(), "report", map[string]any{
		"run_id": "run-1", "step": "green", "provider": "claude", "model": "haiku", "total_tokens": "39153", "output_tokens": "39153",
	})

	if err != nil || r.usages[0].TotalTokens != 39153 || r.usages[0].Step != "green" || r.usages[0].InputTokens != 0 {
		t.Fatalf("jetons %+v, erreur %v", r.usages, err)
	}
}

func TestAnUnknownOperationAndAPluginWithoutAddressAreRefused(t *testing.T) {
	var unknown *UnknownOperationError
	if _, err := (&Dashboard{sender: &recorder{}}).HandleOperation(context.Background(), "block", map[string]any{"run_id": "r"}); !errors.As(err, &unknown) {
		t.Errorf("opération inconnue : %v", err)
	}
	var unconfigured *NotConfiguredError
	if _, err := (&Dashboard{}).HandleOperation(context.Background(), "ask", nil); !errors.As(err, &unconfigured) {
		t.Errorf("sans adresse : %v", err)
	}
}

func TestAStepEventTakesTheWorkflowNameSeenOnTheWorkflowEvent(t *testing.T) {
	r := &recorder{}
	p := &Dashboard{sender: r}
	_, _ = p.HandleEvent(context.Background(), sdk.Event{Type: "workflow.started", Metadata: map[string]string{"workflow_id": "run-1", "workflow_name": "apply-change"}})
	e := stepEvent()
	delete(e.Metadata, "workflow_name")

	_, _ = p.HandleEvent(context.Background(), e)
	_ = p.Shutdown(context.Background())

	if r.got[1].Workflow != "apply-change" {
		t.Fatalf("workflow : %q", r.got[1].Workflow)
	}
}

func TestInAPodEventsAreKeyedByTheRunOfTheOperatorAndKeepTheAWFExecution(t *testing.T) {
	r := &recorder{}
	p := &Dashboard{sender: r, operatorRun: "op-run-9"}

	_, _ = p.HandleEvent(context.Background(), stepEvent())
	_ = p.Shutdown(context.Background())

	m := r.got[0]
	if m.RunID != "op-run-9" || m.Execution != "run-1" || m.Key != "op-run-9/step.completed/green/2" {
		t.Fatalf("message : %+v", m)
	}
}

func TestInAPodAskAndReportTargetTheRunOfTheOperator(t *testing.T) {
	r := &recorder{}
	p := &Dashboard{sender: r, operatorRun: "op-run-9"}

	_, _ = p.HandleOperation(context.Background(), "ask", map[string]any{"kind": "decision", "question": "?", "resume_step": "check"})
	_, _ = p.HandleOperation(context.Background(), "report", map[string]any{"step": "green", "total_tokens": "5"})

	if r.asks[0].RunID != "op-run-9" || r.usages[0].RunID != "op-run-9" {
		t.Fatalf("demande %+v, jetons %+v", r.asks, r.usages)
	}
}
