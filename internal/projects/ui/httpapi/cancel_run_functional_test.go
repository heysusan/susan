package httpapi_test

import (
	"context"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// canceller is a fake RunCanceller: it records the runs it receives and returns err.
type canceller struct {
	mu   sync.Mutex
	runs []domain.RunID
	err  error
}

func (c *canceller) CancelRun(_ context.Context, run domain.RunID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs = append(c.runs, run)
	return c.err
}

func (c *canceller) received() []domain.RunID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]domain.RunID(nil), c.runs...)
}

func newCancelRig(t *testing.T, err error) (*rig, *canceller) {
	t.Helper()
	r := newRig(t)
	c := &canceller{err: err}
	r.svc.Canceller = c
	return r, c
}

// Spec dashboard-api « Cancellation of a run ».
func TestCancelRunAnswers(t *testing.T) {
	t.Run("Running run: 202, the operator receives r1, the log carries r1 and the connection address", func(t *testing.T) {
		r, c := newCancelRig(t, nil)

		status, body, _ := r.do(t, "POST", "/runs/r1/cancellation", nil, "X-Forwarded-For", "203.0.113.9")

		if status != 202 {
			t.Fatalf("POST /runs/r1/cancellation: %d %s, want 202", status, body)
		}
		if got := c.received(); !reflect.DeepEqual(got, []domain.RunID{"r1"}) {
			t.Errorf("the canceller received %v, want [r1]", got)
		}
		logs := r.logs.String()
		if !strings.Contains(logs, "r1") || !strings.Contains(logs, "127.0.0.1") {
			t.Errorf("the log does not carry the run and the connection address: %s", logs)
		}
		if strings.Contains(logs, "203.0.113.9") {
			t.Errorf("the log carries the X-Forwarded-For address: %s", logs)
		}
	})

	for _, c := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"Run unknown to the operator: 404 run_not_found", &application.RunNotFoundError{Run: "r9", Err: io.EOF}, 404, "run_not_found"},
		{"Run already ended: 409 run_finished", &application.RunFinishedError{Run: "r9", Err: io.EOF}, 409, "run_finished"},
		{"Operator down: 502 operator_unreachable", &application.OperatorUnreachableError{Run: "r9", Err: io.EOF}, 502, "operator_unreachable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := newCancelRig(t, c.err)

			status, body, _ := r.do(t, "POST", "/runs/r9/cancellation", nil)

			problemOf(t, status, body, c.status, c.code)
		})
	}
}

// Spec project-items « Cross-site write answered 403 », scenario « Cancellation from another site ».
func TestCancelRunCrossSite(t *testing.T) {
	t.Run("Cancellation from another site: 403 cross_site_request and the operator receives nothing", func(t *testing.T) {
		r, c := newCancelRig(t, nil)

		status, body := r.onHost(t, workstation, "POST", "/runs/r1/cancellation", nil, "Sec-Fetch-Site", "cross-site")

		problemOf(t, status, body, 403, "cross_site_request")
		if got := c.received(); len(got) != 0 {
			t.Errorf("the canceller received %v after a cross-site request, want nothing", got)
		}
	})

	t.Run("a same-origin cancellation from the dashboard page answers 202", func(t *testing.T) {
		r, c := newCancelRig(t, nil)

		status, body := r.onHost(t, workstation, "POST", "/runs/r1/cancellation", nil, "Origin", "http://"+workstation)

		if status != 202 {
			t.Fatalf("POST /runs/r1/cancellation: %d %s, want 202", status, body)
		}
		if got := c.received(); !reflect.DeepEqual(got, []domain.RunID{"r1"}) {
			t.Errorf("the canceller received %v, want [r1]", got)
		}
	})
}
