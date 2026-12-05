// Package controlplane serves the flows that the emitters of a run open (nexus-agent, nexus-plugin, or nexus-collector for
// both), acknowledges their messages by sequence number, and carries the cancellation back.
package controlplane

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/statefile"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// Receiver applies the messages of the emitters of a run. Receive tells what the operator made of the sequence number of
// a message; StateFile returns the state file kept for the run that an emitter resumes.
type Receiver interface {
	Receive(ctx context.Context, id domain.RunID, msg application.AgentMessage) (application.Receipt, error)
	StateFile(ctx context.Context, id domain.RunID) ([]byte, error)
}

// Authenticator decides whether the caller may speak for a run. It gets the context of the stream, which carries the
// identity of the pod (the peer certificate), and the token of the Hello. The security change defines the check.
type Authenticator interface {
	Authenticate(ctx context.Context, run domain.RunID, token string) error
}

type stream = grpc.BidiStreamingServer[agentv1.AgentMessage, agentv1.ControlMessage]

// session is the flow of one emitter of a run. A stream accepts one Send at a time.
type session struct {
	mu sync.Mutex
	s  stream
	// askedAfter and askedAt remember the last resend request, so that a burst of messages ahead of their sequence asks once.
	askedAfter uint64
	askedAt    time.Time
	asked      bool
	upload     statefile.Assembler
}

func (s *session) send(msg *agentv1.ControlMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.s.Send(msg)
}

const (
	// askAgainAfter is how long the server waits before it asks again for the same missing messages.
	askAgainAfter = time.Second
)

// Server is the control plane. It implements the gRPC service and the AgentChannel port.
type Server struct {
	agentv1.UnimplementedControlPlaneServer
	op   Receiver
	auth Authenticator
	log  *slog.Logger

	mu       sync.Mutex
	sessions map[domain.RunID]map[domain.Emitter]*session
}

func NewServer(op Receiver, auth Authenticator, log *slog.Logger) *Server {
	return &Server{op: op, auth: auth, log: log, sessions: map[domain.RunID]map[domain.Emitter]*session{}}
}

var _ application.AgentChannel = (*Server)(nil)

// launchers are the flows that speak for the process that runs awf: the cancellation goes to them, not to the plugin.
func (s *Server) launchers(run domain.RunID) []*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*session
	for emitter, sess := range s.sessions[run] {
		if emitter != domain.EmitterPlugin {
			out = append(out, sess)
		}
	}
	return out
}

// Connected tells whether a flow that can stop awf is open for the run.
func (s *Server) Connected(run domain.RunID) bool { return len(s.launchers(run)) > 0 }

// Cancel sends the cancellation to the agent when its flow is open. Without a flow it does nothing: the run keeps the
// cancellation, and the operator sends it again when the agent says Hello.
func (s *Server) Cancel(_ context.Context, id domain.RunID) error {
	var first error
	for _, sess := range s.launchers(id) {
		err := sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Cancel{Cancel: &agentv1.Cancel{Reason: "cancelled"}}})
		if first == nil {
			first = err
		}
	}
	return first
}

// applyTimeout bounds the application of one message, which no longer depends on the stream staying open.
const applyTimeout = 30 * time.Second

// receive applies a message of an emitter. An agent that cancelled sends its result and leaves at once: the stream is
// then closed while the result is still being written, and a context bound to it would lose the confirmation the run
// needs to end as cancelled.
func (s *Server) receive(ctx context.Context, run domain.RunID, msg application.AgentMessage) (application.Receipt, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), applyTimeout)
	defer cancel()
	return s.op.Receive(ctx, run, msg)
}

func emitterOf(e agentv1.Emitter) domain.Emitter {
	switch e {
	case agentv1.Emitter_EMITTER_PLUGIN:
		return domain.EmitterPlugin
	case agentv1.Emitter_EMITTER_COLLECTOR:
		return domain.EmitterCollector
	}
	return domain.EmitterAgent // an emitter that does not name itself is the agent, as before the plugin and the collector spoke
}

func (s *Server) Connect(st stream) error {
	ctx := st.Context()
	first, err := st.Recv()
	if err != nil {
		return err
	}
	hello := first.GetHello()
	if hello == nil || hello.GetRunId() == "" {
		return status.Error(codes.InvalidArgument, "The first message of a stream must be a Hello that names a run.")
	}
	run := domain.RunID(hello.GetRunId())
	if err := s.auth.Authenticate(ctx, run, hello.GetToken()); err != nil {
		// The cause stays out of the log: it can quote the token.
		s.log.Warn("an agent was refused", "run", run)
		return status.Error(codes.Unauthenticated, "The agent is not allowed to speak for this run.")
	}
	emitter := emitterOf(hello.GetEmitter())
	sess := &session{s: st}
	s.register(run, emitter, sess)
	defer s.unregister(run, emitter, sess)

	if _, err := s.receive(ctx, run, application.AgentMessage{Emitter: emitter, Hello: true}); err != nil {
		return s.statusOf(run, err)
	}
	incoming := make(chan inbound, readAhead)
	go func() {
		for {
			msg, err := st.Recv()
			select {
			case incoming <- inbound{msg: msg, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return s.apply(ctx, run, emitter, sess, incoming)
}

const (
	// readAhead bounds the messages read while one is being applied. Past it, the flow control of gRPC holds the agent back.
	readAhead = 1024
	// holdFor is the longest a step event waits for a later one to replace it while messages keep coming.
	holdFor = 200 * time.Millisecond
)

type inbound struct {
	msg *agentv1.AgentMessage
	err error
}

// apply applies the messages of the flow in order. Writing the run costs a round trip to its registry, so a burst of fast
// steps would queue up behind it, and the heartbeat and the result of the agent with it. Step events that wait are
// coalesced: only the latest one is applied, for the numbers it follows without a hole (FirstSeq to Seq), and its number
// acknowledges them all; the earlier ones travel with it (Earlier) for the history of the steps. An event whose number does not follow the one held is never merged with it, so that a gap stays
// visible. An event that carries a consumption, a heartbeat, a request and a result are never coalesced, and apply the
// held step first.
func (s *Server) apply(ctx context.Context, run domain.RunID, emitter domain.Emitter, sess *session, incoming <-chan inbound) error {
	var held *application.AgentMessage
	var heldSince time.Time
	flush := func() error {
		if held == nil {
			return nil
		}
		msg := *held
		held = nil
		return s.applyOne(ctx, run, sess, msg)
	}
	for {
		var in inbound
		select {
		case in = <-incoming:
		default: // nothing waits behind: apply the held step, then block for the next message
			if err := flush(); err != nil {
				return err
			}
			select {
			case in = <-incoming:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if in.err != nil {
			if err := flush(); err != nil {
				return err
			}
			if errors.Is(in.err, io.EOF) {
				return nil
			}
			return in.err
		}
		if err := s.answer(ctx, run, sess, in.msg); err != nil || answered(in.msg) {
			if err != nil {
				_ = flush()
				return err
			}
			continue
		}
		translated, ok := s.translate(sess, in.msg)
		if !ok {
			_ = flush()
			return status.Error(codes.InvalidArgument, "A message of the stream has no body the operator understands.")
		}
		if translated == nil {
			continue // a chunk of a state file that is not its last
		}
		translated.Emitter = emitter
		if translated.Event != nil && translated.Event.Usage == nil {
			if held != nil && translated.Seq == held.Seq+1 {
				translated.FirstSeq = held.FirstSeq
				translated.Earlier = append(held.Earlier, *held.Event) // applied once, but every step enters the history
			} else {
				if err := flush(); err != nil {
					return err
				}
				heldSince = time.Now()
				translated.FirstSeq = translated.Seq
			}
			held = translated
			if time.Since(heldSince) >= holdFor {
				if err := flush(); err != nil {
					return err
				}
			}
			continue
		}
		if err := flush(); err != nil {
			return err
		}
		if err := s.applyOne(ctx, run, sess, *translated); err != nil {
			return err
		}
		if translated.Result != nil && !sess.asked {
			// The end of the stream is the confirmation: the agent waits for it before it leaves, because sending a message
			// returns when it is queued, not when the operator holds it. A result ahead of its sequence is not held: the
			// stream stays open for the missing messages and the result sent again.
			return nil
		}
	}
}

// applyOne applies a message and answers its emitter: an acknowledgement up to the last number the operator holds, or a
// request to send again after it when the message came ahead of its sequence.
func (s *Server) applyOne(ctx context.Context, run domain.RunID, sess *session, msg application.AgentMessage) error {
	receipt, err := s.receive(ctx, run, msg)
	if err != nil {
		return s.statusOf(run, err)
	}
	if msg.Seq == 0 && msg.Lost == nil {
		return nil // hello, heartbeat, or the result of an emitter that does not number it
	}
	if receipt.Verdict == domain.Gap {
		if sess.asked && sess.askedAfter == receipt.Last && time.Since(sess.askedAt) < askAgainAfter {
			return nil
		}
		sess.asked, sess.askedAfter, sess.askedAt = true, receipt.Last, time.Now()
		s.log.Info("a message came ahead of its sequence, its emitter is asked to send again", "run", run, "emitter", msg.Emitter, "seq", msg.Seq, "after", receipt.Last)
		return sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Resend{Resend: &agentv1.Resend{AfterSeq: receipt.Last}}})
	}
	sess.asked = false
	return sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Ack{Ack: &agentv1.Ack{Seq: receipt.Last}}})
}

// answered tells whether the message is a question that answer replied to.
func answered(msg *agentv1.AgentMessage) bool {
	return msg.GetStateFileQuery() != nil || msg.GetDeliveryQuery() != nil
}

// answer replies to the questions of an emitter: the state file of the run it resumes, and the state of the delivery.
// The operator is the end of the line: what it acknowledged is delivered.
func (s *Server) answer(ctx context.Context, run domain.RunID, sess *session, msg *agentv1.AgentMessage) error {
	switch {
	case msg.GetDeliveryQuery() != nil:
		return sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Delivered{Delivered: &agentv1.Delivered{Complete: true}}})
	case msg.GetStateFileQuery() != nil:
		content, err := s.op.StateFile(ctx, run)
		if err != nil {
			var missing *application.StateFileNotFoundError
			if errors.As(err, &missing) {
				return status.Error(codes.NotFound, "The operator keeps no state file for this run.")
			}
			return s.statusOf(run, err)
		}
		return statefile.Chunks(content, func(chunk *agentv1.StateFile) error {
			return sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_StateFile{StateFile: chunk}})
		})
	}
	return nil
}

func (s *Server) register(run domain.RunID, emitter domain.Emitter, sess *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[run] == nil {
		s.sessions[run] = map[domain.Emitter]*session{}
	}
	s.sessions[run][emitter] = sess
}

// unregister forgets the flow unless a reconnection already replaced it.
func (s *Server) unregister(run domain.RunID, emitter domain.Emitter, sess *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[run][emitter] == sess {
		delete(s.sessions[run], emitter)
		if len(s.sessions[run]) == 0 {
			delete(s.sessions, run)
		}
	}
}

// statusOf answers the agent with a stable message; the cause goes to the log.
func (s *Server) statusOf(run domain.RunID, err error) error {
	var missing *application.RunNotFoundError
	if errors.As(err, &missing) {
		return status.Error(codes.NotFound, "The operator holds no run with this identifier.")
	}
	root := err
	for next := errors.Unwrap(root); next != nil; next = errors.Unwrap(root) {
		root = next
	}
	s.log.Error("a message of an agent could not be applied", "run", run, "cause", err.Error(), "root", root.Error())
	return status.Error(codes.Unavailable, "The operator could not apply the message. Send it again.")
}

// translate turns a message of the wire into one the operator applies. It returns nil for a chunk of a state file that is
// not its last, and false for a message the operator does not understand.
func (s *Server) translate(sess *session, msg *agentv1.AgentMessage) (*application.AgentMessage, bool) {
	out := &application.AgentMessage{}
	if o := msg.GetOrigin(); o != agentv1.Emitter_EMITTER_UNSPECIFIED {
		out.Origin = emitterOf(o)
	}
	switch body := msg.GetBody().(type) {
	case *agentv1.AgentMessage_Hello:
		out.Hello = true
	case *agentv1.AgentMessage_Heartbeat:
		out.Heartbeat = true
	case *agentv1.AgentMessage_Result:
		r := body.Result
		out.Seq = r.GetSeq()
		out.Result = &domain.Outcome{ExitCode: int(r.GetExitCode()), Signal: r.GetSignal(), Cancelled: r.GetCancelled(), Push: pushOf(r.GetPush())}
	case *agentv1.AgentMessage_Event:
		out.Seq = body.Event.GetSeq()
		out.Event = stepEvent(body.Event)
	case *agentv1.AgentMessage_Request:
		r := body.Request
		out.Seq = r.GetSeq()
		out.Request = &application.Request{
			QuestionID: r.GetQuestionId(), Kind: r.GetKind(), Question: r.GetQuestion(), Options: r.GetOptions(),
			Recommended: r.GetRecommended(), ResumeStep: r.GetResumeStep(),
		}
	case *agentv1.AgentMessage_UsageReport:
		out.Seq = body.UsageReport.GetSeq()
		out.Usage = &application.UsageReport{Step: body.UsageReport.GetStep()}
		if u := usage(body.UsageReport.GetUsage()); u != nil {
			out.Usage.Usage = *u
		}
	case *agentv1.AgentMessage_PluginAbsent:
		out.Seq = body.PluginAbsent.GetSeq()
		out.PluginAbsent = true
	case *agentv1.AgentMessage_Lost:
		out.Seq = body.Lost.GetSeq() // set only by a collector that relays the loss of an emitter of its pod
		out.Lost = &application.LostRange{First: body.Lost.GetFirstSeq(), Last: body.Lost.GetLastSeq()}
	case *agentv1.AgentMessage_StateFile:
		file := sess.upload.Add(body.StateFile)
		if file == nil {
			return nil, true
		}
		out.Seq = file.Seq
		out.StateFile = &application.StateFile{ExecutionID: file.ExecutionID, Content: file.Content, Valid: file.Valid}
	default:
		return nil, false
	}
	return out, true
}

func usage(u *agentv1.Usage) *application.Usage {
	if u == nil {
		return nil
	}
	return &application.Usage{
		Provider: u.GetProvider(), Model: u.GetModel(), Total: u.GetTotalTokens(),
		Input: u.GetInputTokens(), Output: u.GetOutputTokens(), Cache: u.GetCacheTokens(), BreakdownKnown: u.GetBreakdownKnown(),
	}
}

// pushStatuses translates the report of the push; a status the operator does not know is a failed push.
var pushStatuses = map[agentv1.PushStatus]domain.PushStatus{
	agentv1.PushStatus_PUSH_STATUS_PUSHED:         domain.PushPushed,
	agentv1.PushStatus_PUSH_STATUS_UNCHANGED:      domain.PushUnchanged,
	agentv1.PushStatus_PUSH_STATUS_DEFAULT_BRANCH: domain.PushDefaultBranch,
	agentv1.PushStatus_PUSH_STATUS_DETACHED:       domain.PushDetached,
	agentv1.PushStatus_PUSH_STATUS_REJECTED:       domain.PushRejected,
}

func pushOf(p *agentv1.Push) *domain.Push {
	if p == nil {
		return nil
	}
	status, ok := pushStatuses[p.GetStatus()]
	if !ok {
		status = domain.PushFailed
	}
	return &domain.Push{Status: status, Branch: p.GetBranch(), Commit: p.GetCommit(), Message: p.GetMessage()}
}

func stepEvent(ev *agentv1.Event) *application.StepEvent {
	out := &application.StepEvent{Seq: ev.GetSeq(), Step: ev.GetStep(), Usage: usage(ev.GetUsage())}
	if ev.GetStatus() == agentv1.StepStatus_STEP_STATUS_FAILED {
		out.Output = ev.GetFailureOutput()
	}
	switch ev.GetStatus() {
	case agentv1.StepStatus_STEP_STATUS_RUNNING:
		out.Status = "step.started"
		if t := ev.GetStartedAt(); t != nil {
			out.At = t.AsTime()
		}
	case agentv1.StepStatus_STEP_STATUS_COMPLETED, agentv1.StepStatus_STEP_STATUS_FAILED:
		out.Status = "step.completed"
		if ev.GetStatus() == agentv1.StepStatus_STEP_STATUS_FAILED {
			out.Status = "step.failed"
		}
		if t := ev.GetCompletedAt(); t != nil {
			out.At = t.AsTime()
		}
		if t := ev.GetStartedAt(); t != nil {
			out.StartedAt = t.AsTime()
		}
	}
	return out
}
