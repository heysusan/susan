package application_test

import (
	"context"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// ReservationUnavailableError is what fakeReserver answers when it is told to fail.
type ReservationUnavailableError struct{}

func (*ReservationUnavailableError) Error() string { return "reservation unavailable" }

// fakeReserver answers a fixed reservation, or err when set, and keeps the specs it received.
type fakeReserver struct {
	mu     sync.Mutex
	answer domain.Reservation
	err    error
	asked  []application.StartSpec
}

func (f *fakeReserver) Reservation(spec application.StartSpec) (domain.Reservation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, spec)
	if f.err != nil {
		return domain.Reservation{}, f.err
	}
	return f.answer, nil
}

// newReservingRig builds an operator whose repository hands out copies, so that only what Save received is read back.
// A nil reserver leaves Deps.Reserver unset.
func newReservingRig(reserver *fakeReserver) *rig {
	r := newRig(2, 2)
	deps := application.Deps{Runs: &copyingRepo{inner: r.repo}, Projects: fakeProjects{"p": true}, Executor: r.exec, Vault: r.vault,
		Usage: r.usage, Channel: r.channel, IDs: &seqIDs{}, Clock: r.clock.Now}
	if reserver != nil {
		deps.Reserver = reserver
	}
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.NewJSONHandler(r.logs, nil)),
	}, deps)
	return r
}

func (r *rig) saved(t *testing.T, id domain.RunID) *domain.Run {
	t.Helper()
	run, ok, err := r.repo.Find(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("run %s not saved: %v", id, err)
	}
	return run
}

func TestStartRecordsTheReservation(t *testing.T) {
	reserver := &fakeReserver{answer: domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}}
	r := newReservingRig(reserver)

	id := r.request(t, "p").Run.ID()

	got := r.saved(t, id).Reserved()
	if got == nil || *got != (domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}) {
		t.Fatalf("saved reservation = %v, want {1000 2147483648}", got)
	}
	if len(reserver.asked) != 1 || len(r.exec.started) != 1 {
		t.Fatalf("reserver asked %d times, executor started %d times, want 1 and 1", len(reserver.asked), len(r.exec.started))
	}
	if !reflect.DeepEqual(reserver.asked[0], r.exec.started[0]) {
		t.Fatalf("reserver received %+v, executor received %+v", reserver.asked[0], r.exec.started[0])
	}
}

func TestStartWithoutReserverRecordsNothing(t *testing.T) {
	r := newReservingRig(nil)

	id := r.request(t, "p").Run.ID()

	if got := r.saved(t, id).Reserved(); got != nil {
		t.Fatalf("saved reservation = %v, want nil", got)
	}
	if ids := r.exec.startedIDs(); len(ids) != 1 || ids[0] != id {
		t.Fatalf("executor started %v, want [%s]", ids, id)
	}
}

func TestReservationFailureIsLoggedAndTheRunGoesOn(t *testing.T) {
	r := newReservingRig(&fakeReserver{err: &ReservationUnavailableError{}})

	id := r.request(t, "p").Run.ID()

	run := r.saved(t, id)
	if got := run.Reserved(); got != nil {
		t.Fatalf("saved reservation = %v, want nil", got)
	}
	if run.State() != domain.Starting {
		t.Fatalf("state = %v, want %v", run.State(), domain.Starting)
	}
	if ids := r.exec.startedIDs(); len(ids) != 1 || ids[0] != id {
		t.Fatalf("executor started %v, want [%s]", ids, id)
	}
	logs := r.logs.String()
	if !strings.Contains(logs, "reservation not computed") || !strings.Contains(logs, "reservation unavailable") {
		t.Fatalf("no warning for the failed reservation in the logs:\n%s", logs)
	}
}
