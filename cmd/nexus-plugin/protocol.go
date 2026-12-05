package main

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
)

const (
	// outboxSize is how many unacknowledged messages the plugin keeps in memory. Past it the oldest are dropped, and
	// declared lost to the recipient when it asks for them.
	outboxSize = 1024
	// ackTimeout is how long ask and report wait for the recipient to acknowledge. With a collector in the pod the
	// acknowledgement follows the write to its journal; without one it needs the operator to answer.
	ackTimeout = 10 * time.Second
	// retryEvery is the wait between two attempts to open the flow.
	retryEvery = time.Second
)

// ProtocolSender delivers the messages of the plugin on the run protocol, to nexus-collector on the pod socket or to
// nexus-operator. It numbers them, keeps them until they are acknowledged, sends them again when asked, and declares
// lost the ones it dropped.
type ProtocolSender struct {
	run, token string
	recipient  application.Recipient
	retry      time.Duration
	wait       time.Duration

	mu      sync.Mutex
	items   []application.Message
	limit   int
	last    uint64
	acked   uint64
	changed chan struct{} // closed and replaced at each acknowledgement
	wake    chan struct{}
	once    sync.Once
}

func newProtocolSender(run, token string, recipient application.Recipient) *ProtocolSender {
	return &ProtocolSender{run: run, token: token, recipient: recipient, retry: retryEvery, wait: ackTimeout,
		limit: outboxSize, changed: make(chan struct{}), wake: make(chan struct{}, 1)}
}

// enqueue numbers the message, keeps it and starts the flow on the first call.
func (s *ProtocolSender) enqueue(m application.Message) uint64 {
	s.mu.Lock()
	s.last++
	m.Seq = s.last
	s.items = append(s.items, m)
	if len(s.items) > s.limit {
		s.items = s.items[len(s.items)-s.limit:]
	}
	seq := s.last
	s.mu.Unlock()
	s.once.Do(func() { go s.link() })
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return seq
}

func (s *ProtocolSender) after(seq uint64) []application.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []application.Message
	for _, m := range s.items {
		if m.Seq > seq {
			out = append(out, m)
		}
	}
	return out
}

func (s *ProtocolSender) ack(seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq <= s.acked {
		return
	}
	s.acked = seq
	kept := s.items[:0]
	for _, m := range s.items {
		if m.Seq > seq {
			kept = append(kept, m)
		}
	}
	s.items = kept
	close(s.changed)
	s.changed = make(chan struct{})
}

// acknowledged waits until the recipient acknowledged the message seq. It returns NotAcknowledgedError when the wait ends
// first: the operation fails, and the workflow goes to its error state instead of reaching `waiting` on a lost request.
func (s *ProtocolSender) acknowledged(ctx context.Context, seq uint64) error {
	ctx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	for {
		s.mu.Lock()
		done, changed := s.acked >= seq, s.changed
		s.mu.Unlock()
		if done {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return &NotAcknowledgedError{Err: ctx.Err()}
		}
	}
}

// link keeps the flow open for the life of the plugin process: it reconnects after a cut and sends again what is not
// acknowledged.
func (s *ProtocolSender) link() {
	for {
		session, err := s.recipient.Connect(context.Background())
		if err == nil {
			err = s.serve(session)
			_ = session.Close() // the flow is over either way
		}
		fmt.Fprintln(os.Stderr, "nexus-plugin: flow to the recipient lost, opening it again:", err)
		time.Sleep(s.retry)
	}
}

func (s *ProtocolSender) serve(session application.Session) error {
	s.mu.Lock()
	sent := s.acked
	s.mu.Unlock()
	if err := session.Send(application.Message{Hello: &application.Hello{RunID: s.run, Token: s.token, ResumeAfterSeq: sent}}); err != nil {
		return err
	}
	inbound := make(chan error, 1)
	resend := make(chan uint64, 1)
	go func() {
		for {
			in, err := session.Receive()
			if err != nil {
				inbound <- err
				return
			}
			if in.Ack != nil {
				s.ack(*in.Ack)
			}
			if in.Resend != nil {
				select { // the latest request replaces the one the sending loop has not read yet
				case <-resend:
				default:
				}
				resend <- *in.Resend
			}
		}
	}()
	for {
		pending := s.after(sent)
		if len(pending) > 0 && pending[0].Seq > sent+1 {
			// The outbox dropped what comes before: the loss is declared, so that the recipient goes on instead of
			// waiting for a gap that will never close.
			lost := application.LostRange{First: sent + 1, Last: pending[0].Seq - 1}
			fmt.Fprintf(os.Stderr, "nexus-plugin: messages %d to %d were dropped, declared lost\n", lost.First, lost.Last)
			if err := session.Send(application.Message{Lost: &lost}); err != nil {
				return err
			}
		}
		for _, m := range pending {
			if err := session.Send(m); err != nil {
				return err
			}
			sent = m.Seq
		}
		select {
		case <-s.wake:
		case after := <-resend:
			sent = after
		case err := <-inbound:
			return err
		}
	}
}

// statuses maps the step events of AWF to the statuses of the protocol. The events of the workflow itself have no message
// of their own: nexus-agent delivers the result of the run.
var statuses = map[string]domain.StepStatus{
	"step.started": domain.StepRunning, "step.completed": domain.StepCompleted, "step.failed": domain.StepFailed,
}

// Send queues a step event. It never waits for the recipient: AWF drops events when the plugin is slow.
func (s *ProtocolSender) Send(_ context.Context, m Message) error {
	status, known := statuses[m.Type]
	if !known || m.Step == "" {
		return nil
	}
	event := &domain.StepEvent{Step: m.Step, Status: status}
	if status == domain.StepRunning {
		event.StartedAt = m.At
	} else {
		event.CompletedAt = m.At
	}
	s.enqueue(application.Message{Event: event})
	return nil
}

// Ask returns nil only once the recipient acknowledged the request: the workflow reaches `waiting` after a confirmed
// deposit only.
func (s *ProtocolSender) Ask(ctx context.Context, m AskMessage) error {
	return s.acknowledged(ctx, s.enqueue(application.Message{Request: &domain.Request{
		QuestionID: m.QuestionID, Kind: m.Kind, Question: m.Question, Options: m.Options, Recommended: m.Recommended, ResumeStep: m.ResumeStep,
	}}))
}

func (s *ProtocolSender) Report(ctx context.Context, m UsageMessage) error {
	usage := domain.Usage{Provider: m.Provider, Model: m.Model, TotalTokens: tokens(m.TotalTokens)}
	if m.InputTokens > 0 && m.OutputTokens > 0 {
		usage.BreakdownKnown, usage.InputTokens, usage.OutputTokens = true, tokens(m.InputTokens), tokens(m.OutputTokens)
	}
	return s.acknowledged(ctx, s.enqueue(application.Message{Usage: &application.UsageReport{Step: m.Step, Usage: usage}}))
}

// tokens reads a count that the workflow gave as text; a negative one is 0.
func tokens(n int) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n)
}
