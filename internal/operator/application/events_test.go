package application_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

func (r *rig) step(t *testing.T, id domain.RunID) string {
	t.Helper()
	run, _, _ := r.repo.Find(context.Background(), id)
	return run.CurrentStep()
}

func runningRun(t *testing.T, r *rig) domain.RunID {
	t.Helper()
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)
	return id
}

func event(key, typ, step string, at time.Time) application.PluginEvent {
	return application.PluginEvent{Key: key, Type: typ, Step: step, At: at}
}

func TestTheSameEventFromThePluginAndFromTheAgentIsAppliedOnce(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()

	first, err1 := r.op.ReceiveEvent(context.Background(), id, event("r/step.started/red/1", "step.started", "red", t0.Add(time.Second)))
	again, err2 := r.op.ReceiveEvent(context.Background(), id, event("r/step.started/red/1", "step.started", "red", t0.Add(time.Second)))

	if err1 != nil || err2 != nil || !first || again {
		t.Fatalf("première %v (%v), seconde %v (%v)", first, err1, again, err2)
	}
	if r.step(t, id) != "red" {
		t.Errorf("étape : %q", r.step(t, id))
	}
}

func TestEventsArrivingOutOfOrderLeaveTheLatestStepCurrent(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()

	_, _ = r.op.ReceiveEvent(context.Background(), id, event("k3", "step.started", "green", t0.Add(3*time.Second)))
	late, _ := r.op.ReceiveEvent(context.Background(), id, event("k2", "step.completed", "red", t0.Add(2*time.Second)))

	if late || r.step(t, id) != "green" {
		t.Fatalf("en retard appliquée %v, étape %q", late, r.step(t, id))
	}
}

func TestWorkflowEventsAndEventsOfAFinishedRunChangeNothing(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()

	if ok, _ := r.op.ReceiveEvent(context.Background(), id, event("w", "workflow.completed", "", t0.Add(time.Second))); ok {
		t.Error("un événement de workflow change l'étape")
	}
	_, _ = r.op.Receive(context.Background(), id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}})
	if ok, _ := r.op.ReceiveEvent(context.Background(), id, event("s", "step.started", "late", t0.Add(time.Hour))); ok {
		t.Error("un événement change un run terminé")
	}
}

func TestAnEventWithoutKeyIsNeverTakenForADuplicate(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()

	a, _ := r.op.ReceiveEvent(context.Background(), id, event("", "step.started", "red", t0.Add(time.Second)))
	r.clock.advance(time.Second) // la limite d'un événement du plugin par seconde et par run
	b, _ := r.op.ReceiveEvent(context.Background(), id, event("", "step.started", "green", t0.Add(2*time.Second)))

	if !a || !b {
		t.Fatalf("appliquées %v et %v", a, b)
	}
}

func TestTheSameEventResentWithALaterTimeByAnotherChannelDoesNotRewindTheStep(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()
	_, _ = r.op.ReceiveEvent(context.Background(), id, event("k1", "step.completed", "red", t0.Add(time.Second)))
	r.clock.advance(time.Second) // la limite d'un événement du plugin par seconde et par run
	_, _ = r.op.ReceiveEvent(context.Background(), id, event("k2", "step.started", "green", t0.Add(3*time.Second)))

	// nexus-collector reads red again from the state file and stamps it with its own, later, time.
	again, _ := r.op.ReceiveEvent(context.Background(), id, event("k1", "step.completed", "red", t0.Add(4*time.Second)))

	if again || r.step(t, id) != "green" {
		t.Fatalf("renvoi appliqué %v, étape %q", again, r.step(t, id))
	}
}

func agentStep(seq uint64, status, step string, at time.Time) application.AgentMessage {
	return application.AgentMessage{Event: &application.StepEvent{Seq: seq, Step: step, Status: status, At: at}}
}

func TestAgentCatchUpAcknowledgesWhatThePluginAlreadyReportedWithoutRewindingTheStep(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()
	_, _ = r.op.ReceiveEvent(context.Background(), id, event(string(id)+"/step.completed/red/0", "step.completed", "red", t0.Add(time.Second)))
	r.clock.advance(time.Second) // la limite d'un événement du plugin par seconde et par run
	_, _ = r.op.ReceiveEvent(context.Background(), id, event(string(id)+"/step.started/green/0", "step.started", "green", t0.Add(3*time.Second)))

	// nexus-collector reads the state file and sends everything, red included, stamped later than the plugin did.(red later than the plugin saw it).
	seq1, err1 := r.op.Receive(context.Background(), id, agentStep(1, "step.completed", "red", t0.Add(4*time.Second)))
	if r.step(t, id) != "green" {
		t.Fatalf("étape après le rattrapage de red : %q", r.step(t, id))
	}
	seq2, err2 := r.op.Receive(context.Background(), id, agentStep(2, "step.completed", "green", t0.Add(5*time.Second)))

	if err1 != nil || err2 != nil || seq1.Last != 1 || seq2.Last != 2 {
		t.Fatalf("acquittements %+v (%v) et %+v (%v)", seq1, err1, seq2, err2)
	}
	if r.step(t, id) != "green" {
		t.Errorf("étape : %q", r.step(t, id))
	}
}

func TestAgentEventsAloneFollowTheRunByTheirTimes(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()

	_, _ = r.op.Receive(context.Background(), id, agentStep(1, "step.completed", "red", t0.Add(2*time.Second)))
	_, _ = r.op.Receive(context.Background(), id, agentStep(2, "step.started", "green", t0.Add(4*time.Second)))

	if r.step(t, id) != "green" {
		t.Fatalf("étape : %q", r.step(t, id))
	}
}

func TestThePluginAbsentSignalIsRecordedOnceAndTheRunGoesOn(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)

	first, err := r.op.ReceiveEvent(context.Background(), id, application.PluginEvent{Key: string(id) + "/agent.plugin_absent//0", Type: application.PluginAbsentEvent})
	again, _ := r.op.ReceiveEvent(context.Background(), id, application.PluginEvent{Key: string(id) + "/agent.plugin_absent//0", Type: application.PluginAbsentEvent})

	run, _, _ := r.repo.Find(context.Background(), id)
	if err != nil || !first || again || !run.PluginAbsent() || run.State() != domain.Running {
		t.Fatalf("première %v, seconde %v, absent %v, état %s, erreur %v", first, again, run.PluginAbsent(), run.State(), err)
	}
}

func TestAChildRunLinkIsAcceptedAndChangesNothingInTheRun(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)

	applied, err := r.op.ReceiveEvent(context.Background(), id, application.PluginEvent{Key: "k", Type: application.ChildRunEvent, Execution: "child-1", Parent: "parent-1"})

	if err != nil || applied || !strings.Contains(r.logs.String(), "child-1") {
		t.Fatalf("appliqué %v, erreur %v, journal %q", applied, err, r.logs.String())
	}
}

func TestThePluginIsLimitedToOneStepEventPerSecondAndRunWithoutReadingTheRun(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()

	first, _ := r.op.ReceiveEvent(context.Background(), id, event("k1", "step.started", "red", t0.Add(1*time.Second)))
	reads := r.repo.readCount()
	second, err := r.op.ReceiveEvent(context.Background(), id, event("k2", "step.started", "green", t0.Add(2*time.Second)))

	if !first || second || err != nil {
		t.Fatalf("première %v, seconde %v (%v), attendu appliquée puis ignorée", first, second, err)
	}
	if got := r.repo.readCount(); got != reads {
		t.Errorf("le run a été lu %d fois de plus pour un événement ignoré", got-reads)
	}
	if r.step(t, id) != "red" {
		t.Errorf("étape : %q, attendu red", r.step(t, id))
	}

	r.clock.advance(time.Second)
	third, _ := r.op.ReceiveEvent(context.Background(), id, event("k2", "step.started", "green", t0.Add(2*time.Second)))
	if !third || r.step(t, id) != "green" {
		t.Errorf("après une seconde : appliquée %v, étape %q, attendu green", third, r.step(t, id))
	}
}

func TestTheLimitIsPerRun(t *testing.T) {
	r := newRig(2, 2)
	a, b := runningRun(t, r), runningRun(t, r)
	t0 := r.clock.Now()

	_, _ = r.op.ReceiveEvent(context.Background(), a, event("a1", "step.started", "red", t0.Add(time.Second)))
	other, _ := r.op.ReceiveEvent(context.Background(), b, event("b1", "step.started", "red", t0.Add(time.Second)))

	if !other {
		t.Error("l'événement d'un autre run a été ignoré à cause du premier")
	}
}

func TestAnEventTheLimitIgnoredIsNotMarkedReceivedSoTheAgentOneApplies(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	t0 := r.clock.Now()
	ctx := context.Background()

	_, _ = r.op.ReceiveEvent(ctx, id, event("k1", "step.started", "red", t0.Add(time.Second)))
	ignored, _ := r.op.ReceiveEvent(ctx, id, event(string(id)+"/step.started/green/0", "step.started", "green", t0.Add(2*time.Second)))
	if ignored {
		t.Fatal("l'événement devait être ignoré par la limite")
	}

	// nexus-collector envoie le même événement, sous la même identité : il s'applique comme nouveau.
	if _, err := r.op.Receive(ctx, id, application.AgentMessage{Seq: 1, Event: &application.StepEvent{Seq: 1, Step: "green", Status: "step.started", At: t0.Add(2 * time.Second)}}); err != nil {
		t.Fatal(err)
	}
	if r.step(t, id) != "green" {
		t.Errorf("étape : %q, attendu green (l'événement ignoré ne doit pas avoir été marqué reçu)", r.step(t, id))
	}
}
