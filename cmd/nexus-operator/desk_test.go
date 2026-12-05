package main

import (
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
)

func TestWithoutADashboardAddressTheOperatorHasNoDestinationForRequests(t *testing.T) {
	tokens, _ := application.NewRunTokens(make([]byte, 32))

	parts := desk("", tokens)

	// A nil pointer in an interface would not be nil for the operator, which would call it.
	if parts.Requests != nil || parts.States != nil || parts.Reports != nil {
		t.Errorf("got %+v, want no destination", parts)
	}
}

func TestTheDashboardAddressGetsTheBasePathOfItsAPI(t *testing.T) {
	tokens, _ := application.NewRunTokens(make([]byte, 32))

	for _, address := range []string{"http://nexus-dashboard.nexus-system.svc:8090", "http://nexus-dashboard.nexus-system.svc:8090/"} {
		parts := desk(address, tokens)
		if parts.Requests == nil || parts.States == nil || parts.Reports == nil {
			t.Fatalf("%q: got %+v, want the three destinations", address, parts)
		}
		if got := parts.client.URL; got != "http://nexus-dashboard.nexus-system.svc:8090/api" {
			t.Errorf("%q: the client calls %q", address, got)
		}
	}
}
