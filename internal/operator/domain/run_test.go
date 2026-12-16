package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

var t0 = time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func queued(t *testing.T) *domain.Run {
	t.Helper()
	run, err := domain.Request("r1", "proj", "factory/apply-change", []string{"change"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func starting(t *testing.T) *domain.Run {
	t.Helper()
	run := queued(t)
	if err := run.Admit(at(1)); err != nil {
		t.Fatal(err)
	}
	return run
}

func running(t *testing.T) *domain.Run {
	t.Helper()
	run := starting(t)
	if err := run.Hello(at(2)); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestRequestStartsQueuedAndKeepsOnlyTheInputNames(t *testing.T) {
	run := queued(t)

	if run.State() != domain.Queued || run.Project() != "proj" || run.Workflow() != "factory/apply-change" {
		t.Fatalf("run : %+v", run)
	}
	if names := run.InputNames(); len(names) != 1 || names[0] != "change" {
		t.Fatalf("noms d'entrées : %v", names)
	}
}

func TestRequestRefusesAnEmptyIdentifierProjectOrWorkflow(t *testing.T) {
	for name, args := range map[string][3]string{"id": {"", "p", "w"}, "project": {"r", "", "w"}, "workflow": {"r", "p", ""}} {
		_, err := domain.Request(domain.RunID(args[0]), domain.ProjectID(args[1]), args[2], nil, t0)

		var invalid *domain.InvalidRequestError
		if !errors.As(err, &invalid) || invalid.Field != name {
			t.Fatalf("%s : attendu InvalidRequestError, reçu %v", name, err)
		}
	}
}

func TestAHappyPathGoesQueuedStartingRunningCompleted(t *testing.T) {
	run := running(t)
	if run.State() != domain.Running {
		t.Fatalf("état : %s", run.State())
	}

	if err := run.Finish(domain.Outcome{ExitCode: 0}, at(10)); err != nil {
		t.Fatal(err)
	}

	if run.State() != domain.Completed || run.ExitCode() == nil || *run.ExitCode() != 0 || !run.FinishedAt().Equal(at(10)) {
		t.Fatalf("run terminé : %+v", run)
	}
}

func TestANonZeroExitCodeFailsTheRunAndKeepsTheCode(t *testing.T) {
	run := running(t)

	_ = run.Finish(domain.Outcome{ExitCode: 30}, at(10))

	if run.State() != domain.Failed || *run.ExitCode() != 30 {
		t.Fatalf("attendu failed avec le code 30, reçu %s %v", run.State(), run.ExitCode())
	}
}

func TestADeathBySignalFailsTheRunAndKeepsTheSignal(t *testing.T) {
	run := running(t)

	_ = run.Finish(domain.Outcome{ExitCode: -1, Signal: "SIGKILL"}, at(10))

	if run.State() != domain.Failed || run.Signal() != "SIGKILL" {
		t.Fatalf("attendu failed par SIGKILL, reçu %s %q", run.State(), run.Signal())
	}
}

func TestCancellingAQueuedRunIsImmediate(t *testing.T) {
	run := queued(t)

	effect, err := run.Cancel(at(1), domain.CancelRequested)

	if err != nil || run.State() != domain.Cancelled || effect != domain.CancelledNow {
		t.Fatalf("attendu cancelled tout de suite, reçu %s %v %v", run.State(), effect, err)
	}
}

func TestCancellingAStartingRunStopsItsWorkloadAndCancelsAtOnce(t *testing.T) {
	run := starting(t)

	effect, err := run.Cancel(at(3), domain.CancelRequested)

	if err != nil || run.State() != domain.Cancelled || effect != domain.CancelledNowStopWorkload {
		t.Fatalf("attendu cancelled et arrêt de la charge, reçu %s %v %v", run.State(), effect, err)
	}
}

func TestCancellingARunningRunWaitsForTheAgentConfirmation(t *testing.T) {
	run := running(t)

	effect, err := run.Cancel(at(3), domain.CancelRequested)
	if err != nil || run.State() != domain.Running || effect != domain.AskAgentToStop || !run.CancelRequested() {
		t.Fatalf("attendu running avec demande d'arrêt, reçu %s %v %v", run.State(), effect, err)
	}
	if again, _ := run.Cancel(at(4), domain.CancelRequested); again != domain.AskAgentToStop {
		t.Fatalf("la demande est idempotente, reçu %v", again)
	}

	_ = run.Finish(domain.Outcome{ExitCode: -1, Signal: "SIGTERM", Cancelled: true}, at(5))

	if run.State() != domain.Cancelled || run.Signal() != "SIGTERM" {
		t.Fatalf("attendu cancelled après la confirmation, reçu %s", run.State())
	}
}

func TestACancelledOutcomeWithoutARequestIsAFailure(t *testing.T) {
	run := running(t)

	_ = run.Finish(domain.Outcome{ExitCode: -1, Cancelled: true}, at(5))

	if run.State() != domain.Failed {
		t.Fatalf("une annulation que personne n'a demandée est un échec, reçu %s", run.State())
	}
}

func TestAMissingAgentMakesTheRunLost(t *testing.T) {
	for name, run := range map[string]*domain.Run{"starting": starting(t), "running": running(t)} {
		if err := run.MarkLost(at(60)); err != nil || run.State() != domain.Lost {
			t.Fatalf("%s : attendu lost, reçu %s %v", name, run.State(), err)
		}
	}
}

func TestAWorkloadThatCannotStartFailsTheRunWithoutAnExitCode(t *testing.T) {
	run := starting(t)

	_ = run.FailToStart(at(2))

	if run.State() != domain.Failed || run.ExitCode() != nil {
		t.Fatalf("attendu failed sans code, reçu %s %v", run.State(), run.ExitCode())
	}
}

func TestNoTransitionLeavesATerminalState(t *testing.T) {
	terminal := map[string]*domain.Run{}
	c := queued(t)
	_, _ = c.Cancel(at(1), domain.CancelRequested)
	terminal["cancelled"] = c
	f := running(t)
	_ = f.Finish(domain.Outcome{ExitCode: 1}, at(5))
	terminal["failed"] = f
	d := running(t)
	_ = d.Finish(domain.Outcome{}, at(5))
	terminal["completed"] = d
	l := running(t)
	_ = l.MarkLost(at(60))
	terminal["lost"] = l

	for name, run := range terminal {
		before := run.State()
		errs := []error{
			run.Admit(at(70)),
			run.Hello(at(70)),
			run.Beat(at(70)),
			run.Finish(domain.Outcome{}, at(70)),
			run.MarkLost(at(70)),
			run.FailToStart(at(70)),
		}
		_, cancelErr := run.Cancel(at(70), domain.CancelRequested)
		errs = append(errs, cancelErr)
		for i, err := range errs {
			var invalid *domain.InvalidTransitionError
			if !errors.As(err, &invalid) {
				t.Fatalf("%s, transition %d : attendu InvalidTransitionError, reçu %v", name, i, err)
			}
		}
		if run.State() != before {
			t.Fatalf("%s : l'état terminal a changé en %s", name, run.State())
		}
	}
}

func TestOutOfOrderTransitionsAreRefused(t *testing.T) {
	if err := queued(t).Hello(at(1)); err == nil {
		t.Fatal("un run en file ne peut pas recevoir Hello")
	}
	if err := queued(t).Finish(domain.Outcome{}, at(1)); err == nil {
		t.Fatal("un run en file ne peut pas se terminer")
	}
	if err := running(t).Admit(at(3)); err == nil {
		t.Fatal("un run en cours ne peut pas être admis une seconde fois")
	}
}

func TestHeartbeatsMoveTheLastBeatForward(t *testing.T) {
	run := running(t)

	_ = run.Beat(at(9))

	if !run.LastBeat().Equal(at(9)) {
		t.Fatalf("dernier battement : %v", run.LastBeat())
	}
}

func TestEventsAreAppliedOnceByTheirSequenceNumber(t *testing.T) {
	run := running(t)

	first, _ := run.StepSeen(1, "red")
	again, _ := run.StepSeen(1, "red")
	older, _ := run.StepSeen(0, "init")
	next, _ := run.StepSeen(2, "green")

	if !first || again || older || !next || run.CurrentStep() != "green" || run.LastSeq() != 2 {
		t.Fatalf("first=%v again=%v older=%v next=%v step=%q seq=%d", first, again, older, next, run.CurrentStep(), run.LastSeq())
	}
}

func TestAnObservedStepSetsTheCurrentStepOnlyWhenItIsNewer(t *testing.T) {
	run := running(t)

	for _, c := range []struct {
		name    string
		step    string
		at      time.Time
		applied bool
		current string
	}{
		{"première", "red", at(10), true, "red"},
		{"plus récente", "green", at(20), true, "green"},
		{"renvoyée à l'identique", "green", at(20), false, "green"},
		{"en retard", "red", at(15), false, "green"},
		{"sans heure", "x", time.Time{}, false, "green"},
	} {
		if got := run.Observe(c.step, c.at); got != c.applied || run.CurrentStep() != c.current {
			t.Errorf("%s : appliquée %v, étape %q", c.name, got, run.CurrentStep())
		}
	}
}

func TestAnObservedStepIsIgnoredOnceTheRunIsOver(t *testing.T) {
	run := running(t)
	if err := run.Finish(domain.Outcome{ExitCode: 0}, at(30)); err != nil {
		t.Fatal(err)
	}

	if run.Observe("late", at(40)) {
		t.Fatal("étape appliquée sur un run terminé")
	}
}

func TestTheTimeOfTheObservedStepSurvivesASnapshot(t *testing.T) {
	run := running(t)
	run.Observe("red", at(10))

	back, err := domain.Restore(run.Snapshot())

	if err != nil || back.Observe("old", at(9)) || !back.Observe("new", at(11)) {
		t.Fatalf("restauré : %v", err)
	}
}

func TestAnAgentEventOlderThanWhatThePluginShowedDoesNotBringTheStepBack(t *testing.T) {
	run := running(t)
	run.Observe("green", at(20)) // the plugin is ahead

	applied, _ := run.StepSeenAt(1, "red", at(10)) // nexus-collector catches up on an earlier step

	if !applied || run.CurrentStep() != "green" || run.LastSeq() != 1 {
		t.Fatalf("appliqué %v, étape %q, rang %d", applied, run.CurrentStep(), run.LastSeq())
	}
}

func TestAnAgentEventWithoutTimeSetsTheStepAsBefore(t *testing.T) {
	run := running(t)

	_, _ = run.StepSeen(1, "red")

	if run.CurrentStep() != "red" {
		t.Fatalf("étape : %q", run.CurrentStep())
	}
}

func TestAckSeqTakesTheNumberWithoutChangingTheStep(t *testing.T) {
	run := running(t)
	_, _ = run.StepSeen(1, "red")

	took := run.AckSeq(2)
	again := run.AckSeq(2)

	if !took || again || run.LastSeq() != 2 || run.CurrentStep() != "red" {
		t.Fatalf("pris %v puis %v, rang %d, étape %q", took, again, run.LastSeq(), run.CurrentStep())
	}
}

func TestThePluginAbsentMarkSurvivesASnapshotAndOnlyCountsOnceWhileTheRunIsActive(t *testing.T) {
	run := running(t)

	first, again := run.MarkPluginAbsent(), run.MarkPluginAbsent()
	back, err := domain.Restore(run.Snapshot())

	if !first || again || err != nil || !back.PluginAbsent() {
		t.Fatalf("première %v, seconde %v, restauré %v (%v)", first, again, back.PluginAbsent(), err)
	}
	if err := run.Finish(domain.Outcome{}, at(30)); err != nil {
		t.Fatal(err)
	}
	if fresh := running(t); fresh.PluginAbsent() {
		t.Fatal("un run neuf est marqué")
	}
}

func TestAFailureBeforeAwfFailsTheRunAndKeepsItsCauseThroughStorage(t *testing.T) {
	run := running(t)
	cause := &domain.Cause{Reason: domain.ReasonWorkspaceClone, Message: "The clone of https://forge.test/p.git at ab12cd3 failed: 403"}

	_ = run.Finish(domain.Outcome{ExitCode: 0, Cause: cause}, at(10))

	if run.State() != domain.Failed || run.Cause() == nil || *run.Cause() != *cause {
		t.Fatalf("state %s, cause %+v", run.State(), run.Cause())
	}
	restored, err := domain.Restore(run.Snapshot())
	if err != nil || restored.Cause() == nil || *restored.Cause() != *cause {
		t.Fatalf("restored cause %+v, err %v", restored.Cause(), err)
	}
}

func TestReserveOnlyWhileStarting(t *testing.T) {
	want := domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}

	t.Run("a starting run records its reservation", func(t *testing.T) {
		run := starting(t)

		if err := run.Reserve(want); err != nil {
			t.Fatalf("réservation refusée : %v", err)
		}

		got := run.Reserved()
		if got == nil || *got != want {
			t.Fatalf("réservation : attendu %+v, reçu %v", want, got)
		}
	})

	for name, build := range map[string]func(*testing.T) *domain.Run{"a queued run": queued, "a running run": running} {
		t.Run(name+" refuses a reservation", func(t *testing.T) {
			run := build(t)
			before := run.State()

			err := run.Reserve(want)

			var invalid *domain.InvalidTransitionError
			if !errors.As(err, &invalid) || invalid.Action != "reserve" || invalid.From != before {
				t.Fatalf("attendu InvalidTransitionError reserve depuis %s, reçu %v", before, err)
			}
			if run.Reserved() != nil {
				t.Fatalf("réservation enregistrée malgré le refus : %+v", run.Reserved())
			}
		})
	}
}

func TestCancelCauseQueued(t *testing.T) {
	run := queued(t)

	_, err := run.Cancel(at(1), domain.CancelBudget)

	if err != nil || run.State() != domain.Cancelled || run.CancelCause() != domain.CancelBudget {
		t.Fatalf("attendu cancelled pour budget, reçu %s %q %v", run.State(), run.CancelCause(), err)
	}
}

func TestCancelCauseRunningKeptAfterConfirmation(t *testing.T) {
	run := running(t)

	if _, err := run.Cancel(at(3), domain.CancelBudget); err != nil {
		t.Fatal(err)
	}
	if run.CancelCause() != domain.CancelBudget {
		t.Fatalf("attendu la cause budget pendant l'attente de l'agent, reçu %q", run.CancelCause())
	}
	_ = run.Finish(domain.Outcome{ExitCode: -1, Signal: "SIGTERM", Cancelled: true}, at(5))

	if run.State() != domain.Cancelled || run.CancelCause() != domain.CancelBudget {
		t.Fatalf("attendu cancelled avec la cause budget, reçu %s %q", run.State(), run.CancelCause())
	}
}

func TestCancelCauseKeptWhenLost(t *testing.T) {
	run := running(t)
	if _, err := run.Cancel(at(3), domain.CancelBudget); err != nil {
		t.Fatal(err)
	}

	_ = run.MarkLost(at(60))

	if run.State() != domain.Lost || run.CancelCause() != domain.CancelBudget {
		t.Fatalf("attendu lost avec la cause budget, reçu %s %q", run.State(), run.CancelCause())
	}
}

func TestCancelCauseFirstCauseKept(t *testing.T) {
	run := running(t)
	if _, err := run.Cancel(at(3), domain.CancelBudget); err != nil {
		t.Fatal(err)
	}

	effect, err := run.Cancel(at(4), domain.CancelRequested)

	if err != nil || effect != domain.AskAgentToStop || run.CancelCause() != domain.CancelBudget {
		t.Fatalf("attendu AskAgentToStop et la première cause budget, reçu %v %q %v", effect, run.CancelCause(), err)
	}
}

func TestCancelCauseAbsentForACompletedRun(t *testing.T) {
	run := running(t)

	_ = run.Finish(domain.Outcome{}, at(5))

	if run.State() != domain.Completed || run.CancelCause() != "" || run.Snapshot().CancelCause != "" {
		t.Fatalf("attendu completed sans cause, reçu %s %q", run.State(), run.CancelCause())
	}
}

func TestCancelCauseRestoredFromAnOldSnapshot(t *testing.T) {
	old := running(t)
	if _, err := old.Cancel(at(3), domain.CancelRequested); err != nil {
		t.Fatal(err)
	}
	snap := old.Snapshot()
	snap.CancelCause = "" // a run stored before the cause existed

	restored, err := domain.Restore(snap)

	if err != nil || restored.CancelCause() != domain.CancelRequested {
		t.Fatalf("attendu la cause requested, reçu %q %v", restored.CancelCause(), err)
	}
}

func TestCancelCauseSnapshotRoundTrip(t *testing.T) {
	run := running(t)
	if _, err := run.Cancel(at(3), domain.CancelBudget); err != nil {
		t.Fatal(err)
	}

	snap := run.Snapshot()
	restored, err := domain.Restore(snap)

	if snap.CancelCause != domain.CancelBudget || err != nil || restored.CancelCause() != domain.CancelBudget {
		t.Fatalf("attendu budget dans le snapshot et après Restore, reçu %q %q %v", snap.CancelCause, restored.CancelCause(), err)
	}
}

func TestAwaitPush(t *testing.T) {
	agentPush := &domain.Push{Status: domain.PushPushed, Branch: "change/export-csv", Commit: "x1"}

	t.Run("the held outcome has no push and the run stays active", func(t *testing.T) {
		run := running(t)

		if err := run.AwaitPush(domain.Outcome{ExitCode: 3, Push: agentPush}, at(10)); err != nil {
			t.Fatal(err)
		}

		held, ok := run.HeldOutcome()
		if !ok || held.ExitCode != 3 || held.Push != nil {
			t.Fatalf("issue retenue : %+v, %v", held, ok)
		}
		if run.State() != domain.Running || run.Push() != nil || run.ExitCode() != nil {
			t.Fatalf("run : état %s, push %+v, code %v", run.State(), run.Push(), run.ExitCode())
		}
	})

	t.Run("a restored snapshot carries the held outcome", func(t *testing.T) {
		run := running(t)
		if err := run.AwaitPush(domain.Outcome{ExitCode: 3, Push: agentPush}, at(10)); err != nil {
			t.Fatal(err)
		}

		snap := run.Snapshot()
		if snap.Held == nil || snap.Held.ExitCode != 3 || snap.Held.Push != nil {
			t.Fatalf("instantané : %+v", snap.Held)
		}
		restored, err := domain.Restore(snap)
		if err != nil {
			t.Fatal(err)
		}
		held, ok := restored.HeldOutcome()
		if !ok || held.ExitCode != 3 || held.Push != nil || restored.State() != domain.Running {
			t.Fatalf("run restauré : %+v, %v, %s", held, ok, restored.State())
		}
	})

	t.Run("a terminal run refuses it", func(t *testing.T) {
		run := running(t)
		if err := run.Finish(domain.Outcome{ExitCode: 0}, at(10)); err != nil {
			t.Fatal(err)
		}

		err := run.AwaitPush(domain.Outcome{ExitCode: 0, Push: agentPush}, at(20))

		var invalid *domain.InvalidTransitionError
		if !errors.As(err, &invalid) || invalid.From != domain.Completed {
			t.Fatalf("attendu InvalidTransitionError depuis completed, reçu %v", err)
		}
		if _, ok := run.HeldOutcome(); ok {
			t.Fatal("un run terminé ne retient aucune issue")
		}
	})
}
