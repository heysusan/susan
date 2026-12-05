package application_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// rigWithCatchUp is a rig whose runs keep a journal: the operator lets a catch-up deliver it before it decides.
func rigWithCatchUp() *rig {
	r := newRig(5, 5)
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 5, DefaultPerProject: 5}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3, CatchUp: true,
	}, application.Deps{Runs: r.repo, Projects: fakeProjects{"p": true, "q": true}, Executor: r.exec, Vault: r.vault, Usage: r.usage,
		Channel: r.channel, Rejections: r.rejects, Workloads: r.workload, IDs: &seqIDs{}, Clock: r.clock.Now})
	return r
}

func (r *rig) sweep(t *testing.T) []domain.RunID {
	t.Helper()
	lost, err := r.op.DetectLost(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return lost
}

// Scénario « Pod terminé pendant une coupure ».
func TestAJobThatEndedWithoutAnAcknowledgedResultIsCaughtUpAndTheRunStaysRunning(t *testing.T) {
	r := rigWithCatchUp()
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadFailed, ExitCode: 2}

	lost := r.sweep(t)

	if len(lost) != 0 || r.state(t, id) != domain.Running || !slices.Equal(r.exec.caughtUp, []domain.RunID{id}) {
		t.Fatalf("got lost %v, state %s, catch-ups %v", lost, r.state(t, id), r.exec.caughtUp)
	}
	if len(r.exec.discarded) != 0 || !r.vault.has(id) {
		t.Fatalf("the journal and the inputs stay while the catch-up runs, got discarded %v", r.exec.discarded)
	}

	r.receive(t, id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}})

	if r.state(t, id) != domain.Completed || !slices.Equal(r.exec.discarded, []domain.RunID{id}) {
		t.Errorf("got state %s, discarded %v: the result of the journal wins over the Job and frees the volume", r.state(t, id), r.exec.discarded)
	}
}

// Scénario « Pod disparu, résultat dans le journal ».
func TestARunWhosePodDisappearedTakesTheResultThatTheCatchUpDelivers(t *testing.T) {
	r := rigWithCatchUp()
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadGone}
	r.sweep(t)
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadGone, CatchUp: application.WorkloadActive}
	r.clock.advance(time.Hour)

	lost := r.sweep(t)

	if len(lost) != 0 || r.state(t, id) != domain.Running || len(r.exec.caughtUp) != 1 {
		t.Fatalf("got lost %v, state %s, catch-ups %v: one catch-up, and the run waits for it", lost, r.state(t, id), r.exec.caughtUp)
	}

	r.receive(t, id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 3}})

	if r.state(t, id) != domain.Failed {
		t.Errorf("got state %s, want the state the result gives", r.state(t, id))
	}
}

// Scénario « Rattrapage sans résultat ».
func TestACatchUpThatEndsWithoutAResultLosesTheRunAndKeepsWhatItDelivered(t *testing.T) {
	for _, ended := range []application.WorkloadPhase{application.WorkloadSucceeded, application.WorkloadFailed} {
		r := rigWithCatchUp()
		id := r.silentRun(t, "p")
		r.workload.answer[id] = application.Workload{Phase: application.WorkloadGone}
		r.sweep(t)
		r.receive(t, id, step(1, "red"))
		r.clock.advance(31 * time.Second) // a delivered message counts as a sign of life
		r.workload.answer[id] = application.Workload{Phase: application.WorkloadGone, CatchUp: ended}

		lost := r.sweep(t)

		run, _, _ := r.repo.Find(context.Background(), id)
		if !slices.Equal(lost, []domain.RunID{id}) || run.State() != domain.Lost || run.CurrentStep() != "red" {
			t.Errorf("catch-up %s: got lost %v, state %s, step %q", ended, lost, run.State(), run.CurrentStep())
		}
		if !slices.Equal(r.exec.discarded, []domain.RunID{id}) || r.vault.has(id) || len(r.exec.caughtUp) != 1 {
			t.Errorf("catch-up %s: got discarded %v, catch-ups %v", ended, r.exec.discarded, r.exec.caughtUp)
		}
	}
}

func TestACatchUpThatCannotStartLeavesTheRunForTheNextPass(t *testing.T) {
	r := rigWithCatchUp()
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadSucceeded}
	down := errors.New("connection refused")
	r.exec.catchUpErr = down

	lost, err := r.op.DetectLost(context.Background())

	var dependency *application.DependencyError
	if !errors.As(err, &dependency) || dependency.Port != "executor" || dependency.Op != "catch-up" || !errors.Is(err, down) {
		t.Errorf("got %v", err)
	}
	if len(lost) != 0 || r.state(t, id) != domain.Running {
		t.Fatalf("got lost %v, state %s", lost, r.state(t, id))
	}
	r.exec.catchUpErr = nil
	r.sweep(t)
	if len(r.exec.caughtUp) != 1 {
		t.Errorf("got catch-ups %v on the next pass", r.exec.caughtUp)
	}
}

func TestASilentRunWhosePodStillRunsIsLostWithoutCatchUp(t *testing.T) {
	r := rigWithCatchUp()
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadActive}

	lost := r.sweep(t)

	if len(lost) != 1 || len(r.exec.stopped) != 1 || len(r.exec.caughtUp) != 0 {
		t.Errorf("got lost %v, stopped %v, catch-ups %v: the journal has a single reader", lost, r.exec.stopped, r.exec.caughtUp)
	}
}

// Scénario « Volume orphelin ».
func TestAJournalOlderThanTheCatchUpLimitWithoutAnOpenRunIsDiscardedAndLogged(t *testing.T) {
	r := newRig(5, 5)
	over := r.request(t, "p").Run.ID()
	r.hello(t, over)
	r.receive(t, over, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}})
	open := r.request(t, "p").Run.ID()
	r.hello(t, open)
	recent := r.request(t, "p").Run.ID()
	r.hello(t, recent)
	r.receive(t, recent, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}})
	r.exec.discarded = nil
	old, young := r.clock.Now().Add(-25*time.Hour), r.clock.Now().Add(-23*time.Hour)
	r.exec.journals = []application.Journal{
		{Project: "p", Run: over, CreatedAt: old},
		{Project: "p", Run: open, CreatedAt: old},
		{Project: "p", Run: recent, CreatedAt: young},
		{Project: "q", Run: "unknown", CreatedAt: old},
	}

	discarded, err := r.op.DiscardOrphans(context.Background())

	want := []domain.RunID{over, "unknown"}
	if err != nil || !slices.Equal(discarded, want) || !slices.Equal(r.exec.discarded, want) {
		t.Fatalf("got %v (%v), executor discarded %v, want %v", discarded, err, r.exec.discarded, want)
	}
	if !strings.Contains(r.logs.String(), "orphan journal discarded") {
		t.Errorf("the removal is not logged: %s", r.logs.String())
	}
}

func TestJournalsThatCannotBeListedGiveADependencyError(t *testing.T) {
	r := newRig(5, 5)
	down := errors.New("connection refused")
	r.exec.journalsErr = down

	_, err := r.op.DiscardOrphans(context.Background())

	var dependency *application.DependencyError
	if !errors.As(err, &dependency) || dependency.Port != "executor" || dependency.Op != "journals" || !errors.Is(err, down) {
		t.Errorf("got %v", err)
	}
}

// Scénario « Dépôt inaccessible » : awf n'a pas démarré, le journal n'a rien à livrer.
func TestARunWhoseCloneFailedFailsWithItsCauseWithoutACatchUp(t *testing.T) {
	r := rigWithCatchUp()
	id := r.silentRun(t, "p")
	cause := &domain.Cause{Reason: domain.ReasonWorkspaceClone, Message: "The clone of https://forge.test/p.git at ab12cd3 failed: 403"}
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadFailed, ExitCode: 1, Cause: cause}

	lost := r.sweep(t)

	if len(lost) != 0 || r.state(t, id) != domain.Failed || len(r.exec.caughtUp) != 0 {
		t.Fatalf("got lost %v, state %s, catch-ups %v", lost, r.state(t, id), r.exec.caughtUp)
	}
	view, err := r.op.Get(context.Background(), id)
	if err != nil || view.Run.Cause() == nil || *view.Run.Cause() != *cause {
		t.Errorf("cause = %+v, err = %v", view.Run.Cause(), err)
	}
}
