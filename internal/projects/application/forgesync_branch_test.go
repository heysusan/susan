package application_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// branchForge is a scriptedForge that also reads the branches of o/r: their heads and how many commits each has that main
// does not hold. compares counts the comparisons it served.
type branchForge struct {
	*scriptedForge
	bmu        sync.Mutex
	heads      map[string]string
	ahead      map[string]int
	compares   int
	compareErr error
	failing    map[string]bool // branches whose comparison fails
}

func (f *branchForge) Branches(context.Context, string) (application.BranchHeads, error) {
	f.bmu.Lock()
	defer f.bmu.Unlock()
	heads := map[string]string{}
	for b, sha := range f.heads {
		heads[b] = sha
	}
	return application.BranchHeads{Default: "main", Heads: heads}, nil
}

func (f *branchForge) Ahead(_ context.Context, _, base, head string) (int, error) {
	f.bmu.Lock()
	defer f.bmu.Unlock()
	f.compares++
	if f.compareErr != nil {
		return 0, f.compareErr
	}
	if f.failing[head] {
		return 0, errors.New("compare refused")
	}
	return f.ahead[head], nil
}

func (f *branchForge) remove(name string) {
	f.bmu.Lock()
	defer f.bmu.Unlock()
	delete(f.heads, name)
}

func (f *branchForge) branch(name, sha string, ahead int) {
	f.bmu.Lock()
	defer f.bmu.Unlock()
	f.heads[name], f.ahead[name] = sha, ahead
}

// branchRig is a rig whose item csv, of change test-smoke in project p (repository o/r), has a run started.
func branchRig(t *testing.T) (*forgeRig, *branchForge) {
	t.Helper()
	r := newForgeRig(t)
	forge := &branchForge{scriptedForge: r.forge, heads: map[string]string{"main": "m1"}, ahead: map[string]int{}}
	r.sync.Forge = forge
	if err := r.sync.Directory.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	item, err := domain.NewItem(domain.ItemSpec{ID: "csv", Type: domain.Task, Title: "Smoke", Priority: domain.P2, Change: "test-smoke", Project: "p", Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.Items().Save(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	facts := application.ForgeFacts{Sync: r.sync}
	r.svc.Facts = application.CombineFacts{fakeFacts{"csv": domain.Evidence{Confirmed: true, Started: true}}, facts}
	r.svc.Branches = facts
	return r, forge
}

func (r *forgeRig) refresh(t *testing.T) {
	t.Helper()
	if err := r.sync.Refresh(context.Background(), "o/r"); err != nil {
		t.Fatal(err)
	}
}

func (r *forgeRig) csvStatus(t *testing.T) domain.Status {
	t.Helper()
	c, err := r.svc.Status(context.Background(), "csv")
	if err != nil {
		t.Fatal(err)
	}
	return c.Status
}

func TestABuildBranchMergedWithoutPullRequestEndsTheItem(t *testing.T) {
	t.Run("a branch ahead of main keeps the item in progress, then its merge ends it", func(t *testing.T) {
		r, forge := branchRig(t)
		forge.branch("test/smoke", "b1", 2)
		r.refresh(t)
		if got := r.csvStatus(t); got != domain.InProgress {
			t.Fatalf("status with the branch ahead: %s", got)
		}

		forge.branch("main", "m2", 0)
		forge.branch("test/smoke", "b1", 0)
		r.refresh(t)
		if got := r.csvStatus(t); got != domain.Done {
			t.Fatalf("status once merged: %s", got)
		}
	})

	t.Run("a fast-forward merge seen after the branch was ahead ends the item", func(t *testing.T) {
		r, forge := branchRig(t)
		forge.branch("test/smoke", "b1", 1)
		r.refresh(t)
		forge.branch("main", "b1", 0)
		forge.branch("test/smoke", "b1", 0)
		r.refresh(t)
		if got := r.csvStatus(t); got != domain.Done {
			t.Fatalf("status after a fast-forward: %s", got)
		}
	})

	t.Run("a branch at the head of main, never ahead, is a new branch and not a merge", func(t *testing.T) {
		r, forge := branchRig(t)
		forge.branch("test/smoke", "m1", 0)
		r.refresh(t)
		if got := r.csvStatus(t); got != domain.InProgress {
			t.Fatalf("status of a new branch: %s", got)
		}
	})

	t.Run("the branch of the older packs counts too", func(t *testing.T) {
		r, forge := branchRig(t)
		forge.branch("main", "m2", 0)
		forge.branch("change/test-smoke", "b1", 0)
		r.refresh(t)
		if got := r.csvStatus(t); got != domain.Done {
			t.Fatalf("status with change/<change> merged: %s", got)
		}
	})

	t.Run("a branch of the same name in another repository is not the item's", func(t *testing.T) {
		r, forge := branchRig(t)
		forge.branch("main", "m2", 0)
		forge.branch("test/smoke", "b1", 0)
		if err := r.sync.Refresh(context.Background(), "o/other"); err != nil {
			t.Fatal(err)
		}
		if got := r.csvStatus(t); got != domain.InProgress {
			t.Fatalf("status from another repository: %s", got)
		}
	})
}

func TestAMergedBuildBranchDeletedAfterwardsKeepsTheItemDone(t *testing.T) {
	r, forge := branchRig(t)
	forge.branch("test/smoke", "b1", 2)
	r.refresh(t)
	forge.branch("main", "m2", 0)
	forge.branch("test/smoke", "b1", 0)
	r.refresh(t)
	forge.remove("test/smoke")
	r.refresh(t)
	if got := r.csvStatus(t); got != domain.Done {
		t.Fatalf("status once the merged branch is deleted: %s", got)
	}

	forge.branch("feat/abandoned", "a1", 1)
	r.refresh(t)
	forge.remove("feat/abandoned")
	r.refresh(t)
	if _, ok := r.sync.Branch("o/r", "feat/abandoned"); ok {
		t.Fatal("a deleted branch that was not merged is still known")
	}
}

func TestAFailedComparisonKeepsThePullRequestsReadAndTheLastBranchStates(t *testing.T) {
	r, forge := branchRig(t)
	forge.branch("test/smoke", "b1", 2)
	r.refresh(t)
	forge.compareErr = errors.New("timeout")
	forge.branch("test/smoke", "b2", 3)
	r.forge.set(application.PullRequest{Repository: "o/r", Number: 5, Branch: "test/smoke", Open: true, CI: application.CIPassed})
	if err := r.sync.Refresh(context.Background(), "o/r"); err != nil {
		t.Fatalf("refresh with a failed comparison: %v", err)
	}
	if got := r.csvStatus(t); got != domain.InReview {
		t.Fatalf("status with the pull request read in the same refresh: %s", got)
	}
	if fact, ok := r.sync.Branch("o/r", "test/smoke"); !ok || fact.Ahead != 2 {
		t.Fatalf("branch after a failed comparison: %+v, %v; want the last state, 2 ahead", fact, ok)
	}
}

func TestTheBuildBranchLinksOnlyAPullRequestOfItsRepository(t *testing.T) {
	r, forge := branchRig(t)
	forge.branch("test/smoke", "b1", 2)
	r.forge.set(application.PullRequest{Repository: "o/other", Number: 40, Branch: "test/smoke", Open: true, CI: application.CIPassed})
	r.refresh(t)
	view, _, err := r.svc.GetItem(context.Background(), "csv")
	if err != nil {
		t.Fatal(err)
	}
	if view.Branch == nil || view.Branch.PullRequest != 0 {
		t.Fatalf("branch = %+v, want no pull request: #40 is of o/other", view.Branch)
	}
}

func TestTheComparisonIsReadAgainOnlyWhenAHeadMoves(t *testing.T) {
	r, forge := branchRig(t)
	forge.branch("test/smoke", "b1", 2)
	forge.branch("docs/propose-test-smoke", "d1", 1) // not a build branch: never compared
	r.refresh(t)
	r.refresh(t)
	if forge.compares != 1 {
		t.Fatalf("compares after two reads without a move: %d, want 1", forge.compares)
	}
	forge.branch("test/smoke", "b2", 3)
	r.refresh(t)
	if forge.compares != 2 {
		t.Fatalf("compares after the branch moved: %d, want 2", forge.compares)
	}
}

func TestTheViewOfAnItemCarriesItsBuildBranch(t *testing.T) {
	r, forge := branchRig(t)
	forge.branch("test/smoke", "b1", 2)
	r.forge.set(application.PullRequest{Repository: "o/r", Number: 12, Branch: "test/smoke", Open: true, CI: application.CIPassed})
	r.refresh(t)

	view, _, err := r.svc.GetItem(context.Background(), "csv")
	if err != nil {
		t.Fatal(err)
	}
	want := application.BuildBranch{Name: "test/smoke", DefaultBranch: "main", Ahead: 2, PullRequest: 12}
	if view.Branch == nil || *view.Branch != want {
		t.Fatalf("branch = %+v, want %+v", view.Branch, want)
	}
}

func TestAFailedComparisonOfAnotherBranchKeepsTheBuildBranchOfTheItem(t *testing.T) {
	r, forge := branchRig(t)
	forge.branch("feat/unrelated-history", "u1", 4)
	forge.failing = map[string]bool{"feat/unrelated-history": true}
	forge.branch("test/smoke", "b1", 2)
	r.refresh(t)
	if fact, ok := r.sync.Branch("o/r", "test/smoke"); !ok || fact.Ahead != 2 {
		t.Fatalf("build branch of the item = %+v, %v; want 2 ahead although another branch could not be compared", fact, ok)
	}
}

func TestTheBuildBranchIsFoundWhateverTheCaseOfTheRepository(t *testing.T) {
	r, forge := branchRig(t)
	forge.branch("test/smoke", "b1", 2)
	r.refresh(t)
	if _, ok := r.sync.Branch("O/R", "test/smoke"); !ok {
		t.Fatal("the build branch of O/R is not found, while the forge holds it as o/r")
	}
}
