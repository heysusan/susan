package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
)

const askLine = `{"awf_request": {"kind": "decision", "question": "A ou B ?", "options": ["A","B"], "recommended": "A", "resume_step": "use"}}`

func TestTheLastRequestLineOfAStepOutputIsRead(t *testing.T) {
	out := "compilation ok\n" + `{"awf_request": {"kind": "validation", "question": "ancienne", "resume_step": "x"}}` + "\n" + askLine + "\nfin\n"

	r, err := domain.ParseRequest(out)

	if err != nil || r == nil {
		t.Fatalf("demande %v, erreur %v", r, err)
	}
	if r.Kind != "decision" || r.Question != "A ou B ?" || len(r.Options) != 2 || r.Recommended != "A" || r.ResumeStep != "use" {
		t.Errorf("demande : %+v", r)
	}
	if r.QuestionID != "use" {
		t.Errorf("identifiant de question : %q, attendu l'étape de reprise comme pour l'opération ask", r.QuestionID)
	}
}

func TestAQuestionIdGivenByTheWorkflowIsKept(t *testing.T) {
	r, _ := domain.ParseRequest(`{"awf_request": {"question_id": "q7", "kind": "decision", "question": "?", "resume_step": "use"}}`)

	if r == nil || r.QuestionID != "q7" {
		t.Fatalf("demande : %+v", r)
	}
}

func TestAnOutputWithoutARequestYieldsNothing(t *testing.T) {
	for _, out := range []string{"", "plain text\n", `{"other": 1}`} {
		if r, err := domain.ParseRequest(out); r != nil || err != nil {
			t.Errorf("%q : %v %v", out, r, err)
		}
	}
}

func TestAMarkedLineThatLacksAFieldOrIsNotJSONIsAnErrorNamingTheField(t *testing.T) {
	for field, line := range map[string]string{
		"resume_step": `{"awf_request": {"kind": "decision", "question": "?"}}`,
		"question":    `{"awf_request": {"kind": "decision", "resume_step": "x"}}`,
		"kind":        `{"awf_request": {"question": "?", "resume_step": "x"}}`,
		"":            `{"awf_request": nope`,
	} {
		r, err := domain.ParseRequest("log\n" + line)

		var bad *domain.InvalidRequestOutputError
		if r != nil || !errors.As(err, &bad) || bad.Field != field {
			t.Errorf("%q : %v %v", field, r, err)
		}
	}
}

func TestADeadStepWithARequestEmitsItOnceAtTheEndOfTheStep(t *testing.T) {
	memory := domain.NewMemory()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	snap := func(status domain.StepStatus, output string) domain.Snapshot {
		return domain.Snapshot{Key: "r1", Running: true, StartedAt: t0, Steps: []domain.Step{{Name: "pause", Status: status, StartedAt: t0, CompletedAt: t0.Add(time.Second), Output: output}}}
	}

	first := domain.Diff(memory, snap(domain.StepFailed, "x\n"+askLine))
	again := domain.Diff(memory, snap(domain.StepFailed, "x\n"+askLine))

	if len(first) != 1 || first[0].Request == nil || first[0].Request.ResumeStep != "use" || len(again) != 0 {
		t.Fatalf("premier %+v, second %+v", first, again)
	}
}

func TestAMalformedRequestIsReportedOnTheEventAndTheOutputIsNotKept(t *testing.T) {
	memory := domain.NewMemory()
	s := domain.Snapshot{Key: "r1", Steps: []domain.Step{{Name: "p", Status: domain.StepCompleted, Output: "SECRET\n" + `{"awf_request": {"kind": "x"}}`}}}

	events := domain.Diff(memory, s)

	if len(events) != 1 || events[0].Request != nil || events[0].RequestErr == nil || strings.Contains(events[0].RequestErr.Error(), "SECRET") {
		t.Fatalf("événements %+v", events)
	}
}
