package awfserve_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/infrastructure/awfserve"
	"github.com/gplanchat/susan/internal/testpki"
)

// behindMutualTLS is the awf serve of a proxy that asks for a client certificate: executions and one workflow.
func behindMutualTLS(t *testing.T, ca *testpki.Authority) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/executions", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"body":{"executions":[{"execution_id":"e1","workflow_name":"deploy","status":"completed","started_at":"2026-10-27T09:00:00+01:00","updated_at":"2026-10-27T09:00:05+01:00"}]}}`))
	})
	mux.HandleFunc("GET /api/executions/{id}/events", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
	})
	mux.HandleFunc("GET /api/workflows/local/deploy", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"body":{"Name":"deploy","Initial":"a","Steps":{"a":{"Type":"terminal","Status":"success"}}}}`))
	})
	return ca.Serve(t, mux)
}

func targetOf(address string) *directory {
	d := &directory{}
	d.set(application.ServeTarget{Project: "park", Address: address})
	return d
}

func TestTheRunsAreReadThroughMutualTLS(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	srv := behindMutualTLS(t, ca)
	client := ca.Client(t)
	cfg := ca.ClientConfig(&client)

	snaps, err := source(targetOf(srv.URL), &logs{}, awfserve.WithTLS(cfg)).Snapshots(context.Background())

	if err != nil || len(snaps) != 1 || snaps[0].ID != "e1" {
		t.Fatalf("snapshots = %+v, err = %v", snaps, err)
	}
}

func TestTheWorkflowIsReadThroughMutualTLS(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	srv := behindMutualTLS(t, ca)
	client := ca.Client(t)

	definition, err := awfserve.NewDefinitions(targetOf(srv.URL), awfserve.DefinitionsWithTLS(ca.ClientConfig(&client))).Definition(context.Background(), "park", "deploy")

	if err != nil || definition.Name != "deploy" {
		t.Fatalf("definition = %+v, err = %v", definition, err)
	}
}

func TestWithoutTheClientCertificateNothingIsReadAndTheCauseIsKept(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	srv := behindMutualTLS(t, ca)
	cfg := ca.ClientConfig(nil)

	_, err := source(targetOf(srv.URL), &logs{}, awfserve.WithTLS(cfg)).Snapshots(context.Background())
	var unreachable *awfserve.UnreachableError
	if !errors.As(err, &unreachable) || unreachable.Cause == nil {
		t.Fatalf("err = %v", err)
	}

	_, err = awfserve.NewDefinitions(targetOf(srv.URL), awfserve.DefinitionsWithTLS(cfg)).Definition(context.Background(), "park", "deploy")
	var unavailable *application.WorkflowSourceUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestACertificateOfAnotherAuthorityIsNotTrusted(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	srv := behindMutualTLS(t, ca)
	other := testpki.NewAuthority(t, "elsewhere")
	client := ca.Client(t)
	cfg := other.ClientConfig(&client) // does not trust the server's certificate

	if _, err := source(targetOf(srv.URL), &logs{}, awfserve.WithTLS(cfg)).Snapshots(context.Background()); err == nil {
		t.Fatal("the server certificate was accepted")
	}
}

func TestAnHTTPServerIsNeverReadWhileTLSIsConfigured(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}

	_, err := source(targetOf(srv.URL), &logs{}, awfserve.WithTLS(cfg)).Snapshots(context.Background())
	var refused *awfserve.PlaintextRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v", err)
	}
	_, err = awfserve.NewDefinitions(targetOf(srv.URL), awfserve.DefinitionsWithTLS(cfg)).Definition(context.Background(), "park", "deploy")
	if !errors.As(err, &refused) {
		t.Fatalf("definition err = %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("the server received %d requests", calls.Load())
	}
}

func TestWithoutTLSAnHTTPServerIsStillRead(t *testing.T) {
	f := newFakeServe(t)
	f.add("e1", "deploy", "completed")

	snaps, err := source(targetOf(f.URL), &logs{}).Snapshots(context.Background())

	if err != nil || len(snaps) != 1 {
		t.Fatalf("snapshots = %+v, err = %v", snaps, err)
	}
}
