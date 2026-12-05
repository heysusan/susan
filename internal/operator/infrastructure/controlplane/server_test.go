package controlplane_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/controlplane"
)

const token = "jeton-tres-secret"

type receivedMessage struct {
	run domain.RunID
	msg application.AgentMessage
}

type fakeOperator struct {
	mu       sync.Mutex
	received []receivedMessage
	ackSeq   uint64
	err      error
	// state is the state file the operator keeps for the run that resumes; stateErr is the failure of reading it.
	state    []byte
	stateErr error
	// settle makes the operator take that long over a result, then notes whether the context it was given was cancelled.
	settle    time.Duration
	resultCtx error
	// perEvent makes the operator take that long over each step event, like a run written to the Kubernetes API.
	perEvent time.Duration
}

func (f *fakeOperator) StateFile(_ context.Context, id domain.RunID) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stateErr != nil {
		return nil, f.stateErr
	}
	if f.state == nil {
		return nil, &application.StateFileNotFoundError{Run: id}
	}
	return f.state, nil
}

func (f *fakeOperator) Receive(ctx context.Context, id domain.RunID, msg application.AgentMessage) (application.Receipt, error) {
	if msg.Event != nil && f.perEvent > 0 {
		time.Sleep(f.perEvent)
	}
	if msg.Result != nil && f.settle > 0 {
		time.Sleep(f.settle)
		f.mu.Lock()
		f.resultCtx = ctx.Err()
		f.mu.Unlock()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.received = append(f.received, receivedMessage{id, msg})
	if msg.Seq > 0 {
		f.ackSeq = msg.Seq
	}
	return application.Receipt{Verdict: domain.Fresh, Last: f.ackSeq}, f.err
}

func (f *fakeOperator) messages() []receivedMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]receivedMessage(nil), f.received...)
}

type fakeAuth struct {
	err   error
	calls []string
}

func (a *fakeAuth) Authenticate(_ context.Context, run domain.RunID, presented string) error {
	a.calls = append(a.calls, string(run)+":"+presented)
	return a.err
}

type rig struct {
	op     *fakeOperator
	auth   *fakeAuth
	server *controlplane.Server
	logs   *bytes.Buffer
	client agentv1.ControlPlaneClient
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{op: &fakeOperator{}, auth: &fakeAuth{}, logs: &bytes.Buffer{}}
	r.server = controlplane.NewServer(r.op, r.auth, slog.New(slog.NewJSONHandler(r.logs, nil)))
	listener := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	agentv1.RegisterControlPlaneServer(grpcServer, r.server)
	go func() { _ = grpcServer.Serve(listener) }()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); grpcServer.Stop() })
	r.client = agentv1.NewControlPlaneClient(conn)
	return r
}

func hello(run string) *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Hello{Hello: &agentv1.Hello{RunId: run, Token: token}}}
}

func event(seq uint64, step string, usage *agentv1.Usage) *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Seq: seq, Step: step, Usage: usage}}}
}

func (r *rig) open(t *testing.T, run string) grpc.BidiStreamingClient[agentv1.AgentMessage, agentv1.ControlMessage] {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	stream, err := r.client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(hello(run)); err != nil {
		t.Fatal(err)
	}
	return stream
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAHelloAuthenticatesTheRunAndReachesTheOperator(t *testing.T) {
	r := newRig(t)

	r.open(t, "run-1")
	waitFor(t, "hello received", func() bool { return len(r.op.messages()) == 1 })

	got := r.op.messages()[0]
	if got.run != "run-1" || !got.msg.Hello {
		t.Errorf("got %+v", got)
	}
	if len(r.auth.calls) != 1 || r.auth.calls[0] != "run-1:"+token {
		t.Errorf("got authentication calls %v", r.auth.calls)
	}
}

func TestAnEventReachesTheOperatorWithItsUsageAndIsAcknowledged(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")

	usage := &agentv1.Usage{Provider: "anthropic", Model: "claude", TotalTokens: 1200, BreakdownKnown: true, InputTokens: 1000, OutputTokens: 150, CacheTokens: 50}
	if err := stream.Send(event(1, "red", usage)); err != nil {
		t.Fatal(err)
	}
	ack, err := stream.Recv()

	if err != nil || ack.GetAck().GetSeq() != 1 {
		t.Fatalf("got %v, %v", ack, err)
	}
	waitFor(t, "event received", func() bool { return len(r.op.messages()) == 2 })
	ev := r.op.messages()[1].msg.Event
	want := &application.Usage{Provider: "anthropic", Model: "claude", Total: 1200, Input: 1000, Output: 150, Cache: 50, BreakdownKnown: true}
	if ev == nil || ev.Seq != 1 || ev.Step != "red" || ev.Usage == nil || *ev.Usage != *want {
		t.Errorf("got %+v usage %+v", ev, ev.Usage)
	}
}

func TestAnEventWithoutUsageHasNone(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")

	_ = stream.Send(event(1, "setup", nil))
	_, _ = stream.Recv()

	waitFor(t, "event received", func() bool { return len(r.op.messages()) == 2 })
	if ev := r.op.messages()[1].msg.Event; ev == nil || ev.Usage != nil {
		t.Errorf("got %+v", ev)
	}
}

func TestAHeartbeatAndAResultReachTheOperator(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")

	_ = stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Heartbeat{Heartbeat: &agentv1.Heartbeat{At: timestamppb.Now()}}})
	_ = stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{ExitCode: -1, Signal: "SIGTERM", Cancelled: true}}})

	waitFor(t, "three messages", func() bool { return len(r.op.messages()) == 3 })
	got := r.op.messages()
	if !got[1].msg.Heartbeat {
		t.Errorf("got %+v", got[1])
	}
	if res := got[2].msg.Result; res == nil || res.ExitCode != -1 || res.Signal != "SIGTERM" || !res.Cancelled {
		t.Errorf("got %+v", got[2].msg.Result)
	}
}

func TestARunThatTheAgentDoesNotOwnIsRefusedWithoutReachingTheOperator(t *testing.T) {
	r := newRig(t)
	r.auth.err = errors.New("token expired for " + token)
	stream := r.open(t, "run-1")

	_, err := stream.Recv()

	if status.Code(err) != codes.Unauthenticated || strings.Contains(err.Error(), token) {
		t.Errorf("got %v", err)
	}
	if len(r.op.messages()) != 0 || strings.Contains(r.logs.String(), token) {
		t.Errorf("the operator was reached or the token was logged: %v %s", r.op.messages(), r.logs)
	}
}

func TestAStreamThatDoesNotStartWithAHelloIsRefused(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, _ := r.client.Connect(ctx)

	_ = stream.Send(event(1, "red", nil))
	_, err := stream.Recv()

	if status.Code(err) != codes.InvalidArgument || len(r.auth.calls) != 0 {
		t.Errorf("got %v after %v", err, r.auth.calls)
	}
}

func TestARunTheOperatorDoesNotKnowIsNotFound(t *testing.T) {
	r := newRig(t)
	r.op.err = &application.RunNotFoundError{Run: "run-1"}
	stream := r.open(t, "run-1")

	_, err := stream.Recv()

	if status.Code(err) != codes.NotFound {
		t.Errorf("got %v", err)
	}
}

func TestAFailureOfTheOperatorIsUnavailableAndNeverShowsItsCause(t *testing.T) {
	r := newRig(t)
	r.op.err = &application.DependencyError{Port: "runs", Op: "save", Err: errors.New("connection to 10.0.0.7 refused")}
	stream := r.open(t, "run-1")

	_, err := stream.Recv()

	if status.Code(err) != codes.Unavailable || strings.Contains(err.Error(), "10.0.0.7") {
		t.Errorf("got %v", err)
	}
	if !strings.Contains(r.logs.String(), "10.0.0.7") {
		t.Errorf("the cause is not in the log: %s", r.logs)
	}
}

func TestCancelReachesTheAgentOfTheRun(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")
	waitFor(t, "hello received", func() bool { return len(r.op.messages()) == 1 })

	mustNil(t, r.server.Cancel(context.Background(), "run-1"))
	msg, err := stream.Recv()

	if err != nil || msg.GetCancel() == nil {
		t.Errorf("got %v, %v", msg, err)
	}
}

func TestCancelOfARunWithoutAStreamSucceeds(t *testing.T) {
	r := newRig(t)

	mustNil(t, r.server.Cancel(context.Background(), "run-1"))
}

func TestCancelAfterTheStreamClosedSucceeds(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")
	waitFor(t, "hello received", func() bool { return len(r.op.messages()) == 1 })
	_ = stream.CloseSend()
	waitFor(t, "stream forgotten", func() bool { return !r.server.Connected("run-1") })

	mustNil(t, r.server.Cancel(context.Background(), "run-1"))
}

func TestAReconnectionReplacesTheStreamOfTheRun(t *testing.T) {
	r := newRig(t)
	first := r.open(t, "run-1")
	waitFor(t, "first hello", func() bool { return len(r.op.messages()) == 1 })
	second := r.open(t, "run-1")
	waitFor(t, "second hello", func() bool { return len(r.op.messages()) == 2 })

	mustNil(t, r.server.Cancel(context.Background(), "run-1"))
	msg, err := second.Recv()

	if err != nil || msg.GetCancel() == nil {
		t.Errorf("the new stream got %v, %v", msg, err)
	}
	_ = first
}

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// An agent that cancelled sends its result and leaves at once. Applying the result must not depend on the stream still
// being open: it is the confirmation the run needs to end as cancelled.
func TestAResultIsAppliedEvenWhenTheAgentLeavesRightAfterSendingIt(t *testing.T) {
	r := newRig(t)
	r.op.settle = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := r.client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mustNil(t, stream.Send(hello("run-1")))
	mustNil(t, stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{ExitCode: -1, Cancelled: true}}}))
	waitFor(t, "the result is reached", func() bool { return len(r.op.messages()) == 1 })
	cancel() // the agent exits

	waitFor(t, "the result is settled", func() bool {
		r.op.mu.Lock()
		defer r.op.mu.Unlock()
		return len(r.op.received) == 2 && r.op.resultCtx == nil || r.op.resultCtx != nil
	})
	r.op.mu.Lock()
	defer r.op.mu.Unlock()
	if r.op.resultCtx != nil {
		t.Errorf("the operator applied the result with a cancelled context: %v", r.op.resultCtx)
	}
}

func TestAnEventCarriesItsTransitionAndTheTimeOfIt(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")
	started, done := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 9, 0, 5, 0, time.UTC)
	for seq, ev := range []*agentv1.Event{
		{Seq: 1, Step: "red", Status: agentv1.StepStatus_STEP_STATUS_RUNNING, StartedAt: timestamppb.New(started)},
		{Seq: 2, Step: "red", Status: agentv1.StepStatus_STEP_STATUS_COMPLETED, StartedAt: timestamppb.New(started), CompletedAt: timestamppb.New(done)},
		{Seq: 3, Step: "green", Status: agentv1.StepStatus_STEP_STATUS_FAILED, CompletedAt: timestamppb.New(done)},
		{Seq: 4, Step: "blue", Status: agentv1.StepStatus_STEP_STATUS_COMPLETED},
	} {
		_ = seq
		_ = stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Event{Event: ev}})
		_, _ = stream.Recv()
	}

	waitFor(t, "events received", func() bool { return len(r.op.messages()) == 5 })
	got := r.op.messages()[1:]
	want := []struct {
		status string
		at     time.Time
	}{{"step.started", started}, {"step.completed", done}, {"step.failed", done}, {"step.completed", time.Time{}}}
	for i, w := range want {
		ev := got[i].msg.Event
		if ev.Status != w.status || !ev.At.Equal(w.at) {
			t.Errorf("événement %d : %s à %v au lieu de %s à %v", i+1, ev.Status, ev.At, w.status, w.at)
		}
	}
	// a finished step keeps the start the agent read in the state file, for the history of the steps
	if ev := got[1].msg.Event; !ev.StartedAt.Equal(started) {
		t.Errorf("début de l'étape terminée : %v au lieu de %v", ev.StartedAt, started)
	}
}

// events returns the step events the operator applied, in the order it applied them.
func (f *fakeOperator) events() []*application.StepEvent {
	var out []*application.StepEvent
	for _, m := range f.messages() {
		if m.msg.Event != nil {
			out = append(out, m.msg.Event)
		}
	}
	return out
}

func burst(t *testing.T, stream grpc.BidiStreamingClient[agentv1.AgentMessage, agentv1.ControlMessage], from, to uint64, usageAt uint64) {
	t.Helper()
	for seq := from; seq <= to; seq++ {
		var usage *agentv1.Usage
		if seq == usageAt {
			usage = &agentv1.Usage{Provider: "anthropic", Model: "claude", TotalTokens: 100}
		}
		if err := stream.Send(event(seq, "s"+strconv.FormatUint(seq, 10), usage)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestABurstOfStepEventsIsCoalescedAndTheLastOneIsApplied(t *testing.T) {
	r := newRig(t)
	r.op.perEvent = 20 * time.Millisecond
	stream := r.open(t, "run-1")

	burst(t, stream, 1, 300, 0)

	waitFor(t, "the last event is applied", func() bool {
		ev := r.op.events()
		return len(ev) > 0 && ev[len(ev)-1].Seq == 300
	})
	applied := r.op.events()
	if len(applied) > 40 {
		t.Errorf("the operator applied %d of 300 events, want a few: the ones that wait behind a slow write are coalesced", len(applied))
	}
	if last := applied[len(applied)-1]; last.Step != "s300" {
		t.Errorf("last applied step %q, want s300", last.Step)
	}
	// every step of the burst still reaches the operator, for the history of the steps
	seen := 0
	for _, m := range r.op.messages() {
		if m.msg.Event != nil {
			seen += len(m.msg.Earlier) + 1
		}
	}
	if seen != 300 {
		t.Errorf("the operator received %d step events of 300 with the coalesced ones", seen)
	}
	var acked uint64
	for acked < 300 {
		msg, err := stream.Recv()
		if err != nil {
			t.Fatalf("waiting for the acknowledgement of 300, last was %d: %v", acked, err)
		}
		acked = msg.GetAck().GetSeq()
	}
}

func TestAnEventWithUsageInABurstIsNeverCoalesced(t *testing.T) {
	r := newRig(t)
	r.op.perEvent = 20 * time.Millisecond
	stream := r.open(t, "run-1")

	burst(t, stream, 1, 60, 30)

	waitFor(t, "the last event is applied", func() bool {
		ev := r.op.events()
		return len(ev) > 0 && ev[len(ev)-1].Seq == 60
	})
	withUsage, previous := 0, uint64(0)
	for _, ev := range r.op.events() {
		if ev.Seq <= previous {
			t.Errorf("event %d applied after %d: the order is lost", ev.Seq, previous)
		}
		previous = ev.Seq
		if ev.Usage != nil {
			withUsage++
			if ev.Seq != 30 {
				t.Errorf("usage on event %d, want 30", ev.Seq)
			}
		}
	}
	if withUsage != 1 {
		t.Errorf("the consumption was applied %d times, want once", withUsage)
	}
}

func TestTheResultAfterABurstDoesNotWaitForTheQueue(t *testing.T) {
	r := newRig(t)
	r.op.perEvent = 20 * time.Millisecond
	stream := r.open(t, "run-1")

	burst(t, stream, 1, 300, 0)
	if err := stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{ExitCode: 0}}}); err != nil {
		t.Fatal(err)
	}

	// One by one, 300 events take 6 s at 20 ms: the result would arrive after the 3 s of waitFor.
	waitFor(t, "the result is applied", func() bool {
		for _, m := range r.op.messages() {
			if m.msg.Result != nil {
				return true
			}
		}
		return false
	})
}

func TestTheStreamIsClosedOnceTheResultIsApplied(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")

	if err := stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{ExitCode: 0}}}); err != nil {
		t.Fatal(err)
	}

	// The agent does not close anything: the end of the stream is the confirmation that the operator holds the result.
	done := make(chan error, 1)
	go func() { _, err := stream.Recv(); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("Recv after the result: %v, want io.EOF", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the stream stays open after the result was applied")
	}
	var applied bool
	for _, m := range r.op.messages() {
		applied = applied || m.msg.Result != nil
	}
	if !applied {
		t.Error("the stream ended before the result was applied")
	}
}

func TestTheStreamIsNotClosedBeforeTheResultIsApplied(t *testing.T) {
	r := newRig(t)
	r.op.settle = 300 * time.Millisecond // the operator takes its time over the result
	stream := r.open(t, "run-1")

	_ = stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{ExitCode: 0}}})
	started := time.Now()
	_, err := stream.Recv()

	if !errors.Is(err, io.EOF) || time.Since(started) < 250*time.Millisecond {
		t.Fatalf("Recv returned %v after %v: the end of the stream came before the result was applied", err, time.Since(started))
	}
}

func stateQuery() *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFileQuery{StateFileQuery: &agentv1.StateFileQuery{}}}
}

// Spec agent-requests, « Conservation de l'état », scénario « Reprise dans un pod vierge » : le fichier d'état revient à
// l'identique, en morceaux qui se suivent.
func TestAStateFileLargerThanAChunkComesBackInOrderAndWhole(t *testing.T) {
	r := newRig(t)
	want := bytes.Repeat([]byte("0123456789abcdef"), 12000) // 192 KB: three chunks
	r.op.state = want
	stream := r.open(t, "run-1")
	mustNil(t, stream.Send(stateQuery()))

	var got []byte
	chunks := 0
	for {
		msg, err := stream.Recv()
		mustNil(t, err)
		file := msg.GetStateFile()
		if file == nil {
			t.Fatalf("got %v, want a chunk of the state file", msg)
		}
		if int(file.GetOffset()) != len(got) || file.GetSize() != uint64(len(want)) {
			t.Fatalf("chunk %d: offset %d and size %d, want offset %d and size %d", chunks, file.GetOffset(), file.GetSize(), len(got), len(want))
		}
		got = append(got, file.GetChunk()...)
		chunks++
		if file.GetLast() {
			sum := sha256.Sum256(want)
			if !bytes.Equal(file.GetSha256(), sum[:]) {
				t.Error("the last chunk does not carry the digest of the file")
			}
			break
		}
	}
	if !bytes.Equal(got, want) || chunks != 3 {
		t.Errorf("got %d bytes in %d chunks, want %d bytes in 3", len(got), chunks, len(want))
	}
}

// Scénario « Fichier d'état manquant » : l'émetteur l'apprend par un statut qu'il distingue d'une panne.
func TestAStateFileThatIsNotKeptEndsTheFlowWithNotFound(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")
	mustNil(t, stream.Send(stateQuery()))

	_, err := stream.Recv()

	if status.Code(err) != codes.NotFound {
		t.Fatalf("got %v, want NotFound", err)
	}
}

func TestAnOutageWhileReadingTheStateFileIsUnavailableAndNeverShowsItsCause(t *testing.T) {
	r := newRig(t)
	r.op.stateErr = &application.DependencyError{Port: "states", Op: "get", Err: errors.New("secret-cause")}
	stream := r.open(t, "run-1")
	mustNil(t, stream.Send(stateQuery()))

	_, err := stream.Recv()

	if status.Code(err) != codes.Unavailable || strings.Contains(err.Error(), "secret-cause") {
		t.Fatalf("got %v, want Unavailable without the cause", err)
	}
}

func TestTheFlowGoesOnAfterTheStateFileCameBack(t *testing.T) {
	r := newRig(t)
	r.op.state = []byte("state")
	stream := r.open(t, "run-1")
	mustNil(t, stream.Send(stateQuery()))
	msg, err := stream.Recv()
	mustNil(t, err)
	if !msg.GetStateFile().GetLast() {
		t.Fatalf("got %v, want the whole file in one chunk", msg)
	}

	mustNil(t, stream.Send(event(1, "red", nil)))

	ack, err := stream.Recv()
	mustNil(t, err)
	if ack.GetAck().GetSeq() != 1 {
		t.Errorf("got %v, want the acknowledgement of the event sent after the query", ack)
	}
}

// Change run-branches : la sortie d'une étape en échec et le compte rendu du push atteignent l'opérateur.
func TestTheFailureOutputAndThePushReachTheOperator(t *testing.T) {
	r := newRig(t)
	stream := r.open(t, "run-1")
	_ = stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Seq: 1, Step: "init", Status: agentv1.StepStatus_STEP_STATUS_FAILED, FailureOutput: "Invalid input\n"}}})
	_ = stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{ExitCode: 1, Push: &agentv1.Push{Status: agentv1.PushStatus_PUSH_STATUS_REJECTED, Branch: "feature/y", Commit: "ab12", Message: "fetch first"}}}})

	waitFor(t, "three messages", func() bool { return len(r.op.messages()) == 3 })
	got := r.op.messages()
	if ev := got[1].msg.Event; ev == nil || ev.Output != "Invalid input\n" {
		t.Errorf("event %+v", ev)
	}
	want := domain.Push{Status: domain.PushRejected, Branch: "feature/y", Commit: "ab12", Message: "fetch first"}
	if res := got[2].msg.Result; res == nil || res.Push == nil || *res.Push != want {
		t.Errorf("result %+v", res)
	}
}
