package nexusdashboard_test

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"

	nexusdashboard "github.com/gplanchat/susan/caddy"
)

func TestReadsTheOperatorBlockOfTheCaddyfile(t *testing.T) {
	h, err := parse(t, `nexus_dashboard {
		operator {
			address https://operator.test:8443
			token_file /etc/awf/operator.token
			ca /etc/awf/operator-ca.pem
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	want := nexusdashboard.Operator{Address: "https://operator.test:8443", TokenFile: "/etc/awf/operator.token", CA: "/etc/awf/operator-ca.pem"}
	if h.Operator == nil || *h.Operator != want {
		t.Fatalf("Operator = %+v", h.Operator)
	}
	if _, err := parse(t, `nexus_dashboard { operator { token nope } }`); err == nil || !strings.Contains(err.Error(), "address, token_file and ca") {
		t.Fatalf("err = %v", err)
	}
}

func TestWithoutAnOperatorBlockThereIsNoOperator(t *testing.T) {
	h, err := parse(t, "nexus_dashboard {\n\tstates_dir /s\n}")
	if err != nil || h.Operator != nil {
		t.Fatalf("Operator = %+v, err %v", h.Operator, err)
	}
}

func TestValidateRefusesAnIncompleteOrPlaintextOperator(t *testing.T) {
	cases := map[string]nexusdashboard.Operator{
		"no address":    {TokenFile: "/t"},
		"http address":  {Address: "http://operator.test", TokenFile: "/t"},
		"no token file": {Address: "https://operator.test"},
		"empty block":   {},
	}
	for name, op := range cases {
		t.Run(name, func(t *testing.T) {
			h := &nexusdashboard.Handler{StatesDir: "/s", MercureHubURL: "http://h", MercurePublisherSecret: "s", Operator: &op}
			var missing *nexusdashboard.MissingDirectiveError
			var invalid *nexusdashboard.InvalidDirectiveError
			if err := h.Validate(); !errors.As(err, &missing) && !errors.As(err, &invalid) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestAMissingTokenFileStopsTheConfigurationAndIsNamed(t *testing.T) {
	h := &nexusdashboard.Handler{StatesDir: t.TempDir(), MercureHubURL: "http://127.0.0.1:1", MercurePublisherSecret: "s", PollInterval: caddy.Duration(time.Hour),
		Operator: &nexusdashboard.Operator{Address: "https://operator.test", TokenFile: filepath.Join(t.TempDir(), "absent")}}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	err := h.Provision(ctx)
	t.Cleanup(func() { _ = h.Cleanup() })
	var file *nexusdashboard.OperatorFileError
	if !errors.As(err, &file) || file.Directive != "token_file" || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

// fakeOperator serves runs over TLS and returns the files the Caddy block names. A closed gate makes it answer 503.
func fakeOperator(t *testing.T, runs string, gate *atomic.Bool) *nexusdashboard.Operator {
	t.Helper()
	return fakeOperatorUpTo(t, runs, gate, 0)
}

// fakeOperatorUpTo is fakeOperator with a highest TLS version; 0 keeps the default.
func fakeOperatorUpTo(t *testing.T, runs string, gate *atomic.Bool, maxVersion uint16) *nexusdashboard.Operator {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gate != nil && !gate.Load() { // closed: the operator is down
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"runs":[` + runs + `]}`))
	}))
	srv.TLS = &tls.Config{MaxVersion: maxVersion}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &nexusdashboard.Operator{Address: srv.URL, TokenFile: token, CA: ca}
}

func withOperator(t *testing.T, op *nexusdashboard.Operator) *nexusdashboard.Handler {
	t.Helper()
	h := &nexusdashboard.Handler{StatesDir: t.TempDir(), MercureHubURL: "http://127.0.0.1:1", MercurePublisherSecret: "s", PollInterval: caddy.Duration(10 * time.Millisecond), Operator: op}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := h.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.Validate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cleanup() })
	return h
}

const operatorRun = `{"id":"%s","project":"%s","workflow":"deploy","state":"%s","queue_position":null,"exit_code":null,"inputs":[],
 "created_at":"2026-10-27T09:00:00Z","started_at":"2026-10-27T09:00:01Z","finished_at":"2026-10-27T09:00:09Z","usage":{"total":0,"breakdown":"unknown"}}`

func TestTheRunsOfTheOperatorAppearWithTheirProjectAndTheLostStatus(t *testing.T) {
	run := func(id, project, state string) string {
		return strings.NewReplacer(`"id":"%s"`, `"id":"`+id+`"`, `"project":"%s"`, `"project":"`+project+`"`, `"state":"%s"`, `"state":"`+state+`"`).Replace(operatorRun)
	}
	h := withOperator(t, fakeOperator(t, run("rabc", "park", "lost")+","+run("rdef", "atlas", "running"), nil))
	eventually(t, "the runs of the operator", func() bool {
		_, body := serve(t, h, "/runs?project=park")
		return strings.Contains(body, `"id":"rabc"`) && strings.Contains(body, `"status":"lost"`) && !strings.Contains(body, "rdef")
	})
	if code, body := serve(t, h, "/runs?status=lost"); code != http.StatusOK || !strings.Contains(body, "rabc") {
		t.Fatalf("%d %s", code, body)
	}
}

// TLS 1.2 has no hybrid post-quantum key exchange in Go: an operator that stops at 1.2 is not read.
func TestAnOperatorLimitedToTLS12IsNotRead(t *testing.T) {
	run := strings.NewReplacer(`"id":"%s"`, `"id":"old-tls"`, `"project":"%s"`, `"project":"park"`, `"state":"%s"`, `"state":"completed"`).Replace(operatorRun)
	h := withOperator(t, fakeOperatorUpTo(t, run, nil, tls.VersionTLS12))
	time.Sleep(100 * time.Millisecond) // several synchronizations
	if code, body := serve(t, h, "/runs/old-tls"); code == http.StatusOK {
		t.Fatalf("a run read over TLS 1.2: %s", body)
	}
}

func TestForTheSameRunAwfServeStaysMoreTrustedThanTheOperator(t *testing.T) {
	serveFake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/executions" {
			_, _ = w.Write([]byte(`{"body":{"executions":[{"execution_id":"same","workflow_name":"deploy","status":"failed","started_at":"2026-10-27T09:00:00Z","updated_at":"2026-10-27T09:00:07Z"}]}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"kind\":\"workflow.failed\",\"run_id\":\"same\",\"status\":\"failed\"}\n\n"))
	}))
	t.Cleanup(serveFake.Close)
	completed := strings.NewReplacer(`"id":"%s"`, `"id":"same"`, `"project":"%s"`, `"project":"elsewhere"`, `"state":"%s"`, `"state":"completed"`).Replace(operatorRun)
	// The operator stays down until the server is registered: a terminal status already stored cannot be replaced by
	// another one, so the two sources must be read together for their priority to decide.
	var open atomic.Bool
	h := withOperator(t, fakeOperator(t, completed, &open))
	if code, body := send(t, h, http.MethodPost, "/servers", `{"name":"park","url":"`+serveFake.URL+`"}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	eventually(t, "the awf serve run", func() bool {
		_, body := serve(t, h, "/runs/same")
		return strings.Contains(body, `"status":"failed"`)
	})
	open.Store(true)
	time.Sleep(100 * time.Millisecond) // several synchronizations
	eventually(t, "the merged run", func() bool {
		_, body := serve(t, h, "/runs/same")
		return strings.Contains(body, `"project":"park"`) && strings.Contains(body, `"status":"failed"`)
	})
}
