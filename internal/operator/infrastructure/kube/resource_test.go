package kube_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var t0 = time.Date(2026, 10, 17, 9, 0, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func resource(workflow string, inputNames ...string) kube.WorkflowRun {
	return kube.WorkflowRun{
		APIVersion: "nexus.dashboard/v1alpha1",
		Kind:       "WorkflowRun",
		Metadata:   kube.Metadata{Name: "run-1", Namespace: "proj-a", CreationTimestamp: t0},
		Spec:       kube.Spec{Workflow: workflow, InputNames: inputNames},
	}
}

func TestRunFromResourceTakesTheRunIDFromTheNameAndTheProjectFromTheNamespace(t *testing.T) {
	run, err := kube.RunFromResource(resource("factory/apply-change", "change", "branch"))
	if err != nil {
		t.Fatal(err)
	}

	if run.ID() != "run-1" || run.Project() != "proj-a" || run.Workflow() != "factory/apply-change" {
		t.Errorf("got run %q, project %q, workflow %q", run.ID(), run.Project(), run.Workflow())
	}
	if run.State() != domain.Queued || !run.RequestedAt().Equal(t0) {
		t.Errorf("got state %q requested at %v, want queued at the creation time", run.State(), run.RequestedAt())
	}
	if got := strings.Join(run.InputNames(), ","); got != "change,branch" {
		t.Errorf("got input names %q", got)
	}
}

func TestRunFromResourceRefusesAResourceWithoutWorkflow(t *testing.T) {
	_, err := kube.RunFromResource(resource(""))

	var invalid *domain.InvalidRequestError
	if !errors.As(err, &invalid) || invalid.Field != "workflow" {
		t.Errorf("got %v, want an InvalidRequestError on the workflow", err)
	}
}

func TestStatusOfARunningRunShowsItsStepAndItsDates(t *testing.T) {
	run, _ := kube.RunFromResource(resource("w"))
	mustDo(t, run.Admit(at(1)))
	mustDo(t, run.Hello(at(2)))
	if _, err := run.StepSeen(1, "implement"); err != nil {
		t.Fatal(err)
	}
	mustDo(t, run.Beat(at(5)))

	got := kube.StatusOf(run)

	want := kube.Status{State: "running", CurrentStep: "implement", LastSeq: 1, RequestedAt: t0, StartedAt: at(2), LastBeat: at(5)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// Spec operator-engine, « Séquences et pertes conservées par le registre » : après un redémarrage de l'opérateur, un message
// déjà reçu reste un rejeu et une perte enregistrée reste lisible.
func TestTheResourceKeepsTheLastNumberOfEveryEmitterAndTheLosses(t *testing.T) {
	run, _ := kube.RunFromResource(resource("w"))
	mustDo(t, run.Admit(at(1)))
	mustDo(t, run.Hello(at(2)))
	run.TakeSeq(domain.EmitterAgent, 1)
	run.TakeSeq(domain.EmitterPlugin, 1)
	run.TakeSeq(domain.EmitterPlugin, 2)
	run.DeclareLost(domain.EmitterCollector, 1, 3)
	run.TakeSeq(domain.EmitterCollector, 4)

	written := kube.ResourceFor(run)
	if v := violations(t, written); len(v) != 0 {
		t.Fatalf("the CRD refuses the resource the operator writes: %v", v)
	}
	data, err := json.Marshal(written)
	mustDo(t, err)
	var read kube.WorkflowRun // what the operator gets back from the API after a restart
	mustDo(t, json.Unmarshal(data, &read))
	restored, err := kube.RunFromResource(read)
	mustDo(t, err)

	for emitter, want := range map[domain.Emitter]uint64{domain.EmitterAgent: 1, domain.EmitterPlugin: 2, domain.EmitterCollector: 4} {
		if got := restored.LastSeqOf(emitter); got != want {
			t.Errorf("last number of %s after the operator restarted: %d, want %d", emitter, got, want)
		}
	}
	if restored.Judge(domain.EmitterPlugin, 2) != domain.Replay || restored.Judge(domain.EmitterCollector, 5) != domain.Fresh {
		t.Error("a message already received is not a replay after the operator restarted")
	}
	losses := restored.Losses()
	if len(losses) != 1 || losses[0] != (domain.Loss{Emitter: domain.EmitterCollector, First: 1, Last: 3}) || restored.LostCount(domain.EmitterCollector) != 3 {
		t.Errorf("losses after the operator restarted: %v, count %d", losses, restored.LostCount(domain.EmitterCollector))
	}
}

func TestARunWithoutLossWritesNoLossField(t *testing.T) {
	run, _ := kube.RunFromResource(resource("w"))
	mustDo(t, run.Admit(at(1)))
	mustDo(t, run.Hello(at(2)))
	data, err := json.Marshal(kube.StatusOf(run))
	mustDo(t, err)
	for _, field := range []string{"seqs", "lost", "lostCount"} {
		if strings.Contains(string(data), `"`+field+`"`) {
			t.Errorf("the status of a run that received nothing writes %q: %s", field, data)
		}
	}
}

func TestStatusOfAFailedRunCarriesTheExitCode(t *testing.T) {
	run, _ := kube.RunFromResource(resource("w"))
	mustDo(t, run.Admit(at(1)))
	mustDo(t, run.Hello(at(2)))
	mustDo(t, run.Finish(domain.Outcome{ExitCode: 2}, at(9)))

	got := kube.StatusOf(run)

	if got.State != "failed" || got.ExitCode == nil || *got.ExitCode != 2 || !got.FinishedAt.Equal(at(9)) {
		t.Errorf("got %+v, want failed with exit code 2 at +9 s", got)
	}
}

func TestDecodeResourceRefusesInputValues(t *testing.T) {
	body := `{"apiVersion":"nexus.dashboard/v1alpha1","kind":"WorkflowRun",` +
		`"metadata":{"name":"run-1","namespace":"proj-a"},` +
		`"spec":{"workflow":"w","inputs":{"token":"s3cret-value"}}}`

	_, err := kube.DecodeResource([]byte(body))

	var invalid *kube.InvalidResourceError
	if !errors.As(err, &invalid) || invalid.Field != "inputs" {
		t.Fatalf("got %v, want an InvalidResourceError on the inputs field", err)
	}
	if strings.Contains(err.Error(), "s3cret-value") || strings.Contains(invalid.Error(), "token") {
		t.Errorf("the error message shows an input: %q", err)
	}
}

func TestDecodeResourceAcceptsInputNames(t *testing.T) {
	body := `{"apiVersion":"nexus.dashboard/v1alpha1","kind":"WorkflowRun",` +
		`"metadata":{"name":"run-1","namespace":"proj-a"},` +
		`"spec":{"workflow":"w","inputNames":["token"]}}`

	res, err := kube.DecodeResource([]byte(body))
	if err != nil {
		t.Fatal(err)
	}

	if res.Spec.Workflow != "w" || len(res.Spec.InputNames) != 1 || res.Spec.InputNames[0] != "token" {
		t.Errorf("got %+v", res.Spec)
	}
}

func TestDecodeResourceRefusesContentAfterTheResource(t *testing.T) {
	body := `{"apiVersion":"nexus.dashboard/v1alpha1","kind":"WorkflowRun",` +
		`"metadata":{"name":"run-1","namespace":"proj-a"},"spec":{"workflow":"w"}}` +
		`{"spec":{"inputs":{"token":"s3cret-value"}}}`

	_, err := kube.DecodeResource([]byte(body))

	var invalid *kube.InvalidResourceError
	if !errors.As(err, &invalid) {
		t.Fatalf("got %v, want an InvalidResourceError: a second document slipped past the check on input values", err)
	}
	if strings.Contains(err.Error(), "s3cret-value") {
		t.Errorf("the error message shows an input value: %q", err)
	}
}

func TestDecodeResourceRefusesAnotherKind(t *testing.T) {
	cases := map[string]struct{ body, field string }{
		"another kind": {
			`{"apiVersion":"nexus.dashboard/v1alpha1","kind":"Pod","metadata":{"name":"a"},"spec":{"workflow":"w"}}`, "kind"},
		"another version": {
			`{"apiVersion":"nexus.dashboard/v2","kind":"WorkflowRun","metadata":{"name":"a"},"spec":{"workflow":"w"}}`, "apiVersion"},
		"a core resource": {
			`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"a"},"spec":{"workflow":"w"}}`, "apiVersion"},
		"no kind": {
			`{"apiVersion":"nexus.dashboard/v1alpha1","metadata":{"name":"a"},"spec":{"workflow":"w"}}`, "kind"},
		"no version": {
			`{"kind":"WorkflowRun","metadata":{"name":"a"},"spec":{"workflow":"w"}}`, "apiVersion"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := kube.DecodeResource([]byte(c.body))

			var invalid *kube.InvalidResourceError
			if !errors.As(err, &invalid) || invalid.Field != c.field {
				t.Errorf("got %v, want an InvalidResourceError on %q", err, c.field)
			}
		})
	}
}

func TestTheResourceKeepsNoFieldForInputValues(t *testing.T) {
	data, err := json.Marshal(resource("w", "token"))
	if err != nil {
		t.Fatal(err)
	}

	var spec map[string]json.RawMessage
	var doc struct {
		Spec json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(doc.Spec, &spec); err != nil {
		t.Fatal(err)
	}
	if _, has := spec["inputs"]; has {
		t.Errorf("the spec has an inputs field: %s", doc.Spec)
	}
	if _, has := spec["inputNames"]; !has {
		t.Errorf("the spec lacks inputNames: %s", doc.Spec)
	}
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// runsInEveryState builds runs by the transitions the domain allows, from a freshly requested resource.
func runsInEveryState(t *testing.T) map[string]*domain.Run {
	t.Helper()
	fresh := func() *domain.Run {
		run, err := kube.RunFromResource(resource("w", "change"))
		mustDo(t, err)
		return run
	}
	started := func() *domain.Run {
		run := fresh()
		mustDo(t, run.Admit(at(1)))
		mustDo(t, run.Hello(at(2)))
		return run
	}
	runs := map[string]*domain.Run{"queued": fresh()}

	starting := fresh()
	mustDo(t, starting.Admit(at(1)))
	runs["starting"] = starting

	stopping := started()
	if _, err := stopping.StepSeen(1, "red"); err != nil {
		t.Fatal(err)
	}
	mustDo(t, stopping.Beat(at(5)))
	_, err := stopping.Cancel(at(6), domain.CancelRequested)
	mustDo(t, err)
	runs["running at a step, cancellation requested"] = stopping

	done := started()
	mustDo(t, done.Finish(domain.Outcome{ExitCode: 0}, at(9)))
	runs["completed"] = done

	reserved := fresh()
	mustDo(t, reserved.Admit(at(1)))
	mustDo(t, reserved.Reserve(domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}))
	mustDo(t, reserved.Hello(at(2)))
	mustDo(t, reserved.Finish(domain.Outcome{ExitCode: 0}, at(9)))
	runs["completed, with a reservation"] = reserved

	unstarted := started()
	mustDo(t, unstarted.Finish(domain.Outcome{ExitCode: 1, Cause: &domain.Cause{Reason: domain.ReasonWorkspaceClone, Message: "The clone of https://forge.test/p.git at ab12cd3 failed"}}, at(9)))
	runs["failed before awf, with its cause"] = unstarted

	killed := started()
	mustDo(t, killed.Finish(domain.Outcome{ExitCode: -1, Signal: "SIGKILL"}, at(9)))
	runs["failed by a signal"] = killed

	neverStarted := fresh()
	mustDo(t, neverStarted.Admit(at(1)))
	mustDo(t, neverStarted.FailToStart(at(4)))
	runs["failed to start"] = neverStarted

	dropped := fresh()
	_, err = dropped.Cancel(at(3), domain.CancelRequested)
	mustDo(t, err)
	runs["cancelled while queued"] = dropped

	silent := started()
	mustDo(t, silent.MarkLost(at(9)))
	runs["lost"] = silent

	return runs
}

func TestResourceForCarriesTheRunIdentityTheSpecAndTheStatus(t *testing.T) {
	run := runsInEveryState(t)["running at a step, cancellation requested"]

	res := kube.ResourceFor(run)

	if res.APIVersion != kube.APIVersion || res.Kind != kube.Kind {
		t.Errorf("got %s %s", res.APIVersion, res.Kind)
	}
	if res.Metadata.Name != "run-1" || res.Metadata.Namespace != "proj-a" || !res.Metadata.CreationTimestamp.Equal(t0) {
		t.Errorf("got metadata %+v", res.Metadata)
	}
	if res.Spec.Workflow != "w" || len(res.Spec.InputNames) != 1 || res.Spec.InputNames[0] != "change" {
		t.Errorf("got spec %+v", res.Spec)
	}
	if !reflect.DeepEqual(res.Status, kube.StatusOf(run)) {
		t.Errorf("got status %+v", res.Status)
	}
}

func TestARunReadBackFromItsResourceIsTheRunThatWasWritten(t *testing.T) {
	for name, run := range runsInEveryState(t) {
		t.Run(name, func(t *testing.T) {
			got, err := kube.RunFromResource(kube.ResourceFor(run))
			if err != nil {
				t.Fatal(err)
			}

			if !reflect.DeepEqual(got.Snapshot(), run.Snapshot()) {
				t.Errorf("got %+v, want %+v", got.Snapshot(), run.Snapshot())
			}
		})
	}
}

func TestARunReadBackThroughJSONIsTheRunThatWasWritten(t *testing.T) {
	for name, run := range runsInEveryState(t) {
		t.Run(name, func(t *testing.T) {
			data, err := json.Marshal(kube.ResourceFor(run))
			mustDo(t, err)
			var stored kube.WorkflowRun
			mustDo(t, json.Unmarshal(data, &stored))

			got, err := kube.RunFromResource(stored)
			if err != nil {
				t.Fatal(err)
			}

			if !reflect.DeepEqual(got.Snapshot(), run.Snapshot()) {
				t.Errorf("got %+v, want %+v", got.Snapshot(), run.Snapshot())
			}
		})
	}
}

func TestARunReadBackKeepsItsTransitions(t *testing.T) {
	got, err := kube.RunFromResource(kube.ResourceFor(runsInEveryState(t)["running at a step, cancellation requested"]))
	mustDo(t, err)

	mustDo(t, got.Finish(domain.Outcome{ExitCode: -1, Signal: "SIGTERM", Cancelled: true}, at(9)))

	if got.State() != domain.Cancelled {
		t.Errorf("got state %s, want cancelled: the cancellation request was lost", got.State())
	}
}

func TestAResourceWhoseStatusContradictsTheModelIsRefused(t *testing.T) {
	cases := map[string]struct {
		change func(*kube.Status)
		field  string
	}{
		"an unknown state":                {func(s *kube.Status) { s.State = "paused" }, "state"},
		"running without a start date":    {func(s *kube.Status) { s.StartedAt = time.Time{} }, "startedAt"},
		"completed without a finish date": {func(s *kube.Status) { s.State = "completed" }, "finishedAt"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			res := kube.ResourceFor(runsInEveryState(t)["running at a step, cancellation requested"])
			c.change(&res.Status)

			_, err := kube.RunFromResource(res)

			var invalid *domain.InvalidSnapshotError
			if !errors.As(err, &invalid) || invalid.Field != c.field {
				t.Errorf("got %v, want an InvalidSnapshotError on %q", err, c.field)
			}
		})
	}
}

func TestDecodeResourceRefusesAStatusFromAClient(t *testing.T) {
	body := `{"apiVersion":"nexus.dashboard/v1alpha1","kind":"WorkflowRun",` +
		`"metadata":{"name":"run-1","namespace":"proj-a"},"spec":{"workflow":"w"},` +
		`"status":{"state":"completed","finishedAt":"2026-10-17T09:00:09Z"}}`

	_, err := kube.DecodeResource([]byte(body))

	var invalid *kube.InvalidResourceError
	if !errors.As(err, &invalid) || invalid.Field != "status" {
		t.Errorf("got %v, want an InvalidResourceError on the status: only the operator writes it", err)
	}
}

// The creation timestamp of a resource has a precision of one second: two runs asked within the same second would be
// ordered by their random identifiers. The exact time of the request is kept in the status.
func TestTheRequestTimeSurvivesTheSecondPrecisionOfTheCreationTimestamp(t *testing.T) {
	asked := t0.Add(1500 * time.Millisecond)
	run, err := domain.Request("run-1", "proj-a", "wf", nil, asked)
	if err != nil {
		t.Fatal(err)
	}
	res := kube.ResourceFor(run)
	res.Metadata.CreationTimestamp = res.Metadata.CreationTimestamp.Truncate(time.Second) // what the cluster stores

	back, err := kube.RunFromResource(res)
	if err != nil {
		t.Fatal(err)
	}
	if !back.RequestedAt().Equal(asked) {
		t.Errorf("got request time %v, want %v", back.RequestedAt(), asked)
	}
}

func TestTheTimeOfTheCurrentStepGoesThroughTheStatus(t *testing.T) {
	run, _ := kube.RunFromResource(resource("w"))
	mustDo(t, run.Admit(at(1)))
	mustDo(t, run.Hello(at(2)))
	run.Observe("implement", at(7))

	status := kube.StatusOf(run)
	back, err := domain.Restore(domain.Snapshot{
		ID: run.ID(), Project: run.Project(), Workflow: run.Workflow(), State: domain.State(status.State),
		RequestedAt: t0, StartedAt: status.StartedAt, LastBeat: status.LastBeat, CurrentStep: status.CurrentStep, StepAt: status.StepAt,
	})

	if err != nil || !status.StepAt.Equal(at(7)) || back.Observe("older", at(6)) {
		t.Fatalf("heure de l'étape %v, erreur %v", status.StepAt, err)
	}
}

func TestTheLinkOfAResumeSurvivesTheResourceAndAClientCannotSetIt(t *testing.T) {
	run, err := domain.RequestResume("run-2", "proj-a", "w", []string{"reponse_1"}, domain.Resume{Predecessor: "run-1", From: "decide"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	res := kube.ResourceFor(run)
	back, err := kube.RunFromResource(res)

	if got, ok := back.Resume(); err != nil || !ok || got.Predecessor != "run-1" || got.From != "decide" {
		t.Fatalf("lien : %+v, %v, %v", got, ok, err)
	}
	body := `{"apiVersion":"nexus.dashboard/v1alpha1","kind":"WorkflowRun","metadata":{"name":"run-3","namespace":"proj-a"},` +
		`"spec":{"workflow":"w","resume":{"predecessor":"run-1","from":"decide"}}}`
	_, err = kube.DecodeResource([]byte(body))
	var invalid *kube.InvalidResourceError
	if !errors.As(err, &invalid) || invalid.Field != "spec.resume" {
		t.Fatalf("un client a posé le lien : %v", err)
	}
}

// Spec usage-collection, scenario « Reservation kept after the end »: the status keeps the reservation once the Job is gone.
func TestStatusKeepsTheReservation(t *testing.T) {
	t.Run("a run with a reservation reads it back", func(t *testing.T) {
		data, err := json.Marshal(kube.ResourceFor(runsInEveryState(t)["completed, with a reservation"]))
		mustDo(t, err)
		var stored kube.WorkflowRun
		mustDo(t, json.Unmarshal(data, &stored))

		want := kube.ReservedStatus{CPUMillicores: 1000, MemoryBytes: 2147483648}
		if got := stored.Status.Reserved; got == nil || *got != want {
			t.Errorf("got status.reserved %+v, want %+v", got, want)
		}
		back, err := kube.RunFromResource(stored)
		mustDo(t, err)
		wantRun := domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}
		if got := back.Reserved(); got == nil || *got != wantRun {
			t.Errorf("got reservation %+v, want %+v", got, wantRun)
		}
	})
	t.Run("a status without reserved reads nil", func(t *testing.T) {
		res := kube.ResourceFor(runsInEveryState(t)["completed"])
		if res.Status.Reserved != nil {
			t.Fatalf("got status.reserved %+v for a run without reservation", res.Status.Reserved)
		}
		back, err := kube.RunFromResource(res)
		mustDo(t, err)
		if got := back.Reserved(); got != nil {
			t.Errorf("got reservation %+v, want nil", got)
		}
	})
}

// Change run-branches : le push et la sortie d'une étape en échec traversent le statut de la ressource.
func TestThePushAndTheOutputOfAFailedStepGoThroughTheStatus(t *testing.T) {
	run, _ := kube.RunFromResource(resource("w"))
	mustDo(t, run.Admit(at(1)))
	mustDo(t, run.Hello(at(2)))
	run.RecordStep("init", domain.StepFailed, time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 17, 9, 0, 1, 0, time.UTC))
	run.RecordOutput("init", "Invalid input\n")
	if err := run.Finish(domain.Outcome{ExitCode: 0, Push: &domain.Push{Status: domain.PushPushed, Branch: "feature/x", Commit: "c1"}}, time.Date(2026, 11, 17, 9, 0, 2, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	res := kube.ResourceFor(run)
	res.Status = kube.StatusOf(run)
	back, err := kube.RunFromResource(res)
	if err != nil {
		t.Fatal(err)
	}
	if p := back.Push(); p == nil || p.Branch != "feature/x" || p.Status != domain.PushPushed || p.Commit != "c1" {
		t.Errorf("push %+v", p)
	}
	if s := back.Steps(); len(s) == 0 || s[0].Output != "Invalid input\n" {
		t.Errorf("steps %+v", s)
	}
}

// Spec run-scheduling, scenario « Run lost after a cancellation for budget »: the resource keeps the cause across a restart
// of the operator.
func TestResourceKeepsCancelCause(t *testing.T) {
	run, _ := kube.RunFromResource(resource("w"))
	mustDo(t, run.Admit(at(1)))
	mustDo(t, run.Hello(at(2)))
	_, err := run.Cancel(at(3), domain.CancelBudget)
	mustDo(t, err)
	mustDo(t, run.MarkLost(at(9)))

	written := kube.ResourceFor(run)
	if v := violations(t, written); len(v) != 0 {
		t.Fatalf("the CRD refuses the resource the operator writes: %v", v)
	}
	data, err := json.Marshal(written)
	mustDo(t, err)
	if !strings.Contains(string(data), `"cancellationCause":"budget"`) {
		t.Errorf("the status does not write cancellationCause budget: %s", data)
	}
	var read kube.WorkflowRun // what the operator gets back from the API after a restart
	mustDo(t, json.Unmarshal(data, &read))
	restored, err := kube.RunFromResource(read)
	mustDo(t, err)

	if restored.State() != domain.Lost || restored.CancelCause() != domain.CancelBudget {
		t.Errorf("got state %s with cause %q, want lost with cause budget", restored.State(), restored.CancelCause())
	}
}
