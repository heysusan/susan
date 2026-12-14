package application

import (
	"context"
	"log/slog"
	"net/url"
)

// OverrunNotice tells which cap of a project is exhausted, with its spend, its cap and the link to its budget page.
type OverrunNotice struct {
	Project, Kind string
	Spent, Cap    uint64
	Link          string
}

// OverrunNotifier tells you a cap of a project is exhausted.
type OverrunNotifier interface {
	NotifyOverrun(ctx context.Context, n OverrunNotice) error
}

// NotifiedOverruns keeps, per project, month and cap kind, the last state the watch read.
type NotifiedOverruns interface {
	Last(ctx context.Context, project, month, kind string) (exhausted, found bool, err error)
	Record(ctx context.Context, project, month, kind string, exhausted bool) error
}

// BudgetWatch notifies each transition of a cap to exhausted.
type BudgetWatch struct {
	Budgets  Budgets
	Notified NotifiedOverruns
	Notifier OverrunNotifier
	BaseURL  string
	Log      *slog.Logger
}

// Check reads the budgets once and notifies the caps that became exhausted since the last reading.
// An unreadable entry is skipped; a failed notification or store access is logged and left unrecorded, so the next
// check retries it.
func (w *BudgetWatch) Check(ctx context.Context) error {
	entries, err := w.Budgets.List(ctx)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Reading == nil {
			continue
		}
		month := e.Reading.MonthEnd.Format("2006-01")
		for _, c := range []struct {
			kind string
			r    CapReading
		}{{"tokens", e.Reading.Tokens}, {"euros", e.Reading.Euros}} {
			w.checkCap(ctx, e.Project, month, c.kind, c.r)
		}
	}
	return nil
}

func (w *BudgetWatch) checkCap(ctx context.Context, project, month, kind string, r CapReading) {
	exhausted := r.State == "exhausted"
	last, _, err := w.Notified.Last(ctx, project, month, kind)
	if err != nil {
		w.Log.Warn("budget watch: notified state unreadable", "project", project, "month", month, "kind", kind, "err", err)
		return
	}
	if last == exhausted {
		return
	}
	if exhausted {
		var capValue uint64
		if r.Cap != nil {
			capValue = *r.Cap
		}
		n := OverrunNotice{Project: project, Kind: kind, Spent: r.Spent, Cap: capValue,
			Link: w.BaseURL + "/budget?project=" + url.QueryEscape(project)}
		if err := w.Notifier.NotifyOverrun(ctx, n); err != nil {
			w.Log.Warn("budget watch: overrun notification failed", "project", project, "kind", kind, "err", err)
			return
		}
	}
	if err := w.Notified.Record(ctx, project, month, kind, exhausted); err != nil {
		w.Log.Warn("budget watch: notified state not recorded", "project", project, "month", month, "kind", kind, "err", err)
	}
}
