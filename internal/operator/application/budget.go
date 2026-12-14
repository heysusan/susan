package application

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// EnforceBudgets cancels, with the cause budget, the open runs of every project whose spend of the month has reached
// a cap. A failure on one project joins the returned error and does not stop the others.
func (o *Operator) EnforceBudgets(ctx context.Context) error {
	if o.d.Budgets == nil || o.d.Spending == nil {
		return nil
	}
	budgets, err := o.d.Budgets.All(ctx)
	if err != nil {
		return dep("budgets", "all", err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var errs []error
	over := map[domain.ProjectID]bool{}
	for _, b := range budgets {
		err := o.checkBudget(ctx, b.Project())
		var exhausted *BudgetExhaustedError
		switch {
		case errors.As(err, &exhausted):
			over[b.Project()] = true
		case err != nil:
			// An unreadable spend stops nothing: the next pass reads it again.
			o.log.Warn("budget not enforced", "project", b.Project(), "error", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(append(errs, o.stopOver(ctx, over))...)
}

// stopOver cancels, with the cause budget, the open runs of the projects of over, then moves the queue. The caller
// holds o.mu.
func (o *Operator) stopOver(ctx context.Context, over map[domain.ProjectID]bool) error {
	if len(over) == 0 {
		return nil
	}
	open, err := o.d.Runs.Open(ctx)
	if err != nil {
		return dep("runs", "open", err)
	}
	var errs []error
	// Every run of a project over its cap is cancelled before the queue moves, so none of them starts in between.
	for _, run := range open {
		if !over[run.Project()] || run.CancelRequested() {
			continue
		}
		if err := o.cancel(ctx, run, domain.CancelBudget); err != nil {
			errs = append(errs, err)
		}
	}
	if err := o.schedule(ctx); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// BudgetView is the reading of the budget of a project for the current month: the reading of its caps, the runs
// cancelled for budget during the month, and the history of the cap changes, newest first.
type BudgetView struct {
	Project   domain.ProjectID
	Reading   domain.Reading
	Cancelled []domain.RunID
	History   []domain.Change
}

// BudgetEntry is one project of the list of the budgets: exactly one of View and Err is set, Err being a
// *BudgetUnreadableError.
type BudgetEntry struct {
	Project domain.ProjectID
	View    *BudgetView
	Err     error
}

// Budget reads the budget of a project for the current month. A spend that cannot be read is a
// *BudgetUnreadableError.
func (o *Operator) Budget(ctx context.Context, project domain.ProjectID) (BudgetView, error) {
	b, err := o.d.Budgets.Get(ctx, project)
	if err != nil {
		return BudgetView{}, dep("budgets", "get", err)
	}
	return o.budgetView(ctx, b)
}

// Budgets reads the budget of every project that has one, in project order. A project whose spend cannot be read
// keeps its entry, with its error.
func (o *Operator) Budgets(ctx context.Context) ([]BudgetEntry, error) {
	all, err := o.d.Budgets.All(ctx)
	if err != nil {
		return nil, dep("budgets", "all", err)
	}
	slices.SortFunc(all, func(a, b *domain.Budget) int { return cmp.Compare(a.Project(), b.Project()) })
	entries := make([]BudgetEntry, 0, len(all))
	for _, b := range all {
		entry := BudgetEntry{Project: b.Project()}
		view, err := o.budgetView(ctx, b)
		var unreadable *BudgetUnreadableError
		switch {
		case errors.As(err, &unreadable):
			entry.Err = err
		case err != nil:
			return nil, err
		default:
			entry.View = &view
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// SetCaps replaces the monthly caps of a project, records the change under author and stops its runs when a cap is
// reached.
func (o *Operator) SetCaps(ctx context.Context, project domain.ProjectID, caps domain.Caps, author string) (BudgetView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	known, err := o.d.Projects.Known(ctx, project)
	if err != nil {
		return BudgetView{}, dep("projects", "known", err)
	}
	if !known {
		return BudgetView{}, &UnknownProjectError{Project: project}
	}
	b, err := o.d.Budgets.Get(ctx, project)
	if err != nil {
		return BudgetView{}, dep("budgets", "get", err)
	}
	if err := b.SetMonthly(caps, author, o.d.Clock()); err != nil {
		return BudgetView{}, err
	}
	if err := o.d.Budgets.Save(ctx, b); err != nil {
		return BudgetView{}, dep("budgets", "save", err)
	}
	var exhausted *BudgetExhaustedError
	if err := o.checkBudget(ctx, project); errors.As(err, &exhausted) {
		if err := o.stopOver(ctx, map[domain.ProjectID]bool{project: true}); err != nil {
			return BudgetView{}, err
		}
	}
	return o.budgetView(ctx, b)
}

// budgetView reads a budget against the spend of the current month and lists the runs cancelled for budget in it.
func (o *Operator) budgetView(ctx context.Context, b *domain.Budget) (BudgetView, error) {
	now := o.d.Clock()
	month := domain.MonthOf(now)
	var spend domain.Spend
	if o.d.Spending != nil {
		var err error
		if spend, err = o.d.Spending.MonthSpend(ctx, b.Project(), month, now); err != nil {
			return BudgetView{}, &BudgetUnreadableError{Project: b.Project(), Err: err}
		}
	}
	runs, err := o.d.Runs.OfProject(ctx, b.Project())
	if err != nil {
		return BudgetView{}, dep("runs", "of project", err)
	}
	view := BudgetView{Project: b.Project(), Reading: b.Evaluate(spend, month), Cancelled: []domain.RunID{}, History: b.History()}
	for _, run := range runs {
		// A run asked to stop and not finished yet is still open, so it belongs to the current month.
		inMonth := run.FinishedAt().IsZero() || !run.FinishedAt().Before(month.Start())
		if run.CancelCause() == domain.CancelBudget && inMonth {
			view.Cancelled = append(view.Cancelled, run.ID())
		}
	}
	return view, nil
}
