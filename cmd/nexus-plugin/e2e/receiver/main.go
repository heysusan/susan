// Command receiver is the throwaway recipient of the end-to-end trials of the plugin: it serves the run protocol on a
// Unix socket, as nexus-collector does in a pod, acknowledges every numbered message, and writes one line per message
// to a file, in a fixed form that a shell script can grep.
//
//	receiver <socket> <output file>
package main

import (
	"fmt"
	"net"
	"os"
	"sync"

	"google.golang.org/grpc"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/sequence"
)

type recipient struct {
	agentv1.UnimplementedControlPlaneServer
	mu  sync.Mutex
	out *os.File
}

func (r *recipient) note(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.out, format+"\n", args...)
}

func (r *recipient) Connect(stream agentv1.ControlPlane_ConnectServer) error {
	for {
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		seq := sequence.Of(msg)
		switch body := msg.GetBody().(type) {
		case *agentv1.AgentMessage_Hello:
			r.note("hello emitter=%s run=%s resume_after=%d", body.Hello.GetEmitter(), body.Hello.GetRunId(), body.Hello.GetResumeAfterSeq())
		case *agentv1.AgentMessage_Event:
			r.note("event seq=%d step=%s status=%s", seq, body.Event.GetStep(), body.Event.GetStatus())
		case *agentv1.AgentMessage_Request:
			q := body.Request
			r.note("request seq=%d question_id=%s kind=%s resume_step=%s options=%d recommended=%s", seq, q.GetQuestionId(), q.GetKind(), q.GetResumeStep(), len(q.GetOptions()), q.GetRecommended())
		case *agentv1.AgentMessage_UsageReport:
			r.note("usage seq=%d step=%s total=%d", seq, body.UsageReport.GetStep(), body.UsageReport.GetUsage().GetTotalTokens())
		case *agentv1.AgentMessage_Lost:
			r.note("lost first=%d last=%d", body.Lost.GetFirstSeq(), body.Lost.GetLastSeq())
		default:
			r.note("other seq=%d", seq)
		}
		if seq > 0 {
			if err := stream.Send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Ack{Ack: &agentv1.Ack{Seq: seq}}}); err != nil {
				return err
			}
		}
	}
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: receiver <socket> <output file>")
		os.Exit(2)
	}
	listener, err := net.Listen("unix", os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "receiver:", err)
		os.Exit(1)
	}
	out, err := os.OpenFile(os.Args[2], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- file named by the trial
	if err != nil {
		fmt.Fprintln(os.Stderr, "receiver:", err)
		os.Exit(1)
	}
	server := grpc.NewServer()
	agentv1.RegisterControlPlaneServer(server, &recipient{out: out})
	if err := server.Serve(listener); err != nil {
		fmt.Fprintln(os.Stderr, "receiver:", err)
		os.Exit(1)
	}
}
