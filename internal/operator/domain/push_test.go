package domain_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Spec run-workspace « Push refusé » : un push refusé fait échouer un run qui a réussi, avec une cause qui nomme la branche.
func TestARejectedPushFailsTheRunWithACauseThatNamesTheBranch(t *testing.T) {
	r := running(t)
	push := &domain.Push{Status: domain.PushRejected, Branch: "feature/y", Commit: "ab12cd3", Message: "! [rejected] (fetch first)"}
	if err := r.Finish(domain.Outcome{ExitCode: 0, Push: push}, time.Now()); err != nil {
		t.Fatal(err)
	}
	c := r.Cause()
	if r.State() != domain.Failed || c == nil || c.Reason != domain.ReasonBranchPushRejected || !strings.Contains(c.Message, "feature/y") {
		t.Fatalf("state %s, cause %+v", r.State(), c)
	}
	if got := r.Push(); got == nil || got.Commit != "ab12cd3" {
		t.Fatalf("push gardé : %+v", got)
	}
}

func TestAFailedPushFailsTheRun(t *testing.T) {
	r := running(t)
	if err := r.Finish(domain.Outcome{ExitCode: 0, Push: &domain.Push{Status: domain.PushFailed, Branch: "feature/z"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if c := r.Cause(); r.State() != domain.Failed || c == nil || c.Reason != domain.ReasonBranchPushFailed || !strings.Contains(c.Message, "feature/z") {
		t.Fatalf("state %s, cause %+v", r.State(), r.Cause())
	}
}

// Un push qui n'envoie rien ne change pas l'issue du run ; un run annulé reste annulé.
func TestAPushThatSentNothingOrACancelledRunKeepsItsState(t *testing.T) {
	for _, status := range []domain.PushStatus{domain.PushPushed, domain.PushUnchanged, domain.PushDefaultBranch, domain.PushDetached} {
		r := running(t)
		if err := r.Finish(domain.Outcome{Push: &domain.Push{Status: status, Branch: "main"}}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if r.State() != domain.Completed || r.Cause() != nil {
			t.Errorf("%s : state %s, cause %+v", status, r.State(), r.Cause())
		}
	}
	r := running(t)
	if _, err := r.Cancel(time.Now(), domain.CancelRequested); err != nil {
		t.Fatal(err)
	}
	if err := r.Finish(domain.Outcome{ExitCode: -1, Cancelled: true, Push: &domain.Push{Status: domain.PushRejected, Branch: "feature/y"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if r.State() != domain.Cancelled || r.Push() == nil {
		t.Errorf("state %s, push %+v", r.State(), r.Push())
	}
}

func TestThePushSurvivesTheSnapshot(t *testing.T) {
	r := running(t)
	if err := r.Finish(domain.Outcome{Push: &domain.Push{Status: domain.PushPushed, Branch: "feature/x", Commit: "c1"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	back, err := domain.Restore(r.Snapshot())
	if err != nil || back.Push() == nil || back.Push().Branch != "feature/x" {
		t.Fatalf("restauré : %+v, %v", back.Push(), err)
	}
}

// Spec run-agent « Sortie d'une étape en échec » : le run garde la sortie de ses 5 dernières étapes en échec.
func TestTheRunKeepsTheOutputOfItsLastFailedSteps(t *testing.T) {
	r := running(t)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	for i := range domain.MaxStepOutputs + 2 {
		name := fmt.Sprintf("s%d", i)
		r.RecordStep(name, domain.StepFailed, at, at.Add(time.Second))
		r.RecordOutput(name, "out "+name)
	}
	steps := r.Steps()
	kept := 0
	for _, s := range steps {
		if s.Output != "" {
			kept++
		}
	}
	if kept != domain.MaxStepOutputs || steps[0].Output != "" || steps[len(steps)-1].Output != "out s6" {
		t.Fatalf("%d sorties gardées : %+v", kept, steps)
	}
	back, err := domain.Restore(r.Snapshot())
	if err != nil || back.Steps()[len(steps)-1].Output != "out s6" {
		t.Fatalf("la sortie ne survit pas à l'instantané : %v", err)
	}
}
