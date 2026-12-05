package httpapi_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

const ingress = "dashboard.nexus.kube.home"

// newWriteGateRig serves the service of newRig through a server whose LocalWrites is local, with a fake starter and a
// fake canceller, and creates item-1.
func newWriteGateRig(t *testing.T, local func(*http.Request) bool) (*rig, *starter, *canceller) {
	t.Helper()
	r := newRig(t)
	st, c := &starter{}, &canceller{}
	r.svc.Runs, r.svc.Links, r.svc.Canceller = st, r.store.Links(), c
	server := httpapi.NewServer(r.svc, tokens{}, r.relay, slog.New(slog.NewTextHandler(r.logs, nil)))
	server.LocalWrites = local
	r.srv = httptest.NewServer(server.Handler())
	t.Cleanup(r.srv.Close)
	if status, body, _ := r.do(t, "POST", "/items", idea); status != 201 {
		t.Fatalf("creation: %d %s, want 201", status, body)
	}
	return r, st, c
}

func onWorkstation(r *http.Request) bool { return r.Host == workstation }

var launch = map[string]any{"project": "susan", "workflow": "flow-propose"}

// Spec project-items « Run writes off a loopback host need the sign-in ».
func TestWriteGate(t *testing.T) {
	t.Run("Cancellation through the ingress without the sign-in: 403 sign_in_required and the operator receives no cancellation", func(t *testing.T) {
		r, _, c := newWriteGateRig(t, onWorkstation)

		status, body := r.onHost(t, ingress, "POST", "/runs/r1/cancellation", nil)

		problemOf(t, status, body, 403, "sign_in_required")
		if got := c.received(); len(got) != 0 {
			t.Errorf("the canceller received %v, want nothing", got)
		}
	})

	t.Run("Launch through the ingress without the sign-in: 403 sign_in_required and no run is started", func(t *testing.T) {
		r, st, _ := newWriteGateRig(t, onWorkstation)

		status, body := r.onHost(t, ingress, "POST", "/items/item-1/runs", launch)

		problemOf(t, status, body, 403, "sign_in_required")
		if st.spec.Workflow != "" {
			t.Errorf("the starter received %+v, want nothing", st.spec)
		}
	})

	t.Run("Workstation: the cancellation of r1 reaches the operator", func(t *testing.T) {
		r, _, c := newWriteGateRig(t, onWorkstation)

		status, body := r.onHost(t, workstation, "POST", "/runs/r1/cancellation", nil)

		if status != 202 {
			t.Fatalf("POST /runs/r1/cancellation: %d %s, want 202", status, body)
		}
		if got := c.received(); !reflect.DeepEqual(got, []domain.RunID{"r1"}) {
			t.Errorf("the canceller received %v, want [r1]", got)
		}
	})

	t.Run("Workstation: the launch reaches the starter", func(t *testing.T) {
		r, st, _ := newWriteGateRig(t, onWorkstation)

		status, body := r.onHost(t, workstation, "POST", "/items/item-1/runs", launch)

		if status != 201 {
			t.Fatalf("POST /items/item-1/runs: %d %s, want 201", status, body)
		}
		if st.spec.Workflow != "flow-propose" {
			t.Errorf("the starter received %+v, want the workflow flow-propose", st.spec)
		}
	})

	t.Run("a read through the ingress passes: GET /items answers 200", func(t *testing.T) {
		r, _, _ := newWriteGateRig(t, onWorkstation)

		if status, body := r.onHost(t, ingress, "GET", "/items", nil); status != 200 {
			t.Fatalf("GET /items: %d %s, want 200", status, body)
		}
	})

	t.Run("Ingress behind the sign-in: with LocalWrites nil, the cancellation through the ingress reaches the operator", func(t *testing.T) {
		r, _, c := newWriteGateRig(t, nil)

		status, body := r.onHost(t, ingress, "POST", "/runs/r1/cancellation", nil)

		if status != 202 {
			t.Fatalf("POST /runs/r1/cancellation: %d %s, want 202", status, body)
		}
		if got := c.received(); !reflect.DeepEqual(got, []domain.RunID{"r1"}) {
			t.Errorf("the canceller received %v, want [r1]", got)
		}
	})
}
