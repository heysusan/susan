package wiring_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
	runsdomain "github.com/gplanchat/susan/internal/runs/domain"
)

type finishCall struct {
	run projdomain.RunID
	end projapp.MergeRunEnd
}

// fakeFinisher records each FinishMerge call and, when record is set, writes a merged outcome as the service does.
// When release is set, each call waits for it to close.
type fakeFinisher struct {
	mu      sync.Mutex
	calls   []finishCall
	done    chan finishCall
	release chan struct{}
	record  projapp.MergeRecords
}

func newFinisher() *fakeFinisher { return &fakeFinisher{done: make(chan finishCall, 8)} }

func (f *fakeFinisher) FinishMerge(ctx context.Context, run projdomain.RunID, end projapp.MergeRunEnd) error {
	if f.release != nil {
		<-f.release
	}
	if f.record != nil {
		if _, err := f.record.RecordMerge(ctx, run, projapp.MergeRecord{Outcome: projdomain.MergeMerged, Commit: end.PushCommit}, projdomain.GateEvent{}); err != nil {
			return err
		}
	}
	call := finishCall{run, end}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	f.done <- call
	return nil
}

func (f *fakeFinisher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// waitCall waits for the next FinishMerge call, or fails the test after one second.
func (f *fakeFinisher) waitCall(t *testing.T) finishCall {
	t.Helper()
	select {
	case call := <-f.done:
		return call
	case <-time.After(time.Second):
		t.Fatal("FinishMerge was not called within 1 s")
		return finishCall{}
	}
}

type batchRecorder struct {
	mu      sync.Mutex
	batches [][]runsdomain.Event
}

func (p *batchRecorder) Publish(_ context.Context, events []runsdomain.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.batches = append(p.batches, events)
	return nil
}

func (p *batchRecorder) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.batches)
}

// linkRun links run to item-1 with kind; a merge link also gets its record, at the head h1 of change/export-csv.
func linkRun(t *testing.T, store *memory.Store, run projdomain.RunID, kind projdomain.RunKind) {
	t.Helper()
	ctx := context.Background()
	if err := store.Links().Link(ctx, run, "item-1", run, kind); err != nil {
		t.Fatal(err)
	}
	if kind == projdomain.MergeRun {
		if err := store.Links().BeginMerge(ctx, run, "change/export-csv", "h1", "", "", 0, projdomain.GateEvent{}); err != nil {
			t.Fatal(err)
		}
	}
}

func finishedBatch(run string) []runsdomain.Event {
	return []runsdomain.Event{runsdomain.RunFinished{RunID: runsdomain.RunID(run), Status: runsdomain.RunCompleted, At: now}}
}

// Spec branch-merge, requirement "Merge follow-up in the dashboard" (design D5).
func TestMergeFollowUp(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*memory.Store, *fakeOp, *fakeFinisher, *batchRecorder, *wiring.MergeFollowUp) {
		store, op, finisher, next := memory.New(), newOp(), newFinisher(), &batchRecorder{}
		return store, op, finisher, next, &wiring.MergeFollowUp{
			Next: next, Merges: store.Links(), Op: op, Finish: finisher, Log: slog.New(slog.DiscardHandler),
		}
	}

	t.Run("a finished merge run reaches FinishMerge with the push and the failed step of the operator run", func(t *testing.T) {
		store, op, finisher, _, follow := setup(t)
		linkRun(t, store, "r1", projdomain.MergeRun)
		op.runs["r1"] = wiring.RunInfo{ID: "r1", Project: "p", Workflow: "merge-change", State: "failed",
			Push: wiring.Push{Status: "pushed", Commit: "m1"}, FailedStep: "test"}

		if err := follow.Publish(ctx, finishedBatch("r1")); err != nil {
			t.Fatalf("Publish err = %v", err)
		}

		call := finisher.waitCall(t)
		want := finishCall{"r1", projapp.MergeRunEnd{State: "failed", PushStatus: "pushed", PushCommit: "m1", FailedStep: "test"}}
		if call != want {
			t.Errorf("FinishMerge got %+v, want %+v", call, want)
		}
	})

	t.Run("a finished work run does not reach FinishMerge", func(t *testing.T) {
		store, op, finisher, next, follow := setup(t)
		linkRun(t, store, "r1", projdomain.WorkRun)
		op.add("r1", "p", "apply-change", "completed")

		if err := follow.Publish(ctx, finishedBatch("r1")); err != nil {
			t.Fatalf("Publish err = %v", err)
		}

		select {
		case call := <-finisher.done:
			t.Errorf("FinishMerge got %+v, want no call for a work run", call)
		case <-time.After(100 * time.Millisecond):
		}
		if next.count() != 1 {
			t.Errorf("next publisher received %d batches, want 1", next.count())
		}
	})

	t.Run("the batch reaches Next before the follow-up ends", func(t *testing.T) {
		store, op, finisher, next, follow := setup(t)
		finisher.release = make(chan struct{})
		linkRun(t, store, "r1", projdomain.MergeRun)
		op.add("r1", "p", "merge-change", "completed")
		batch := finishedBatch("r1")

		if err := follow.Publish(ctx, batch); err != nil {
			t.Fatalf("Publish err = %v", err)
		}

		if next.count() != 1 || finisher.count() != 0 {
			t.Errorf("after Publish: %d batches passed on and %d follow-ups ended, want 1 and 0", next.count(), finisher.count())
		}
		close(finisher.release)
		finisher.waitCall(t)
	})
}

// Spec branch-merge, requirement "Merge follow-up resumed after a restart" (design D5).
func TestMergeSweep(t *testing.T) {
	ctx := context.Background()
	store, op, finisher := memory.New(), newOp(), newFinisher()
	finisher.record = store.Links()
	linkRun(t, store, "r1", projdomain.MergeRun)
	linkRun(t, store, "r2", projdomain.MergeRun)
	op.runs["r1"] = wiring.RunInfo{ID: "r1", Project: "p", Workflow: "merge-change", State: "completed",
		Push: wiring.Push{Status: "pushed", Commit: "m1"}}
	op.add("r2", "p", "merge-change", "running")
	follow := &wiring.MergeFollowUp{Merges: store.Links(), Op: op, Finish: finisher, Log: slog.New(slog.DiscardHandler)}

	follow.Sweep(ctx)

	t.Run("a pending record whose run is completed is merged once", func(t *testing.T) {
		want := []finishCall{{"r1", projapp.MergeRunEnd{State: "completed", PushStatus: "pushed", PushCommit: "m1"}}}
		if len(finisher.calls) != 1 || finisher.calls[0] != want[0] {
			t.Errorf("FinishMerge calls = %+v, want %+v", finisher.calls, want)
		}
	})

	t.Run("a pending record whose run is running is left", func(t *testing.T) {
		if r, _, _ := store.Links().MergeOf(ctx, "r2"); r.Outcome != "" {
			t.Errorf("outcome of r2 = %q, want none", r.Outcome)
		}
		for _, call := range finisher.calls {
			if call.run == "r2" {
				t.Errorf("FinishMerge was called for the running run r2")
			}
		}
	})

	t.Run("a second sweep after a record makes no port call", func(t *testing.T) {
		reads, calls := len(op.reads), finisher.count()
		if _, err := store.Links().RecordMerge(ctx, "r2", projapp.MergeRecord{Outcome: projdomain.MergeRunFailed}, projdomain.GateEvent{}); err != nil {
			t.Fatal(err)
		}

		follow.Sweep(ctx)

		if len(op.reads) != reads || finisher.count() != calls {
			t.Errorf("second sweep made %d operator reads and %d FinishMerge calls, want none", len(op.reads)-reads, finisher.count()-calls)
		}
	})
}
