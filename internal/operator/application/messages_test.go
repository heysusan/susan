package application_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

type memRequests struct {
	deposited []application.Request
	err       error
}

func (m *memRequests) Deposit(_ context.Context, _ domain.ProjectID, _ domain.RunID, req application.Request) error {
	if m.err != nil {
		return m.err
	}
	m.deposited = append(m.deposited, req)
	return nil
}

type memStateFiles struct {
	stored map[domain.RunID][]byte
	err    error
	gets   int // calls to Get
}

func (m *memStateFiles) Put(_ context.Context, _ domain.ProjectID, id domain.RunID, file application.StateFile) error {
	if m.err != nil {
		return m.err
	}
	if m.stored == nil {
		m.stored = map[domain.RunID][]byte{}
	}
	m.stored[id] = file.Content
	return nil
}

func (m *memStateFiles) Get(_ context.Context, _ domain.ProjectID, id domain.RunID) ([]byte, error) {
	m.gets++
	if m.err != nil {
		return nil, m.err
	}
	content, ok := m.stored[id]
	if !ok {
		return nil, &application.StateFileNotFoundError{Run: id}
	}
	return content, nil
}

// memReports stands for the control plane of the requests: it receives the token reports.
type memReports struct {
	mu    sync.Mutex
	usage []application.UsageReport
	err   error
	// during runs while Report is being called, to observe what the operator does meanwhile.
	during func()
}

func (m *memReports) Report(_ context.Context, _ domain.ProjectID, _ domain.RunID, u application.UsageReport) error {
	if m.during != nil {
		m.during()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.usage = append(m.usage, u)
	return nil
}

func step(seq uint64, name string) application.AgentMessage {
	return application.AgentMessage{Seq: seq, Event: &application.StepEvent{Seq: seq, Step: name}}
}

func (r *rig) receive(t *testing.T, id domain.RunID, msg application.AgentMessage) application.Receipt {
	t.Helper()
	receipt, err := r.op.Receive(context.Background(), id, msg)
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	return receipt
}

func (r *rig) run(t *testing.T, id domain.RunID) *domain.Run {
	t.Helper()
	run, ok, err := r.repo.Find(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("run %s: %v", id, err)
	}
	return run
}

// Spec run-event-relay, « Ingestion idempotente ».
func TestAMessageIsAppliedOnceAndAReplayIsOnlyAcknowledged(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)

	if got := r.receive(t, id, step(1, "red")); got != (application.Receipt{Verdict: domain.Fresh, Last: 1}) {
		t.Fatalf("first message: %+v", got)
	}
	if got := r.receive(t, id, step(1, "green")); got != (application.Receipt{Verdict: domain.Replay, Last: 1}) {
		t.Fatalf("replay: %+v", got)
	}
	if r.step(t, id) != "red" {
		t.Errorf("the replay was applied: step %q", r.step(t, id))
	}
}

func TestAMessageAheadOfItsSequenceIsNeitherAppliedNorTaken(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.receive(t, id, step(1, "red"))

	got := r.receive(t, id, step(3, "blue"))

	if got != (application.Receipt{Verdict: domain.Gap, Last: 1}) {
		t.Fatalf("message 3 after message 1: %+v, want a gap and the last number 1", got)
	}
	if r.step(t, id) != "red" || r.run(t, id).LastSeqOf(domain.EmitterAgent) != 1 {
		t.Errorf("the message ahead of its sequence was applied: step %q", r.step(t, id))
	}
}

func TestEachEmitterHasItsOwnNumbers(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.receive(t, id, step(1, "red"))

	fromPlugin := step(1, "green")
	fromPlugin.Emitter = domain.EmitterPlugin
	if got := r.receive(t, id, fromPlugin); got.Verdict != domain.Fresh || got.Last != 1 {
		t.Fatalf("message 1 of the plugin after message 1 of the agent: %+v", got)
	}
	run := r.run(t, id)
	if run.LastSeqOf(domain.EmitterAgent) != 1 || run.LastSeqOf(domain.EmitterPlugin) != 1 {
		t.Errorf("last numbers: agent %d, plugin %d", run.LastSeqOf(domain.EmitterAgent), run.LastSeqOf(domain.EmitterPlugin))
	}
}

// A burst of step events is applied as its latest one, which stands for the numbers before it.
func TestAMessageThatStandsForABurstTakesEveryNumberOfIt(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.receive(t, id, step(1, "red"))

	last := step(9, "blue")
	last.FirstSeq = 2
	if got := r.receive(t, id, last); got != (application.Receipt{Verdict: domain.Fresh, Last: 9}) {
		t.Fatalf("burst 2 to 9: %+v", got)
	}
	if r.step(t, id) != "blue" {
		t.Errorf("step %q, want the latest of the burst", r.step(t, id))
	}
}

// Spec run-event-relay, « Perte déclarée et enregistrée ».
func TestADeclaredLossIsRecordedLoggedAndTheNextMessageApplies(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.receive(t, id, step(1, "red"))

	got := r.receive(t, id, application.AgentMessage{Lost: &application.LostRange{First: 2, Last: 3}})
	if got.Last != 3 {
		t.Fatalf("after the loss of 2 to 3: %+v, want the last number 3", got)
	}
	if got := r.receive(t, id, step(4, "blue")); got.Verdict != domain.Fresh {
		t.Fatalf("message 4 after the loss: %+v", got)
	}
	run := r.run(t, id)
	if run.LostCount(domain.EmitterAgent) != 2 || len(run.Losses()) != 1 {
		t.Errorf("losses %v, count %d", run.Losses(), run.LostCount(domain.EmitterAgent))
	}
	if !strings.Contains(r.logs.String(), "messages of a run were lost") {
		t.Errorf("the loss is not logged: %s", r.logs.String())
	}
}

// Spec run-outbox, « Perte déclarée par un émetteur du pod » : la perte relayée par le collecteur est enregistrée sur
// l'émetteur d'origine avec sa plage, et tient un numéro de la séquence du collecteur.
func TestALossRelayedByTheCollectorIsRecordedOnItsOriginAndTakesANumberOfTheCollector(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	relayed := func(seq uint64, msg application.AgentMessage) application.AgentMessage {
		msg.Emitter, msg.Origin, msg.Seq = domain.EmitterCollector, domain.EmitterPlugin, seq
		return msg
	}
	r.receive(t, id, relayed(1, step(1, "red")))
	loss := relayed(2, application.AgentMessage{Lost: &application.LostRange{First: 5, Last: 6}})

	if got := r.receive(t, id, loss); got.Verdict != domain.Fresh || got.Last != 2 {
		t.Fatalf("relayed loss: %+v, want it fresh at number 2 of the collector", got)
	}
	if got := r.receive(t, id, loss); got.Verdict != domain.Replay {
		t.Fatalf("the same loss sent again: %+v, want a replay", got)
	}
	if got := r.receive(t, id, relayed(3, step(3, "blue"))); got.Verdict != domain.Fresh || got.Last != 3 {
		t.Fatalf("message 3 after the loss: %+v", got)
	}
	run := r.run(t, id)
	want := domain.Loss{Emitter: domain.EmitterPlugin, First: 5, Last: 6}
	if losses := run.Losses(); len(losses) != 1 || losses[0] != want {
		t.Errorf("losses %v, want %v once", losses, want)
	}
	if run.LostCount(domain.EmitterPlugin) != 2 || run.LostCount(domain.EmitterCollector) != 0 {
		t.Errorf("lost: plugin %d, collector %d", run.LostCount(domain.EmitterPlugin), run.LostCount(domain.EmitterCollector))
	}
}

func TestALossDoesNotKeepTheResultFromEndingTheRun(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.receive(t, id, application.AgentMessage{Lost: &application.LostRange{First: 1, Last: 5}})

	got := r.receive(t, id, application.AgentMessage{Seq: 6, Result: &domain.Outcome{ExitCode: 3}})

	if got.Verdict != domain.Fresh || got.Last != 6 {
		t.Fatalf("result after a loss: %+v", got)
	}
	if run := r.run(t, id); run.State() != domain.Failed || *run.ExitCode() != 3 {
		t.Errorf("state %s, want failed with the reported exit code", run.State())
	}
}

func TestAResultAheadOfItsSequenceDoesNotEndTheRun(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.receive(t, id, step(1, "red"))

	got := r.receive(t, id, application.AgentMessage{Seq: 5, Result: &domain.Outcome{ExitCode: 0}})

	if got.Verdict != domain.Gap || r.state(t, id) != domain.Running {
		t.Errorf("result 5 after message 1: %+v, state %s", got, r.state(t, id))
	}
}

func TestARequestIsDepositedOnceAndNotAcknowledgedWhenTheDepositFails(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	ask := application.AgentMessage{Seq: 1, Emitter: domain.EmitterPlugin, Request: &application.Request{QuestionID: "q1", Kind: "decision", Question: "A ou B ?", ResumeStep: "use"}}

	r.requests.err = errors.New("dashboard down")
	if _, err := r.op.Receive(context.Background(), id, ask); err == nil {
		t.Fatal("a request the dashboard did not take was acknowledged")
	}
	if r.run(t, id).LastSeqOf(domain.EmitterPlugin) != 0 {
		t.Fatal("the number of a request that was not deposited was taken")
	}

	r.requests.err = nil
	if got := r.receive(t, id, ask); got.Verdict != domain.Fresh || got.Last != 1 {
		t.Fatalf("request sent again: %+v", got)
	}
	r.receive(t, id, ask) // a replay
	if len(r.requests.deposited) != 1 || r.requests.deposited[0].QuestionID != "q1" {
		t.Errorf("deposited %v, want the request once", r.requests.deposited)
	}
}

// Spec run-event-relay, « Redistribution par l'opérateur ». The tokens that the report operation of the plugin sends go to the
// control plane of the requests; the operator counts for itself the ones the agent reads in the state file, not these.
func TestAUsageReportGoesToTheDashboardOnceAndIsNotCountedTwice(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.receive(t, id, application.AgentMessage{Seq: 1, Event: &application.StepEvent{Seq: 1, Step: "red", Usage: &application.Usage{Total: 100}}})
	report := application.AgentMessage{Seq: 1, Emitter: domain.EmitterPlugin, Usage: &application.UsageReport{Step: "red", Usage: application.Usage{Total: 100}}}

	r.receive(t, id, report)
	r.receive(t, id, report) // a replay

	if len(r.reports.usage) != 1 || r.reports.usage[0].Step != "red" || r.reports.usage[0].Usage.Total != 100 {
		t.Errorf("reports handed to the dashboard: %+v, want the report once", r.reports.usage)
	}
	if all, _ := r.usage.All(context.Background()); len(all) != 1 {
		t.Errorf("%d consumptions counted by the operator, want the one of the agent only: %+v", len(all), all)
	}
}

// Scénario « Tableau de bord injoignable ».
func TestWhatTheDashboardDidNotTakeIsNotAcknowledged(t *testing.T) {
	down := errors.New("dashboard down")
	for name, c := range map[string]struct {
		breakIt func(*rig)
		msg     application.AgentMessage
	}{
		"a request":      {func(r *rig) { r.requests.err = down }, application.AgentMessage{Seq: 1, Request: &application.Request{QuestionID: "q1", ResumeStep: "use"}}},
		"a usage report": {func(r *rig) { r.reports.err = down }, application.AgentMessage{Seq: 1, Usage: &application.UsageReport{Step: "red"}}},
		"a state file":   {func(r *rig) { r.states.err = down }, application.AgentMessage{Seq: 1, StateFile: &application.StateFile{Content: []byte("s"), Valid: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(2, 2)
			id := runningRun(t, r)
			c.breakIt(r)

			_, err := r.op.Receive(context.Background(), id, c.msg)

			var dep *application.DependencyError
			if !errors.As(err, &dep) || !errors.Is(err, down) {
				t.Fatalf("got %v, want a DependencyError that carries the cause", err)
			}
			if r.run(t, id).LastSeqOf(domain.EmitterAgent) != 0 {
				t.Error("the number of a message the dashboard did not take was taken: its emitter would not send it again")
			}
		})
	}
}

// A slow dashboard must not hold the other runs back: the operator hands a message over without its lock.
func TestTheOperatorServesAnotherRunWhileTheDashboardTakesAMessage(t *testing.T) {
	r := newRig(4, 4)
	slow, other := runningRun(t, r), runningRun(t, r)
	served := make(chan error, 1)
	r.reports.during = func() {
		go func() {
			_, err := r.op.Receive(context.Background(), other, application.AgentMessage{Heartbeat: true})
			served <- err
		}()
		select {
		case err := <-served:
			served <- err
		case <-time.After(2 * time.Second):
			served <- errors.New("the other run waited for the dashboard")
		}
	}

	r.receive(t, slow, application.AgentMessage{Seq: 1, Usage: &application.UsageReport{Step: "red"}})

	if err := <-served; err != nil {
		t.Error(err)
	}
}

// Spec run-event-relay, « Événement d'étape non suivi » : un événement d'étape est appliqué et acquitté sans rien attendre
// du tableau de bord, qui suit le flux d'événements de l'opérateur.
func TestAStepEventIsAppliedAndAcknowledgedWithoutAnyCallToTheDashboard(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.requests.err, r.reports.err, r.states.err = errors.New("down"), errors.New("down"), errors.New("down")

	got := r.receive(t, id, application.AgentMessage{Seq: 1, Event: &application.StepEvent{Seq: 1, Step: "red", Status: "step.completed", At: r.clock.Now().Add(time.Second)}})

	if got.Verdict != domain.Fresh || got.Last != 1 || r.step(t, id) != "red" {
		t.Errorf("receipt %+v, step %q", got, r.step(t, id))
	}
}

func TestTheStateFileOfASuspendedRunIsHandedToTheDashboard(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)

	got := r.receive(t, id, application.AgentMessage{Seq: 1, StateFile: &application.StateFile{ExecutionID: "exec-1", Content: []byte("state"), Valid: true}})

	if got.Verdict != domain.Fresh || got.Last != 1 || string(r.states.stored[id]) != "state" {
		t.Fatalf("receipt %+v, stored %q", got, r.states.stored[id])
	}
}

func TestAStateFileWithAWrongDigestIsNotStoredButItsNumberIsTaken(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)

	got := r.receive(t, id, application.AgentMessage{Seq: 1, StateFile: &application.StateFile{ExecutionID: "exec-1", Content: []byte("bad")}})

	if got.Verdict != domain.Fresh || got.Last != 1 || r.states.stored[id] != nil {
		t.Errorf("receipt %+v, stored %q: the number is taken so that the sequence goes on, the file is not kept", got, r.states.stored[id])
	}
}

// resumingRun asks for a run that takes up a suspended one, and lets its agent say hello.
func resumingRun(t *testing.T, r *rig) domain.RunID {
	t.Helper()
	view, err := r.op.Request(context.Background(), application.RequestRun{
		Project: "p", Workflow: "factory/ask", Inputs: domain.NewInputs(map[string]string{"reponse_1": "B"}),
		Resume: &domain.Resume{Predecessor: "run-0", From: "decide"},
	})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	r.hello(t, view.Run.ID())
	return view.Run.ID()
}

// Spec agent-requests, « Conservation de l'état », scénario « Reprise dans un pod vierge ».
func TestTheRunThatResumesGetsTheStateFileKeptForIt(t *testing.T) {
	r := newRig(2, 2)
	id := resumingRun(t, r)
	r.states.stored = map[domain.RunID][]byte{id: []byte("state of the suspended run")}

	got, err := r.op.StateFile(context.Background(), id)

	if err != nil || string(got) != "state of the suspended run" {
		t.Errorf("got %q, %v", got, err)
	}
}

// Scénario « Fichier d'état manquant ».
func TestAStateFileThatIsNotKeptIsNotFound(t *testing.T) {
	r := newRig(2, 2)
	id := resumingRun(t, r)

	_, err := r.op.StateFile(context.Background(), id)

	var missing *application.StateFileNotFoundError
	if !errors.As(err, &missing) || missing.Run != id {
		t.Errorf("got %v, want a StateFileNotFoundError for the run", err)
	}
}

func TestARunThatDoesNotResumeHasNoStateFileAndTheDashboardIsNotAsked(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)
	r.states.stored = map[domain.RunID][]byte{id: []byte("the state this run sent when it stopped")}

	_, err := r.op.StateFile(context.Background(), id)

	var missing *application.StateFileNotFoundError
	if !errors.As(err, &missing) {
		t.Errorf("got %v, want a StateFileNotFoundError: only a run that resumes has a state file to restore", err)
	}
	if r.states.gets != 0 {
		t.Errorf("the dashboard was asked %d times for a run that does not resume", r.states.gets)
	}
}

func TestAnOutageOfTheDashboardIsNotTakenForAMissingStateFile(t *testing.T) {
	r := newRig(2, 2)
	id := resumingRun(t, r)
	down := errors.New("dashboard down")
	r.states.err = down

	_, err := r.op.StateFile(context.Background(), id)

	var missing *application.StateFileNotFoundError
	var dep *application.DependencyError
	if errors.As(err, &missing) || !errors.As(err, &dep) || !errors.Is(err, down) {
		t.Errorf("got %v, want a DependencyError that carries the cause: the emitter must try again, not give up", err)
	}
}

func TestTheStateFileOfARunTheOperatorDoesNotKnowIsARunNotFound(t *testing.T) {
	r := newRig(2, 2)

	_, err := r.op.StateFile(context.Background(), "unknown")

	var missing *application.RunNotFoundError
	if !errors.As(err, &missing) {
		t.Errorf("got %v, want a RunNotFoundError", err)
	}
}

func TestTheHelloOfThePluginDoesNotStartTheRun(t *testing.T) {
	r := newRig(2, 2)
	id := r.request(t, "p").Run.ID()

	r.receive(t, id, application.AgentMessage{Hello: true, Emitter: domain.EmitterPlugin})

	if r.state(t, id) != domain.Starting {
		t.Errorf("state %s: only the agent or the collector starts the run", r.state(t, id))
	}
}

func TestThePluginAbsentSignalIsRecordedOnce(t *testing.T) {
	r := newRig(2, 2)
	id := runningRun(t, r)

	r.receive(t, id, application.AgentMessage{Seq: 1, PluginAbsent: true})

	if !r.run(t, id).PluginAbsent() {
		t.Error("the run does not say that the plugin is absent")
	}
}
