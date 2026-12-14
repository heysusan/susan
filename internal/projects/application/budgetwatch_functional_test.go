package application_test

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

// memNotified is a NotifiedOverruns in memory, keyed by project, month and kind.
type memNotified struct {
	states map[[3]string]bool
}

func (m *memNotified) Last(_ context.Context, project, month, kind string) (bool, bool, error) {
	exhausted, found := m.states[[3]string{project, month, kind}]
	return exhausted, found, nil
}

func (m *memNotified) Record(_ context.Context, project, month, kind string, exhausted bool) error {
	if m.states == nil {
		m.states = map[[3]string]bool{}
	}
	m.states[[3]string{project, month, kind}] = exhausted
	return nil
}

// fakeOverrunNotifier records each notice it sends, and fails while fail is set.
type fakeOverrunNotifier struct {
	sent []application.OverrunNotice
	fail error
}

func (f *fakeOverrunNotifier) NotifyOverrun(_ context.Context, n application.OverrunNotice) error {
	if f.fail != nil {
		return f.fail
	}
	f.sent = append(f.sent, n)
	return nil
}

// errNotifyDown is the failure of the fake notifier.
var errNotifyDown = errors.New("notifier down")

var (
	december = time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	january  = time.Date(2027, 1, 31, 23, 59, 59, 0, time.UTC)
)

// capOf builds the reading of one cap of 1000 in the given state.
func capOf(state string) application.CapReading {
	c := uint64(1000)
	spent := uint64(500)
	if state == "exhausted" {
		spent = 1200
	}
	return application.CapReading{Spent: spent, Cap: &c, Remaining: int64(c) - int64(spent), State: state}
}

func entryOf(project string, monthEnd time.Time, tokens, euros string) application.BudgetEntry {
	return application.BudgetEntry{Project: project, Reading: &application.BudgetReading{
		Project: project, MonthEnd: monthEnd, Tokens: capOf(tokens), Euros: capOf(euros),
	}}
}

type watchRig struct {
	budgets  *fakeBudgets
	notified *memNotified
	notifier *fakeOverrunNotifier
	watch    *application.BudgetWatch
}

func newWatchRig(entries ...application.BudgetEntry) *watchRig {
	r := &watchRig{budgets: &fakeBudgets{entries: entries}, notified: &memNotified{}, notifier: &fakeOverrunNotifier{}}
	r.watch = &application.BudgetWatch{
		Budgets: r.budgets, Notified: r.notified, Notifier: r.notifier,
		BaseURL: "https://dashboard.example", Log: slog.New(slog.DiscardHandler),
	}
	return r
}

func (r *watchRig) check(t *testing.T) {
	t.Helper()
	if err := r.watch.Check(context.Background()); err != nil {
		t.Fatalf("Check: err = %v, want nil", err)
	}
}

func TestBudgetWatchNotifiesOncePerExhaustion(t *testing.T) {
	r := newWatchRig(entryOf("acme", december, "ok", "exhausted"))

	r.check(t)
	r.check(t)

	want := []application.OverrunNotice{{Project: "acme", Kind: "euros", Spent: 1200, Cap: 1000, Link: "https://dashboard.example/budget?project=acme"}}
	if !reflect.DeepEqual(r.notifier.sent, want) {
		t.Errorf("sent = %+v, want %+v", r.notifier.sent, want)
	}
}

func TestBudgetWatchNotifiesAgainAfterTheCapWasNotExhausted(t *testing.T) {
	r := newWatchRig(entryOf("acme", december, "ok", "exhausted"))
	r.check(t)
	r.budgets.entries = []application.BudgetEntry{entryOf("acme", december, "ok", "ok")}
	r.check(t)
	r.budgets.entries = []application.BudgetEntry{entryOf("acme", december, "ok", "exhausted")}
	r.check(t)

	if len(r.notifier.sent) != 2 {
		t.Errorf("sent %d notifications (%+v), want 2", len(r.notifier.sent), r.notifier.sent)
	}
}

func TestBudgetWatchNotifiesEachCapOfOneSpend(t *testing.T) {
	r := newWatchRig(entryOf("acme", december, "exhausted", "exhausted"))

	r.check(t)

	kinds := map[string]int{}
	for _, n := range r.notifier.sent {
		kinds[n.Kind]++
	}
	if !reflect.DeepEqual(kinds, map[string]int{"tokens": 1, "euros": 1}) {
		t.Errorf("notifications per kind = %v, want one for tokens and one for euros", kinds)
	}
}

func TestBudgetWatchRetriesAFailedNotification(t *testing.T) {
	r := newWatchRig(entryOf("acme", december, "ok", "exhausted"))
	r.notifier.fail = errNotifyDown

	r.check(t)
	if exhausted, _, _ := r.notified.Last(context.Background(), "acme", "2026-12", "euros"); exhausted {
		t.Fatalf("a failed notification is recorded exhausted, want it left unrecorded")
	}
	r.notifier.fail = nil
	r.check(t)
	r.check(t)

	if len(r.notifier.sent) != 1 {
		t.Errorf("sent %d notifications (%+v), want 1 once the notifier recovers", len(r.notifier.sent), r.notifier.sent)
	}
	if exhausted, found, _ := r.notified.Last(context.Background(), "acme", "2026-12", "euros"); !exhausted || !found {
		t.Errorf("state after the sent notification = (%v, %v), want recorded exhausted", exhausted, found)
	}
}

func TestBudgetWatchSkipsAnUnreadableEntry(t *testing.T) {
	r := newWatchRig(
		application.BudgetEntry{Project: "acme", Refusal: &application.Refusal{Code: "budget_unreadable", Title: "Spend unreadable", Hint: "Retry later."}},
		entryOf("beta", december, "exhausted", "ok"),
	)

	r.check(t)

	for key := range r.notified.states {
		if key[0] == "acme" {
			t.Errorf("recorded %v for the unreadable entry, want nothing", key)
		}
	}
	want := []application.OverrunNotice{{Project: "beta", Kind: "tokens", Spent: 1200, Cap: 1000, Link: "https://dashboard.example/budget?project=beta"}}
	if !reflect.DeepEqual(r.notifier.sent, want) {
		t.Errorf("sent = %+v, want %+v", r.notifier.sent, want)
	}
}

func TestBudgetWatchNewMonthNotifiesAgain(t *testing.T) {
	r := newWatchRig(entryOf("acme", december, "ok", "exhausted"))
	r.check(t)
	if exhausted, found, _ := r.notified.Last(context.Background(), "acme", "2026-12", "euros"); !exhausted || !found {
		t.Fatalf("December state = (%v, %v), want recorded exhausted", exhausted, found)
	}
	r.budgets.entries = []application.BudgetEntry{entryOf("acme", january, "ok", "exhausted")}

	r.check(t)

	if len(r.notifier.sent) != 2 {
		t.Errorf("sent %d notifications (%+v), want 2: one in December, one in January", len(r.notifier.sent), r.notifier.sent)
	}
}
