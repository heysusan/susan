package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/application"
)

// flow is a recipient under the control of the test: it records what the plugin sends, acknowledges each numbered message
// unless silent, and sends what the test pushes.
type flow struct {
	mu     sync.Mutex
	sent   []application.Message
	silent bool
	in     chan application.Inbound
	closed chan struct{}
	once   sync.Once
}

func newFlow() *flow {
	return &flow{in: make(chan application.Inbound, 64), closed: make(chan struct{})}
}

func (f *flow) Send(m application.Message) error {
	select {
	case <-f.closed:
		return errors.New("flow cut")
	default:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, m)
	if m.Seq > 0 && !f.silent {
		seq := m.Seq
		f.in <- application.Inbound{Ack: &seq}
	}
	return nil
}

func (f *flow) Receive() (application.Inbound, error) {
	select {
	case in := <-f.in:
		return in, nil
	case <-f.closed:
		return application.Inbound{}, errors.New("flow cut")
	}
}

func (f *flow) Close() error { f.once.Do(func() { close(f.closed) }); return nil }

func (f *flow) messages() []application.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]application.Message(nil), f.sent...)
}

// kinds names the numbered messages of the flow, in order, with their number.
func (f *flow) kinds() string {
	var out []string
	for _, m := range f.messages() {
		switch {
		case m.Event != nil:
			out = append(out, fmt.Sprintf("%d:event:%s:%s", m.Seq, m.Event.Step, m.Event.Status))
		case m.Request != nil:
			out = append(out, fmt.Sprintf("%d:request:%s", m.Seq, m.Request.QuestionID))
		case m.Usage != nil:
			out = append(out, fmt.Sprintf("%d:usage:%s", m.Seq, m.Usage.Step))
		case m.Lost != nil:
			out = append(out, fmt.Sprintf("lost:%d-%d", m.Lost.First, m.Lost.Last))
		}
	}
	return strings.Join(out, " ")
}

// script hands out its flows in order, then the last one again; an error stands for an unreachable recipient.
type script struct {
	mu    sync.Mutex
	steps []any
	calls int
}

func (s *script) Connect(context.Context) (application.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	step := s.steps[min(s.calls, len(s.steps)-1)]
	s.calls++
	if err, down := step.(error); down {
		return nil, err
	}
	return step.(*flow), nil
}

func sender(steps ...any) *ProtocolSender {
	s := newProtocolSender("run-1", "tk", &script{steps: steps})
	s.retry, s.wait = 5*time.Millisecond, 2*time.Second
	return s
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

func ask(id string) AskMessage {
	return AskMessage{RunID: "run-1", QuestionID: id, Kind: "decision", Question: "A ou B ?", Options: []string{"A", "B"}, Recommended: "A", ResumeStep: "use"}
}

// Spec agent-requests : nexus.ask rend la main à l'accusé du destinataire, et la demande part avec tout son contenu.
func TestAskReturnsOnceTheRecipientAcknowledgedTheRequest(t *testing.T) {
	f := newFlow()
	s := sender(f)

	if err := s.Ask(context.Background(), ask("q1")); err != nil {
		t.Fatalf("Ask = %v", err)
	}
	msgs := f.messages()
	if hello := msgs[0].Hello; hello == nil || hello.RunID != "run-1" || hello.Token != "tk" {
		t.Fatalf("premier message : %+v", msgs[0])
	}
	request := msgs[1].Request
	if msgs[1].Seq != 1 || request.QuestionID != "q1" || request.Kind != "decision" || request.Question != "A ou B ?" || len(request.Options) != 2 || request.Recommended != "A" || request.ResumeStep != "use" {
		t.Fatalf("demande remise : %+v", msgs[1])
	}
}

// Spec agent-requests, « Dépôt sans collecteur, opérateur injoignable » : sans accusé dans le délai, nexus.ask échoue avec
// une cause lisible, et le workflow passe par sa branche d'erreur.
func TestAskFailsWithAReadableCauseWhenNobodyAcknowledges(t *testing.T) {
	for name, s := range map[string]*ProtocolSender{
		"destinataire injoignable":        sender(errors.New("no route")),
		"destinataire qui n'acquitte pas": func() *ProtocolSender { f := newFlow(); f.silent = true; return sender(f) }(),
	} {
		s.wait = 60 * time.Millisecond
		err := s.Ask(context.Background(), ask("q1"))
		var late *NotAcknowledgedError
		if !errors.As(err, &late) || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "nexus-collector") {
			t.Errorf("%s : Ask = %v", name, err)
		}
	}
}

// Une demande posée pendant une coupure part à la reconnexion, et nexus.ask rend la main à son accusé.
func TestARequestAskedDuringACutLeavesWhenTheFlowComesBack(t *testing.T) {
	f := newFlow()
	down := errors.New("no route")
	s := sender(down, down, down, f)
	if err := s.Ask(context.Background(), ask("q1")); err != nil {
		t.Fatalf("Ask = %v", err)
	}
	if got := f.kinds(); got != "1:request:q1" {
		t.Fatalf("messages remis : %s", got)
	}
}

// Les événements d'étape partent sans attendre, numérotés dans l'ordre ; les événements du workflow n'ont pas de message.
func TestStepEventsLeaveNumberedAndWorkflowEventsAreNotSent(t *testing.T) {
	f := newFlow()
	s := sender(f)
	for _, m := range []Message{
		{RunID: "run-1", Type: "workflow.started", At: at},
		{RunID: "run-1", Type: "step.retrying", Step: "red", At: at}, // un type que le protocole ne porte pas
		{RunID: "run-1", Type: "step.started", Step: "red", At: at},
		{RunID: "run-1", Type: "step.completed", Step: "red", At: at.Add(time.Minute)},
		{RunID: "run-1", Type: "step.failed", Step: "green", At: at.Add(2 * time.Minute)},
		{RunID: "run-1", Type: "workflow.failed", At: at.Add(2 * time.Minute)},
	} {
		if err := s.Send(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "trois événements remis", func() bool { return len(strings.Fields(f.kinds())) == 3 })
	if got := f.kinds(); got != "1:event:red:running 2:event:red:completed 3:event:green:failed" {
		t.Fatalf("messages remis : %s", got)
	}
	msgs := f.messages()
	if !msgs[1].Event.StartedAt.Equal(at) || !msgs[2].Event.CompletedAt.Equal(at.Add(time.Minute)) {
		t.Errorf("heures des événements : %+v, %+v", msgs[1].Event, msgs[2].Event)
	}
}

func TestReportDeliversTheTokensOfAStepAndWaitsForItsAcknowledgement(t *testing.T) {
	f := newFlow()
	s := sender(f)
	if err := s.Report(context.Background(), UsageMessage{RunID: "run-1", Step: "green", Provider: "claude", Model: "haiku", TotalTokens: 39153, OutputTokens: 39153}); err != nil {
		t.Fatalf("Report = %v", err)
	}
	usage := f.messages()[1].Usage
	if usage == nil || usage.Step != "green" || usage.Usage.TotalTokens != 39153 || usage.Usage.Model != "haiku" || usage.Usage.BreakdownKnown {
		t.Fatalf("jetons remis : %+v", usage)
	}
}

// Spec run-event-relay : le plugin répond à un Resend par le renvoi des messages qu'il détient encore.
func TestAResendIsAnsweredWithTheMessagesStillHeld(t *testing.T) {
	f := newFlow()
	f.silent = true
	s := sender(f)
	for _, step := range []string{"a", "b", "c"} {
		_ = s.Send(context.Background(), Message{Type: "step.completed", Step: step, At: at})
	}
	eventually(t, "trois événements remis", func() bool { return len(strings.Fields(f.kinds())) == 3 })

	after := uint64(1)
	f.in <- application.Inbound{Resend: &after}
	eventually(t, "événements renvoyés", func() bool { return len(strings.Fields(f.kinds())) == 5 })
	if got := f.kinds(); !strings.HasSuffix(got, "2:event:b:completed 3:event:c:completed") || strings.Contains(got, "lost") {
		t.Fatalf("messages remis : %s", got)
	}
}

// Spec run-event-relay : ce que la file a abandonné pendant une longue coupure est déclaré perdu, avant ce qu'elle détient.
func TestMessagesDroppedDuringALongCutAreDeclaredLost(t *testing.T) {
	f := newFlow()
	down := errors.New("no route")
	steps := []any{down}
	s := newProtocolSender("run-1", "", &script{steps: steps})
	s.retry, s.limit = 5*time.Millisecond, 2
	for _, step := range []string{"a", "b", "c", "d", "e"} {
		_ = s.Send(context.Background(), Message{Type: "step.completed", Step: step, At: at})
	}
	time.Sleep(20 * time.Millisecond)
	script := s.recipient.(*script)
	script.mu.Lock()
	script.steps = []any{f}
	script.mu.Unlock()

	eventually(t, "événements encore détenus remis", func() bool { return strings.Count(f.kinds(), "event") == 2 })
	if got := f.kinds(); got != "lost:1-3 4:event:d:completed 5:event:e:completed" {
		t.Fatalf("messages remis : %s", got)
	}
}

// Le plugin règle son destinataire comme nexus-agent : la socket du collecteur, ou l'opérateur ; sans l'un ni l'autre,
// il n'envoie rien et ask dit quel réglage manque.
func TestTheRecipientComesFromTheSettingsOfTheAgent(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(k string) string { return values[k] }
	}
	if to, err := recipientFrom(env(map[string]string{"NEXUS_AGENT_SOCKET": filepath.Join(t.TempDir(), "collector.sock")})); err != nil || to == nil {
		t.Errorf("socket du collecteur : %v, %v", to, err)
	}
	if to, err := recipientFrom(env(nil)); err != nil || to != nil {
		t.Errorf("aucun réglage : %v, %v", to, err)
	}
	if to, err := recipientFrom(env(map[string]string{"NEXUS_AGENT_ENDPOINT": "operator:8443"})); err != nil || to == nil {
		t.Errorf("opérateur en clair, sans identité TLS : %v, %v", to, err)
	}
	var failed *SendError
	if _, err := recipientFrom(env(map[string]string{"NEXUS_AGENT_ENDPOINT": "operator:8443", "NEXUS_AGENT_TLS_CERT": "/absent.crt"})); !errors.As(err, &failed) || errors.Unwrap(failed) == nil {
		t.Errorf("opérateur avec une identité TLS illisible : %v", err)
	}
	var unconfigured *NotConfiguredError
	if _, err := (&Dashboard{}).HandleOperation(context.Background(), "ask", nil); !errors.As(err, &unconfigured) || !strings.Contains(err.Error(), "NEXUS_AGENT_SOCKET") {
		t.Errorf("ask sans destinataire : %v", err)
	}
}
