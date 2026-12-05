package nexusdashboard_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	nexusdashboard "github.com/gplanchat/susan/caddy"
)

func TestReadsTheOTLPAndAwfServeDirectives(t *testing.T) {
	h, err := parse(t, `nexus_dashboard {
		otlp_listen 127.0.0.1:4317
		otlp_trace_retention 5m
		otlp_max_traces 200
		awf_serve http://127.0.0.1:8080 park
		awf_serve https://serve.test:8443 shop
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if h.OTLPListen != "127.0.0.1:4317" || time.Duration(h.OTLPTraceRetention) != 5*time.Minute || h.OTLPMaxTraces != 200 {
		t.Fatalf("otlp = %q %v %d", h.OTLPListen, h.OTLPTraceRetention, h.OTLPMaxTraces)
	}
	want := []nexusdashboard.ServeServer{{Address: "http://127.0.0.1:8080", Project: "park"}, {Address: "https://serve.test:8443", Project: "shop"}}
	if len(h.AwfServe) != 2 || h.AwfServe[0] != want[0] || h.AwfServe[1] != want[1] {
		t.Fatalf("awf_serve = %+v", h.AwfServe)
	}
}

func TestRejectsAMalformedOTLPOrAwfServeDirective(t *testing.T) {
	for name, input := range map[string]string{
		"retention not a duration":  "otlp_trace_retention soon",
		"retention not positive":    "otlp_trace_retention 0s",
		"max traces not a number":   "otlp_max_traces many",
		"max traces not positive":   "otlp_max_traces 0",
		"awf_serve without project": "awf_serve http://127.0.0.1:8080",
		"awf_serve with three args": "awf_serve http://127.0.0.1:8080 park extra",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parse(t, "nexus_dashboard {\n\t"+input+"\n}"); err == nil {
				t.Fatal("the directive must be refused")
			}
		})
	}
}

func TestValidateRefusesAnIncoherentSourceConfiguration(t *testing.T) {
	cases := map[string]struct {
		directive string
		mutate    func(*nexusdashboard.Handler)
	}{
		"otlp address without a port":   {"otlp_listen", func(h *nexusdashboard.Handler) { h.OTLPListen = "localhost" }},
		"retention without a listener":  {"otlp_trace_retention", func(h *nexusdashboard.Handler) { h.OTLPTraceRetention = caddy.Duration(time.Minute) }},
		"max traces without a listener": {"otlp_max_traces", func(h *nexusdashboard.Handler) { h.OTLPMaxTraces = 10 }},
		"negative max traces":           {"otlp_max_traces", func(h *nexusdashboard.Handler) { h.OTLPListen = ":4317"; h.OTLPMaxTraces = -1 }},
		"awf_serve without a project": {"awf_serve", func(h *nexusdashboard.Handler) {
			h.AwfServe = []nexusdashboard.ServeServer{{Address: "http://127.0.0.1:1"}}
		}},
		"awf_serve with a bad address": {"awf_serve", func(h *nexusdashboard.Handler) {
			h.AwfServe = []nexusdashboard.ServeServer{{Address: "127.0.0.1:1", Project: "p"}}
		}},
		"awf_serve in clear with TLS": {"awf_serve", func(h *nexusdashboard.Handler) {
			h.ServeTLS = &nexusdashboard.ServeTLS{CA: "/ca.pem"}
			h.AwfServe = []nexusdashboard.ServeServer{{Address: "http://127.0.0.1:1", Project: "p"}}
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := &nexusdashboard.Handler{StatesDir: "/s", MercureHubURL: "http://h", MercurePublisherSecret: "s"}
			c.mutate(h)
			var invalid *nexusdashboard.InvalidDirectiveError
			err := h.Validate()
			if !errors.As(err, &invalid) || invalid.Directive != c.directive || !strings.Contains(err.Error(), c.directive) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func provisionHandler(t *testing.T, h *nexusdashboard.Handler) error {
	t.Helper()
	h.StatesDir, h.MercureHubURL, h.MercurePublisherSecret = t.TempDir(), "http://127.0.0.1:1", "s"
	h.PollInterval = caddy.Duration(10 * time.Millisecond)
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	t.Cleanup(func() { _ = h.Cleanup() })
	return h.Provision(ctx)
}

func freeAddress(t *testing.T) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()
	return lis.Addr().String()
}

func TestABusyOTLPAddressStopsTheConfigurationAndNamesTheDirective(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { busy.Close() })
	err = provisionHandler(t, &nexusdashboard.Handler{OTLPListen: busy.Addr().String()})
	var listen *nexusdashboard.OTLPListenError
	if !errors.As(err, &listen) || listen.Address != busy.Addr().String() || !strings.Contains(err.Error(), "otlp_listen") {
		t.Fatalf("err = %v", err)
	}
}

func span(id, parent byte, name string, start, end int, attrs ...*commonpb.KeyValue) *tracepb.Span {
	s := &tracepb.Span{
		TraceId: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}, SpanId: []byte{id, 0, 0, 0, 0, 0, 0, 0}, Name: name,
		StartTimeUnixNano: uint64(time.Date(2026, 10, 30, 9, 0, start, 0, time.UTC).UnixNano()),
		EndTimeUnixNano:   uint64(time.Date(2026, 10, 30, 9, 0, end, 0, time.UTC).UnixNano()),
		Attributes:        attrs,
	}
	if parent != 0 {
		s.ParentSpanId = []byte{parent, 0, 0, 0, 0, 0, 0, 0}
	}
	return s
}

func attr(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func TestATraceSentToOTLPListenShowsUpAsARunOfUnknownOutcome(t *testing.T) {
	addr := freeAddress(t)
	h := &nexusdashboard.Handler{OTLPListen: addr}
	if err := provisionHandler(t, h); err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_, err = coltrace.NewTraceServiceClient(conn).Export(context.Background(), &coltrace.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{attr("service.name", "park")}},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{
			span(2, 1, "step.fetch", 1, 3, attr("step.name", "fetch")),
			span(1, 0, "workflow.run", 0, 7, attr("workflow.name", "demo"), attr("execution_id", "otel-1")),
		}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the traced run", func() bool {
		_, body := serve(t, h, "/runs/otel-1")
		return strings.Contains(body, `"status":"unknown"`) && strings.Contains(body, `"project":"park"`) && strings.Contains(body, `"fetch"`)
	})
}

func TestWithoutOTLPListenNoPortIsOpenedAndNothingBreaks(t *testing.T) {
	h := &nexusdashboard.Handler{}
	if err := provisionHandler(t, h); err != nil {
		t.Fatal(err)
	}
	if code, _ := serve(t, h, "/runs"); code != http.StatusOK {
		t.Fatalf("code = %d", code)
	}
}

func TestTheServersDeclaredByAwfServeAreFollowedWithTheirProject(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/executions":
			_, _ = w.Write([]byte(`{"body":{"executions":[{"execution_id":"decl-1","workflow_name":"deploy","status":"completed","started_at":"2026-10-27T09:00:00Z","updated_at":"2026-10-27T09:00:07Z"}]}}`))
		case strings.HasSuffix(r.URL.Path, "/events"):
			w.Header().Set("Content-Type", "text/event-stream")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	h := &nexusdashboard.Handler{AwfServe: []nexusdashboard.ServeServer{{Address: fake.URL, Project: "shop"}}}
	if err := provisionHandler(t, h); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the run of the declared server", func() bool {
		_, body := serve(t, h, "/runs/decl-1")
		return strings.Contains(body, `"project":"shop"`)
	})
}

func TestSourceStateNamesEachSourceAndMarksTheDisabledOnes(t *testing.T) {
	h := &nexusdashboard.Handler{}
	if err := provisionHandler(t, h); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the states folder", func() bool {
		_, body := serve(t, h, "/source")
		return strings.Contains(body, `"name":"states","state":"available"`)
	})
	_, body := serve(t, h, "/source")
	for _, want := range []string{`"name":"serve"`, `"name":"otlp","state":"disabled"`, `"name":"operator","state":"disabled"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
}

func TestTheOTLPSourceIsAvailableOnceTheReceiverListens(t *testing.T) {
	h := &nexusdashboard.Handler{OTLPListen: freeAddress(t)}
	if err := provisionHandler(t, h); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the receiver", func() bool {
		_, body := serve(t, h, "/source")
		return strings.Contains(body, `"name":"otlp","state":"available"`)
	})
}
