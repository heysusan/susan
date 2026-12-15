package application_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
)

var errDropped = errors.New("flux coupé")

// fakeSession enregistre ce que l'agent envoie et acquitte chaque message numéroté, comme un destinataire qui répond.
type fakeSession struct {
	mu     sync.Mutex
	sent   []application.Message
	silent bool // n'acquitte rien
	// pending retient la confirmation de livraison : la session répond « pas encore » jusqu'à confirm, comme un collecteur
	// dont le journal attend l'opérateur.
	pending bool
	in      chan application.Inbound
	closed  chan struct{}
	once    sync.Once
}

func newSession() *fakeSession {
	return &fakeSession{in: make(chan application.Inbound, 64), closed: make(chan struct{})}
}

func (s *fakeSession) Send(m application.Message) error {
	select {
	case <-s.closed:
		return errDropped
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m)
	if m.Seq > 0 && !s.silent {
		seq := m.Seq
		s.in <- application.Inbound{Ack: &seq}
	}
	if m.DeliveryQuery {
		complete := !s.pending
		s.in <- application.Inbound{Delivered: &complete}
	}
	return nil
}

// confirm dit que l'opérateur a tout acquitté.
func (s *fakeSession) confirm() {
	complete := true
	s.in <- application.Inbound{Delivered: &complete}
}

func (s *fakeSession) Receive() (application.Inbound, error) {
	select {
	case in := <-s.in:
		return in, nil
	case <-s.closed:
		return application.Inbound{}, errDropped
	}
}

func (s *fakeSession) Close() error { s.once.Do(func() { close(s.closed) }); return nil }

func (s *fakeSession) messages() []application.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]application.Message(nil), s.sent...)
}

// fakeRecipient rend, à chaque connexion, le prochain élément du scénario : une session ou une erreur ; au-delà, le dernier.
type fakeRecipient struct {
	mu       sync.Mutex
	script   []any
	attempts int
}

func (r *fakeRecipient) Connect(context.Context) (application.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := min(r.attempts, len(r.script)-1)
	r.attempts++
	switch step := r.script[i].(type) {
	case error:
		return nil, step
	case application.Session:
		return step, nil
	}
	return nil, errors.New("scénario invalide")
}

type fakeProcess struct {
	done        chan domain.Result
	terminated  chan time.Duration
	onTerminate domain.Result
	mu          sync.Mutex
	calls       []string
	signalErr   error
}

func newProcess() *fakeProcess {
	return &fakeProcess{done: make(chan domain.Result, 1), terminated: make(chan time.Duration, 1), onTerminate: domain.Result{ExitCode: -1, Signal: "SIGTERM"}}
}

func (p *fakeProcess) Wait() domain.Result { return <-p.done }
func (p *fakeProcess) Suspend() error      { return p.note("suspend") }
func (p *fakeProcess) Continue() error     { return p.note("continue") }
func (p *fakeProcess) note(call string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, call)
	return p.signalErr
}
func (p *fakeProcess) seen() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.calls, ",")
}
func (p *fakeProcess) Terminate(grace time.Duration) {
	p.terminated <- grace
	p.done <- p.onTerminate
}

type fakeLauncher struct {
	process *fakeProcess
	err     error
	starts  atomic.Int32
	resumed atomic.Pointer[application.Resumption]
}

func (l *fakeLauncher) Start(_ context.Context, resume *application.Resumption) (application.Process, error) {
	l.starts.Add(1)
	l.resumed.Store(resume)
	if l.err != nil {
		return nil, l.err
	}
	return l.process, nil
}

type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}
func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func cfg() application.Config {
	return application.Config{RunID: "r1", Token: "jeton", Version: "0.1", AwfVersion: "0.11.7", HeartbeatEvery: 10 * time.Millisecond, BackoffMin: 5 * time.Millisecond, BackoffMax: 40 * time.Millisecond, KillAfter: 2 * time.Second, DeliveryWait: time.Second}
}

type outcome struct {
	result domain.Result
	err    error
}

func start(c application.Config, launcher application.Launcher, recipient application.Recipient) <-chan outcome {
	return startWith(c, launcher, recipient, nil)
}

func startWith(c application.Config, launcher application.Launcher, recipient application.Recipient, events <-chan domain.StepEvent) <-chan outcome {
	out := make(chan outcome, 1)
	go func() {
		r, err := application.New(c, launcher, recipient, events).Run(context.Background())
		out <- outcome{r, err}
	}()
	return out
}

func wait(t *testing.T, ch <-chan outcome) outcome {
	t.Helper()
	select {
	case o := <-ch:
		return o
	case <-time.After(3 * time.Second):
		t.Fatal("l'agent ne rend pas la main")
		return outcome{}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("délai dépassé : %s", what)
}

func resultOf(msgs []application.Message) *application.Message {
	for i := range msgs {
		if msgs[i].Result != nil {
			return &msgs[i]
		}
	}
	return nil
}

// Spec run-agent, « Run réussi » : awf sort avec 0, l'agent remet un résultat de succès et le rend.
func TestASuccessfulRunDeliversASuccessAndReturnsIt(t *testing.T) {
	session, proc := newSession(), newProcess()
	done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	eventually(t, "Hello envoyé", func() bool { return len(session.messages()) >= 1 })

	ended := time.Now()
	proc.done <- domain.Result{}
	got := wait(t, done)

	if got.err != nil || !got.result.Succeeded() {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
	if waited := time.Since(ended); waited > 500*time.Millisecond {
		t.Errorf("l'agent a attendu %v après l'accusé du résultat", waited)
	}
	hello := session.messages()[0].Hello
	if hello == nil || hello.RunID != "r1" || hello.Token != "jeton" || hello.AwfVersion != "0.11.7" || hello.ResumeAfterSeq != 0 {
		t.Fatalf("premier message : %+v", session.messages()[0])
	}
	result := resultOf(session.messages())
	if result == nil || result.Seq != 1 || !result.Result.Succeeded() {
		t.Fatalf("résultat remis : %+v", result)
	}
}

// Spec run-agent, « Run interrompu par un signal » : le résultat remis précise le signal.
func TestARunKilledByASignalDeliversTheSignal(t *testing.T) {
	session, proc := newSession(), newProcess()
	done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})

	proc.done <- domain.Result{ExitCode: -1, Signal: "SIGKILL"}
	got := wait(t, done)

	if got.err != nil || got.result.Succeeded() || got.result.Signal != "SIGKILL" {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
	if result := resultOf(session.messages()); result == nil || result.Result.Signal != "SIGKILL" || result.Result.ExitCode != -1 {
		t.Fatalf("résultat remis : %+v", result)
	}
}

func TestAnAwfThatDoesNotStartIsALaunchFailure(t *testing.T) {
	absent := errors.New("absent")
	_, err := application.New(cfg(), &fakeLauncher{err: absent}, &fakeRecipient{script: []any{newSession()}}, nil).Run(context.Background())
	var launch *application.LaunchFailed
	if !errors.As(err, &launch) || !errors.Is(err, absent) {
		t.Fatalf("Run = %v", err)
	}
}

// Le résultat attend l'accusé du destinataire ; sans accusé dans le délai, l'agent sort quand même avec le résultat d'awf.
func TestWithoutAnAcknowledgementTheAgentLeavesAfterTheWaitWithTheResult(t *testing.T) {
	session, proc := newSession(), newProcess()
	session.silent = true
	var logs syncBuffer
	c := cfg()
	c.DeliveryWait, c.Logger = 80*time.Millisecond, slog.New(slog.NewJSONHandler(&logs, nil))
	done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	began := time.Now()

	proc.done <- domain.Result{ExitCode: 3}
	got := wait(t, done)

	if got.err != nil || got.result.ExitCode != 3 {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
	if elapsed := time.Since(began); elapsed < 70*time.Millisecond {
		t.Errorf("l'agent est sorti après %v, avant la fin de l'attente", elapsed)
	}
	if !strings.Contains(logs.String(), `"non_acquittes_par_le_destinataire":1`) {
		t.Errorf("le message non acquitté n'est pas compté dans le journal : %s", logs.String())
	}
}

// Un flux que le destinataire ferme après le résultat vaut confirmation : c'est ce que fait l'opérateur.
func TestAFlowClosedByTheRecipientAfterTheResultIsADelivery(t *testing.T) {
	proc := newProcess()
	closing := &closingSession{fakeSession: newSession()}
	closing.silent = true
	done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{closing}})
	began := time.Now()

	proc.done <- domain.Result{}
	if got := wait(t, done); got.err != nil || time.Since(began) > 500*time.Millisecond {
		t.Fatalf("Run = %v après %v : la fermeture du flux n'a pas valu confirmation", got.err, time.Since(began))
	}
}

// closingSession ferme le flux dès qu'elle a reçu le résultat, sans l'acquitter.
type closingSession struct {
	*fakeSession
	end chan struct{}
	one sync.Once
}

func (s *closingSession) Send(m application.Message) error {
	err := s.fakeSession.Send(m)
	if m.Result != nil {
		s.one.Do(func() { close(s.ending()) })
	}
	return err
}

func (s *closingSession) ending() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.end == nil {
		s.end = make(chan struct{})
	}
	return s.end
}

func (s *closingSession) Receive() (application.Inbound, error) {
	select {
	case <-s.ending():
		return application.Inbound{}, io.EOF
	case <-s.closed:
		return application.Inbound{}, errDropped
	}
}

// Les battements partent tant qu'awf tourne, sans numéro : ils ne s'acquittent ni ne se rejouent.
func TestHeartbeatsLeaveWhileAwfRunsAndCarryNoNumber(t *testing.T) {
	session, proc := newSession(), newProcess()
	done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	beats := func() (n int) {
		for _, m := range session.messages() {
			if m.Heartbeat != nil {
				if m.Seq != 0 {
					t.Errorf("battement numéroté %d", m.Seq)
				}
				n++
			}
		}
		return n
	}
	eventually(t, "deux battements", func() bool { return beats() >= 2 })
	proc.done <- domain.Result{}
	wait(t, done)
	if result := resultOf(session.messages()); result.Seq != 1 {
		t.Errorf("le résultat porte le numéro %d : les battements ont pris des numéros", result.Seq)
	}
}

// Une coupure pendant le run ne l'arrête pas : le résultat part sur le flux suivant, après une attente qui double.
func TestTheResultIsDeliveredOnTheNextFlowAfterAnOutage(t *testing.T) {
	first, second, proc := newSession(), newSession(), newProcess()
	var mu sync.Mutex
	var slept []time.Duration
	c := cfg()
	c.Sleep = func(d time.Duration) { mu.Lock(); slept = append(slept, d); mu.Unlock(); time.Sleep(time.Millisecond) }
	down := errors.New("hors ligne")
	done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{first, down, down, down, second}})
	eventually(t, "Hello envoyé", func() bool { return len(first.messages()) >= 1 })
	first.Close()
	proc.done <- domain.Result{ExitCode: 2}

	if got := wait(t, done); got.err != nil || got.result.ExitCode != 2 {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
	if result := resultOf(second.messages()); result == nil || result.Result.ExitCode != 2 {
		t.Fatalf("résultat sur le second flux : %+v", second.messages())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(slept) < 3 || slept[1] != 2*slept[0] || slept[2] != 2*slept[1] {
		t.Fatalf("l'attente doit doubler à chaque échec : %v", slept)
	}
}

// Spec run-agent, « Collecteur absent » : le destinataire ne répond pas pendant le délai de démarrage, awf n'est pas lancé.
func TestWithoutARecipientAwfIsNotLaunched(t *testing.T) {
	launcher := &fakeLauncher{process: newProcess()}
	recipient := &fakeRecipient{script: []any{errors.New("socket absente")}}
	c := cfg()
	c.StartWait = 60 * time.Millisecond

	got := wait(t, start(c, launcher, recipient))

	var absent *application.RecipientAbsent
	if !errors.As(got.err, &absent) || errors.Unwrap(absent) == nil {
		t.Fatalf("Run = %v", got.err)
	}
	if launcher.starts.Load() != 0 {
		t.Errorf("awf a été lancé %d fois sans destinataire", launcher.starts.Load())
	}
	if recipient.attempts < 2 {
		t.Errorf("%d essai de connexion pendant le délai de démarrage", recipient.attempts)
	}
}

// Un destinataire qui répond avant la fin du délai de démarrage laisse awf partir.
func TestARecipientThatAnswersWithinTheStartDelayLetsAwfStart(t *testing.T) {
	session, proc := newSession(), newProcess()
	down := errors.New("pas encore")
	done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{down, down, session}})
	proc.done <- domain.Result{}
	if got := wait(t, done); got.err != nil || !got.result.Succeeded() {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
}

// Un destinataire refusé pour de bon au démarrage ne lance pas awf.
func TestARecipientRefusedForGoodAtStartDoesNotLaunchAwf(t *testing.T) {
	launcher := &fakeLauncher{process: newProcess()}
	refused := &application.RecipientRefused{Cause: errors.New("certificat inconnu")}
	got := wait(t, start(cfg(), launcher, &fakeRecipient{script: []any{refused}}))
	var definitive *application.RecipientRefused
	if !errors.As(got.err, &definitive) || launcher.starts.Load() != 0 {
		t.Fatalf("Run = %v, %d lancements", got.err, launcher.starts.Load())
	}
}

// Un destinataire refusé pour de bon pendant le run arrête awf : rien ne pourrait plus être rapporté.
func TestARecipientRefusedForGoodDuringTheRunStopsAwf(t *testing.T) {
	first, proc := newSession(), newProcess()
	refused := &application.RecipientRefused{Cause: errors.New("certificat inconnu")}
	done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{first, refused}})
	eventually(t, "Hello envoyé", func() bool { return len(first.messages()) >= 1 })
	first.Close()

	got := wait(t, done)

	var definitive *application.RecipientRefused
	if !errors.As(got.err, &definitive) || got.result.Signal != "SIGTERM" {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
	select {
	case grace := <-proc.terminated:
		if grace != 2*time.Second {
			t.Errorf("délai avant l'arrêt forcé : %v", grace)
		}
	default:
		t.Error("awf n'a pas reçu la demande d'arrêt")
	}
}

func eventSeqs(msgs []application.Message) (out []uint64) {
	for _, m := range msgs {
		if m.Event != nil {
			out = append(out, m.Seq)
		}
	}
	return out
}

// Spec run-agent, « Renvoi demandé » : le destinataire demande le renvoi après un numéro que l'agent détient encore.
func TestAResendIsAnsweredWithTheMessagesStillHeld(t *testing.T) {
	session, proc, events := newSession(), newProcess(), make(chan domain.StepEvent, 8)
	session.silent = true
	c := cfg()
	c.DeliveryWait = 50 * time.Millisecond
	done := startWith(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}}, events)
	for i := 0; i < 3; i++ {
		events <- domain.StepEvent{Step: "build", Status: domain.StepCompleted}
	}
	eventually(t, "trois événements envoyés", func() bool { return len(eventSeqs(session.messages())) == 3 })

	after := uint64(1)
	session.in <- application.Inbound{Resend: &after}
	eventually(t, "événements renvoyés", func() bool { return len(eventSeqs(session.messages())) == 5 })
	proc.done <- domain.Result{}
	wait(t, done)

	if seqs := eventSeqs(session.messages()); seqs[0] != 1 || seqs[2] != 3 || seqs[3] != 2 || seqs[4] != 3 {
		t.Fatalf("événements envoyés : %v, attendu 1 à 3 puis 2 et 3 renvoyés", seqs)
	}
	for _, m := range session.messages() {
		if m.Lost != nil {
			t.Errorf("perte déclarée alors que l'agent détient les messages demandés : %+v", m.Lost)
		}
	}
}

// Spec run-agent, « Messages abandonnés pendant une longue coupure » : la file a débordé, l'agent déclare la plage perdue
// puis envoie ce qu'il détient.
func TestMessagesDroppedDuringALongOutageAreDeclaredLostBeforeTheOnesStillHeld(t *testing.T) {
	first, later, proc, events := newSession(), newSession(), newProcess(), make(chan domain.StepEvent, 8)
	c := cfg()
	c.OutboxSize = 2
	release := make(chan struct{})
	c.Sleep = func(time.Duration) { <-release } // la coupure dure jusqu'à ce que le test la lève
	done := startWith(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{first, errors.New("hors ligne"), later}}, events)
	eventually(t, "Hello envoyé", func() bool { return len(first.messages()) >= 1 })
	first.Close()
	time.Sleep(20 * time.Millisecond) // le flux est tombé avant les événements
	for i := 0; i < 5; i++ {
		events <- domain.StepEvent{Step: "build", Status: domain.StepCompleted}
	}
	time.Sleep(30 * time.Millisecond) // les cinq événements entrent dans la file, qui garde les deux derniers
	close(release)
	eventually(t, "événements encore détenus envoyés", func() bool { return len(eventSeqs(later.messages())) == 2 })
	proc.done <- domain.Result{}
	wait(t, done)

	var lost *application.LostRange
	lostAt, firstEventAt := -1, -1
	for i, m := range later.messages() {
		if m.Lost != nil && lost == nil {
			lost, lostAt = m.Lost, i
		}
		if m.Event != nil && firstEventAt < 0 {
			firstEventAt = i
		}
	}
	if lost == nil || *lost != (application.LostRange{First: 1, Last: 3}) {
		t.Fatalf("perte déclarée : %+v, attendu les numéros 1 à 3", lost)
	}
	if lostAt > firstEventAt {
		t.Errorf("la perte doit être déclarée avant les messages encore détenus")
	}
	if seqs := eventSeqs(later.messages()); seqs[0] != 4 || seqs[1] != 5 {
		t.Errorf("événements envoyés après la perte : %v, attendu 4 et 5", seqs)
	}
}

func kinds(msgs []application.Message) (out []string) {
	for _, m := range msgs {
		switch {
		case m.Event != nil:
			out = append(out, "event:"+m.Event.Step)
		case m.Request != nil:
			out = append(out, "request:"+m.Request.QuestionID)
		case m.PluginAbsent:
			out = append(out, "plugin-absent")
		case m.Result != nil:
			out = append(out, "result")
		}
	}
	return out
}

// Spec run-event-relay, « Événement perdu par le plugin » : la fin du run, lue dans le fichier d'état après la sortie
// d'awf, est remise avant le résultat.
func TestTheLastEventsOfTheStateFileAreDeliveredBeforeTheResult(t *testing.T) {
	session, proc, events := newSession(), newProcess(), make(chan domain.StepEvent, 4)
	c := cfg()
	c.DrainAfterExit = 80 * time.Millisecond
	done := startWith(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}}, events)
	events <- domain.StepEvent{Step: "build", Status: domain.StepCompleted, Usage: &domain.Usage{TotalTokens: 1200}}

	proc.done <- domain.Result{}
	time.Sleep(20 * time.Millisecond) // awf est sorti : le fichier d'état est relu
	events <- domain.StepEvent{Step: "report", Status: domain.StepCompleted}
	wait(t, done)

	got := kinds(session.messages())
	if strings.Join(got, ",") != "event:build,event:report,result" {
		t.Fatalf("messages remis : %v", got)
	}
	next := uint64(1)
	for _, m := range session.messages() {
		if m.Event == nil && m.Result == nil {
			continue // Hello et demande de livraison n'ont pas de numéro
		}
		if m.Seq != next {
			t.Errorf("message numéroté %d, attendu %d : la séquence a un trou", m.Seq, next)
		}
		next++
	}
	if usage := session.messages()[1].Event.Usage; usage == nil || usage.TotalTokens != 1200 {
		t.Errorf("les jetons de l'étape ne suivent pas l'événement : %+v", usage)
	}
}

// Spec run-event-relay, « Plugin qui ne démarre pas » : le destinataire reçoit le signal, le run continue avec les
// événements du fichier d'état.
func TestAPluginThatDoesNotStartIsReportedAndTheRunGoesOn(t *testing.T) {
	session, proc, events := newSession(), newProcess(), make(chan domain.StepEvent, 4)
	c := cfg()
	c.PluginMarker, c.PluginWait = filepath.Join(t.TempDir(), "plugin.ready"), 40*time.Millisecond
	done := startWith(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}}, events)

	eventually(t, "signal « plugin absent »", func() bool { return strings.Contains(strings.Join(kinds(session.messages()), ","), "plugin-absent") })
	events <- domain.StepEvent{Step: "build", Status: domain.StepCompleted}
	eventually(t, "événement relayé après le signal", func() bool { return strings.HasSuffix(strings.Join(kinds(session.messages()), ","), "event:build") })
	proc.done <- domain.Result{}
	if got := wait(t, done); got.err != nil || !got.result.Succeeded() {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
}

func TestAPluginThatStartedIsNotReported(t *testing.T) {
	session, proc := newSession(), newProcess()
	marker := filepath.Join(t.TempDir(), "plugin.ready")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := cfg()
	c.PluginMarker, c.PluginWait = marker, 30*time.Millisecond
	done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	time.Sleep(80 * time.Millisecond)
	proc.done <- domain.Result{}
	wait(t, done)
	if got := strings.Join(kinds(session.messages()), ","); got != "result" {
		t.Fatalf("messages remis : %v", got)
	}
}

// Spec agent-requests, « Reprise sans plugin » : la demande écrite sur la sortie d'une étape est remise au destinataire,
// dans son propre message, juste après l'événement de l'étape.
func TestARequestReadOnTheOutputOfAStepIsDeliveredAfterItsEvent(t *testing.T) {
	session, proc, events := newSession(), newProcess(), make(chan domain.StepEvent, 4)
	var logs syncBuffer
	c := cfg()
	c.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	done := startWith(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}}, events)
	events <- domain.StepEvent{Step: "ask", Status: domain.StepCompleted, Request: &domain.Request{QuestionID: "use", Kind: "decision", Question: "A ou B ?", Options: []string{"A", "B"}, ResumeStep: "use"}}
	events <- domain.StepEvent{Step: "broken", Status: domain.StepCompleted, RequestErr: errors.New("ligne mal formée")}
	eventually(t, "trois messages remis", func() bool { return len(kinds(session.messages())) == 3 })
	proc.done <- domain.Result{}
	wait(t, done)

	if got := strings.Join(kinds(session.messages()), ","); got != "event:ask,request:use,event:broken,result" {
		t.Fatalf("messages remis : %v", got)
	}
	msgs := session.messages()
	if msgs[1].Event.Request != nil || msgs[2].Request.Question != "A ou B ?" || msgs[2].Seq != 2 {
		t.Errorf("événement %+v, demande %+v", msgs[1].Event, msgs[2])
	}
	if !strings.Contains(logs.String(), "demande illisible") {
		t.Errorf("la demande mal formée n'est pas journalisée : %s", logs.String())
	}
}

type fakeStore struct {
	mu       sync.Mutex
	restored []byte
	err      error
}

func (f *fakeStore) Restore(state []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.restored = state
	return "exec-1", nil
}

func (f *fakeStore) content() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.restored)
}

// stateSession répond à la demande du fichier d'état : le contenu donné, ou une coupure, ou rien.
type stateSession struct {
	*fakeSession
	state *application.RestoredState
	err   error
	never bool // ne répond pas
}

func (s *stateSession) Send(m application.Message) error {
	err := s.fakeSession.Send(m)
	if m.StateQuery && !s.never {
		if s.err != nil {
			s.Close()
		} else {
			s.in <- application.Inbound{State: s.state}
		}
	}
	return err
}

func resuming() application.Config {
	c := cfg()
	c.ResumeFrom = "use"
	return c
}

// Spec run-agent, « Reprise dans un pod vierge » : le fichier d'état est restauré à l'identique, puis awf reprend à
// l'étape de reprise.
func TestAResumeRestoresTheStateFileThenResumesAwfAtTheStep(t *testing.T) {
	fetch := &stateSession{fakeSession: newSession(), state: &application.RestoredState{Content: []byte("state of the run"), Valid: true}}
	session, proc, store := newSession(), newProcess(), &fakeStore{}
	launcher := &fakeLauncher{process: proc}
	c := resuming()
	c.States = store
	done := start(c, launcher, &fakeRecipient{script: []any{fetch, session}})
	eventually(t, "awf relancé", func() bool { return launcher.starts.Load() == 1 })

	if store.content() != "state of the run" {
		t.Fatalf("fichier restauré : %q", store.content())
	}
	if resume := launcher.resumed.Load(); resume == nil || *resume != (application.Resumption{Execution: "exec-1", From: "use"}) {
		t.Fatalf("reprise : %+v", resume)
	}
	if msgs := fetch.messages(); len(msgs) != 2 || msgs[0].Hello == nil || !msgs[1].StateQuery {
		t.Fatalf("messages de la restauration : %+v", msgs)
	}
	proc.done <- domain.Result{}
	if got := wait(t, done); got.err != nil || !got.result.Succeeded() || resultOf(session.messages()) == nil {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
}

type fakeAnswerInputs struct {
	name string
	mu   sync.Mutex
	read []byte
}

func (f *fakeAnswerInputs) AnswerInput(state []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = state
	return f.name, nil
}

func (f *fakeAnswerInputs) state() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.read)
}

// Spec run-agent, « Answer under the input the question names » : à la reprise, le launcher reçoit l'input que nomme la
// dernière demande du fichier d'état restauré.
func TestResumptionCarriesAnswerInput(t *testing.T) {
	for name, input := range map[string]string{
		"Review decision":        "egm_decision",
		"Question without input": "",
	} {
		t.Run(name, func(t *testing.T) {
			fetch := &stateSession{fakeSession: newSession(), state: &application.RestoredState{Content: []byte("state of the run"), Valid: true}}
			session, proc := newSession(), newProcess()
			launcher := &fakeLauncher{process: proc}
			fake := &fakeAnswerInputs{name: input}
			cfg := resuming()
			cfg.States = &fakeStore{}
			cfg.AnswerInputs = fake
			done := start(cfg, launcher, &fakeRecipient{script: []any{fetch, session}})
			eventually(t, "awf relancé", func() bool { return launcher.starts.Load() == 1 })

			want := application.Resumption{Execution: "exec-1", From: "use", AnswerInput: input}
			if resume := launcher.resumed.Load(); resume == nil || *resume != want {
				t.Errorf("reprise : %+v, attendu %+v", resume, want)
			}
			if fake.state() != "state of the run" {
				t.Errorf("état lu : %q", fake.state())
			}
			proc.done <- domain.Result{}
			wait(t, done)
		})
	}
}

// Spec run-agent, « Fichier d'état indisponible » : awf n'est pas lancé, le destinataire reçoit un échec dont le code
// nomme la restauration.
func TestWithoutTheStateFileAwfIsNotLaunchedAndAFailureIsDelivered(t *testing.T) {
	for name, build := range map[string]func() (*stateSession, *fakeStore, application.Config){
		"le destinataire ne l'a pas": func() (*stateSession, *fakeStore, application.Config) {
			return &stateSession{fakeSession: newSession(), err: errors.New("absent")}, &fakeStore{}, resuming()
		},
		"son empreinte ne correspond pas": func() (*stateSession, *fakeStore, application.Config) {
			return &stateSession{fakeSession: newSession(), state: &application.RestoredState{Content: []byte("x")}}, &fakeStore{}, resuming()
		},
		"il ne se restaure pas": func() (*stateSession, *fakeStore, application.Config) {
			return &stateSession{fakeSession: newSession(), state: &application.RestoredState{Content: []byte("x"), Valid: true}}, &fakeStore{err: errors.New("disque plein")}, resuming()
		},
		"le destinataire ne répond pas": func() (*stateSession, *fakeStore, application.Config) {
			c := resuming()
			c.StartWait = 60 * time.Millisecond
			return &stateSession{fakeSession: newSession(), never: true}, &fakeStore{}, c
		},
	} {
		t.Run(name, func(t *testing.T) {
			fetch, store, c := build()
			c.States = store
			session, launcher := newSession(), &fakeLauncher{process: newProcess()}

			got := wait(t, start(c, launcher, &fakeRecipient{script: []any{fetch, session}}))

			var failed *application.RestoreFailed
			if !errors.As(got.err, &failed) || errors.Unwrap(failed) == nil || got.result.ExitCode != application.ExitRestore {
				t.Fatalf("Run = %+v, %v", got.result, got.err)
			}
			if launcher.starts.Load() != 0 {
				t.Errorf("awf a été lancé sans son fichier d'état")
			}
			if result := resultOf(session.messages()); result == nil || result.Result.ExitCode != application.ExitRestore {
				t.Errorf("résultat remis : %+v", session.messages())
			}
		})
	}
}

type fakeSuspension struct {
	file      application.StateFile
	suspended bool
	err       error
}

func (s fakeSuspension) Capture() (application.StateFile, bool, error) {
	return s.file, s.suspended, s.err
}

// Un run arrêté sur l'état de suspension remet son fichier d'état avant le résultat : la reprise l'attend.
func TestASuspendedRunDeliversItsStateFileBeforeTheResult(t *testing.T) {
	file := application.StateFile{ExecutionID: "exec-1", Path: "/states/exec-1.json", Content: []byte("state")}
	for name, c := range map[string]struct {
		suspension application.Suspension
		cancel     bool
		want       string
	}{
		"suspendu":          {fakeSuspension{file: file, suspended: true}, false, "state,result"},
		"terminé":           {fakeSuspension{}, false, "result"},
		"fichier illisible": {fakeSuspension{err: errors.New("illisible")}, false, "result"},
		"annulé":            {fakeSuspension{file: file, suspended: true}, true, "result"},
		"sans lecteur":      {nil, false, "result"},
	} {
		session, proc := newSession(), newProcess()
		conf := cfg()
		conf.Suspension = c.suspension
		done := start(conf, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
		eventually(t, "Hello envoyé", func() bool { return len(session.messages()) >= 1 })
		if c.cancel {
			session.in <- application.Inbound{Cancel: true} // awf reçoit l'arrêt et sort
		} else {
			proc.done <- domain.Result{}
		}
		wait(t, done)
		var got []string
		for _, m := range session.messages() {
			switch {
			case m.State != nil:
				got = append(got, "state")
				if m.Seq != 1 || m.State.Path != file.Path || string(m.State.Content) != "state" {
					t.Errorf("%s : fichier remis %+v, numéro %d", name, m.State, m.Seq)
				}
			case m.Result != nil:
				got = append(got, "result")
			}
		}
		if strings.Join(got, ",") != c.want {
			t.Errorf("%s : messages %v, attendu %s", name, got, c.want)
		}
	}
}

// Spec run-agent, « Annulation honorée » et « awf ignore le signal d'arrêt » : awf reçoit l'arrêt, avec le délai avant
// l'arrêt forcé, et le résultat remis porte la confirmation de l'annulation et le signal qui a mis fin à awf.
func TestACancellationStopsAwfAndTheResultConfirmsIt(t *testing.T) {
	for name, ending := range map[string]domain.Result{
		"awf s'arrête au signal":       {ExitCode: -1, Signal: "SIGTERM"},
		"awf ignore le signal d'arrêt": {ExitCode: -1, Signal: "SIGKILL"},
	} {
		session, proc := newSession(), newProcess()
		proc.onTerminate = ending
		done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
		eventually(t, "Hello envoyé", func() bool { return len(session.messages()) >= 1 })

		session.in <- application.Inbound{Cancel: true}
		got := wait(t, done)

		if grace := <-proc.terminated; grace != 2*time.Second {
			t.Errorf("%s : délai avant l'arrêt forcé %v", name, grace)
		}
		result := resultOf(session.messages())
		if got.err != nil || result == nil || !result.Result.Cancelled || result.Result.Signal != ending.Signal || !got.result.Cancelled {
			t.Errorf("%s : Run = %+v, %v ; résultat remis %+v", name, got.result, got.err, result)
		}
	}
}

// Spec run-agent, « Journal à 90 % » et « File vidée » : awf est figé à la pause, relancé à la relance, et le run aboutit.
func TestAPauseSuspendsAwfAndAResumeLetsItGoOn(t *testing.T) {
	session, proc := newSession(), newProcess()
	done := start(cfg(), &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	eventually(t, "Hello envoyé", func() bool { return len(session.messages()) >= 1 })

	session.in <- application.Inbound{Pause: true}
	eventually(t, "awf figé", func() bool { return proc.seen() == "suspend" })
	session.in <- application.Inbound{Resume: true}
	eventually(t, "awf relancé", func() bool { return proc.seen() == "suspend,continue" })

	proc.done <- domain.Result{}
	if got := wait(t, done); got.err != nil || !got.result.Succeeded() {
		t.Fatalf("une pause a fait échouer le run : %+v, %v", got.result, got.err)
	}
}

func TestAPauseThatCannotBeAppliedIsLoggedAndTheRunGoesOn(t *testing.T) {
	session, proc := newSession(), newProcess()
	proc.signalErr = errors.New("groupe disparu")
	var logs syncBuffer
	c := cfg()
	c.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	eventually(t, "Hello envoyé", func() bool { return len(session.messages()) >= 1 })

	session.in <- application.Inbound{Pause: true}
	eventually(t, "échec journalisé", func() bool { return strings.Contains(logs.String(), "n'a pas pu être mis en pause") })
	proc.done <- domain.Result{}
	if got := wait(t, done); got.err != nil || !got.result.Succeeded() {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
}

func asked(msgs []application.Message) bool {
	for _, m := range msgs {
		if m.DeliveryQuery {
			return true
		}
	}
	return false
}

// Spec run-agent, « Livraison confirmée » : l'accusé du destinataire ne suffit pas, l'agent attend que l'opérateur ait
// acquitté le résultat, puis sort aussitôt avec le code du run.
func TestTheAgentLeavesAsSoonAsTheOperatorHoldsTheResult(t *testing.T) {
	session, proc := newSession(), newProcess()
	session.pending = true
	c := cfg()
	c.DeliveryWait = 2 * time.Second
	done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})

	proc.done <- domain.Result{ExitCode: 4}
	eventually(t, "confirmation de livraison demandée", func() bool { return asked(session.messages()) })
	select {
	case got := <-done:
		t.Fatalf("l'agent est sorti avant la confirmation de l'opérateur : %+v", got)
	case <-time.After(80 * time.Millisecond):
	}
	confirmed := time.Now()
	session.confirm()

	got := wait(t, done)
	if got.err != nil || got.result.ExitCode != 4 || time.Since(confirmed) > 500*time.Millisecond {
		t.Fatalf("Run = %+v, %v, %v après la confirmation", got.result, got.err, time.Since(confirmed))
	}
	for i, m := range session.messages() {
		if m.DeliveryQuery && resultOf(session.messages()[:i]) == nil {
			t.Errorf("la confirmation est demandée avant le résultat")
		}
	}
}

// Spec run-agent, « Coupure plus longue que le délai » : sans confirmation à la fin du délai de livraison, l'agent le
// journalise et sort avec le code du run.
func TestWithoutTheConfirmationTheAgentLeavesAtTheEndOfTheDeliveryDelay(t *testing.T) {
	session, proc := newSession(), newProcess()
	session.pending = true
	var logs syncBuffer
	c := cfg()
	c.DeliveryWait, c.Logger = 80*time.Millisecond, slog.New(slog.NewJSONHandler(&logs, nil))
	done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	began := time.Now()

	proc.done <- domain.Result{ExitCode: 4}
	got := wait(t, done)

	if got.err != nil || got.result.ExitCode != 4 {
		t.Fatalf("Run = %+v, %v", got.result, got.err)
	}
	if elapsed := time.Since(began); elapsed < 70*time.Millisecond || elapsed > time.Second {
		t.Errorf("l'agent est sorti après %v, attendu le délai de livraison", elapsed)
	}
	if !strings.Contains(logs.String(), "livraison non confirmée") || !strings.Contains(logs.String(), `"non_acquittes_par_le_destinataire":0`) {
		t.Errorf("la livraison non confirmée n'est pas journalisée avec son compte : %s", logs.String())
	}
}

// fakeEvidence rend ce que le run a laissé dans le pod : les rapports d'awf et le dernier message du modèle.
type fakeEvidence struct{ text string }

func (f fakeEvidence) Collect() string { return f.text }

func evidenceOf(msgs []application.Message) *domain.StepEvent {
	for _, m := range msgs {
		if m.Event != nil && m.Event.Step == application.EvidenceStep {
			return m.Event
		}
	}
	return nil
}

// Un run en échec remet, avant son résultat, ce que le pod perdra avec lui : une étape en échec dont la sortie porte les
// rapports d'awf et le message du modèle, bornée et masquée comme toute sortie d'étape en échec.
func TestAFailedRunDeliversTheEvidenceOfThePodBeforeTheResult(t *testing.T) {
	session, proc := newSession(), newProcess()
	c := cfg()
	c.Secrets = []string{"sk-ant-api03-valeur-secrete"}
	c.Evidence = fakeEvidence{text: "claude: authentication_failed: Invalid API key (sk-ant-api03-valeur-secrete)\nreport flow-propose.json: {\"phase\":\"agent\"}\n"}
	done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
	proc.done <- domain.Result{ExitCode: 3}
	wait(t, done)

	msgs := session.messages()
	got := strings.Join(kinds(msgs), ",")
	if got != "event:"+application.EvidenceStep+",result" {
		t.Fatalf("messages remis : %v", got)
	}
	ev := evidenceOf(msgs)
	if ev.Status != domain.StepFailed || !strings.Contains(ev.FailureOutput, "Invalid API key") || !strings.Contains(ev.FailureOutput, `"phase":"agent"`) {
		t.Errorf("preuve remise : %+v", ev)
	}
	if strings.Contains(ev.FailureOutput, "valeur-secrete") || ev.Stdout != "" || ev.Stderr != "" {
		t.Errorf("la preuve laisse passer un secret ou la sortie brute : %+v", ev)
	}
}

// Un run réussi, annulé, ou sans rien à remettre, n'ajoute aucune étape.
func TestASucceededOrCancelledRunDeliversNoEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		result   domain.Result
		evidence string
	}{
		{"succès", domain.Result{}, "rapport"},
		{"rien à remettre", domain.Result{ExitCode: 3}, ""},
	} {
		session, proc := newSession(), newProcess()
		c := cfg()
		c.Evidence = fakeEvidence{text: tc.evidence}
		done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
		proc.done <- tc.result
		wait(t, done)
		if ev := evidenceOf(session.messages()); ev != nil {
			t.Errorf("%s : étape de preuve remise : %+v", tc.name, ev)
		}
	}
}

// Un run suspendu sur une demande sort d'awf en échec (l'état terminal « waiting ») : il n'a pas échoué, aucune preuve
// n'est remise. Un run annulé non plus.
func TestASuspendedOrCancelledRunDeliversNoEvidence(t *testing.T) {
	file := application.StateFile{ExecutionID: "exec-1", Path: "/states/exec-1.json", Content: []byte("state")}
	for name, cancel := range map[string]bool{"suspendu": false, "annulé": true} {
		session, proc := newSession(), newProcess()
		c := cfg()
		c.Evidence = fakeEvidence{text: "rapport"}
		if !cancel {
			c.Suspension = fakeSuspension{file: file, suspended: true}
		}
		proc.onTerminate = domain.Result{ExitCode: 3}
		done := start(c, &fakeLauncher{process: proc}, &fakeRecipient{script: []any{session}})
		eventually(t, "Hello envoyé", func() bool { return len(session.messages()) >= 1 })
		if cancel {
			session.in <- application.Inbound{Cancel: true}
		} else {
			proc.done <- domain.Result{ExitCode: 3}
		}
		wait(t, done)
		if ev := evidenceOf(session.messages()); ev != nil {
			t.Errorf("%s : étape de preuve remise : %+v", name, ev)
		}
	}
}
