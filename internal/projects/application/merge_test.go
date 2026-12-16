package application_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// fakeHeads is a BranchHeadReader that knows the heads of the branches of the project susan, and fails with errs[branch]
// for a branch listed there. asked records the branches read.
type fakeHeads struct {
	heads map[string]string
	errs  map[string]error
	asked []string
}

func (f *fakeHeads) Head(_ context.Context, project, branch string) (string, bool, error) {
	f.asked = append(f.asked, project+"/"+branch)
	if err := f.errs[branch]; err != nil {
		return "", false, err
	}
	if project != "susan" {
		return "", false, nil
	}
	sha, found := f.heads[branch]
	return sha, found, nil
}

// mergeRig holds s1, an item of susan/export-csv, with the evidence and the progress that each case sets. item is the
// item whose merge the case checks, s1 unless withItem sets another one.
type mergeRig struct {
	e       *env
	starter *fakeStarter
	heads   *fakeHeads
	item    domain.ItemID
}

var (
	evidenceBacklog    = domain.Evidence{}
	evidenceInProgress = domain.Evidence{Started: true}
	evidenceInReview   = domain.Evidence{Started: true, PROpen: true}
	evidenceDone       = domain.Evidence{Started: true, PRMerged: true}
)

func newMergeRig(t *testing.T, evidence domain.Evidence, progress application.ChangeProgress) *mergeRig {
	t.Helper()
	e, reader := newProgressEnv(t)
	reader.read = func(context.Context) (application.ChangeProgress, error) { return progress, nil }
	e.facts["s1"] = evidence
	r := &mergeRig{e: e, item: "s1", starter: &fakeStarter{}, heads: &fakeHeads{heads: map[string]string{
		"change/export-csv":       "c0ffee1",
		"docs/propose-export-csv": "d0c5000",
	}}}
	links := e.store.Links()
	e.svc.Runs, e.svc.Links, e.svc.RunItems, e.svc.MergeRecords, e.svc.BranchHeads = r.starter, links, links, links, r.heads
	return r
}

// withItem saves the item id of susan/change, with evidence, and makes it the item of the case.
func (r *mergeRig) withItem(t *testing.T, id domain.ItemID, change string, evidence domain.Evidence) {
	t.Helper()
	item, err := domain.NewItem(domain.ItemSpec{
		ID: id, Project: "susan", Change: change, Type: domain.Task, Title: string(id), Priority: domain.P2,
		Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.e.store.Items().Save(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	r.e.facts[id] = evidence
	r.item = id
}

// pastMerge links a finished merge run r0 to s1 with outcome.
func (r *mergeRig) pastMerge(t *testing.T, outcome domain.MergeOutcome) {
	t.Helper()
	ctx := context.Background()
	links := r.e.store.Links()
	if err := links.Link(ctx, "r0", "s1", "r0", domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if err := links.BeginMerge(ctx, "r0", "change/export-csv", "0ld0001", "", "", 0, domain.GateEvent{}); err != nil {
		t.Fatal(err)
	}
	if _, err := links.RecordMerge(ctx, "r0", application.MergeRecord{Outcome: outcome}, domain.GateEvent{}); err != nil {
		t.Fatal(err)
	}
}

func progressWith(done, total int, accepted, archived application.Place) application.ChangeProgress {
	return application.ChangeProgress{
		Known: true, DraftingBranch: true, Accepted: accepted, Archived: archived,
		Tasks: &application.TaskCount{Done: done, Total: total},
	}
}

// wantMerge checks that StartMerge started merge-change on branch at head, and linked the run as merge with its record.
func (r *mergeRig) wantMerge(t *testing.T, view application.RunView, err error, branch, head string) {
	t.Helper()
	ctx := context.Background()
	if err != nil {
		t.Fatalf("error %v, want a merge of %s", err, branch)
	}
	if view.Run.ID != "run-7" {
		t.Errorf("run %q, want run-7", view.Run.ID)
	}
	if len(r.starter.started) != 1 {
		t.Fatalf("starts: %+v, want one", r.starter.started)
	}
	spec := r.starter.started[0]
	if spec.Project != "susan" || spec.Workflow != "merge-change" || spec.Inputs["branch"] != branch || spec.Inputs["expected_head"] != head {
		t.Errorf("start %+v, want merge-change of susan on %s at %s", spec, branch, head)
	}
	linked, lerr := r.e.store.Links().LinksOf(ctx, r.item)
	if lerr != nil || len(linked) == 0 || linked[len(linked)-1] != (application.RunLink{Run: "run-7", Kind: domain.MergeRun}) {
		t.Errorf("links of %s: %+v (error %v), want run-7 last with kind merge", r.item, linked, lerr)
	}
	record, found, merr := r.e.store.Links().MergeOf(ctx, "run-7")
	if merr != nil || !found || record.Branch != branch || record.Head != head || record.Outcome != "" {
		t.Errorf("merge record of run-7: %+v (found %v, error %v), want %s at %s without outcome", record, found, merr, branch, head)
	}
}

// wantNothingToMerge checks a NothingToMergeError for s1 and that no run started.
func (r *mergeRig) wantNothingToMerge(t *testing.T, err error) {
	t.Helper()
	nothing, ok := errors.AsType[*application.NothingToMergeError](err)
	if !ok || nothing.Item != "s1" {
		t.Errorf("error %v, want a NothingToMergeError for s1", err)
	}
	if len(r.starter.started) != 0 {
		t.Errorf("starts: %+v, want none", r.starter.started)
	}
}

func TestStartMerge(t *testing.T) {
	ctx := context.Background()
	none, branch, main := application.PlaceNone, application.PlaceBranch, application.PlaceMain

	t.Run("a backlog item with acceptance branch merges docs/propose-export-csv at the head of the forge", func(t *testing.T) {
		r := newMergeRig(t, evidenceBacklog, progressWith(0, 12, branch, none))

		view, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantMerge(t, view, err, "docs/propose-export-csv", "d0c5000")
	})

	t.Run("an in-progress item with 12 of 12 tasks done merges change/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))

		view, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
	})

	for _, outcome := range []domain.MergeOutcome{
		domain.MergeMainMoved, domain.MergeBranchMoved, domain.MergeForgeRefused,
		domain.MergeConflict, domain.MergeTestsFailed, domain.MergeRunFailed,
	} {
		t.Run("an in-review item with 12 of 12 tasks done merges change/export-csv after a last merge "+string(outcome), func(t *testing.T) {
			r := newMergeRig(t, evidenceInReview, progressWith(12, 12, main, none))
			r.pastMerge(t, outcome)

			view, err := r.e.svc.StartMerge(ctx, "s1")

			r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
		})
	}

	t.Run("an in-review item with 12 of 12 tasks done and no merge link merges change/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, main, none))

		view, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
	})

	t.Run("an in-review item with 11 of 12 tasks done and a last merge main_moved has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(11, 12, main, none))
		r.pastMerge(t, domain.MergeMainMoved)

		_, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantNothingToMerge(t, err)
	})

	t.Run("an in-review item with 12 of 12 tasks done whose change/export-csv the forge does not list has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, main, none))
		delete(r.heads.heads, "change/export-csv")

		_, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantNothingToMerge(t, err)
	})

	t.Run("a done item with archive branch merges docs/propose-export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceDone, progressWith(12, 12, main, branch))

		view, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantMerge(t, view, err, "docs/propose-export-csv", "d0c5000")
	})

	t.Run("a done item with archive main has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceDone, progressWith(12, 12, main, main))

		_, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantNothingToMerge(t, err)
	})

	t.Run("a done item with archive branch whose docs/propose-export-csv the forge does not list has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceDone, progressWith(12, 12, main, branch))
		delete(r.heads.heads, "docs/propose-export-csv")

		_, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantNothingToMerge(t, err)
	})

	t.Run("an in-progress item of export-csv with 12 of 12 tasks done merges feat/export-csv before change/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.heads.heads["feat/export-csv"] = "fea7001"

		view, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantMerge(t, view, err, "feat/export-csv", "fea7001")
	})

	t.Run("an in-progress item of export-csv with 12 of 12 tasks done and change/export-csv alone merges change/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))

		view, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
		if !slices.Contains(r.heads.asked, "susan/feat/export-csv") {
			t.Errorf("heads read: %v, want feat/export-csv read before change/export-csv", r.heads.asked)
		}
	})

	t.Run("an in-progress item of fix-login with 12 of 12 tasks done merges fix/login", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.withItem(t, "s3", "fix-login", evidenceInProgress)
		r.heads.heads["fix/login"] = "f1x0001"

		view, err := r.e.svc.StartMerge(ctx, "s3")

		r.wantMerge(t, view, err, "fix/login", "f1x0001")
	})

	t.Run("a forge error on feat/export-csv gives a ForgeUnavailableError without reading change/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.heads.errs = map[string]error{"feat/export-csv": errors.New("forge unreachable")}

		_, err := r.e.svc.StartMerge(ctx, "s1")

		if _, ok := errors.AsType[*application.ForgeUnavailableError](err); !ok {
			t.Errorf("error %v, want a ForgeUnavailableError", err)
		}
		if !slices.Contains(r.heads.asked, "susan/feat/export-csv") || slices.Contains(r.heads.asked, "susan/change/export-csv") {
			t.Errorf("heads read: %v, want feat/export-csv and not change/export-csv", r.heads.asked)
		}
		if len(r.starter.started) != 0 {
			t.Errorf("starts: %+v, want none", r.starter.started)
		}
	})

	t.Run("an in-progress item of export-csv with 12 of 12 tasks done and neither build branch on the forge has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		delete(r.heads.heads, "change/export-csv")

		_, err := r.e.svc.StartMerge(ctx, "s1")

		r.wantNothingToMerge(t, err)
		if !slices.Contains(r.heads.asked, "susan/feat/export-csv") || !slices.Contains(r.heads.asked, "susan/change/export-csv") {
			t.Errorf("heads read: %v, want feat/export-csv and change/export-csv", r.heads.asked)
		}
	})

	t.Run("an active last run gives a RunActiveError and starts no run", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, main, none))
		r.pastMerge(t, domain.MergeMainMoved)
		r.e.svc.Activity = &fakeActivity{active: true}

		_, err := r.e.svc.StartMerge(ctx, "s1")

		active, ok := errors.AsType[*application.RunActiveError](err)
		if !ok || active.Item != "s1" || active.Run != "r0" {
			t.Errorf("error %v, want a RunActiveError for s1 and r0", err)
		}
		if len(r.starter.started) != 0 {
			t.Errorf("starts: %+v, want none", r.starter.started)
		}
	})
}

func TestLastMerge(t *testing.T) {
	ctx := context.Background()

	t.Run("the view of an item carries the record of its last merge link", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, application.PlaceMain, application.PlaceNone))
		r.pastMerge(t, domain.MergeMainMoved)
		links := r.e.store.Links()
		if err := links.Link(ctx, "r1", "s1", "r1", domain.MergeRun); err != nil {
			t.Fatal(err)
		}
		if err := links.BeginMerge(ctx, "r1", "change/export-csv", "c0ffee1", "", "", 0, domain.GateEvent{}); err != nil {
			t.Fatal(err)
		}
		if _, err := links.RecordMerge(ctx, "r1", application.MergeRecord{Outcome: domain.MergeConflict}, domain.GateEvent{}); err != nil {
			t.Fatal(err)
		}
		if err := links.Link(ctx, "r2", "s1", "r2", domain.WorkRun); err != nil {
			t.Fatal(err)
		}

		v, _, err := r.e.svc.GetItem(ctx, "s1")

		if err != nil || v.LastMerge == nil {
			t.Fatalf("last merge %+v, error %v, want the record of r1", v.LastMerge, err)
		}
		if v.LastMerge.Run != "r1" || v.LastMerge.Branch != "change/export-csv" || v.LastMerge.Outcome != domain.MergeConflict {
			t.Errorf("last merge %+v, want r1 on change/export-csv with conflict", v.LastMerge)
		}
	})

	t.Run("the view of an item without merge link carries no last merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, application.PlaceMain, application.PlaceNone))

		v, _, err := r.e.svc.GetItem(ctx, "s1")

		if err != nil || v.LastMerge != nil {
			t.Errorf("last merge %+v, error %v, want nil", v.LastMerge, err)
		}
	})
}

// stateAnswer is one answer of fakeMergeRequests.State.
type stateAnswer struct {
	merged bool
	commit string
	err    error
}

// fakeMergeRequests is a MergeRequests whose State gives states in order, the last one repeating (not merged when
// empty), whose Open gives the merge request 17, and whose MergeAt gives mergeErr or merges at the commit it receives.
// calls records each call.
type fakeMergeRequests struct {
	states   []stateAnswer
	mergeErr error
	calls    []string
}

func (f *fakeMergeRequests) State(_ context.Context, project, branch, commit string) (bool, string, error) {
	f.calls = append(f.calls, "state "+project+" "+branch+" "+commit)
	if len(f.states) == 0 {
		return false, "", nil
	}
	a := f.states[0]
	if len(f.states) > 1 {
		f.states = f.states[1:]
	}
	return a.merged, a.commit, a.err
}

func (f *fakeMergeRequests) Open(_ context.Context, project, branch string) (int, error) {
	f.calls = append(f.calls, "open "+project+" "+branch)
	return 17, nil
}

func (f *fakeMergeRequests) MergeAt(_ context.Context, project string, number int, commit string) (string, error) {
	f.calls = append(f.calls, "merge "+project+" "+strconv.Itoa(number)+" "+commit)
	if f.mergeErr != nil {
		return "", f.mergeErr
	}
	return commit, nil
}

// newFinishRig links the merge run r1 to s1, on change/export-csv at c0ffee1 without outcome, with a fake MergeRequests.
func newFinishRig(t *testing.T) (*mergeRig, *fakeMergeRequests) {
	t.Helper()
	ctx := context.Background()
	r := newMergeRig(t, evidenceInReview, progressWith(12, 12, application.PlaceMain, application.PlaceNone))
	links := r.e.store.Links()
	if err := links.Link(ctx, "r1", "s1", "r1", domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if err := links.BeginMerge(ctx, "r1", "change/export-csv", "c0ffee1", "", "", 0, domain.GateEvent{}); err != nil {
		t.Fatal(err)
	}
	port := &fakeMergeRequests{}
	r.e.svc.MergeRequests = port
	return r, port
}

// recordOf is the merge record of r1.
func (r *mergeRig) recordOf(t *testing.T) application.MergeRecord {
	t.Helper()
	record, found, err := r.e.store.Links().MergeOf(context.Background(), "r1")
	if err != nil || !found {
		t.Fatalf("merge record of r1: found %v, error %v", found, err)
	}
	return record
}

func wantCalls(t *testing.T, port *fakeMergeRequests, want ...string) {
	t.Helper()
	if !slices.Equal(port.calls, want) {
		t.Errorf("port calls %q, want %q", port.calls, want)
	}
}

func TestFinishMerge(t *testing.T) {
	ctx := context.Background()
	completed := func(push, commit string) application.MergeRunEnd {
		return application.MergeRunEnd{State: "completed", PushStatus: push, PushCommit: commit}
	}

	t.Run("a completed run that pushed m1 merges at m1 and records merged", func(t *testing.T) {
		r, port := newFinishRig(t)

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port, "state susan change/export-csv m1", "open susan change/export-csv", "merge susan 17 m1")
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.PullRequest != 17 || got.Commit != "m1" {
			t.Errorf("record %+v, want merged by 17 at m1", got)
		}
	})

	t.Run("a completed run with push unchanged merges at the recorded head", func(t *testing.T) {
		r, port := newFinishRig(t)

		err := r.e.svc.FinishMerge(ctx, "r1", completed("unchanged", ""))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port, "state susan change/export-csv c0ffee1", "open susan change/export-csv", "merge susan 17 c0ffee1")
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.Commit != "c0ffee1" {
			t.Errorf("record %+v, want merged at c0ffee1", got)
		}
	})

	t.Run("a tested commit already on the default branch records merged with no Open", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.states = []stateAnswer{{merged: true, commit: "m1"}}

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port, "state susan change/export-csv m1")
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.PullRequest != 0 || got.Commit != "m1" {
			t.Errorf("record %+v, want merged at m1 without pull request", got)
		}
	})

	for _, tc := range []struct {
		name    string
		err     error
		outcome domain.MergeOutcome
		status  int
	}{
		{"a MainMovedError from MergeAt records main_moved", &application.MainMovedError{}, domain.MergeMainMoved, 0},
		{"a BranchMovedError from MergeAt records branch_moved", &application.BranchMovedError{}, domain.MergeBranchMoved, 0},
		{"a MergeRefusedError forge_refused 405 from MergeAt records forge_refused with 405",
			&application.MergeRefusedError{Code: "forge_refused", Status: 405}, domain.MergeForgeRefused, 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, port := newFinishRig(t)
			port.mergeErr = tc.err

			err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

			if err != nil {
				t.Fatalf("error %v, want none", err)
			}
			wantCalls(t, port, "state susan change/export-csv m1", "open susan change/export-csv", "merge susan 17 m1",
				"state susan change/export-csv m1")
			if got := r.recordOf(t); got.Outcome != tc.outcome || got.ForgeStatus != tc.status {
				t.Errorf("record %+v, want %s with forge status %d", got, tc.outcome, tc.status)
			}
		})
	}

	for step, outcome := range map[string]domain.MergeOutcome{
		"head": domain.MergeBranchMoved, "merge": domain.MergeConflict, "test": domain.MergeTestsFailed,
	} {
		t.Run("a failed step "+step+" records "+string(outcome)+" with no port call", func(t *testing.T) {
			r, port := newFinishRig(t)

			err := r.e.svc.FinishMerge(ctx, "r1", application.MergeRunEnd{State: "failed", FailedStep: step})

			if err != nil {
				t.Fatalf("error %v, want none", err)
			}
			wantCalls(t, port)
			if got := r.recordOf(t); got.Outcome != outcome {
				t.Errorf("record %+v, want %s", got, outcome)
			}
		})
	}

	t.Run("a completed run with push unchanged and a failed step test records tests_failed with no port call", func(t *testing.T) {
		r, port := newFinishRig(t)
		end := completed("unchanged", "")
		end.FailedStep = "test"

		err := r.e.svc.FinishMerge(ctx, "r1", end)

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port)
		if got := r.recordOf(t); got.Outcome != domain.MergeTestsFailed {
			t.Errorf("record %+v, want tests_failed", got)
		}
	})

	t.Run("a refused MergeAt while the second State reads merged records merged", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.states = []stateAnswer{{}, {merged: true, commit: "m1"}}
		port.mergeErr = &application.MainMovedError{}

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.Commit != "m1" {
			t.Errorf("record %+v, want merged at m1", got)
		}
	})

	t.Run("a push default_branch records run_failed with no port call", func(t *testing.T) {
		r, port := newFinishRig(t)

		err := r.e.svc.FinishMerge(ctx, "r1", completed("default_branch", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port)
		if got := r.recordOf(t); got.Outcome != domain.MergeRunFailed {
			t.Errorf("record %+v, want run_failed", got)
		}
	})

	t.Run("a MergePendingError from MergeAt records nothing and returns the error", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.mergeErr = &application.MergePendingError{Project: "susan", Number: 17}

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if _, ok := errors.AsType[*application.MergePendingError](err); !ok {
			t.Errorf("error %v, want a MergePendingError", err)
		}
		if got := r.recordOf(t); got.Outcome != "" {
			t.Errorf("record %+v, want no outcome", got)
		}
	})

	t.Run("an OperatorUnreachableError records nothing and returns the error", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.states = []stateAnswer{{err: &application.OperatorUnreachableError{Run: "r1"}}}

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if _, ok := errors.AsType[*application.OperatorUnreachableError](err); !ok {
			t.Errorf("error %v, want an OperatorUnreachableError", err)
		}
		if got := r.recordOf(t); got.Outcome != "" {
			t.Errorf("record %+v, want no outcome", got)
		}
	})
}
