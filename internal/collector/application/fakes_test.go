package application_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/gplanchat/susan/internal/collector/application"
)

var errDropped = errors.New("connexion coupée")

// fakeSession enregistre ce que le collecteur envoie ; dropAfter coupe la connexion après n envois réussis (0 : jamais).
type fakeSession struct {
	mu        sync.Mutex
	sent      []application.Outbound
	dropAfter int
	inbound   chan application.Inbound
	closed    chan struct{}
	// L'opérateur ferme le flux une fois le résultat appliqué. La fausse session fait de même dès l'envoi du résultat, sauf
	// si manualConfirm est posé : le test confirme alors par confirm.
	manualConfirm bool
	autoAck       bool // acquitte chaque message relayé dès son envoi, comme l'opérateur
	confirmed     chan struct{}
	confirmOnce   sync.Once
}

func (s *fakeSession) confirm() { s.confirmOnce.Do(func() { close(s.confirmed) }) }

func newSession(dropAfter int) *fakeSession {
	return &fakeSession{dropAfter: dropAfter, inbound: make(chan application.Inbound, 16), closed: make(chan struct{}), confirmed: make(chan struct{})}
}

func (s *fakeSession) Send(m application.Outbound) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dropAfter > 0 && len(s.sent) >= s.dropAfter {
		return errDropped
	}
	s.sent = append(s.sent, m)
	if s.autoAck && m.Relayed != nil {
		seq := m.Relayed.Seq
		s.inbound <- application.Inbound{Ack: &seq}
	}
	if m.Relayed != nil && m.Relayed.Result && !s.manualConfirm {
		s.confirm()
	}
	return nil
}

func (s *fakeSession) Receive() (application.Inbound, error) {
	select {
	case in := <-s.inbound:
		return in, nil
	case <-s.confirmed:
		return application.Inbound{}, io.EOF
	case <-s.closed:
		return application.Inbound{}, errDropped
	}
}

func (s *fakeSession) Close() error {
	select {
	case <-s.closed:
	default:
		close(s.closed)
	}
	return nil
}

func (s *fakeSession) messages() []application.Outbound {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]application.Outbound(nil), s.sent...)
}

// fakeUplink rend, à chaque connexion, le prochain élément du scénario : une session ou une erreur.
type fakeUplink struct {
	mu       sync.Mutex
	script   []any // *fakeSession ou error ; au-delà, la dernière session est reprise
	attempts int
}

func (u *fakeUplink) Connect(context.Context) (application.Session, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	i := u.attempts
	u.attempts++
	if i >= len(u.script) {
		i = len(u.script) - 1
	}
	switch step := u.script[i].(type) {
	case error:
		return nil, step
	case *fakeSession:
		return step, nil
	}
	return nil, errors.New("scénario invalide")
}

// fakeBrake enregistre la pause et la relance demandées à nexus-agent.
type fakeBrake struct {
	mu    sync.Mutex
	calls []string
}

func (b *fakeBrake) Pause()  { b.record("pause") }
func (b *fakeBrake) Resume() { b.record("resume") }
func (b *fakeBrake) Cancel() { b.record("cancel") }
func (b *fakeBrake) record(call string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, call)
}
func (b *fakeBrake) seen() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.calls, ",")
}

// syncBuffer est un journal que le test lit pendant que l'agent y écrit.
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
