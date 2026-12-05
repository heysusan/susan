package otlp_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/gplanchat/susan/internal/runs/infrastructure/otlp"
)

func str(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func pbSpan(span, parent byte, name string, start, end int, attrs ...*commonpb.KeyValue) *tracepb.Span {
	s := &tracepb.Span{
		TraceId: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}, SpanId: []byte{span, 0, 0, 0, 0, 0, 0, 0}, Name: name,
		StartTimeUnixNano: uint64(t0.Add(time.Duration(start) * time.Second).UnixNano()),
		EndTimeUnixNano:   uint64(t0.Add(time.Duration(end) * time.Second).UnixNano()),
		Attributes:        attrs,
	}
	if parent != 0 {
		s.ParentSpanId = []byte{parent, 0, 0, 0, 0, 0, 0, 0}
	}
	return s
}

func startServer(t *testing.T, r *otlp.Receiver) coltrace.TraceServiceClient {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := otlp.NewServer(r)
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return coltrace.NewTraceServiceClient(conn)
}

func TestExportedSpansReachTheReceiverAsRunsWithTheirProjectAndNoCommand(t *testing.T) {
	l := &logs{}
	r := receiver(l)
	client := startServer(t, r)
	_, err := client.Export(context.Background(), &coltrace.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("service.name", "park")}},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{
			pbSpan(2, 1, "step.fetch", 1, 3, str("step.name", "fetch"), str("step.type", "command"), str("shell.command", "echo password=hunter2")),
			pbSpan(1, 0, "workflow.run", 0, 7, str("workflow.name", "demo"), str("execution_id", "r1")),
			pbSpan(9, 0, "http.request", 0, 1),
		}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	obs := r.Observations()
	if len(obs) != 1 || obs[0].ID != "r1" || obs[0].Project != "park" || len(obs[0].Steps) != 1 || obs[0].Steps[0].Name != "fetch" {
		t.Fatalf("observations = %+v", obs)
	}
	if !obs[0].FinishedAt.Equal(t0.Add(7 * time.Second)) {
		t.Fatalf("finished = %v", obs[0].FinishedAt)
	}
	if strings.Contains(l.String(), "hunter2") {
		t.Fatalf("the command was logged: %s", l.String())
	}
}

func TestAnAddressInUseIsAListenError(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()
	_, err = otlp.Listen(lis.Addr().String())
	var listen *otlp.ListenError
	if !errors.As(err, &listen) || listen.Address != lis.Addr().String() || listen.Cause == nil {
		t.Fatalf("err = %v", err)
	}
}
