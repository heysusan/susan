package application_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

func stepsOf(t *testing.T, r *rig, id domain.RunID) []domain.StepSpan {
	t.Helper()
	run, _, err := r.repo.Find(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return run.Steps()
}

func TestTheAgentStepsEnterTheHistoryEvenWhenThePluginReportedThemFirst(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()
	ctx := context.Background()
	// the plugin reports the end of red first, over its own flow
	if _, err := r.op.Receive(ctx, id, application.AgentMessage{Emitter: domain.EmitterPlugin, Seq: 1, Event: &application.StepEvent{Seq: 1, Step: "red", Status: "step.completed", At: t0.Add(3 * time.Second)}}); err != nil {
		t.Fatal(err)
	}
	// the agent reports the same end, with the start read in the state file
	if _, err := r.op.Receive(ctx, id, application.AgentMessage{Seq: 1, Event: &application.StepEvent{Seq: 1, Step: "red", Status: "step.completed", StartedAt: t0.Add(time.Second), At: t0.Add(3 * time.Second)}}); err != nil {
		t.Fatal(err)
	}

	want := []domain.StepSpan{{Name: "red", Status: domain.StepCompleted, StartedAt: t0.Add(time.Second), FinishedAt: t0.Add(3 * time.Second)}}
	if got := stepsOf(t, r, id); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestTheAgentStepsRelayedByTheCollectorEnterTheHistoryAndThePluginOnesDoNot(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()
	ctx := context.Background()
	collector := func(seq uint64, origin domain.Emitter, step string) application.AgentMessage {
		return application.AgentMessage{Emitter: domain.EmitterCollector, Origin: origin, Seq: seq, Event: &application.StepEvent{Seq: seq, Step: step, Status: "step.started", At: t0.Add(time.Duration(seq) * time.Second)}}
	}
	_, _ = r.op.Receive(ctx, id, collector(1, domain.EmitterPlugin, "lint"))
	_, _ = r.op.Receive(ctx, id, collector(2, domain.EmitterAgent, "check/lint"))

	got := stepsOf(t, r, id)
	if len(got) != 1 || got[0].Name != "check/lint" || got[0].Status != domain.StepRunning {
		t.Fatalf("got %+v, want check/lint only", got)
	}
}

func TestEveryStepOfACoalescedBurstEntersTheHistory(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()
	ev := func(seq uint64, step string) application.StepEvent {
		return application.StepEvent{Seq: seq, Step: step, Status: "step.completed", StartedAt: t0.Add(time.Duration(seq) * time.Second), At: t0.Add(time.Duration(seq)*time.Second + 500*time.Millisecond)}
	}
	last := ev(3, "c")
	msg := application.AgentMessage{Seq: 3, FirstSeq: 1, Event: &last, Earlier: []application.StepEvent{ev(1, "a"), ev(2, "b")}}
	if _, err := r.op.Receive(context.Background(), id, msg); err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, s := range stepsOf(t, r, id) {
		names = append(names, s.Name)
	}
	if !reflect.DeepEqual(names, []string{"a", "b", "c"}) {
		t.Fatalf("got %v", names)
	}
}

// Spec run-agent « Sortie d'une étape en échec » : la sortie que l'agent joint à une étape en échec entre dans l'historique.
func TestTheOutputOfAFailedStepEntersTheHistory(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()
	if _, err := r.op.Receive(context.Background(), id, application.AgentMessage{Seq: 1, Event: &application.StepEvent{Seq: 1, Step: "init", Status: "step.failed", StartedAt: t0, At: t0.Add(time.Second), Output: "Invalid input\n"}}); err != nil {
		t.Fatal(err)
	}
	if got := stepsOf(t, r, id); len(got) != 1 || got[0].Output != "Invalid input\n" {
		t.Fatalf("got %+v", got)
	}
}

// The output of a failed step that a burst coalesced (a child step that fails right before its parent) enters the history.
func TestTheOutputOfAFailedStepInABurstEntersTheHistory(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()
	child := application.StepEvent{Seq: 1, Step: "check/lint", Status: "step.failed", StartedAt: t0, At: t0.Add(time.Second), Output: "lint failed\n"}
	parent := application.StepEvent{Seq: 2, Step: "check", Status: "step.failed", StartedAt: t0, At: t0.Add(2 * time.Second)}
	if _, err := r.op.Receive(context.Background(), id, application.AgentMessage{Seq: 2, FirstSeq: 1, Earlier: []application.StepEvent{child}, Event: &parent}); err != nil {
		t.Fatal(err)
	}
	if got := stepsOf(t, r, id); len(got) != 2 || got[0].Output != "lint failed\n" {
		t.Fatalf("got %+v", got)
	}
}
