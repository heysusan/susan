package httpprobe_test

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/infrastructure/httpprobe"
	"github.com/gplanchat/susan/internal/testpki"
)

var executions = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte(`{"body":{"executions":[]}}`))
})

func TestAServerBehindMutualTLSIsReachableWithTheRightCertificate(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	srv := ca.Serve(t, executions)
	client := ca.Client(t)

	got := httpprobe.New(time.Second, httpprobe.WithTLS(ca.ClientConfig(&client))).Probe(context.Background(), address(t, srv.URL))

	if !got.Reachable {
		t.Fatalf("probe = %+v", got)
	}
}

func TestTheHandshakeFailuresAreReportedAsTLS(t *testing.T) {
	ca := testpki.NewAuthority(t, "park")
	other := testpki.NewAuthority(t, "elsewhere")
	srv := ca.Serve(t, executions)
	good, foreign := ca.Client(t), other.Client(t)
	cases := map[string]*probeCase{
		"no client certificate":              {cfg: ca.ClientConfig(nil)},
		"a client certificate of another CA": {cfg: ca.ClientConfig(&foreign)},
		"a server certificate of another CA": {cfg: other.ClientConfig(&good)},
		"no configuration, a private CA":     {cfg: nil},
		"the system roots, a private CA":     {cfg: ca.ClientConfig(&good), systemRoots: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := c.cfg
			if c.systemRoots && cfg != nil {
				cfg = cfg.Clone()
				cfg.RootCAs = nil
			}
			var opts []httpprobe.Option
			if cfg != nil {
				opts = append(opts, httpprobe.WithTLS(cfg))
			}
			got := httpprobe.New(time.Second, opts...).Probe(context.Background(), address(t, srv.URL))
			if got.Reachable || got.Reason != application.ReasonTLS {
				t.Fatalf("probe = %+v, want the tls reason", got)
			}
		})
	}
}

type probeCase struct {
	cfg         *tls.Config
	systemRoots bool
}

func TestAnHTTPSServerThatSpeaksPlainHTTPIsReportedAsTLS(t *testing.T) {
	srv := httptest.NewServer(executions) // http, but registered with an https address
	defer srv.Close()
	ca := testpki.NewAuthority(t, "park")
	client := ca.Client(t)

	got := httpprobe.New(time.Second, httpprobe.WithTLS(ca.ClientConfig(&client))).Probe(context.Background(), address(t, "https://"+srv.Listener.Addr().String()))

	if got.Reachable || got.Reason != application.ReasonTLS {
		t.Fatalf("probe = %+v", got)
	}
}

func TestAnHTTPAddressIsRefusedWithoutAnyRequestWhileTLSIsConfigured(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	ca := testpki.NewAuthority(t, "park")
	client := ca.Client(t)

	got := httpprobe.New(time.Second, httpprobe.WithTLS(ca.ClientConfig(&client))).Probe(context.Background(), address(t, srv.URL))

	if got.Reachable || got.Reason != application.ReasonPlaintext {
		t.Fatalf("probe = %+v", got)
	}
	if calls.Load() != 0 {
		t.Fatalf("the server received %d requests", calls.Load())
	}
}
