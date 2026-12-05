// Package contracttest holds the contract cases of the ControlPlane service: what any recipient of the run protocol
// (nexus-collector on the pod socket, nexus-operator behind mutual TLS) owes to an emitter. Each recipient runs the
// same cases from its own tests:
//
//	for _, c := range contracttest.Cases() {
//		t.Run(c.Name, func(t *testing.T) { c.Run(t, newServerUnderTest(t)) })
//	}
package contracttest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"time"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
)

// Reporter is the part of *testing.T the cases use. Fatalf must stop the case, as testing.T does.
type Reporter interface {
	Helper()
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// Applied names a message the recipient took into account, once.
type Applied struct {
	Emitter agentv1.Emitter
	Seq     uint64
}

// LostRange is a range of sequence numbers that an emitter declared lost and the recipient recorded.
type LostRange struct {
	Emitter     agentv1.Emitter
	First, Last uint64
}

// Server is a recipient under test, with what a case needs to drive and to observe it from the outside.
type Server struct {
	// Client reaches the recipient. The case closes nothing: the test that built the server owns its lifetime.
	Client agentv1.ControlPlaneClient
	// RunID and Token open a flow that the recipient accepts.
	RunID, Token string
	// Cancel makes the recipient cancel the run, as the operator does on a user's request.
	Cancel func()
	// SeedStateFile gives the recipient the state file it must hand back to a StateFileQuery.
	SeedStateFile func(content []byte)
	// StoredStateFile returns the state file the recipient received from the emitter, nil when none is complete.
	StoredStateFile func() []byte
	// Applied lists the sequenced messages the recipient took into account, in order, each one once.
	Applied func() []Applied
	// Lost lists the losses the recipient recorded for the run, in order.
	Lost func() []LostRange
}

// Case is one behaviour of the contract.
type Case struct {
	Name string
	Run  func(r Reporter, s Server)
}

const wait = 2 * time.Second

// flow is one emitter's stream to the recipient.
type flow struct {
	r      Reporter
	stream agentv1.ControlPlane_ConnectClient
	cancel context.CancelFunc
	in     chan *agentv1.ControlMessage
	err    chan error
}

func open(r Reporter, s Server, emitter agentv1.Emitter, resumeAfter uint64) *flow {
	r.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := s.Client.Connect(ctx)
	if err != nil {
		cancel()
		r.Fatalf("the recipient refuses the flow: %v", err)
	}
	f := &flow{r: r, stream: stream, cancel: cancel, in: make(chan *agentv1.ControlMessage, 64), err: make(chan error, 1)}
	go func() {
		for {
			m, err := stream.Recv()
			if err != nil {
				f.err <- err
				return
			}
			f.in <- m
		}
	}()
	f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Hello{Hello: &agentv1.Hello{
		RunId: s.RunID, Token: s.Token, AgentVersion: "contract", Emitter: emitter, ResumeAfterSeq: resumeAfter,
	}}})
	return f
}

func (f *flow) close() { f.cancel() }

func (f *flow) send(m *agentv1.AgentMessage) {
	f.r.Helper()
	if err := f.stream.Send(m); err != nil {
		f.r.Fatalf("the recipient refuses a message: %v", err)
	}
}

// next returns the next message of the recipient that keep accepts, or fails the case after the wait.
func (f *flow) next(what string, keep func(*agentv1.ControlMessage) bool) *agentv1.ControlMessage {
	f.r.Helper()
	deadline := time.After(wait)
	for {
		select {
		case m := <-f.in:
			if keep(m) {
				return m
			}
		case err := <-f.err:
			// The recipient may close the flow right after its last message: what it sent before is already read.
			for pending := true; pending; {
				select {
				case m := <-f.in:
					if keep(m) {
						f.err <- err // the flow stays closed for the next wait
						return m
					}
				default:
					pending = false
				}
			}
			if errors.Is(err, io.EOF) {
				f.r.Fatalf("the recipient closed the flow before %s", what)
			}
			f.r.Fatalf("the flow failed before %s: %v", what, err)
		case <-deadline:
			f.r.Fatalf("no %s from the recipient within %s", what, wait)
		}
	}
}

// acked waits until the recipient acknowledges the emitter's messages up to seq.
func (f *flow) acked(seq uint64) {
	f.r.Helper()
	f.next("acknowledgement", func(m *agentv1.ControlMessage) bool { return m.GetAck() != nil && m.GetAck().GetSeq() >= seq })
}

func event(seq uint64, step string) *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Seq: seq, Step: step, Status: agentv1.StepStatus_STEP_STATUS_COMPLETED}}}
}

func count(applied []Applied, want Applied) int {
	n := 0
	for _, a := range applied {
		if a == want {
			n++
		}
	}
	return n
}

// Cases returns the contract of the ControlPlane service.
func Cases() []Case {
	return []Case{
		{"a sequenced message is acknowledged", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(event(1, "first"))
			f.acked(1)
			if n := count(s.Applied(), Applied{agentv1.Emitter_EMITTER_AGENT, 1}); n != 1 {
				r.Errorf("the event is applied %d times, want once", n)
			}
		}},
		{"a heartbeat is accepted and never acknowledged by a sequence number of its own", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Heartbeat{Heartbeat: &agentv1.Heartbeat{}}})
			f.send(event(1, "first"))
			f.acked(1)
			if len(s.Applied()) != 1 {
				r.Errorf("applied %v: a heartbeat is not a sequenced message", s.Applied())
			}
		}},
		{"a message replayed after a cut is acknowledged and applied once", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			f.send(event(1, "first"))
			f.send(event(2, "second"))
			f.acked(2)
			f.close()
			// The acknowledgement of 2 is lost on the emitter's side: it comes back and resends from 2.
			g := open(r, s, agentv1.Emitter_EMITTER_AGENT, 1)
			defer g.close()
			g.send(event(2, "second"))
			g.send(event(3, "third"))
			g.acked(3)
			for seq := uint64(1); seq <= 3; seq++ {
				if n := count(s.Applied(), Applied{agentv1.Emitter_EMITTER_AGENT, seq}); n != 1 {
					r.Errorf("message %d is applied %d times, want once", seq, n)
				}
			}
		}},
		{"a message ahead of its sequence is neither applied nor acknowledged, and its emitter is asked to send again", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(event(1, "first"))
			f.acked(1)
			f.send(event(3, "third")) // 2 never came
			m := f.next("resend request", func(m *agentv1.ControlMessage) bool { return m.GetResend() != nil || m.GetAck().GetSeq() >= 3 })
			if m.GetResend() == nil {
				r.Fatalf("message 3 is acknowledged although message 2 never came")
			}
			if m.GetResend().GetAfterSeq() != 1 {
				r.Errorf("resend asked after %d, want after 1, the last message received", m.GetResend().GetAfterSeq())
			}
			if n := count(s.Applied(), Applied{agentv1.Emitter_EMITTER_AGENT, 3}); n != 0 {
				r.Errorf("message 3 is applied before the gap is closed")
			}
			f.send(event(2, "second"))
			f.send(event(3, "third"))
			f.acked(3)
			for seq := uint64(1); seq <= 3; seq++ {
				if n := count(s.Applied(), Applied{agentv1.Emitter_EMITTER_AGENT, seq}); n != 1 {
					r.Errorf("message %d is applied %d times, want once", seq, n)
				}
			}
			if len(s.Lost()) != 0 {
				r.Errorf("a loss is recorded although the emitter sent the missing message: %v", s.Lost())
			}
		}},
		{"a result ahead of its sequence waits for the missing events, then is applied after them", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(event(1, "first"))
			f.acked(1)
			// The events 2 and 3 never came: the result must not close the run before them.
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 4, ExitCode: 0}}})
			m := f.next("resend request", func(m *agentv1.ControlMessage) bool { return m.GetResend() != nil || m.GetAck().GetSeq() >= 4 })
			if m.GetResend() == nil {
				r.Fatalf("the result is acknowledged although events 2 and 3 never came")
			}
			if n := count(s.Applied(), Applied{agentv1.Emitter_EMITTER_AGENT, 4}); n != 0 {
				r.Errorf("the result is applied before the gap is closed")
			}
			f.send(event(2, "second"))
			f.send(event(3, "last"))
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 4, ExitCode: 0}}})
			f.acked(4)
			var order []uint64
			for _, a := range s.Applied() {
				if a.Emitter == agentv1.Emitter_EMITTER_AGENT {
					order = append(order, a.Seq)
				}
			}
			if len(order) != 4 || order[0] != 1 || order[1] != 2 || order[2] != 3 || order[3] != 4 {
				r.Errorf("applied in the order %v, want 1, 2, 3 then the result 4, each once", order)
			}
		}},
		{"a declared loss is recorded, and the sequence goes on after it", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(event(1, "first"))
			f.acked(1)
			f.send(event(4, "fourth"))
			f.next("resend request", func(m *agentv1.ControlMessage) bool { return m.GetResend() != nil })
			// The emitter dropped 2 and 3: it says so, then sends what it still holds.
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: 2, LastSeq: 3}}})
			f.send(event(4, "fourth"))
			f.acked(4)
			lost := s.Lost()
			if len(lost) != 1 || lost[0] != (LostRange{agentv1.Emitter_EMITTER_AGENT, 2, 3}) {
				r.Errorf("losses recorded: %v, want messages 2 to 3 of the agent", lost)
			}
			if n := count(s.Applied(), Applied{agentv1.Emitter_EMITTER_AGENT, 4}); n != 1 {
				r.Errorf("message 4 is applied %d times after the loss, want once", n)
			}
		}},
		{"a loss does not keep the result from being applied", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: 1, LastSeq: 5}}})
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 6, ExitCode: 3}}})
			f.acked(6)
			if n := count(s.Applied(), Applied{agentv1.Emitter_EMITTER_AGENT, 6}); n != 1 {
				r.Errorf("the result is applied %d times after a loss, want once", n)
			}
		}},
		{"two emitters of one run keep their own sequence numbers", func(r Reporter, s Server) {
			agent := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer agent.close()
			plugin := open(r, s, agentv1.Emitter_EMITTER_PLUGIN, 0)
			defer plugin.close()
			agent.send(event(1, "first"))
			plugin.send(event(1, "second"))
			agent.acked(1)
			plugin.acked(1)
			for _, want := range []Applied{{agentv1.Emitter_EMITTER_AGENT, 1}, {agentv1.Emitter_EMITTER_PLUGIN, 1}} {
				if n := count(s.Applied(), want); n != 1 {
					r.Errorf("%v is applied %d times, want once", want, n)
				}
			}
		}},
		{"a cancellation reaches the emitter", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(event(1, "first"))
			f.acked(1)
			s.Cancel()
			f.next("cancellation", func(m *agentv1.ControlMessage) bool { return m.GetCancel() != nil })
		}},
		{"a request is acknowledged", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_PLUGIN, 0)
			defer f.close()
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Request{Request: &agentv1.Request{
				Seq: 1, QuestionId: "q1", Kind: "decision", Question: "A ou B ?", Options: []string{"A", "B"}, ResumeStep: "use",
			}}})
			f.acked(1)
			if n := count(s.Applied(), Applied{agentv1.Emitter_EMITTER_PLUGIN, 1}); n != 1 {
				r.Errorf("the request is applied %d times, want once", n)
			}
		}},
		{"a usage report is acknowledged", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_PLUGIN, 0)
			defer f.close()
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_UsageReport{UsageReport: &agentv1.UsageReport{
				Seq: 1, Step: "red", Usage: &agentv1.Usage{Provider: "claude", Model: "haiku", TotalTokens: 1200},
			}}})
			f.acked(1)
		}},
		{"a state file sent in chunks is stored whole and acknowledged at its last chunk", func(r Reporter, s Server) {
			content := bytes.Repeat([]byte("state "), 40)
			sum := sha256.Sum256(content)
			half := len(content) / 2
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			chunk := func(offset int, data []byte, last bool) *agentv1.AgentMessage {
				return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFile{StateFile: &agentv1.StateFile{
					Seq: 1, ExecutionId: "exec-1", Size: uint64(len(content)), Sha256: sum[:], Offset: uint64(offset), Chunk: data, Last: last,
				}}}
			}
			f.send(chunk(0, content[:half], false))
			if got := s.StoredStateFile(); got != nil {
				r.Errorf("a state file of %d bytes is stored before its last chunk", len(got))
			}
			f.send(chunk(half, content[half:], true))
			f.acked(1)
			if got := s.StoredStateFile(); !bytes.Equal(got, content) {
				r.Errorf("stored %d bytes, want the %d bytes sent", len(got), len(content))
			}
		}},
		{"a state file whose digest does not match is refused", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFile{StateFile: &agentv1.StateFile{
				Seq: 1, ExecutionId: "exec-1", Size: 5, Sha256: make([]byte, 32), Chunk: []byte("hello"), Last: true,
			}}})
			f.send(event(2, "after"))
			f.acked(2)
			if got := s.StoredStateFile(); got != nil {
				r.Errorf("a state file with a wrong digest is stored (%d bytes)", len(got))
			}
		}},
		{"the state file of the run to resume comes back in chunks", func(r Reporter, s Server) {
			content := bytes.Repeat([]byte("resume "), 30)
			s.SeedStateFile(content)
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFileQuery{StateFileQuery: &agentv1.StateFileQuery{}}})
			var got []byte
			for {
				m := f.next("state file", func(m *agentv1.ControlMessage) bool { return m.GetStateFile() != nil }).GetStateFile()
				if int(m.GetOffset()) != len(got) {
					r.Fatalf("chunk at offset %d, want %d", m.GetOffset(), len(got))
				}
				got = append(got, m.GetChunk()...)
				if m.GetLast() {
					sum := sha256.Sum256(content)
					if !bytes.Equal(m.GetSha256(), sum[:]) || m.GetSize() != uint64(len(content)) {
						r.Errorf("size %d and digest of the last chunk do not describe the file", m.GetSize())
					}
					break
				}
			}
			if !bytes.Equal(got, content) {
				r.Errorf("received %d bytes, want the %d bytes seeded", len(got), len(content))
			}
		}},
		{"the delivery state answers a query", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(event(1, "first"))
			f.acked(1)
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_DeliveryQuery{DeliveryQuery: &agentv1.DeliveryQuery{}}})
			f.next("delivery state", func(m *agentv1.ControlMessage) bool { return m.GetDelivered() != nil })
		}},
		{"the result is acknowledged", func(r Reporter, s Server) {
			f := open(r, s, agentv1.Emitter_EMITTER_AGENT, 0)
			defer f.close()
			f.send(event(1, "first"))
			f.send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 2, ExitCode: 0}}})
			f.acked(2)
		}},
	}
}
