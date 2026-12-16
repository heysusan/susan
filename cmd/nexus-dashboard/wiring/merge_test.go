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

// sweepForge is a MergeRequests whose State reads merged once a MergeAt merged the commit, whose Open gives the merge
// request 17, and whose MergeAt gives mergeErr, merges the first call, and answers MainMovedError to a later one at a
// merged commit. When overlap is set, each MergeAt waits until two calls arrived, or one second.
type sweepForge struct {
	mu       sync.Mutex
	merged   map[string]bool
	mergeAts int
	mergeErr error
	overlap  *sync.WaitGroup
}

func (f *sweepForge) State(_ context.Context, _, _, commit string) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.merged[commit] {
		return true, commit, nil
	}
	return false, "", nil
}

func (f *sweepForge) Open(context.Context, string, string) (int, error) { return 17, nil }

func (f *sweepForge) MergeAt(_ context.Context, _ string, _ int, commit string) (string, error) {
	f.mu.Lock()
	f.mergeAts++
	f.mu.Unlock()
	if f.overlap != nil {
		f.overlap.Done()
		waited := make(chan struct{})
		go func() { f.overlap.Wait(); close(waited) }()
		select {
		case <-waited:
		case <-time.After(time.Second):
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mergeErr != nil {
		return "", f.mergeErr
	}
	if f.merged[commit] {
		return "", &projapp.MainMovedError{}
	}
	f.merged[commit] = true
	return commit, nil
}

func (f *sweepForge) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mergeAts
}

// sweepGate is a GateReader that reads change/export-csv at m1 and no tooling path.
type sweepGate struct{}

func (sweepGate) DefaultHead(context.Context, string) (string, string, error) {
	return "main", "ba5e002", nil
}
func (sweepGate) Head(context.Context, string, string) (string, bool, error) { return "m1", true, nil }
func (sweepGate) Tooling(context.Context, string, string, string) ([]string, error) {
	return nil, nil
}

// sweepStarter is a RunStarter that counts the runs it starts.
type sweepStarter struct {
	mu     sync.Mutex
	starts int
}

func (s *sweepStarter) Start(context.Context, projapp.StartSpec) (projapp.OperatorRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	return projapp.OperatorRun{ID: projdomain.RunID("v" + string(rune('0'+s.starts)))}, nil
}

func (s *sweepStarter) Cancel(context.Context, projdomain.RunID) error { return nil }

func (s *sweepStarter) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

// sweepRig is a sweep over the real service, with item-1 of heysusan/susan-dev (project susan) and its merge run r1 on
// change/export-csv, verified at m1.
type sweepRig struct {
	store   *memory.Store
	forge   *sweepForge
	starter *sweepStarter
	follow  *wiring.MergeFollowUp
}

func newSweepRig(t *testing.T) *sweepRig {
	t.Helper()
	ctx := context.Background()
	store := memory.New()
	item, err := projdomain.NewItem(projdomain.ItemSpec{
		ID: "item-1", Project: "heysusan/susan-dev", Change: "export-csv", Type: projdomain.Task, Title: "item-1",
		Priority: projdomain.P2, Creator: projdomain.Creator{Kind: projdomain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Items().Save(ctx, item); err != nil {
		t.Fatal(err)
	}
	links := store.Links()
	if err := links.Link(ctx, "r1", "item-1", "r1", projdomain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if err := links.BeginMerge(ctx, "r1", "change/export-csv", "c0ffee1", "ba5e001", "img", 0, projdomain.GateEvent{}); err != nil {
		t.Fatal(err)
	}
	if recorded, err := links.RecordMerge(ctx, "r1", projapp.MergeRecord{Outcome: projdomain.MergeVerified, Commit: "m1"}, projdomain.GateEvent{}); err != nil || !recorded {
		t.Fatalf("record verified: recorded %v, error %v", recorded, err)
	}
	forge, starter := &sweepForge{merged: map[string]bool{}}, &sweepStarter{}
	svc := &projapp.Service{
		Items: store.Items(), Links: links, RunItems: links, MergeRecords: links, MergeRequests: forge,
		GateEvents: links, GateReader: sweepGate{}, Runs: starter, BranchHeads: sweepGate{},
		ProjectName: func(ref string) string {
			if ref == "heysusan/susan-dev" {
				return "susan"
			}
			return ref
		},
		Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler),
	}
	op := newOp()
	op.runs["r1"] = wiring.RunInfo{ID: "r1", Project: "susan", Workflow: "merge-change", State: "completed",
		Push: wiring.Push{Status: "pushed", Commit: "m1"}}
	return &sweepRig{store: store, forge: forge, starter: starter,
		follow: &wiring.MergeFollowUp{Merges: links, Op: op, Finish: svc, Log: slog.New(slog.DiscardHandler)}}
}

func (r *sweepRig) outcome(t *testing.T) projdomain.MergeOutcome {
	t.Helper()
	record, _, err := r.store.Links().MergeOf(context.Background(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	return record.Outcome
}

func (r *sweepRig) count(t *testing.T, stream string, kind projdomain.GateEventType) int {
	t.Helper()
	events, err := r.store.Links().Stream(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Type == kind {
			n++
		}
	}
	return n
}

// Spec branch-merge, requirements "Merge follow-up resumed after a restart" and "Advance of a verified commit" (design
// D4 and D5).
func TestMergeSweepAdvances(t *testing.T) {
	ctx := context.Background()

	t.Run("a verified link left by an unreachable forge gets one advance per sweep", func(t *testing.T) {
		r := newSweepRig(t)
		r.forge.mergeErr = &projapp.ForgeUnavailableError{}

		r.follow.Sweep(ctx)
		r.follow.Sweep(ctx)

		if r.forge.calls() != 2 || r.outcome(t) != projdomain.MergeVerified {
			t.Errorf("after two sweeps: %d MergeAt and outcome %q, want 2 and verified", r.forge.calls(), r.outcome(t))
		}
	})

	t.Run("restart between the verification and the advance: the sweep merges at m1 once", func(t *testing.T) {
		r := newSweepRig(t)

		r.follow.Sweep(ctx)
		r.follow.Sweep(ctx)

		if r.forge.calls() != 1 || r.outcome(t) != projdomain.MergeMerged {
			t.Errorf("after two sweeps: %d MergeAt and outcome %q, want 1 and merged", r.forge.calls(), r.outcome(t))
		}
	})

	t.Run("two overlapping sweeps on one verified link leave one merged, one main_advanced and no new run", func(t *testing.T) {
		r := newSweepRig(t)
		r.forge.overlap = &sync.WaitGroup{}
		r.forge.overlap.Add(2)

		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { r.follow.Sweep(ctx) })
		}
		wg.Wait()

		if r.outcome(t) != projdomain.MergeMerged {
			t.Errorf("outcome = %q, want merged", r.outcome(t))
		}
		if n := r.count(t, "gate:susan/export-csv", projdomain.MainAdvanced); n != 1 {
			t.Errorf("main_advanced events = %d, want 1", n)
		}
		if r.starter.count() != 0 {
			t.Errorf("runs started = %d, want none", r.starter.count())
		}
	})

	t.Run("the main_advanced of an item of heysusan/susan-dev goes to gate:susan/export-csv", func(t *testing.T) {
		r := newSweepRig(t)

		r.follow.Sweep(ctx)

		if n := r.count(t, "gate:susan/export-csv", projdomain.MainAdvanced); n != 1 {
			t.Errorf("main_advanced events in gate:susan/export-csv = %d, want 1", n)
		}
		if n := r.count(t, "gate:heysusan/susan-dev/export-csv", projdomain.MainAdvanced); n != 0 {
			t.Errorf("main_advanced events in gate:heysusan/susan-dev/export-csv = %d, want none", n)
		}
	})
}
