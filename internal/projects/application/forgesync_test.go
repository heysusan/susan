package application_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
)

// scriptedForge is a Forge whose pull requests the test sets and whose failures it triggers.
type scriptedForge struct {
	mu     sync.Mutex
	prs    map[int]application.PullRequest
	down   error
	notice application.WebhookNotice
	ok     bool
	badSig bool
	reads  int
}

func (f *scriptedForge) PullRequest(_ context.Context, repo string, n int) (application.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return application.PullRequest{}, f.down
	}
	return f.prs[n], nil
}

func (f *scriptedForge) OpenPullRequests(_ context.Context, repo string) ([]application.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.down != nil {
		return nil, f.down
	}
	var open []application.PullRequest
	for _, pr := range f.prs {
		if pr.Open {
			open = append(open, pr)
		}
	}
	return open, nil
}

func (f *scriptedForge) Decode(w application.Webhook) (application.WebhookNotice, bool, error) {
	if f.badSig {
		return application.WebhookNotice{}, false, &application.InvalidWebhookError{Delivery: w.Delivery}
	}
	return f.notice, f.ok, nil
}

func (f *scriptedForge) set(pr application.PullRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs[pr.Number] = pr
}

type forgeRig struct {
	forge *scriptedForge
	sync  *application.ForgeSync
	now   time.Time
	svc   *application.Service
	store *memory.Store
}

func newForgeRig(t *testing.T) *forgeRig {
	t.Helper()
	r := &forgeRig{forge: &scriptedForge{prs: map[int]application.PullRequest{}}, now: now, store: memory.New()}
	r.sync = &application.ForgeSync{Forge: r.forge, Directory: &application.ProjectDirectory{Source: &memorySource{projects: []application.ProjectRepository{{Project: "p", Repository: "o/r"}}}, Log: slog.New(slog.DiscardHandler)}, Now: func() time.Time { return r.now }, StaleAfter: 10 * time.Minute, Log: slog.New(slog.DiscardHandler)}
	r.svc = &application.Service{
		Items: r.store.Items(), Requests: r.store.Requests(), Facts: application.ForgeFacts{Sync: r.sync},
		Now: func() time.Time { return r.now }, Log: slog.New(slog.DiscardHandler),
	}
	item, err := domain.NewItem(domain.ItemSpec{ID: "a", Type: domain.Task, Title: "a", Priority: domain.P2, Change: "add-auth", Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = r.store.Items().Save(context.Background(), item)
	return r
}

func (r *forgeRig) status(t *testing.T) domain.Status {
	t.Helper()
	c, err := r.svc.Status(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	return c.Status
}

func prOf(number int, branch string, open, merged bool, ci application.CIState) application.PullRequest {
	return application.PullRequest{Repository: "o/r", Number: number, Branch: branch, Open: open, Merged: merged, CI: ci}
}

func TestAnAuthenticMergeWebhookEndsTheItemOfThatBranch(t *testing.T) {
	r := newForgeRig(t)
	r.forge.ok = true
	merged := prOf(7, "add-auth", false, true, application.CIUnknown)
	r.forge.notice = application.WebhookNotice{Repository: "o/r", PullRequest: &merged}

	err := r.sync.HandleWebhook(context.Background(), application.Webhook{Event: "pull_request", Delivery: "d"})

	if err != nil || r.status(t) != domain.Done {
		t.Fatalf("statut %s, erreur %v", r.status(t), err)
	}
}

func TestAnOpenPullRequestPutsTheItemInReviewAndTheChecksAreKeptAcrossWebhooks(t *testing.T) {
	r := newForgeRig(t)
	r.forge.set(prOf(7, "add-auth", true, false, application.CIPassed))
	if err := r.sync.Refresh(context.Background(), "o/r"); err != nil {
		t.Fatal(err)
	}
	if r.status(t) != domain.InReview {
		t.Fatalf("statut : %s", r.status(t))
	}

	// A "synchronized" webhook carries the pull request without its checks: the known ones stay.
	again := prOf(7, "add-auth", true, false, application.CIUnknown)
	r.forge.ok, r.forge.notice = true, application.WebhookNotice{Repository: "o/r", PullRequest: &again}
	_ = r.sync.HandleWebhook(context.Background(), application.Webhook{})

	if pr, _ := r.sync.ByBranch("o/r", "add-auth"); pr.CI != application.CIPassed {
		t.Errorf("CI : %q", pr.CI)
	}
}

// The branch docs/propose-<change> is where flow-propose commits the change: its pull request
// reviews the plan, not the work, so only a pull request of the branch <change> means in-review.
func TestAPullRequestOfTheDraftingBranchLeavesTheItemInBacklog(t *testing.T) {
	r := newForgeRig(t)
	item, err := domain.NewItem(domain.ItemSpec{ID: "csv", Type: domain.Task, Title: "Export CSV", Priority: domain.P2, Change: "export-csv", Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.Items().Save(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	r.forge.set(prOf(8, "docs/propose-export-csv", true, false, application.CIPassed))

	if err := r.sync.Refresh(context.Background(), "o/r"); err != nil {
		t.Fatal(err)
	}

	if _, ok := r.sync.ByBranch("o/r", "docs/propose-export-csv"); !ok {
		t.Fatal("the pull request of the drafting branch is not read")
	}
	c, err := r.svc.Status(context.Background(), "csv")
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != domain.Backlog {
		t.Fatalf("statut : %s", c.Status)
	}
}

func TestAWebhookWithABadSignatureChangesNoStatus(t *testing.T) {
	r := newForgeRig(t)
	r.forge.badSig = true
	merged := prOf(7, "add-auth", false, true, application.CIUnknown)
	r.forge.notice = application.WebhookNotice{Repository: "o/r", PullRequest: &merged}

	err := r.sync.HandleWebhook(context.Background(), application.Webhook{Delivery: "d-9"})

	var invalid *application.InvalidWebhookError
	if !errors.As(err, &invalid) || invalid.Delivery != "d-9" || r.status(t) == domain.Done {
		t.Fatalf("statut %s, erreur %v", r.status(t), err)
	}
}

func TestACIWebhookMakesTheRepositoryBeReadAgain(t *testing.T) {
	r := newForgeRig(t)
	r.forge.set(prOf(7, "add-auth", true, false, application.CIFailed))
	r.forge.ok, r.forge.notice = true, application.WebhookNotice{Repository: "o/r"}

	_ = r.sync.HandleWebhook(context.Background(), application.Webhook{Event: "status"})

	if pr, ok := r.sync.ByBranch("o/r", "add-auth"); !ok || pr.CI != application.CIFailed || r.forge.reads != 1 {
		t.Fatalf("PR %+v, lectures %d", pr, r.forge.reads)
	}
}

func TestALostMergeWebhookIsCaughtUpByTheNextRead(t *testing.T) {
	r := newForgeRig(t)
	r.forge.set(prOf(7, "add-auth", true, false, application.CIPassed))
	_ = r.sync.Refresh(context.Background(), "o/r")
	if r.status(t) != domain.InReview {
		t.Fatalf("avant : %s", r.status(t))
	}

	r.forge.set(prOf(7, "add-auth", false, true, application.CIPassed)) // merged, and no webhook arrived
	r.now = r.now.Add(5 * time.Minute)
	err := r.sync.Refresh(context.Background(), "o/r")

	if err != nil || r.status(t) != domain.Done {
		t.Fatalf("statut %s, erreur %v", r.status(t), err)
	}
}

func TestTheReadHappensAtStartupAndAtEachTick(t *testing.T) {
	r := newForgeRig(t)
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.sync.Run(ctx, ticks); close(done) }()

	eventually := func(want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			r.forge.mu.Lock()
			n := r.forge.reads
			r.forge.mu.Unlock()
			if n == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("lectures attendues : %d", want)
	}
	eventually(1)
	ticks <- time.Time{}
	eventually(2)
	cancel()
	<-done
}

func TestAnUnreachableForgeKeepsTheLastStateAndSaysHowOldItIs(t *testing.T) {
	r := newForgeRig(t)
	r.forge.set(prOf(7, "add-auth", true, false, application.CIPassed))
	_ = r.sync.Refresh(context.Background(), "o/r")
	if fresh := r.sync.Freshness("o/r"); fresh.Stale || fresh.Age != 0 {
		t.Fatalf("après lecture : %+v", fresh)
	}

	r.forge.down = errors.New("réseau coupé")
	r.now = r.now.Add(3 * time.Minute)
	err := r.sync.Refresh(context.Background(), "o/r")

	var unavailable *application.ForgeUnavailableError
	if !errors.As(err, &unavailable) || unavailable.Repository != "o/r" || !errors.Is(err, r.forge.down) {
		t.Fatalf("erreur : %v", err)
	}
	fresh := r.sync.Freshness("o/r")
	if !fresh.Stale || fresh.Age != 3*time.Minute || fresh.Err == nil || !fresh.ReadAt.Equal(now) {
		t.Errorf("fraîcheur : %+v", fresh)
	}
	if r.status(t) != domain.InReview {
		t.Errorf("le statut a changé sur un état périmé : %s", r.status(t))
	}
}

func TestARepositoryNeverReadOrOldWithoutErrorIsStale(t *testing.T) {
	r := newForgeRig(t)
	if !r.sync.Freshness("o/r").Stale {
		t.Error("jamais lu mais frais")
	}
	_ = r.sync.Refresh(context.Background(), "o/r")
	r.now = r.now.Add(11 * time.Minute)

	if fresh := r.sync.Freshness("o/r"); !fresh.Stale || fresh.Err != nil {
		t.Errorf("fraîcheur : %+v", fresh)
	}
}

func TestAReadThatFailsHalfwayKeepsEveryKnownState(t *testing.T) {
	r := newForgeRig(t)
	r.forge.set(prOf(7, "add-auth", true, false, application.CIPassed))
	_ = r.sync.Refresh(context.Background(), "o/r")
	// the pull request left the open list but the individual read fails
	r.forge.mu.Lock()
	delete(r.forge.prs, 7)
	r.forge.mu.Unlock()
	r.forge.down = nil
	r.forge.mu.Lock()
	r.forge.prs[8] = prOf(8, "other", true, false, application.CIPending)
	r.forge.mu.Unlock()

	// PullRequest(7) returns the zero value in the script: simulate a failing individual read through down after the list
	failing := &listThenFail{scriptedForge: r.forge}
	r.sync.Forge = failing
	err := r.sync.Refresh(context.Background(), "o/r")

	if err == nil {
		t.Fatal("la lecture partielle n'est pas signalée")
	}
	if pr, ok := r.sync.ByBranch("o/r", "add-auth"); !ok || !pr.Open {
		t.Errorf("l'état connu a changé : %+v %v", pr, ok)
	}
	if _, ok := r.sync.ByBranch("o/r", "other"); ok {
		t.Error("une lecture partielle a été appliquée")
	}
}

type listThenFail struct{ *scriptedForge }

func (l *listThenFail) PullRequest(context.Context, string, int) (application.PullRequest, error) {
	return application.PullRequest{}, errors.New("coupé")
}

func TestFactsFromSeveralSourcesAreCombined(t *testing.T) {
	r := newForgeRig(t)
	r.forge.set(prOf(7, "add-auth", true, false, application.CIPassed))
	_ = r.sync.Refresh(context.Background(), "o/r")
	r.svc.Facts = application.CombineFacts{fakeFacts{"a": domain.Evidence{Confirmed: true, Started: true}}, application.ForgeFacts{Sync: r.sync}}

	if got := r.status(t); got != domain.InReview {
		t.Fatalf("statut : %s", got)
	}
}

func TestADeliveryThatNamesNoRepositoryReadsThemAll(t *testing.T) {
	r := newForgeRig(t)
	r.forge.set(prOf(7, "add-auth", true, false, application.CIFailed))
	r.forge.ok, r.forge.notice = true, application.WebhookNotice{}

	_ = r.sync.HandleWebhook(context.Background(), application.Webhook{Event: "action_run_failure"})

	if pr, ok := r.sync.ByBranch("o/r", "add-auth"); !ok || pr.CI != application.CIFailed {
		t.Fatalf("PR %+v (%v)", pr, ok)
	}
}

// TestForgeFactsChangeBranch covers the spec forge-status « Pull request of the change branch »: flow-apply works on
// change/<change> in a run, so its pull request counts first; the branch <change> counts when change/<change> has none.
func TestForgeFactsChangeBranch(t *testing.T) {
	// startedCSV gives a rig whose item csv, of change export-csv, has a run started.
	startedCSV := func(t *testing.T, prs ...application.PullRequest) *forgeRig {
		t.Helper()
		r := newForgeRig(t)
		item, err := domain.NewItem(domain.ItemSpec{ID: "csv", Type: domain.Task, Title: "Export CSV", Priority: domain.P2, Change: "export-csv", Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.store.Items().Save(context.Background(), item); err != nil {
			t.Fatal(err)
		}
		r.svc.Facts = application.CombineFacts{fakeFacts{"csv": domain.Evidence{Confirmed: true, Started: true}}, application.ForgeFacts{Sync: r.sync}}
		for _, pr := range prs {
			r.forge.set(pr)
		}
		if err := r.sync.Refresh(context.Background(), "o/r"); err != nil {
			t.Fatal(err)
		}
		return r
	}
	statusOfCSV := func(t *testing.T, r *forgeRig) domain.Status {
		t.Helper()
		c, err := r.svc.Status(context.Background(), "csv")
		if err != nil {
			t.Fatal(err)
		}
		return c.Status
	}

	t.Run("an open pull request on change/<change> puts the item in review, then done once merged", func(t *testing.T) {
		r := startedCSV(t, prOf(9, "change/export-csv", true, false, application.CIPassed))
		if got := statusOfCSV(t, r); got != domain.InReview {
			t.Fatalf("status with the pull request open: %s", got)
		}

		merged := prOf(9, "change/export-csv", false, true, application.CIUnknown)
		r.forge.ok, r.forge.notice = true, application.WebhookNotice{Repository: "o/r", PullRequest: &merged}
		if err := r.sync.HandleWebhook(context.Background(), application.Webhook{Event: "pull_request", Delivery: "d"}); err != nil {
			t.Fatal(err)
		}
		if got := statusOfCSV(t, r); got != domain.Done {
			t.Fatalf("status once merged: %s", got)
		}
	})

	t.Run("without a pull request on change/<change>, the one of the branch <change> counts", func(t *testing.T) {
		r := startedCSV(t, prOf(10, "export-csv", true, false, application.CIPassed))
		if got := statusOfCSV(t, r); got != domain.InReview {
			t.Fatalf("status: %s", got)
		}
	})

	t.Run("with both branches, the pull request of change/<change> decides", func(t *testing.T) {
		r := startedCSV(t, prOf(12, "export-csv", true, false, application.CIPassed))
		merged := prOf(11, "change/export-csv", false, true, application.CIUnknown)
		r.forge.ok, r.forge.notice = true, application.WebhookNotice{Repository: "o/r", PullRequest: &merged}
		if err := r.sync.HandleWebhook(context.Background(), application.Webhook{Event: "pull_request", Delivery: "d"}); err != nil {
			t.Fatal(err)
		}
		if got := statusOfCSV(t, r); got != domain.Done {
			t.Fatalf("status: %s", got)
		}
	})

	t.Run("a pull request of the drafting branch alone leaves the item in progress", func(t *testing.T) {
		r := startedCSV(t, prOf(13, "docs/propose-export-csv", true, false, application.CIPassed))
		if got := statusOfCSV(t, r); got != domain.InProgress {
			t.Fatalf("status: %s", got)
		}
	})

	t.Run("an item without change gets no pull request fact from a pull request on change/", func(t *testing.T) {
		r := newForgeRig(t)
		r.forge.set(prOf(14, "change/", true, false, application.CIPassed))
		if err := r.sync.Refresh(context.Background(), "o/r"); err != nil {
			t.Fatal(err)
		}
		item, err := domain.NewItem(domain.ItemSpec{ID: "loose", Type: domain.Task, Title: "Loose", Priority: domain.P2, Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
		if err != nil {
			t.Fatal(err)
		}

		e, err := application.ForgeFacts{Sync: r.sync}.Facts(context.Background(), item)

		if err != nil || e.PROpen || e.PRMerged {
			t.Fatalf("evidence %+v, error %v", e, err)
		}
	})
}

// forgeFactsOf gives the pull request facts of an item of change, after one read of the given pull requests.
func forgeFactsOf(t *testing.T, change string, prs ...application.PullRequest) domain.Evidence {
	t.Helper()
	r := newForgeRig(t)
	for _, pr := range prs {
		r.forge.set(pr)
	}
	if err := r.sync.Refresh(context.Background(), "o/r"); err != nil {
		t.Fatal(err)
	}
	item, err := domain.NewItem(domain.ItemSpec{ID: "b", Type: domain.Task, Title: "b", Priority: domain.P2, Change: change, Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
	if err != nil {
		t.Fatal(err)
	}
	e, err := application.ForgeFacts{Sync: r.sync}.Facts(context.Background(), item)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// Pack openspec-tdd 0.11.0 pushes <type>/<name>, or feat/<change> for an untyped name; a change applied by an older pack
// keeps change/<change>.
func TestForgeFactsBranchOfPack011(t *testing.T) {
	cases := []struct {
		name   string
		change string
		prs    []application.PullRequest
		open   bool
	}{
		{"typed change on its typed branch", "feat-export", []application.PullRequest{prOf(20, "feat/export", true, false, application.CIPassed)}, true},
		{"untyped change on feat/<change>", "export-csv", []application.PullRequest{prOf(21, "feat/export-csv", true, false, application.CIPassed)}, true},
		{"typed change applied by pack 0.10", "feat-export", []application.PullRequest{prOf(22, "change/feat-export", true, false, application.CIPassed)}, true},
		{"untyped change applied by pack 0.10", "export-csv", []application.PullRequest{prOf(23, "change/export-csv", true, false, application.CIPassed)}, true},
		{"change on a branch named after it", "export-csv", []application.PullRequest{prOf(24, "export-csv", true, false, application.CIPassed)}, true},
		{"another type on the same name", "fix-export", []application.PullRequest{prOf(25, "feat/export", true, false, application.CIPassed)}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := forgeFactsOf(t, c.change, c.prs...); got.PROpen != c.open {
				t.Errorf("PROpen = %v, want %v", got.PROpen, c.open)
			}
		})
	}
}

// Two repositories can each have a branch of the same name: the facts of an item come from the pull request of its own
// repository, never from the one of another repository.
func TestTheFactsOfAnItemComeFromThePullRequestOfItsOwnRepository(t *testing.T) {
	r := newForgeRig(t)
	if err := r.sync.Directory.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.forge.ok = true
	for _, pr := range []application.PullRequest{
		{Repository: "o/r", Number: 7, Branch: "add-auth", Merged: true},
		{Repository: "o/other", Number: 9, Branch: "add-auth", Open: true},
	} {
		r.forge.notice = application.WebhookNotice{Repository: pr.Repository, PullRequest: &pr}
		if err := r.sync.HandleWebhook(context.Background(), application.Webhook{Event: "pull_request"}); err != nil {
			t.Fatal(err)
		}
	}
	item, err := domain.NewItem(domain.ItemSpec{ID: "c", Type: domain.Task, Title: "c", Priority: domain.P2, Change: "add-auth", Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := item.AssignProject("p"); err != nil {
		t.Fatal(err)
	}

	e, err := application.ForgeFacts{Sync: r.sync, Branch: func(*domain.Item) string { return "add-auth" }}.Facts(context.Background(), item)

	if err != nil || !e.PRMerged || e.PROpen {
		t.Fatalf("evidence %+v, error %v", e, err)
	}
}

// evidenceSource is a FactSource that gives the same evidence for every item.
type evidenceSource domain.Evidence

func (e evidenceSource) Facts(context.Context, *domain.Item) (domain.Evidence, error) {
	return domain.Evidence(e), nil
}

func TestCombineFactsKeepsStoppedForBudget(t *testing.T) {
	combined := application.CombineFacts{evidenceSource{Confirmed: true}, evidenceSource{StoppedForBudget: true}}

	got, err := combined.Facts(context.Background(), nil)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if !got.StoppedForBudget {
		t.Errorf("StoppedForBudget = false, want true: the mark of one source is dropped by the merge")
	}
	if !got.Confirmed {
		t.Errorf("Confirmed = false, want true")
	}
}

func TestForgeFactsGated(t *testing.T) {
	gated := func(project string) bool { return project == "p" }
	item := func(t *testing.T, r *forgeRig) *domain.Item {
		t.Helper()
		it, found, err := r.store.Items().Find(context.Background(), "csv")
		if err != nil || !found {
			t.Fatalf("item csv: found %v, error %v", found, err)
		}
		return it
	}
	facts := func(t *testing.T, r *forgeRig, g func(string) bool) domain.Evidence {
		t.Helper()
		e, err := application.ForgeFacts{Sync: r.sync, Gated: g}.Facts(context.Background(), item(t, r))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}

	t.Run("an open pull request of a gated project gives no PROpen", func(t *testing.T) {
		r, _ := branchRig(t)
		r.forge.set(prOf(7, "test/smoke", true, false, application.CIPassed))
		r.refresh(t)
		if e := facts(t, r, gated); e.PROpen || e.PRMerged {
			t.Fatalf("evidence: %+v", e)
		}
	})

	t.Run("a merged pull request of a gated project gives no PRMerged", func(t *testing.T) {
		r, _ := branchRig(t)
		r.forge.set(prOf(7, "test/smoke", true, false, application.CIPassed))
		r.refresh(t)
		r.forge.set(prOf(7, "test/smoke", false, true, application.CIPassed))
		r.refresh(t)
		if e := facts(t, r, gated); e.PROpen || e.PRMerged {
			t.Fatalf("evidence: %+v", e)
		}
	})

	t.Run("a merged branch of a gated project still gives BranchMerged", func(t *testing.T) {
		r, forge := branchRig(t)
		forge.branch("test/smoke", "b1", 2)
		r.refresh(t)
		forge.branch("main", "m2", 0)
		forge.branch("test/smoke", "b1", 0)
		r.refresh(t)
		if e := facts(t, r, gated); !e.BranchMerged {
			t.Fatalf("evidence: %+v", e)
		}
	})

	t.Run("a project that is not gated reads its pull requests as before", func(t *testing.T) {
		r, _ := branchRig(t)
		r.forge.set(prOf(7, "test/smoke", true, false, application.CIPassed))
		r.refresh(t)
		if e := facts(t, r, func(string) bool { return false }); !e.PROpen {
			t.Fatalf("open: %+v", e)
		}
		r.forge.set(prOf(7, "test/smoke", false, true, application.CIPassed))
		r.refresh(t)
		if e := facts(t, r, nil); !e.PRMerged {
			t.Fatalf("merged: %+v", e)
		}
	})
}
