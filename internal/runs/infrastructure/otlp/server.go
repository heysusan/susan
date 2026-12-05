package otlp

import (
	"context"
	"encoding/hex"
	"net"
	"time"

	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
)

// ListenError means the address of the OTLP receiver could not be opened, most often because it is in use.
type ListenError struct {
	Address string
	Cause   error
}

func (*ListenError) Error() string   { return "The OTLP receiver could not listen on its address." }
func (e *ListenError) Unwrap() error { return e.Cause }

// Listen opens the address of the receiver. It is separate from Serve so that a bad address fails at startup.
func Listen(address string) (net.Listener, error) {
	lis, err := net.Listen("tcp", address)
	if err != nil {
		return nil, &ListenError{Address: address, Cause: err}
	}
	return lis, nil
}

// Server is the OTLP gRPC endpoint (TraceService.Export) in front of a Receiver.
type Server struct {
	coltrace.UnimplementedTraceServiceServer
	receiver *Receiver
	grpc     *grpc.Server
}

func NewServer(r *Receiver) *Server {
	s := &Server{receiver: r, grpc: grpc.NewServer()}
	coltrace.RegisterTraceServiceServer(s.grpc, s)
	return s
}

// Serve answers on the listener until Stop is called.
func (s *Server) Serve(lis net.Listener) error { return s.grpc.Serve(lis) }

// Stop ends the server and its open connections.
func (s *Server) Stop() { s.grpc.Stop() }

// Export translates a batch of spans and hands it to the receiver. A span that does not follow the conventions of
// AWF is the receiver's to ignore: the export itself never fails for it, so the sender does not retry.
func (s *Server) Export(_ context.Context, req *coltrace.ExportTraceServiceRequest) (*coltrace.ExportTraceServiceResponse, error) {
	var spans []Span
	for _, rs := range req.GetResourceSpans() {
		service := stringAttr(rs.GetResource().GetAttributes(), "service.name")
		for _, ss := range rs.GetScopeSpans() {
			for _, sp := range ss.GetSpans() {
				spans = append(spans, translate(service, sp))
			}
		}
	}
	s.receiver.Add(spans)
	return &coltrace.ExportTraceServiceResponse{}, nil
}

// translate keeps the identifiers, the times and the three attributes AWF puts on its spans; nothing else of the span
// (above all not `shell.command`) goes further.
func translate(service string, sp *tracepb.Span) Span {
	return Span{
		TraceID: hex.EncodeToString(sp.GetTraceId()), SpanID: hex.EncodeToString(sp.GetSpanId()),
		ParentSpanID: hex.EncodeToString(sp.GetParentSpanId()), Service: service,
		Start: time.Unix(0, int64(sp.GetStartTimeUnixNano())).UTC(), End: time.Unix(0, int64(sp.GetEndTimeUnixNano())).UTC(),
		WorkflowName: stringAttr(sp.GetAttributes(), "workflow.name"),
		ExecutionID:  stringAttr(sp.GetAttributes(), "execution_id"),
		StepName:     stringAttr(sp.GetAttributes(), "step.name"),
	}
}

func stringAttr(attrs []*commonpb.KeyValue, key string) string {
	for _, kv := range attrs {
		if kv.GetKey() == key {
			return kv.GetValue().GetStringValue()
		}
	}
	return ""
}
