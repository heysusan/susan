package httpapi_test

import (
	"context"
	"io"
	"reflect"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// activity is a fake RunActivity: it records the runs it is asked about and answers active, or err.
type activity struct {
	mu     sync.Mutex
	asked  []domain.RunID
	active bool
	err    error
}

func (a *activity) Active(_ context.Context, run domain.RunID) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, run)
	return a.active, a.err
}

// newRunActiveRig serves the handler of newRig with a recording operator and the fake activity, and creates item-1,
// which newRig links to run-1 then run-2, so run-2 is its last run.
func newRunActiveRig(t *testing.T, act *activity) (*rig, *operator) {
	t.Helper()
	r := newRig(t)
	op := &operator{}
	r.svc.Runs, r.svc.Links, r.svc.Activity = op, r.store.Links(), act
	if status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1"}); status != 201 {
		t.Fatalf("creation: %d %s, want 201", status, body)
	}
	return r, op
}

func (o *operator) startedSpecs() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.specs)
}

// Spec project-items « One active run per item ».
func TestStartRunActiveAnswers(t *testing.T) {
	launch := map[string]any{"project": "susan", "workflow": "openspec-tdd/flow-apply"}

	t.Run("Second launch while a run is active: 409 run_active and no start", func(t *testing.T) {
		act := &activity{active: true}
		r, op := newRunActiveRig(t, act)

		status, body, _ := r.do(t, "POST", "/items/item-1/runs", launch)

		problemOf(t, status, body, 409, "run_active")
		if n := op.startedSpecs(); n != 0 {
			t.Errorf("the operator received %d runs, want none", n)
		}
		if !reflect.DeepEqual(act.asked, []domain.RunID{"run-2"}) {
			t.Errorf("the activity was asked about %v, want the last run [run-2]", act.asked)
		}
	})

	t.Run("Operator unreachable at the launch: 502 operator_unreachable and no start", func(t *testing.T) {
		r, op := newRunActiveRig(t, &activity{err: io.ErrUnexpectedEOF})

		status, body, _ := r.do(t, "POST", "/items/item-1/runs", launch)

		problemOf(t, status, body, 502, "operator_unreachable")
		if n := op.startedSpecs(); n != 0 {
			t.Errorf("the operator received %d runs, want none", n)
		}
	})

	t.Run("Launch after the end of the run: 201 and the run is started", func(t *testing.T) {
		r, op := newRunActiveRig(t, &activity{active: false})

		status, body, _ := r.do(t, "POST", "/items/item-1/runs", launch)

		if status != 201 {
			t.Fatalf("POST /items/item-1/runs: %d %s, want 201", status, body)
		}
		if n := op.startedSpecs(); n != 1 {
			t.Errorf("the operator received %d runs, want 1", n)
		}
	})
}
