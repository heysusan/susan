package application_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

const secret = "valeur-tres-secrete"

type rig struct {
	op       *application.Operator
	repo     *memRepo
	exec     *fakeExecutor
	vault    *memVault
	usage    *memUsage
	channel  *fakeChannel
	clock    *clock
	logs     *bytes.Buffer
	secretIn domain.Inputs
	rejects  *memRejections
	workload *fakeWorkloads
	requests *memRequests
	reports  *memReports
	states   *memStateFiles
}

func newRig(global, perProject int) *rig {
	r := &rig{requests: &memRequests{}, reports: &memReports{}, states: &memStateFiles{}, usage: &memUsage{}, repo: newRepo(), exec: &fakeExecutor{failOn: map[domain.RunID]error{}}, vault: newVault(), channel: &fakeChannel{}, clock: &clock{now: time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)}, logs: &bytes.Buffer{}, rejects: &memRejections{failOn: map[domain.RunID]error{}}, workload: newWorkloads()}
	r.secretIn = domain.NewInputs(map[string]string{"change": secret})
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: global, DefaultPerProject: perProject}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.NewJSONHandler(r.logs, nil)),
	}, application.Deps{Runs: r.repo, Projects: fakeProjects{"p": true, "q": true}, Executor: r.exec, Vault: r.vault, Usage: r.usage, Channel: r.channel, Requests: r.requests, States: r.states, Reports: r.reports, Rejections: r.rejects, IDs: &seqIDs{}, Clock: r.clock.Now})
	return r
}

func (r *rig) request(t *testing.T, project string) application.View {
	t.Helper()
	view, err := r.op.Request(context.Background(), application.RequestRun{Project: domain.ProjectID(project), Workflow: "factory/apply-change", Inputs: r.secretIn})
	if err != nil {
		t.Fatalf("request : %v", err)
	}
	return view
}

func (r *rig) hello(t *testing.T, id domain.RunID) {
	t.Helper()
	if _, err := r.op.Receive(context.Background(), id, application.AgentMessage{Hello: true}); err != nil {
		t.Fatalf("hello : %v", err)
	}
}

func (r *rig) state(t *testing.T, id domain.RunID) domain.State {
	t.Helper()
	run, ok, _ := r.repo.Find(context.Background(), id)
	if !ok {
		t.Fatalf("run %s inconnu", id)
	}
	return run.State()
}

func TestTheVaultIsAddressedWithTheProjectOfTheRunAtEveryStep(t *testing.T) {
	r := newRig(2, 2)

	view := r.request(t, "p")
	id := view.Run.ID()
	r.hello(t, id)
	if _, err := r.op.Receive(context.Background(), id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}}); err != nil {
		t.Fatal(err)
	}

	want := []string{"put p " + string(id), "get p " + string(id), "delete p " + string(id)}
	if got := strings.Join(r.vault.ops, "|"); got != strings.Join(want, "|") {
		t.Errorf("attendu les appels %q, reçu %q", want, r.vault.ops)
	}
}

func TestARunWhoseInputsAreGoneFailsForGoodWithoutStartingAnything(t *testing.T) {
	r := newRig(2, 2)
	r.vault.getErr = &application.InputsNotFoundError{}

	view := r.request(t, "p")

	if r.state(t, view.Run.ID()) != domain.Failed || view.Run.ExitCode() != nil || len(r.exec.started) != 0 {
		t.Errorf("attendu failed sans code de sortie et sans démarrage, reçu %s, %d démarrage(s)", r.state(t, view.Run.ID()), len(r.exec.started))
	}
}

func TestAnUnreachableVaultLeavesTheRunQueuedAndTheNextPassStartsIt(t *testing.T) {
	r := newRig(2, 2)
	r.vault.getErr = errors.New("api injoignable")

	view := r.request(t, "p")

	id := view.Run.ID()
	if r.state(t, id) != domain.Queued || len(r.exec.started) != 0 || !r.vault.has(id) {
		t.Fatalf("attendu queued, aucun démarrage et entrées conservées, reçu %s, %d démarrage(s), entrées %v", r.state(t, id), len(r.exec.started), r.vault.has(id))
	}

	r.vault.getErr = nil
	if err := r.op.Schedule(context.Background()); err != nil {
		t.Fatal(err)
	}

	if r.state(t, id) != domain.Starting || len(r.exec.started) != 1 {
		t.Errorf("attendu starting avec un démarrage au passage suivant, reçu %s, %d démarrage(s)", r.state(t, id), len(r.exec.started))
	}
	if v, ok := r.exec.started[0].Inputs.Value("change"); !ok || v != secret {
		t.Errorf("le démarrage n'a pas reçu les entrées")
	}
}

func TestARequestWithAFreeSlotStartsItsWorkloadWithTheInputs(t *testing.T) {
	r := newRig(2, 2)

	view := r.request(t, "p")

	if view.Run.State() != domain.Starting || view.QueuePosition != 0 {
		t.Fatalf("attendu starting sans position, reçu %s %d", view.Run.State(), view.QueuePosition)
	}
	if len(r.exec.started) != 1 {
		t.Fatalf("attendu un démarrage, reçu %d", len(r.exec.started))
	}
	if v, ok := r.exec.started[0].Inputs.Value("change"); !ok || v != secret {
		t.Fatal("l'exécuteur reçoit les valeurs des entrées")
	}
	if names := view.Run.InputNames(); len(names) != 1 || names[0] != "change" {
		t.Fatalf("le run garde les noms : %v", names)
	}
}

func TestARequestAtTheProjectCapIsQueuedWithItsPosition(t *testing.T) {
	r := newRig(5, 1)
	r.request(t, "p")

	second := r.request(t, "p")
	third := r.request(t, "p")

	if second.Run.State() != domain.Queued || second.QueuePosition != 1 || third.QueuePosition != 2 {
		t.Fatalf("attendu en file aux rangs 1 et 2, reçu %s %d puis %d", second.Run.State(), second.QueuePosition, third.QueuePosition)
	}
	if len(r.exec.started) != 1 {
		t.Fatalf("seul le premier démarre, reçu %d", len(r.exec.started))
	}
}

func TestAnUnknownProjectIsRefusedBeforeAnythingIsStored(t *testing.T) {
	r := newRig(2, 2)

	_, err := r.op.Request(context.Background(), application.RequestRun{Project: "inconnu", Workflow: "w", Inputs: r.secretIn})

	var unknown *application.UnknownProjectError
	if !errors.As(err, &unknown) || unknown.Project != "inconnu" {
		t.Fatalf("attendu UnknownProjectError, reçu %v", err)
	}
	if strings.Contains(err.Error(), "inconnu") {
		t.Fatal("le message ne contient pas le nom du projet : il est dans la propriété typée")
	}
	if open, _ := r.repo.Open(context.Background()); len(open) != 0 || len(r.vault.stored) != 0 {
		t.Fatal("rien n'est enregistré pour un projet inconnu")
	}
}

func TestTheAgentTakesTheRunFromStartingToCompletedAndItsSlotGoesToTheQueue(t *testing.T) {
	r := newRig(5, 1)
	first, second := r.request(t, "p"), r.request(t, "p")
	id := first.Run.ID()

	r.hello(t, id)
	if r.state(t, id) != domain.Running {
		t.Fatalf("attendu running, reçu %s", r.state(t, id))
	}
	ack, err := r.op.Receive(context.Background(), id, step(1, "red"))
	if err != nil || ack.Last != 1 || ack.Verdict != domain.Fresh {
		t.Fatalf("attendu l'acquittement 1, reçu %+v (%v)", ack, err)
	}
	again, _ := r.op.Receive(context.Background(), id, step(1, "red"))
	if again.Last != 1 || again.Verdict != domain.Replay {
		t.Fatalf("un renvoi est acquitté sans être rejoué, reçu %+v", again)
	}

	if _, err := r.op.Receive(context.Background(), id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}}); err != nil {
		t.Fatal(err)
	}

	if r.state(t, id) != domain.Completed || r.vault.has(id) {
		t.Fatalf("attendu completed et entrées supprimées, reçu %s", r.state(t, id))
	}
	// Run livré sans rattrapage : le résultat est acquitté, le volume du journal part et la charge n'est pas touchée.
	if !slices.Equal(r.exec.discarded, []domain.RunID{id}) || len(r.exec.stopped) != 0 {
		t.Fatalf("attendu le volume du journal supprimé, reçu %v (arrêts : %v)", r.exec.discarded, r.exec.stopped)
	}
	if r.state(t, second.Run.ID()) != domain.Starting {
		t.Fatalf("la place libérée va au run suivant, reçu %s", r.state(t, second.Run.ID()))
	}
}

func TestAFailedRunKeepsItsExitCode(t *testing.T) {
	r := newRig(2, 2)
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)

	_, _ = r.op.Receive(context.Background(), id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 30}})

	run, _, _ := r.repo.Find(context.Background(), id)
	if run.State() != domain.Failed || *run.ExitCode() != 30 {
		t.Fatalf("attendu failed avec le code 30, reçu %s %v", run.State(), run.ExitCode())
	}
}

func TestCancellingAQueuedRunCreatesNoWorkloadAndDropsItsInputs(t *testing.T) {
	r := newRig(5, 1)
	r.request(t, "p")
	queued := r.request(t, "p")

	view, err := r.op.Cancel(context.Background(), queued.Run.ID())

	if err != nil || view.Run.State() != domain.Cancelled || r.vault.has(queued.Run.ID()) {
		t.Fatalf("attendu cancelled et entrées supprimées, reçu %v %v", view.Run.State(), err)
	}
	if len(r.exec.started) != 1 || len(r.exec.stopped) != 0 || len(r.channel.cancelled) != 0 {
		t.Fatal("aucune charge n'est créée, arrêtée ou signalée pour un run en file")
	}
}

func TestCancellingARunningRunAsksTheAgentThenWaitsForItsConfirmation(t *testing.T) {
	r := newRig(5, 1)
	running := r.request(t, "p")
	next := r.request(t, "p")
	id := running.Run.ID()
	r.hello(t, id)

	view, err := r.op.Cancel(context.Background(), id)
	if err != nil || view.Run.State() != domain.Running || len(r.channel.cancelled) != 1 || r.channel.cancelled[0] != id {
		t.Fatalf("attendu running et demande à l'agent, reçu %v %v %v", view.Run.State(), r.channel.cancelled, err)
	}

	_, _ = r.op.Receive(context.Background(), id, application.AgentMessage{Result: &domain.Outcome{ExitCode: -1, Signal: "SIGTERM", Cancelled: true}})

	if r.state(t, id) != domain.Cancelled || r.state(t, next.Run.ID()) != domain.Starting {
		t.Fatalf("attendu cancelled puis le run suivant démarre, reçu %s et %s", r.state(t, id), r.state(t, next.Run.ID()))
	}
}

func TestCancellingAStartingRunStopsItsWorkload(t *testing.T) {
	r := newRig(5, 5)
	id := r.request(t, "p").Run.ID()

	view, err := r.op.Cancel(context.Background(), id)

	if err != nil || view.Run.State() != domain.Cancelled || len(r.exec.stopped) != 1 {
		t.Fatalf("attendu cancelled et charge arrêtée, reçu %v %v %v", view.Run.State(), r.exec.stopped, err)
	}
}

func TestAnAgentThatReconnectsAfterACancellationIsAskedAgain(t *testing.T) {
	r := newRig(5, 5)
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)
	_, _ = r.op.Cancel(context.Background(), id)

	r.hello(t, id) // reconnexion

	if len(r.channel.cancelled) != 2 {
		t.Fatalf("la demande est renvoyée à la reconnexion, demandes : %d", len(r.channel.cancelled))
	}
}

func TestACancelledRunCannotBeCancelledAgain(t *testing.T) {
	r := newRig(5, 5)
	id := r.request(t, "p").Run.ID()
	_, _ = r.op.Cancel(context.Background(), id)

	_, err := r.op.Cancel(context.Background(), id)

	var invalid *domain.InvalidTransitionError
	if !errors.As(err, &invalid) {
		t.Fatalf("attendu InvalidTransitionError, reçu %v", err)
	}
}

func TestSilenceOfThreeIntervalsMakesARunLostFreesItsSlotAndIsLogged(t *testing.T) {
	r := newRig(5, 1)
	silent := r.request(t, "p")
	waiting := r.request(t, "p")
	id := silent.Run.ID()
	r.hello(t, id)

	r.clock.advance(29 * time.Second)
	lost, err := r.op.DetectLost(context.Background())
	if err != nil || len(lost) != 0 {
		t.Fatalf("29 s de silence ne suffisent pas : %v %v", lost, err)
	}
	r.clock.advance(2 * time.Second) // 31 s : plus de trois intervalles
	lost, err = r.op.DetectLost(context.Background())

	if err != nil || len(lost) != 1 || lost[0] != id {
		t.Fatalf("attendu %s perdu, reçu %v %v", id, lost, err)
	}
	if r.state(t, id) != domain.Lost || len(r.exec.stopped) != 1 {
		t.Fatalf("attendu lost et charge arrêtée, reçu %s %v", r.state(t, id), r.exec.stopped)
	}
	if r.state(t, waiting.Run.ID()) != domain.Starting {
		t.Fatalf("la place libérée va au run suivant, reçu %s", r.state(t, waiting.Run.ID()))
	}
	if !strings.Contains(r.logs.String(), `"msg":"run lost"`) || !strings.Contains(r.logs.String(), string(id)) {
		t.Fatalf("l'événement est journalisé : %s", r.logs.String())
	}
}

func TestAHeartbeatKeepsARunAlive(t *testing.T) {
	r := newRig(5, 5)
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)
	r.clock.advance(25 * time.Second)
	_, _ = r.op.Receive(context.Background(), id, application.AgentMessage{Heartbeat: true})
	r.clock.advance(25 * time.Second)

	lost, _ := r.op.DetectLost(context.Background())

	if len(lost) != 0 {
		t.Fatalf("le battement repousse la détection, reçu %v", lost)
	}
}

func TestAPodThatNeverSaysHelloIsLostToo(t *testing.T) {
	r := newRig(5, 5)
	id := r.request(t, "p").Run.ID()

	r.clock.advance(31 * time.Second)
	lost, _ := r.op.DetectLost(context.Background())

	if len(lost) != 1 || r.state(t, id) != domain.Lost {
		t.Fatalf("attendu perdu, reçu %v %s", lost, r.state(t, id))
	}
}

func TestAWorkloadThatCannotStartFailsTheRunAndTheQueueMovesOn(t *testing.T) {
	r := newRig(5, 1)
	r.exec.failOn["r1"] = errors.New("quota dépassé")

	first := r.request(t, "p")
	second := r.request(t, "p")

	if r.state(t, first.Run.ID()) != domain.Failed || first.Run.ExitCode() != nil || r.vault.has(first.Run.ID()) {
		t.Fatalf("attendu failed sans code ni entrées, reçu %s", r.state(t, first.Run.ID()))
	}
	if r.state(t, second.Run.ID()) != domain.Starting {
		t.Fatalf("le run suivant démarre, reçu %s", r.state(t, second.Run.ID()))
	}
}

func TestMessagesFromTheAgentOfATerminalRunAreIgnored(t *testing.T) {
	r := newRig(5, 5)
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)
	r.clock.advance(31 * time.Second)
	_, _ = r.op.DetectLost(context.Background())

	_, err := r.op.Receive(context.Background(), id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}})

	if err != nil || r.state(t, id) != domain.Lost {
		t.Fatalf("un run perdu ne ressuscite pas : %v %s", err, r.state(t, id))
	}
}

func TestAnUnknownRunIsReportedByItsIdentifier(t *testing.T) {
	r := newRig(5, 5)

	_, err := r.op.Cancel(context.Background(), "absent")

	var notFound *application.RunNotFoundError
	if !errors.As(err, &notFound) || notFound.Run != "absent" {
		t.Fatalf("attendu RunNotFoundError, reçu %v", err)
	}
}

func TestAStorageFailureIsWrappedWithItsCause(t *testing.T) {
	r := newRig(5, 5)
	cause := errors.New("disque plein")
	r.repo.fail = cause

	_, err := r.op.Request(context.Background(), application.RequestRun{Project: "p", Workflow: "w", Inputs: r.secretIn})

	var dep *application.DependencyError
	if !errors.As(err, &dep) || !errors.Is(err, cause) {
		t.Fatalf("attendu DependencyError portant sa cause, reçu %v", err)
	}
}

func TestNoLogAndNoRunStateRevealsAnInputValue(t *testing.T) {
	r := newRig(5, 1)
	first := r.request(t, "p")
	second := r.request(t, "p")
	r.hello(t, first.Run.ID())
	_, _ = r.op.Cancel(context.Background(), second.Run.ID())
	_, _ = r.op.Receive(context.Background(), first.Run.ID(), application.AgentMessage{Result: &domain.Outcome{ExitCode: 1}})
	r.clock.advance(time.Hour)
	_, _ = r.op.DetectLost(context.Background())

	state := ""
	for _, run := range r.repo.runs {
		state += fmt.Sprintf("%+v %#v\n", run, run)
	}
	if strings.Contains(r.logs.String(), secret) || strings.Contains(state, secret) {
		t.Fatalf("une valeur d'entrée apparaît dans les journaux ou l'état :\n%s\n%s", r.logs.String(), state)
	}
	if r.logs.Len() == 0 {
		t.Fatal("les journaux ne doivent pas être vides : le test ne prouverait rien")
	}
}

func (r *rig) usageEvent(t *testing.T, id domain.RunID, seq uint64, total uint64) error {
	t.Helper()
	_, err := r.op.Receive(context.Background(), id, application.AgentMessage{Event: &application.StepEvent{Seq: seq, Step: "red", Usage: &application.Usage{Provider: "claude", Model: "haiku", Total: total}}})
	return err
}

func TestAnAgentStepRecordsItsConsumptionOnceEvenWhenResent(t *testing.T) {
	r := newRig(2, 2)
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)

	for i := 0; i < 2; i++ {
		if err := r.usageEvent(t, id, 1, 579); err != nil {
			t.Fatal(err)
		}
	}

	got, err := r.op.Consumption(context.Background(), domain.UsageQuery{})
	if err != nil || len(got) != 1 || got[0].Total != 579 || got[0].Calls != 1 || got[0].Model != "haiku" || got[0].UnknownBreakdown != 579 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAFailedUsageWriteLeavesTheEventUnacknowledgedSoItIsRetried(t *testing.T) {
	r := newRig(2, 2)
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)
	r.usage.fail = errors.New("base indisponible")

	err := r.usageEvent(t, id, 1, 10)

	var dep *application.DependencyError
	if !errors.As(err, &dep) {
		t.Fatalf("attendu une DependencyError, reçu %v", err)
	}
	r.usage.fail = nil
	if err := r.usageEvent(t, id, 1, 10); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.op.Consumption(context.Background(), domain.UsageQuery{}); len(got) != 1 || got[0].Total != 10 {
		t.Fatalf("le renvoi doit compter une fois : %+v", got)
	}
}

func TestTheConsumptionOfALostRunStays(t *testing.T) {
	r := newRig(2, 2)
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)
	r.usageEvent(t, id, 1, 100)
	r.usageEvent(t, id, 2, 50)
	r.clock.advance(31 * time.Second)

	if lost, _ := r.op.DetectLost(context.Background()); len(lost) != 1 {
		t.Fatalf("attendu un run perdu, reçu %v", lost)
	}

	got, _ := r.op.Consumption(context.Background(), domain.UsageQuery{Project: "p"})
	if len(got) != 1 || got[0].Total != 150 || got[0].Calls != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestTheViewOfARequestShowsTheRunAfterTheSchedulingWithARepositoryThatCopies(t *testing.T) {
	r := newRig(2, 2)
	r.op = application.New(application.Config{Limits: domain.Limits{Global: 2, DefaultPerProject: 2}},
		application.Deps{Runs: &copyingRepo{inner: r.repo}, Projects: fakeProjects{"p": true}, Executor: r.exec, Vault: r.vault,
			Usage: r.usage, Channel: r.channel, IDs: &seqIDs{}, Clock: r.clock.Now})

	view := r.request(t, "p")

	if view.Run.State() != domain.Starting {
		t.Errorf("the view shows a %s run, but a slot was free and the run is starting", view.Run.State())
	}
	if stored := r.state(t, view.Run.ID()); stored != domain.Starting {
		t.Errorf("the store holds a %s run", stored)
	}
}

func TestAnInputTheVaultRefusesIsReportedAsSuchAndLeavesNoRun(t *testing.T) {
	r := newRig(2, 2)
	r.vault.putErr = &application.InvalidInputError{Name: "bad name"}

	_, err := r.op.Request(context.Background(), application.RequestRun{Project: "p", Workflow: "w", Inputs: r.secretIn})

	var refused *application.InvalidInputError
	var outage *application.DependencyError
	if !errors.As(err, &refused) || errors.As(err, &outage) {
		t.Errorf("got %v, want the InvalidInputError and not a DependencyError", err)
	}
	if all, _ := r.repo.All(context.Background()); len(all) != 0 {
		t.Errorf("a run was saved: %d", len(all))
	}
}

func TestARunThatResumesASuspendedOneStartsWithItsLinkAndTheAnswerAsItsOnlyInput(t *testing.T) {
	r := newRig(5, 5)
	answer := domain.NewInputs(map[string]string{"reponse_1": secret})

	view, err := r.op.Request(context.Background(), application.RequestRun{
		Project: "p", Workflow: "factory/ask", Inputs: answer, Resume: &domain.Resume{Predecessor: "run-1", From: "decide"},
	})

	if err != nil {
		t.Fatal(err)
	}
	if len(r.exec.started) != 1 {
		t.Fatalf("workloads : %d", len(r.exec.started))
	}
	spec := r.exec.started[0]
	if spec.Run != view.Run.ID() || spec.Resume == nil || spec.Resume.Predecessor != "run-1" || spec.Resume.From != "decide" {
		t.Errorf("démarrage : %+v", spec)
	}
	if got := spec.Inputs.Names(); len(got) != 1 || got[0] != "reponse_1" {
		t.Errorf("entrées : %v", got)
	}
	if strings.Contains(r.logs.String(), secret) {
		t.Error("la réponse est dans les journaux")
	}
}

func TestAResumeWithoutPredecessorIsRefusedAndStartsNothing(t *testing.T) {
	r := newRig(5, 5)

	_, err := r.op.Request(context.Background(), application.RequestRun{Project: "p", Workflow: "w", Resume: &domain.Resume{From: "decide"}})

	var invalid *domain.InvalidRequestError
	if !errors.As(err, &invalid) || len(r.exec.started) != 0 {
		t.Fatalf("erreur %v, workloads %d", err, len(r.exec.started))
	}
}

// Spec branch-merge « Integrity of the verified commit »: the push of a merge-change run comes from the push container.
func TestHeldPush(t *testing.T) {
	agentPush := &domain.Push{Status: domain.PushPushed, Branch: "change/export-csv", Commit: "x1"}
	containerPush := &domain.Push{Status: domain.PushFailed, Branch: "change/export-csv", Message: "tree_mismatch: x"}

	started := func(t *testing.T, workflow string) (*rig, domain.RunID) {
		t.Helper()
		r := rigWithCatchUp()
		view, err := r.op.Request(context.Background(), application.RequestRun{Project: "p", Workflow: workflow, Inputs: r.secretIn})
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		id := view.Run.ID()
		r.hello(t, id)
		r.receive(t, id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 3, Push: agentPush}})
		return r, id
	}

	t.Run("a merge-change result leaves the run active with no push", func(t *testing.T) {
		r, id := started(t, "merge-change")
		run := r.run(t, id)

		if !run.State().IsActive() || run.Push() != nil {
			t.Fatalf("got state %s, push %+v", run.State(), run.Push())
		}
		if held, ok := run.HeldOutcome(); !ok || held.ExitCode != 3 {
			t.Errorf("got held %+v, %v", held, ok)
		}
	})

	t.Run("Push report forged on the agent channel: the sweep finishes the run with the push of the push container", func(t *testing.T) {
		r, id := started(t, "merge-change")
		r.workload.answer[id] = application.Workload{Phase: application.WorkloadFailed, ExitCode: 1, Push: containerPush}

		r.sweep(t)

		run := r.run(t, id)
		if !run.State().IsTerminal() {
			t.Fatalf("got state %s: a held run finishes whatever its silence", run.State())
		}
		if code := run.ExitCode(); code == nil || *code != 3 {
			t.Errorf("got exit code %v, want the held 3", code)
		}
		if got := run.Push(); got == nil || *got != *containerPush {
			t.Errorf("got push %+v, want %+v", got, containerPush)
		}
		if len(r.exec.caughtUp) != 0 {
			t.Errorf("got catch-ups %v", r.exec.caughtUp)
		}
	})

	t.Run("No report from the push container: the run finishes with push failed", func(t *testing.T) {
		r, id := started(t, "merge-change")
		r.workload.answer[id] = application.Workload{Phase: application.WorkloadSucceeded}

		r.sweep(t)

		run := r.run(t, id)
		got := run.Push()
		if !run.State().IsTerminal() || got == nil || got.Status != domain.PushFailed || got.Message != "the push container sent no report" {
			t.Errorf("got state %s, push %+v", run.State(), got)
		}
		if len(r.exec.caughtUp) != 0 {
			t.Errorf("got catch-ups %v", r.exec.caughtUp)
		}
	})

	// The engine reports an agent container that exited while its workspace container still runs as active with no Push.
	t.Run("an active workload leaves the run held, however long its silence", func(t *testing.T) {
		r, id := started(t, "merge-change")
		r.workload.answer[id] = application.Workload{Phase: application.WorkloadActive}
		r.clock.advance(31 * time.Second)

		lost := r.sweep(t)

		run := r.run(t, id)
		if len(lost) != 0 || !run.State().IsActive() || run.Push() != nil {
			t.Fatalf("got lost %v, state %s, push %+v", lost, run.State(), run.Push())
		}
		if _, ok := run.HeldOutcome(); !ok {
			t.Error("the held outcome is gone")
		}
		if len(r.exec.stopped) != 0 {
			t.Errorf("got stopped %v", r.exec.stopped)
		}
	})

	t.Run("a flow-apply result finishes the run at once with the push of the agent", func(t *testing.T) {
		r, id := started(t, "flow-apply")

		run := r.run(t, id)
		if !run.State().IsTerminal() {
			t.Fatalf("got state %s", run.State())
		}
		if got := run.Push(); got == nil || *got != *agentPush {
			t.Errorf("got push %+v", got)
		}
	})
}
