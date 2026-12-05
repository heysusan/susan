package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/susancli/domain"
)

func TestEndpointAcceptsHTTPS(t *testing.T) {
	for _, raw := range []string{"https://operator.example.test", "https://operator.example.test:8443/", "https://10.0.0.5"} {
		if _, err := domain.NewEndpoint(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestEndpointAcceptsClearTextOnLoopback(t *testing.T) {
	for _, raw := range []string{"http://localhost:8443", "http://LOCALHOST:8443", "http://127.0.0.1:8443", "http://127.1.2.3", "http://[::1]:8443"} {
		if _, err := domain.NewEndpoint(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestEndpointRefusesClearTextOffLoopback(t *testing.T) {
	for _, raw := range []string{"http://operator.example.test", "http://10.0.0.5:8443", "http://localhost.example.test"} {
		_, err := domain.NewEndpoint(raw)
		var insecure *domain.InsecureEndpointError
		if !errors.As(err, &insecure) {
			t.Fatalf("%s: got %v, want InsecureEndpointError", raw, err)
		}
	}
}

func TestEndpointRefusesWhatIsNotAnHTTPAddress(t *testing.T) {
	for _, raw := range []string{"", "operator.example.test", "ftp://operator.example.test", "https://", "://x"} {
		_, err := domain.NewEndpoint(raw)
		var invalid *domain.InvalidEndpointError
		if !errors.As(err, &invalid) {
			t.Fatalf("%q: got %v, want InvalidEndpointError", raw, err)
		}
	}
}

// A secret may sit in the address (user:password@host): no error text carries it.
func TestEndpointErrorsNeverCarryCredentials(t *testing.T) {
	_, err := domain.NewEndpoint("http://admin:s3cret@operator.example.test")
	var insecure *domain.InsecureEndpointError
	if !errors.As(err, &insecure) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "s3cret") || strings.Contains(insecure.Host, "s3cret") {
		t.Fatalf("credentials leaked: %q %q", err.Error(), insecure.Host)
	}
	if insecure.Host != "operator.example.test" {
		t.Fatalf("host = %q", insecure.Host)
	}
}

func TestEndpointJoinsPaths(t *testing.T) {
	e, err := domain.NewEndpoint("https://operator.example.test/base/")
	if err != nil {
		t.Fatal(err)
	}
	if got := e.URL("/v1/runs"); got != "https://operator.example.test/base/v1/runs" {
		t.Fatalf("got %s", got)
	}
}

// The access token travels in SUSAN_TOKEN only: an address holding credentials would send them as Basic auth.
func TestEndpointRefusesCredentials(t *testing.T) {
	for _, raw := range []string{"https://admin:s3cret@operator.example.test", "https://admin@operator.example.test"} {
		_, err := domain.NewEndpoint(raw)
		var invalid *domain.InvalidEndpointError
		if !errors.As(err, &invalid) {
			t.Fatalf("%s: got %v, want InvalidEndpointError", raw, err)
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Fatalf("credentials leaked: %q", err.Error())
		}
	}
}

// A query or a fragment would end up in the middle of every joined path.
func TestEndpointRefusesQueryAndFragment(t *testing.T) {
	for _, raw := range []string{"https://operator.example.test?x=1", "https://operator.example.test/base?x=1", "https://operator.example.test/#top", "https://operator.example.test?"} {
		_, err := domain.NewEndpoint(raw)
		var invalid *domain.InvalidEndpointError
		if !errors.As(err, &invalid) {
			t.Fatalf("%s: got %v, want InvalidEndpointError", raw, err)
		}
	}
}
