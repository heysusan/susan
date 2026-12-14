package domain_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// everyState builds a run in each state it can reach, by the transitions the domain allows.
func everyState(t *testing.T) map[string]*domain.Run {
	t.Helper()
	runs := map[string]*domain.Run{}

	runs["queued"] = queued(t)
	runs["starting"] = starting(t)

	stepping := running(t)
	if _, err := stepping.StepSeen(1, "red"); err != nil {
		t.Fatal(err)
	}
	mustDo(t, stepping.Beat(at(5)))
	runs["running at a step"] = stepping

	stopping := running(t)
	_, err := stopping.Cancel(at(4), domain.CancelRequested)
	mustDo(t, err)
	runs["running, cancellation requested"] = stopping

	done := running(t)
	mustDo(t, done.Finish(domain.Outcome{ExitCode: 0}, at(9)))
	runs["completed"] = done

	failed := running(t)
	mustDo(t, failed.Finish(domain.Outcome{ExitCode: 2}, at(9)))
	runs["failed with an exit code"] = failed

	killed := running(t)
	mustDo(t, killed.Finish(domain.Outcome{ExitCode: -1, Signal: "SIGKILL"}, at(9)))
	runs["failed by a signal"] = killed

	neverStarted := starting(t)
	mustDo(t, neverStarted.FailToStart(at(4)))
	runs["failed to start"] = neverStarted

	dropped := queued(t)
	_, err = dropped.Cancel(at(3), domain.CancelRequested)
	mustDo(t, err)
	runs["cancelled while queued"] = dropped

	stopped := running(t)
	_, err = stopped.Cancel(at(4), domain.CancelRequested)
	mustDo(t, err)
	mustDo(t, stopped.Finish(domain.Outcome{ExitCode: -1, Signal: "SIGTERM", Cancelled: true}, at(9)))
	runs["cancelled while running"] = stopped

	silent := running(t)
	mustDo(t, silent.MarkLost(at(9)))
	runs["lost"] = silent

	return runs
}

func TestRestoreGivesBackTheRunASnapshotWasTakenFrom(t *testing.T) {
	for name, run := range everyState(t) {
		t.Run(name, func(t *testing.T) {
			restored, err := domain.Restore(run.Snapshot())
			if err != nil {
				t.Fatal(err)
			}

			if !reflect.DeepEqual(restored.Snapshot(), run.Snapshot()) {
				t.Errorf("got %+v, want %+v", restored.Snapshot(), run.Snapshot())
			}
			if restored.State() != run.State() || restored.ID() != run.ID() || restored.Project() != run.Project() {
				t.Errorf("accessors differ: %s %s %s", restored.State(), restored.ID(), restored.Project())
			}
		})
	}
}

func TestARestoredRunKeepsItsTransitions(t *testing.T) {
	restored, err := domain.Restore(everyState(t)["running at a step"].Snapshot())
	mustDo(t, err)

	mustDo(t, restored.Beat(at(7)))
	seen, err := restored.StepSeen(1, "red")
	mustDo(t, err)
	mustDo(t, restored.Finish(domain.Outcome{ExitCode: 0}, at(9)))

	if seen || restored.State() != domain.Completed || !restored.LastBeat().Equal(at(7)) {
		t.Errorf("got state %s, last beat %v, step 1 applied again: %v", restored.State(), restored.LastBeat(), seen)
	}
}

func TestARestoredTerminalRunRefusesEveryTransition(t *testing.T) {
	restored, err := domain.Restore(everyState(t)["completed"].Snapshot())
	mustDo(t, err)

	_, cancelErr := restored.Cancel(at(10), domain.CancelRequested)
	beatErr := restored.Beat(at(10))

	var invalid *domain.InvalidTransitionError
	if !errors.As(cancelErr, &invalid) || !errors.As(beatErr, &invalid) {
		t.Errorf("got %v and %v, want InvalidTransitionError", cancelErr, beatErr)
	}
}

func TestRestoreRefusesASnapshotThatBreaksTheModel(t *testing.T) {
	cases := map[string]struct {
		change func(*domain.Snapshot)
		field  string
	}{
		"an unknown state":                       {func(s *domain.Snapshot) { s.State = "paused" }, "state"},
		"a running run that never started":       {func(s *domain.Snapshot) { s.StartedAt = time.Time{} }, "startedAt"},
		"a running run without a last beat":      {func(s *domain.Snapshot) { s.LastBeat = time.Time{} }, "lastBeat"},
		"a starting run without a last beat":     {func(s *domain.Snapshot) { s.State, s.LastBeat = domain.Starting, time.Time{} }, "lastBeat"},
		"a terminal run without a finish date":   {func(s *domain.Snapshot) { s.State, s.FinishedAt = domain.Failed, time.Time{} }, "finishedAt"},
		"a queued run that already has an exit":  {func(s *domain.Snapshot) { s.State, s.ExitCode = domain.Queued, ptr(0) }, "exitCode"},
		"a running run that already has an exit": {func(s *domain.Snapshot) { s.ExitCode = ptr(0) }, "exitCode"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			snapshot := everyState(t)["running at a step"].Snapshot()
			c.change(&snapshot)

			_, err := domain.Restore(snapshot)

			var invalid *domain.InvalidSnapshotError
			if !errors.As(err, &invalid) || invalid.Field != c.field {
				t.Errorf("got %v, want an InvalidSnapshotError on %q", err, c.field)
			}
		})
	}
}

func TestRestoreRefusesASnapshotWithoutIdentity(t *testing.T) {
	for field, change := range map[string]func(*domain.Snapshot){
		"id":       func(s *domain.Snapshot) { s.ID = "" },
		"project":  func(s *domain.Snapshot) { s.Project = "" },
		"workflow": func(s *domain.Snapshot) { s.Workflow = "" },
	} {
		t.Run(field, func(t *testing.T) {
			snapshot := queued(t).Snapshot()
			change(&snapshot)

			_, err := domain.Restore(snapshot)

			var invalid *domain.InvalidRequestError
			if !errors.As(err, &invalid) || invalid.Field != field {
				t.Errorf("got %v, want an InvalidRequestError on %q", err, field)
			}
		})
	}
}

func TestARestoredRunSharesNothingWithItsSnapshot(t *testing.T) {
	snapshot := everyState(t)["failed with an exit code"].Snapshot()
	snapshot.InputNames = []string{"change", "branch"}

	restored, err := domain.Restore(snapshot)
	mustDo(t, err)
	snapshot.InputNames[0] = "changed"
	*snapshot.ExitCode = 99

	if got := restored.InputNames(); got[0] != "change" {
		t.Errorf("the input names follow the snapshot: %v", got)
	}
	if code := restored.ExitCode(); code == nil || *code != 2 {
		t.Errorf("the exit code follows the snapshot: %v", code)
	}
}

func ptr(n int) *int { return &n }

func TestStatesListsEachStateARunReaches(t *testing.T) {
	reached := map[domain.State]bool{}
	for _, run := range everyState(t) {
		reached[run.State()] = true
	}
	listed := map[domain.State]bool{}
	for _, state := range domain.States() {
		listed[state] = true
	}

	if len(domain.States()) != len(listed) || !reflect.DeepEqual(listed, reached) {
		t.Errorf("States() is %v, the runs reach %v", domain.States(), reached)
	}
}

func TestARunThatResumesASuspendedOneKeepsItsLinkThroughASnapshot(t *testing.T) {
	run, err := domain.RequestResume("run-2", "p", "factory/ask", []string{"reponse_1"}, domain.Resume{Predecessor: "run-1", From: "decide"}, at(0))
	if err != nil {
		t.Fatal(err)
	}

	restored, err := domain.Restore(run.Snapshot())
	if err != nil {
		t.Fatal(err)
	}

	got, ok := restored.Resume()
	if !ok || got.Predecessor != "run-1" || got.From != "decide" || restored.State() != domain.Queued {
		t.Fatalf("lien de reprise : %+v, %v", got, ok)
	}
	if _, ok := mustRun(t).Resume(); ok {
		t.Error("un run ordinaire a un lien de reprise")
	}
}

func TestAResumeNeedsAPredecessorAndAStep(t *testing.T) {
	for name, resume := range map[string]domain.Resume{"sans prédécesseur": {From: "decide"}, "sans étape": {Predecessor: "run-1"}} {
		_, err := domain.RequestResume("run-2", "p", "w", nil, resume, at(0))
		var invalid *domain.InvalidRequestError
		if !errors.As(err, &invalid) {
			t.Errorf("%s : %v", name, err)
		}
	}
}

func mustRun(t *testing.T) *domain.Run {
	t.Helper()
	run, err := domain.Request("run-1", "p", "w", nil, at(0))
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestReservationSurvivesTheSnapshot(t *testing.T) {
	t.Run("a reserved run keeps its reservation", func(t *testing.T) {
		want := domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}
		run := starting(t)
		mustDo(t, run.Reserve(want))

		restored, err := domain.Restore(run.Snapshot())
		mustDo(t, err)

		got := restored.Reserved()
		if got == nil || *got != want {
			t.Fatalf("réservation restaurée : attendu %+v, reçu %v", want, got)
		}
	})

	t.Run("a run without reservation restores without one", func(t *testing.T) {
		restored, err := domain.Restore(starting(t).Snapshot())
		mustDo(t, err)

		if got := restored.Reserved(); got != nil {
			t.Fatalf("attendu aucune réservation, reçu %+v", got)
		}
	})
}
