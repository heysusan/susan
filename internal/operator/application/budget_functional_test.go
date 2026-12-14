package application_test

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// budgetRig is the rig of service_test.go with a memory budget store and a fake spend.
type budgetRig struct {
	*rig
	budgets  *memBudgets
	spending *fakeSpending
}

// newBudgetRig builds the operator with both budget ports; withSpending false leaves Deps.Spending nil.
func newBudgetRig(withSpending bool) *budgetRig { return newBudgetRigLimited(withSpending, 5) }

// newBudgetRigLimited builds the budget rig with a limit of perProject runs at a time for each project.
func newBudgetRigLimited(withSpending bool, perProject int) *budgetRig {
	r := &budgetRig{rig: newRig(5, perProject), budgets: newBudgets(), spending: newSpending()}
	d := application.Deps{
		Runs: r.repo, Projects: fakeProjects{"p": true, "q": true}, Executor: r.exec, Vault: r.vault, Usage: r.usage,
		Channel: r.channel, Requests: r.requests, States: r.states, Reports: r.reports, Rejections: r.rejects,
		IDs: &seqIDs{}, Clock: r.clock.Now, Budgets: r.budgets,
	}
	if withSpending {
		d.Spending = r.spending
	}
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 5, DefaultPerProject: perProject}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.DiscardHandler),
	}, d)
	return r
}

// spendStoreDownError stands for a consumption store that does not answer.
type spendStoreDownError struct{}

func (spendStoreDownError) Error() string { return "The consumption store does not answer." }

func tokenCap(n uint64) *uint64 { return &n }

func euroCap(euros int64) *domain.Micros { m := domain.Micros(euros * 1_000_000); return &m }

func euros(n int64) domain.Micros { return domain.Micros(n * 1_000_000) }

func (r *budgetRig) capProject(t *testing.T, project string, caps domain.Caps) {
	t.Helper()
	b := domain.NewBudget(domain.ProjectID(project))
	if err := b.SetMonthly(caps, "local", r.clock.Now()); err != nil {
		t.Fatalf("SetMonthly: %v", err)
	}
	if err := r.budgets.Save(context.Background(), b); err != nil {
		t.Fatalf("Save: %v", err)
	}
}

func (r *budgetRig) try(project string) (application.View, error) {
	return r.op.Request(context.Background(), application.RequestRun{Project: domain.ProjectID(project), Workflow: "factory/apply-change", Inputs: r.secretIn})
}

func (r *budgetRig) runsOf(t *testing.T, project string) []*domain.Run {
	t.Helper()
	all, err := r.repo.All(context.Background())
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	var out []*domain.Run
	for _, run := range all {
		if run.Project() == domain.ProjectID(project) {
			out = append(out, run)
		}
	}
	return out
}

// Scenario « Request from susan ».
func TestBudgetRequestFailsOverTheCap(t *testing.T) {
	r := newBudgetRig(true)
	r.capProject(t, "p", domain.Caps{Euros: euroCap(50)})
	r.spending.spends["p"] = domain.Spend{Tokens: 900_000, Model: euros(52)}

	_, err := r.try("p")

	var exhausted *application.BudgetExhaustedError
	if !errors.As(err, &exhausted) {
		t.Fatalf("error = %v, want *BudgetExhaustedError", err)
	}
	if exhausted.Project != "p" || exhausted.Kind != domain.CapEuros || exhausted.Spent != 52_000_000 || exhausted.Cap != 50_000_000 {
		t.Errorf("error = %+v, want project p, kind euros, spent 52 000 000, cap 50 000 000", exhausted)
	}
	if runs := r.runsOf(t, "p"); len(runs) != 0 {
		t.Errorf("runs saved = %d, want 0", len(runs))
	}
	if len(r.exec.started) != 0 {
		t.Errorf("workloads started = %d, want 0", len(r.exec.started))
	}
}

// Scenario « Other project ».
func TestBudgetRequestOfAnotherProjectIsAccepted(t *testing.T) {
	r := newBudgetRig(true)
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["p"] = domain.Spend{Tokens: 1_500}
	r.capProject(t, "q", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["q"] = domain.Spend{Tokens: 200}

	view, err := r.try("q")

	if err != nil {
		t.Fatalf("request of q: %v", err)
	}
	if view.Run == nil || view.Run.Project() != "q" {
		t.Errorf("view = %+v, want a run of q", view)
	}
	if _, err := r.try("p"); err == nil {
		t.Error("request of p accepted, want *BudgetExhaustedError")
	}
}

// Scenario « Answer during an overrun ».
func TestBudgetRequestOfAResumptionFails(t *testing.T) {
	r := newBudgetRig(true)
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["p"] = domain.Spend{Tokens: 1_000}
	answer := domain.NewInputs(map[string]string{"reponse_1": secret})

	_, err := r.op.Request(context.Background(), application.RequestRun{
		Project: "p", Workflow: "factory/ask", Inputs: answer, Resume: &domain.Resume{Predecessor: "run-1", From: "decide"},
	})

	var exhausted *application.BudgetExhaustedError
	if !errors.As(err, &exhausted) || exhausted.Kind != domain.CapTokens {
		t.Fatalf("error = %v, want *BudgetExhaustedError on tokens", err)
	}
	if runs := r.runsOf(t, "p"); len(runs) != 0 {
		t.Errorf("runs saved = %d, want 0", len(runs))
	}
	if len(r.exec.started) != 0 {
		t.Errorf("workloads started = %d, want 0", len(r.exec.started))
	}
}

// Scenario « Project without a cap ».
func TestBudgetRequestWithoutCapIsAccepted(t *testing.T) {
	r := newBudgetRig(true)
	r.spending.fails["p"] = spendStoreDownError{}

	view, err := r.try("p")

	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if view.Run == nil {
		t.Fatal("no run in the view")
	}
	if n := r.spending.callCount(); n != 0 {
		t.Errorf("spend read %d times, want 0", n)
	}
}

// Scenario « Usage store down ».
func TestBudgetRequestWhenSpendingFailsIsUnreadable(t *testing.T) {
	r := newBudgetRig(true)
	first := r.request(t, "p").Run.ID()
	r.hello(t, first)
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.fails["p"] = spendStoreDownError{}

	_, err := r.try("p")

	var unreadable *application.BudgetUnreadableError
	if !errors.As(err, &unreadable) {
		t.Fatalf("error = %v, want *BudgetUnreadableError", err)
	}
	if unreadable.Project != "p" || !errors.Is(err, spendStoreDownError{}) {
		t.Errorf("error = %+v, want project p with the cause of the store chained", unreadable)
	}
	if runs := r.runsOf(t, "p"); len(runs) != 1 {
		t.Errorf("runs saved = %d, want only the running one", len(runs))
	}
	if got := r.state(t, first); got != domain.Running {
		t.Errorf("running run = %s, want running", got)
	}
}

// Scenario « Unpriced model under a euro cap ».
func TestBudgetRequestUnpricedModelUnderAEuroCap(t *testing.T) {
	unpriced := domain.Spend{Tokens: 100_000, Model: euros(20), Unpriced: 40_000}

	t.Run("euro cap fails as unreadable", func(t *testing.T) {
		r := newBudgetRig(true)
		r.capProject(t, "p", domain.Caps{Euros: euroCap(50)})
		r.spending.spends["p"] = unpriced

		_, err := r.try("p")

		var unreadable *application.BudgetUnreadableError
		if !errors.As(err, &unreadable) {
			t.Fatalf("error = %v, want *BudgetUnreadableError", err)
		}
		if unreadable.Project != "p" || unreadable.Unpriced != 40_000 {
			t.Errorf("error = %+v, want project p with 40 000 unpriced tokens", unreadable)
		}
		if runs := r.runsOf(t, "p"); len(runs) != 0 {
			t.Errorf("runs saved = %d, want 0", len(runs))
		}
	})

	t.Run("token cap only is accepted", func(t *testing.T) {
		r := newBudgetRig(true)
		r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000_000)})
		r.spending.spends["p"] = unpriced

		if _, err := r.try("p"); err != nil {
			t.Fatalf("request: %v", err)
		}
		if n := r.spending.callCount(); n == 0 {
			t.Error("spend never read under a token cap")
		}
	})

	t.Run("euro cap reached fails as exhausted", func(t *testing.T) {
		r := newBudgetRig(true)
		r.capProject(t, "p", domain.Caps{Euros: euroCap(50)})
		r.spending.spends["p"] = domain.Spend{Tokens: 100_000, Model: euros(52), Unpriced: 40_000}

		_, err := r.try("p")

		var exhausted *application.BudgetExhaustedError
		if !errors.As(err, &exhausted) || exhausted.Kind != domain.CapEuros {
			t.Fatalf("error = %v, want *BudgetExhaustedError on euros", err)
		}
	})
}

// Budget check skipped when the operator has no Spending port.
func TestBudgetRequestWithoutSpendingIsAccepted(t *testing.T) {
	r := newBudgetRig(false)
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})

	view, err := r.try("p")

	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if view.Run == nil {
		t.Fatal("no run in the view")
	}
}

func (r *budgetRig) enforce(t *testing.T) error {
	t.Helper()
	return r.op.EnforceBudgets(context.Background())
}

func (r *budgetRig) runOf(t *testing.T, id domain.RunID) *domain.Run {
	t.Helper()
	run, ok, err := r.repo.Find(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("run %s not found: %v", id, err)
	}
	return run
}

// asked counts the cancellations sent to the agent of a run.
func (r *budgetRig) asked(id domain.RunID) int {
	r.channel.mu.Lock()
	defer r.channel.mu.Unlock()
	n := 0
	for _, c := range r.channel.cancelled {
		if c == id {
			n++
		}
	}
	return n
}

// running requests a run of project and has its agent say hello.
func (r *budgetRig) running(t *testing.T, project string) domain.RunID {
	t.Helper()
	id := r.request(t, project).Run.ID()
	r.hello(t, id)
	return id
}

// assertAskedForBudget checks that a running run received one cancellation and carries the cause budget.
func (r *budgetRig) assertAskedForBudget(t *testing.T, id domain.RunID) {
	t.Helper()
	run := r.runOf(t, id)
	if n := r.asked(id); n != 1 {
		t.Errorf("run %s: cancellations sent to its agent = %d, want 1", id, n)
	}
	if !run.CancelRequested() || run.CancelCause() != domain.CancelBudget {
		t.Errorf("run %s: cancel requested %v with cause %q, want true with cause budget", id, run.CancelRequested(), run.CancelCause())
	}
}

// assertCancelledForBudget checks that a run is cancelled with the cause budget.
func (r *budgetRig) assertCancelledForBudget(t *testing.T, id domain.RunID) {
	t.Helper()
	run := r.runOf(t, id)
	if run.State() != domain.Cancelled || run.CancelCause() != domain.CancelBudget {
		t.Errorf("run %s: state %s with cause %q, want cancelled with cause budget", id, run.State(), run.CancelCause())
	}
}

// Scenario « Two running runs ».
func TestBudgetStopOnTheSweepPass(t *testing.T) {
	r := newBudgetRigLimited(true, 2)
	first := r.running(t, "p")
	second := r.running(t, "p")
	queued := r.request(t, "p").Run.ID()
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["p"] = domain.Spend{Tokens: 1_200}
	before := r.budgets.saved["p"]

	if err := r.enforce(t); err != nil {
		t.Fatalf("EnforceBudgets: %v", err)
	}

	r.assertAskedForBudget(t, first)
	r.assertAskedForBudget(t, second)
	r.assertCancelledForBudget(t, queued)
	if after := r.budgets.saved["p"]; !reflect.DeepEqual(before, after) {
		t.Errorf("stored budget = %+v, want it unchanged %+v", after, before)
	}
}

// Scenario « Cluster cost between two passes ».
func TestBudgetStopOnTheSweepPassForClusterCost(t *testing.T) {
	r := newBudgetRig(true)
	id := r.running(t, "p")
	r.capProject(t, "p", domain.Caps{Euros: euroCap(10)})
	r.spending.spends["p"] = domain.Spend{Cluster: euros(10)}

	if err := r.enforce(t); err != nil {
		t.Fatalf("EnforceBudgets: %v", err)
	}

	r.assertAskedForBudget(t, id)
}

// Scenario « Starting run and queued run ».
func TestBudgetStopStartsNoQueuedRunOfTheProject(t *testing.T) {
	r := newBudgetRigLimited(true, 1)
	starting := r.request(t, "p").Run.ID()
	queued := r.request(t, "p").Run.ID()
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["p"] = domain.Spend{Tokens: 1_000}

	if err := r.enforce(t); err != nil {
		t.Fatalf("EnforceBudgets: %v", err)
	}

	r.assertCancelledForBudget(t, starting)
	r.assertCancelledForBudget(t, queued)
	for _, s := range r.exec.startedIDs() {
		if s == queued {
			t.Errorf("workload of the queued run %s started", queued)
		}
	}
}

// Scenario « Other project untouched ».
func TestBudgetStopLeavesOtherProjectsRunning(t *testing.T) {
	r := newBudgetRig(true)
	stopped := r.running(t, "p")
	other := r.running(t, "q")
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["p"] = domain.Spend{Tokens: 1_500}

	if err := r.enforce(t); err != nil {
		t.Fatalf("EnforceBudgets: %v", err)
	}

	r.assertAskedForBudget(t, stopped)
	if n := r.asked(other); n != 0 {
		t.Errorf("cancellations sent to the run of q = %d, want 0", n)
	}
	if run := r.runOf(t, other); run.State() != domain.Running || run.CancelRequested() {
		t.Errorf("run of q: state %s, cancel requested %v, want running and not requested", run.State(), run.CancelRequested())
	}
}

// A run whose agent is already asked to stop is not asked again on the next pass.
func TestBudgetStopDoesNotAskTwice(t *testing.T) {
	r := newBudgetRig(true)
	id := r.running(t, "p")
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["p"] = domain.Spend{Tokens: 1_500}

	if err := r.enforce(t); err != nil {
		t.Fatalf("first EnforceBudgets: %v", err)
	}
	if err := r.enforce(t); err != nil {
		t.Fatalf("second EnforceBudgets: %v", err)
	}

	r.assertAskedForBudget(t, id)
}

// Scenario « Spend unreadable while a run runs ».
func TestBudgetStopWhenSpendingFailsCancelsNothing(t *testing.T) {
	r := newBudgetRig(true)
	id := r.running(t, "p")
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.fails["p"] = spendStoreDownError{}

	_ = r.enforce(t) // the outcome of an unreadable spend is the log; the runs are what this scenario checks

	if n := r.asked(id); n != 0 {
		t.Errorf("cancellations sent = %d, want 0", n)
	}
	if run := r.runOf(t, id); run.State() != domain.Running || run.CancelRequested() {
		t.Errorf("run: state %s, cancel requested %v, want running and not requested", run.State(), run.CancelRequested())
	}

	t.Run("the first pass that reads the spend again stops the run", func(t *testing.T) {
		delete(r.spending.fails, "p")
		r.spending.spends["p"] = domain.Spend{Tokens: 1_500}

		if err := r.enforce(t); err != nil {
			t.Fatalf("EnforceBudgets: %v", err)
		}

		r.assertAskedForBudget(t, id)
	})
}

// A project whose spend cannot be read does not keep the pass from stopping the runs of another project.
func TestBudgetStopOneProjectFailingDoesNotStopTheOthers(t *testing.T) {
	r := newBudgetRig(true)
	unread := r.running(t, "p")
	stopped := r.running(t, "q")
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.fails["p"] = spendStoreDownError{}
	r.capProject(t, "q", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["q"] = domain.Spend{Tokens: 1_500}

	_ = r.enforce(t) // whether the failure of p is returned or only logged, q is stopped

	r.assertAskedForBudget(t, stopped)
	if run := r.runOf(t, unread); run.State() != domain.Running || run.CancelRequested() {
		t.Errorf("run of p: state %s, cancel requested %v, want running and not requested", run.State(), run.CancelRequested())
	}
}

func (r *budgetRig) setCaps(t *testing.T, project string, caps domain.Caps) application.BudgetView {
	t.Helper()
	view, err := r.op.SetCaps(context.Background(), domain.ProjectID(project), caps, "local")
	if err != nil {
		t.Fatalf("SetCaps: %v", err)
	}
	return view
}

// assertFirstChange checks the newest entry of the history of a budget view.
func assertFirstChange(t *testing.T, view application.BudgetView, kind domain.CapKind, newValue uint64) {
	t.Helper()
	if len(view.History) == 0 {
		t.Fatal("history empty, want the change recorded")
	}
	c := view.History[0]
	if c.Author != "local" || c.Kind != kind || c.New == nil || *c.New != newValue {
		t.Errorf("first change = %+v, want author local, kind %s, new %d", c, kind, newValue)
	}
}

// Scenario « Cap raised after a stop ».
func TestBudgetWriteHigherCapAfterAStopAcceptsRequests(t *testing.T) {
	r := newBudgetRigLimited(true, 1)
	r.running(t, "p")
	queued := r.request(t, "p").Run.ID()
	r.capProject(t, "p", domain.Caps{Euros: euroCap(50)})
	r.spending.spends["p"] = domain.Spend{Model: euros(52)}
	if err := r.enforce(t); err != nil {
		t.Fatalf("EnforceBudgets: %v", err)
	}
	r.assertCancelledForBudget(t, queued)

	view := r.setCaps(t, "p", domain.Caps{Euros: euroCap(80)})

	assertFirstChange(t, view, domain.CapEuros, 80_000_000)
	r.assertCancelledForBudget(t, queued)
	if _, err := r.try("p"); err != nil {
		t.Fatalf("request after the cap raised: %v", err)
	}
}

// Scenario « Cap raised still below the spend ».
func TestBudgetWriteCapStillBelowTheSpendKeepsRefusing(t *testing.T) {
	r := newBudgetRig(true)
	r.capProject(t, "p", domain.Caps{Euros: euroCap(50)})
	r.spending.spends["p"] = domain.Spend{Model: euros(52)}

	view := r.setCaps(t, "p", domain.Caps{Euros: euroCap(51)})

	assertFirstChange(t, view, domain.CapEuros, 51_000_000)
	if view.Reading.Euros.State != domain.CapExhausted {
		t.Errorf("euro cap state = %q, want exhausted", view.Reading.Euros.State)
	}
	_, err := r.try("p")
	var exhausted *application.BudgetExhaustedError
	if !errors.As(err, &exhausted) || exhausted.Kind != domain.CapEuros || exhausted.Cap != 51_000_000 {
		t.Fatalf("error = %v, want *BudgetExhaustedError on euros with cap 51 000 000", err)
	}
}

// Scenario « Cap lowered under the spend ».
func TestBudgetWriteLowerCapStopsRunningRuns(t *testing.T) {
	r := newBudgetRig(true)
	id := r.running(t, "p")
	r.capProject(t, "p", domain.Caps{Euros: euroCap(50)})
	r.spending.spends["p"] = domain.Spend{Model: euros(35)}

	view := r.setCaps(t, "p", domain.Caps{Euros: euroCap(30)})

	assertFirstChange(t, view, domain.CapEuros, 30_000_000)
	r.assertAskedForBudget(t, id)
}

// Scenario « Cap unset while exhausted ».
func TestBudgetWriteUnsetCapAcceptsRequests(t *testing.T) {
	r := newBudgetRig(true)
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["p"] = domain.Spend{Tokens: 1_500}

	view := r.setCaps(t, "p", domain.Caps{})

	if len(view.History) == 0 || view.History[0].Kind != domain.CapTokens || view.History[0].New != nil {
		t.Errorf("history = %+v, want first the token cap unset", view.History)
	}
	if _, err := r.try("p"); err != nil {
		t.Fatalf("request after the cap unset: %v", err)
	}
}

// A change of the caps of a project unknown to the operator fails and stores nothing.
func TestBudgetWriteUnknownProject(t *testing.T) {
	r := newBudgetRig(true)

	_, err := r.op.SetCaps(context.Background(), "ghost", domain.Caps{Tokens: tokenCap(1_000)}, "local")

	var unknown *application.UnknownProjectError
	if !errors.As(err, &unknown) || unknown.Project != "ghost" {
		t.Fatalf("error = %v, want *UnknownProjectError for ghost", err)
	}
	if _, ok := r.budgets.saved["ghost"]; ok {
		t.Error("budget of ghost saved, want nothing stored")
	}
}

// Requirement « Budget reading »: the runs cancelled for budget during the month.
func TestBudgetReadListsRunsCancelledForBudgetThisMonth(t *testing.T) {
	r := newBudgetRigLimited(true, 1)
	asked := r.running(t, "p")
	byPerson := r.request(t, "p").Run.ID()
	if _, err := r.op.Cancel(context.Background(), byPerson); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	queued := r.request(t, "p").Run.ID()
	other := r.request(t, "q").Run.ID()
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["p"] = domain.Spend{Tokens: 1_500}
	r.capProject(t, "q", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["q"] = domain.Spend{Tokens: 1_500}
	if err := r.enforce(t); err != nil {
		t.Fatalf("EnforceBudgets: %v", err)
	}
	r.assertCancelledForBudget(t, other)

	view, err := r.op.Budget(context.Background(), "p")

	if err != nil {
		t.Fatalf("Budget: %v", err)
	}
	if view.Project != "p" || view.Reading.Tokens.Spent != 1_500 || view.Reading.Tokens.State != domain.CapExhausted {
		t.Errorf("view = %+v, want project p with 1 500 tokens spent, exhausted", view)
	}
	got := map[domain.RunID]bool{}
	for _, id := range view.Cancelled {
		got[id] = true
	}
	want := map[domain.RunID]bool{asked: true, queued: true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cancelled for budget = %v, want %s (asked, not finished) and %s (queued); not %s (by a person) nor %s (project q)",
			view.Cancelled, asked, queued, byPerson, other)
	}
}

// Scenario « Usage store down », on the reading of the budget.
func TestBudgetReadWhenSpendingFailsIsUnreadable(t *testing.T) {
	r := newBudgetRig(true)
	r.capProject(t, "p", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.fails["p"] = spendStoreDownError{}

	_, err := r.op.Budget(context.Background(), "p")

	var unreadable *application.BudgetUnreadableError
	if !errors.As(err, &unreadable) {
		t.Fatalf("error = %v, want *BudgetUnreadableError", err)
	}
	if unreadable.Project != "p" || !errors.Is(err, spendStoreDownError{}) {
		t.Errorf("error = %+v, want project p with the cause of the store chained", unreadable)
	}
}

// Scenario « Unpriced model under a euro cap »: the Budget page still reads the caps and the priced spend.
func TestBudgetReadWithUnpricedTokensUnderAEuroCap(t *testing.T) {
	r := newBudgetRig(true)
	r.capProject(t, "p", domain.Caps{Euros: euroCap(50)})
	r.spending.spends["p"] = domain.Spend{Tokens: 100_000, Model: euros(20), Unpriced: 40_000}

	view, err := r.op.Budget(context.Background(), "p")

	if err != nil {
		t.Fatalf("Budget: %v", err)
	}
	e := view.Reading.Euros
	if e.Spent != 20_000_000 || e.Cap == nil || *e.Cap != 50_000_000 {
		t.Errorf("euro reading = %+v, want 20 000 000 spent of a 50 000 000 cap", e)
	}
}

// Scenario « One unreadable project among several ».
func TestBudgetReadListKeepsTheReadableProjects(t *testing.T) {
	r := newBudgetRig(true)
	r.capProject(t, "acme", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.fails["acme"] = spendStoreDownError{}
	r.capProject(t, "beta", domain.Caps{Tokens: tokenCap(1_000)})
	r.spending.spends["beta"] = domain.Spend{Tokens: 400}

	entries, err := r.op.Budgets(context.Background())

	if err != nil {
		t.Fatalf("Budgets: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want acme then beta", entries)
	}
	acme, beta := entries[0], entries[1]
	var unreadable *application.BudgetUnreadableError
	if acme.Project != "acme" || acme.View != nil || !errors.As(acme.Err, &unreadable) {
		t.Errorf("acme = %+v, want no view and a *BudgetUnreadableError", acme)
	}
	if beta.Project != "beta" || beta.Err != nil || beta.View == nil || beta.View.Reading.Tokens.Spent != 400 {
		t.Errorf("beta = %+v, want its view with 400 tokens spent and no error", beta)
	}
}
