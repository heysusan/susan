package application_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
)

// fakePusher answers the push after a delay, and counts the calls.
var _ application.Pusher = (*fakePusher)(nil)

type fakePusher struct {
	answer domain.Push
	delay  time.Duration
	calls  atomic.Int32
}

func (p *fakePusher) Push(context.Context) domain.Push {
	p.calls.Add(1)
	time.Sleep(p.delay)
	return p.answer
}

// Spec run-agent, « Push avant le résultat » : l'agent demande le push à la fin d'awf, attend son compte rendu en gardant
// ses battements, puis le joint au résultat.
func TestThePushIsAskedAfterAwfAndJoinsTheResult(t *testing.T) {
	session, proc := newSession(), newProcess()
	pusher := &fakePusher{answer: domain.Push{Status: domain.PushRejected, Branch: "feature/y", Commit: "ab12cd3"}, delay: 80 * time.Millisecond}
	c := cfg()
	c.Push = pusher
	done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	eventually(t, "Hello envoyé", func() bool { return len(session.messages()) >= 1 })
	proc.done <- domain.Result{ExitCode: 0}
	time.Sleep(10 * time.Millisecond)
	before := len(session.messages())
	got := wait(t, done)

	result := resultOf(session.messages())
	if result == nil || result.Result.Push == nil || result.Result.Push.Status != domain.PushRejected || result.Result.Push.Branch != "feature/y" {
		t.Fatalf("résultat remis : %+v", result)
	}
	if got.result.Push == nil || pusher.calls.Load() != 1 {
		t.Fatalf("Run = %+v, %d push", got.result, pusher.calls.Load())
	}
	beats := 0
	for _, m := range session.messages()[before:] {
		if m.Heartbeat != nil {
			beats++
		}
	}
	if beats == 0 {
		t.Error("aucun battement pendant le push : l'opérateur prendrait le run pour perdu")
	}
}

func TestWithoutARepositoryNothingIsPushed(t *testing.T) {
	session, proc := newSession(), newProcess()
	done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	proc.done <- domain.Result{}
	wait(t, done)
	if result := resultOf(session.messages()); result == nil || result.Result.Push != nil {
		t.Fatalf("résultat remis : %+v", result)
	}
}

// Spec run-agent, « Sortie d'une étape en échec » : l'événement porte la fin bornée et masquée de la sortie, jamais la
// sortie brute.
func TestTheEventOfAFailedStepCarriesItsMaskedOutputOnly(t *testing.T) {
	session, proc, events := newSession(), newProcess(), make(chan domain.StepEvent, 4)
	c := cfg()
	c.Secrets = []string{"jeton-du-run-0123"}
	done := startWith(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}}, events)
	events <- domain.StepEvent{Step: "init", Status: domain.StepFailed, Stdout: "token jeton-du-run-0123\n", Stderr: "Invalid input\n"}
	eventually(t, "événement remis", func() bool { return len(kinds(session.messages())) == 1 })
	proc.done <- domain.Result{ExitCode: 1}
	wait(t, done)

	ev := session.messages()[1].Event
	if ev == nil || ev.FailureOutput != "token [masqué]\nInvalid input\n" || ev.Stdout != "" || ev.Stderr != "" {
		t.Fatalf("événement remis : %+v", ev)
	}
	if strings.Contains(ev.FailureOutput, "0123") {
		t.Fatal("le secret a fui")
	}
}
