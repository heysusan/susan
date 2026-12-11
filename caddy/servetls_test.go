package nexusdashboard_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"

	nexusdashboard "github.com/gplanchat/susan/caddy"
	"github.com/gplanchat/susan/internal/testpki"
)

func TestReadsTheServeTLSBlockOfTheCaddyfile(t *testing.T) {
	h, err := parse(t, `nexus_dashboard {
		serve_tls {
			ca /etc/awf/ca.pem
			client_cert /etc/awf/client.pem
			client_key /etc/awf/client.key
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	want := nexusdashboard.ServeTLS{CA: "/etc/awf/ca.pem", ClientCert: "/etc/awf/client.pem", ClientKey: "/etc/awf/client.key"}
	if h.ServeTLS == nil || *h.ServeTLS != want {
		t.Fatalf("ServeTLS = %+v", h.ServeTLS)
	}
}

func TestRejectsAnUnknownDirectiveOfServeTLS(t *testing.T) {
	_, err := parse(t, `nexus_dashboard { serve_tls { insecure_skip_verify } }`)
	if err == nil || !strings.Contains(err.Error(), "ca, client_cert and client_key") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateRefusesAnIncompleteServeTLS(t *testing.T) {
	handler := func(tls *nexusdashboard.ServeTLS) *nexusdashboard.Handler {
		return &nexusdashboard.Handler{StatesDir: "/s", MercureHubURL: "http://h", MercurePublisherSecret: "s", ServeTLS: tls}
	}
	cases := map[string]nexusdashboard.ServeTLS{
		"a certificate without its key": {ClientCert: "/c.pem"},
		"a key without its certificate": {ClientKey: "/c.key"},
		"an empty block":                {},
	}
	for name, tls := range cases {
		t.Run(name, func(t *testing.T) {
			var invalid *nexusdashboard.InvalidDirectiveError
			if err := handler(&tls).Validate(); !errors.As(err, &invalid) || invalid.Directive != "serve_tls" {
				t.Fatalf("err = %v", err)
			}
		})
	}
	// checking the server only is allowed
	if err := handler(&nexusdashboard.ServeTLS{CA: "/ca.pem"}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func provisionWithTLS(t *testing.T, tls *nexusdashboard.ServeTLS) error {
	t.Helper()
	h := &nexusdashboard.Handler{StatesDir: t.TempDir(), MercureHubURL: "http://127.0.0.1:1", MercurePublisherSecret: "s", PollInterval: caddy.Duration(time.Hour), ServeTLS: tls}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	err := h.Provision(ctx)
	t.Cleanup(func() { _ = h.Cleanup() })
	return err
}

func TestProvisionNamesTheFileThatCannotBeLoadedAndKeepsTheCause(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	caFile, certFile, keyFile := testpki.Files(t, ca, ca.Client(t))
	notPEM := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		tls       nexusdashboard.ServeTLS
		directive string
	}{
		"a missing CA":                {nexusdashboard.ServeTLS{CA: "/nowhere/ca.pem"}, "ca"},
		"a CA file that holds no PEM": {nexusdashboard.ServeTLS{CA: notPEM}, "ca"},
		"a missing certificate":       {nexusdashboard.ServeTLS{CA: caFile, ClientCert: "/nowhere/c.pem", ClientKey: keyFile}, "client_cert"},
		"a key that does not match":   {nexusdashboard.ServeTLS{CA: caFile, ClientCert: certFile, ClientKey: notPEM}, "client_cert"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := provisionWithTLS(t, &c.tls)
			var file *nexusdashboard.TLSFileError
			if !errors.As(err, &file) || file.Directive != c.directive || file.Cause == nil {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), "nowhere") || strings.Contains(err.Error(), notPEM) {
				t.Fatalf("the message holds a path: %v", err)
			}
		})
	}
}

func TestTheRunsAndTheWorkflowAreReadThroughMutualTLSAndTheServerIsProbedWithIt(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	caFile, certFile, keyFile := testpki.Files(t, ca, ca.Client(t))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/executions", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"body":{"executions":[{"execution_id":"srv-1","workflow_name":"deploy","status":"completed","started_at":"2026-10-27T09:00:00Z","updated_at":"2026-10-27T09:00:07Z"}]}}`))
	})
	mux.HandleFunc("GET /api/executions/{id}/events", func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Type", "text/event-stream") })
	mux.HandleFunc("GET /api/workflows/local/deploy", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"body":{"Name":"deploy","Initial":"done","Steps":{"done":{"Name":"done","Type":"terminal","Status":"success"}}}}`))
	})
	proxy := ca.Serve(t, mux)

	h := &nexusdashboard.Handler{StatesDir: t.TempDir(), MercureHubURL: "http://127.0.0.1:1", MercurePublisherSecret: "s", PollInterval: caddy.Duration(10 * time.Millisecond),
		ServeTLS: &nexusdashboard.ServeTLS{CA: caFile, ClientCert: certFile, ClientKey: keyFile}}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := h.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cleanup() })

	if code, body := send(t, h, http.MethodPost, "/servers", `{"name":"park","url":"`+proxy.URL+`"}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	eventually(t, "the run read through mutual TLS", func() bool {
		_, body := serve(t, h, "/runs/srv-1")
		return strings.Contains(body, `"project":"park"`)
	})
	if code, body := serve(t, h, "/runs/srv-1/workflow"); code != http.StatusOK || !strings.Contains(body, `"name":"deploy"`) {
		t.Fatalf("workflow: %d %s", code, body)
	}
	if _, body := serve(t, h, "/servers"); !strings.Contains(body, `"state":"reachable"`) {
		t.Fatalf("servers: %s", body)
	}
}

// TLS 1.2 has no hybrid post-quantum key exchange in Go: a proxy that stops at 1.2 is refused.
func TestAServerLimitedToTLS12IsNotReachable(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	caFile, certFile, keyFile := testpki.Files(t, ca, ca.Client(t))
	old := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"body":{"executions":[]}}`)) }))
	old.TLS = &tls.Config{Certificates: []tls.Certificate{ca.Server(t).Certificate}, MaxVersion: tls.VersionTLS12}
	old.StartTLS()
	t.Cleanup(old.Close)
	h := &nexusdashboard.Handler{StatesDir: t.TempDir(), MercureHubURL: "http://127.0.0.1:1", MercurePublisherSecret: "s", PollInterval: caddy.Duration(10 * time.Millisecond),
		ServeTLS: &nexusdashboard.ServeTLS{CA: caFile, ClientCert: certFile, ClientKey: keyFile}}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := h.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cleanup() })

	if code, body := send(t, h, http.MethodPost, "/servers", `{"name":"park","url":"`+old.URL+`"}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	if _, body := serve(t, h, "/servers"); strings.Contains(body, `"state":"reachable"`) {
		t.Fatalf("a TLS 1.2 server is reachable: %s", body)
	}
}

func TestAnHTTPServerIsRefusedAndReportedWhileServeTLSIsSet(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	caFile, certFile, keyFile := testpki.Files(t, ca, ca.Client(t))
	var calls int
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	t.Cleanup(plain.Close)
	h := &nexusdashboard.Handler{StatesDir: t.TempDir(), MercureHubURL: "http://127.0.0.1:1", MercurePublisherSecret: "s", PollInterval: caddy.Duration(10 * time.Millisecond),
		ServeTLS: &nexusdashboard.ServeTLS{CA: caFile, ClientCert: certFile, ClientKey: keyFile}}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := h.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cleanup() })

	if code, body := send(t, h, http.MethodPost, "/servers", `{"name":"park","url":"`+plain.URL+`"}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	_, body := serve(t, h, "/servers")
	if !strings.Contains(body, `"reason":"plaintext"`) {
		t.Fatalf("servers: %s", body)
	}
	if calls != 0 {
		t.Fatalf("the plain http server received %d requests", calls)
	}
}
