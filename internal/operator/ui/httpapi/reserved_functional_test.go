package httpapi_test

import (
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// A run whose pod requested 1 000 millicores and 2 GiB, finished since.
func reservedRun(t *testing.T, id string) *domain.Run {
	t.Helper()
	run := queuedRun(t, id)
	must(t, run.Admit(at(5)))
	must(t, run.Reserve(domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}))
	must(t, run.Hello(at(70)))
	must(t, run.Finish(domain.Outcome{ExitCode: 0}, at(2400)))
	return run
}

// Spec usage-collection, « Resources reserved by a run ».
func TestRunReadCarriesTheReservation(t *testing.T) {
	t.Run("run on Kubernetes returns its reservation after the end", func(t *testing.T) {
		r := newRig(t)
		r.op.details["r1"] = detail(reservedRun(t, "r1"), 0, knownUsage)

		got := decode(t, r.do("GET", "/v1/runs/r1", ""))

		want := map[string]any{"cpu_millicores": float64(1000), "memory_bytes": float64(2147483648)}
		if !reflect.DeepEqual(got["reserved"], want) {
			t.Errorf("got reserved %#v, want %#v", got["reserved"], want)
		}
	})

	t.Run("run on Docker returns a null reservation", func(t *testing.T) {
		r := newRig(t)
		r.op.details["r2"] = detail(failedRun(t, "r2"), 0, knownUsage)

		got := decode(t, r.do("GET", "/v1/runs/r2", ""))

		reserved, present := got["reserved"]
		if !present || reserved != nil {
			t.Errorf("got reserved %#v (present: %v), want null", reserved, present)
		}
	})
}
