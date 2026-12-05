package httpprobe_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
	"github.com/gplanchat/susan/internal/servers/infrastructure/httpprobe"
)

func address(t *testing.T, raw string) domain.Address {
	t.Helper()
	a, err := domain.NewAddress(raw)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func probe(t *testing.T, h http.Handler, timeout time.Duration) application.Probe {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	return httpprobe.New(timeout).Probe(context.Background(), address(t, srv.URL))
}

func TestAServerThatListsExecutionsIsReachable(t *testing.T) {
	var path atomic.Value
	got := probe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path.Store(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"$schema":"x","body":{"executions":[]}}`))
	}), time.Second)
	if !got.Reachable || got.Reason != application.ReasonNone {
		t.Fatalf("probe = %+v", got)
	}
	if path.Load() != "/api/executions" {
		t.Fatalf("path = %v", path.Load())
	}
}

func TestAnAnswerThatIsNotTheAwfServeAPIIsNotAWF(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"not found":               func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) },
		"server error":            func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"html":                    func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>hello</html>")) },
		"json, no key":            func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"hello":"world"}`)) },
		"json array":              func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) },
		"not wrapped":             func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"executions":[]}`)) },
		"body without executions": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"body":{"other":1}}`)) },
		"endless body": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"x":"` + strings.Repeat("a", 2<<20)))
		},
	}
	for label, h := range cases {
		if got := probe(t, h, time.Second); got.Reachable || got.Reason != application.ReasonNotAWF {
			t.Errorf("%s: probe = %+v", label, got)
		}
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	var followed atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followed.Store(true)
		_, _ = w.Write([]byte(`{"body":{"executions":[]}}`))
	}))
	defer other.Close()
	got := probe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/api/executions", http.StatusFound)
	}), time.Second)
	if got.Reachable || got.Reason != application.ReasonNotAWF || followed.Load() {
		t.Fatalf("probe = %+v, followed = %v", got, followed.Load())
	}
}

func TestASlowServerTimesOut(t *testing.T) {
	got := probe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}), 100*time.Millisecond)
	if got.Reachable || got.Reason != application.ReasonTimeout {
		t.Fatalf("probe = %+v", got)
	}
}

func TestAServerThatIsStoppedRefusesTheConnection(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	got := httpprobe.New(time.Second).Probe(context.Background(), address(t, url))
	if got.Reachable || got.Reason != application.ReasonRefused {
		t.Fatalf("probe = %+v", got)
	}
}

func TestAnAddressThatDoesNotResolveIsRefused(t *testing.T) {
	got := httpprobe.New(time.Second).Probe(context.Background(), address(t, "http://no-such-host.invalid:2511"))
	if got.Reachable || got.Reason != application.ReasonRefused {
		t.Fatalf("probe = %+v", got)
	}
}

func TestACancelledContextStopsTheProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if got := httpprobe.New(time.Second).Probe(ctx, address(t, srv.URL)); got.Reachable {
		t.Fatalf("probe = %+v", got)
	}
}
