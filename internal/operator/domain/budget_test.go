package domain

import (
	"errors"
	"testing"
	"time"
)

const euro Micros = 1_000_000

func tokensCap(v uint64) *uint64 { return &v }

func eurosCap(v Micros) *Micros { return &v }

func microsValue(v Micros) *uint64 { u := uint64(v); return &u }

var december = MonthOf(time.Date(2026, time.December, 12, 10, 0, 0, 0, time.UTC))

func cappedBudget(t *testing.T, caps Caps) *Budget {
	t.Helper()
	b := NewBudget("acme")
	if err := b.SetMonthly(caps, "local", time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("SetMonthly: %v", err)
	}
	return b
}

func sameValue(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameChange(a, b Change) bool {
	return a.At.Equal(b.At) && a.Author == b.Author && a.Kind == b.Kind && sameValue(a.Old, b.Old) && sameValue(a.New, b.New)
}

func TestBudgetUnsetCapLimitsNothing(t *testing.T) {
	t.Run("token cap only", func(t *testing.T) {
		b := cappedBudget(t, Caps{Tokens: tokensCap(2_000_000)})
		r := b.Evaluate(Spend{Tokens: 1_500_000, Model: 90 * euro}, december)
		if _, exhausted := r.Exhausted(); exhausted {
			t.Fatal("a spend under the token cap and no euro cap reads exhausted")
		}
		if r.Euros.State != CapUnset || r.Euros.Cap != nil {
			t.Fatalf("euro cap: state %q cap %v, want unset and nil", r.Euros.State, r.Euros.Cap)
		}
		if r.Tokens.State != CapOK {
			t.Fatalf("token cap: state %q, want ok", r.Tokens.State)
		}
		if r.State != CapOK {
			t.Fatalf("budget state %q, want ok", r.State)
		}
	})
	t.Run("new project", func(t *testing.T) {
		b := NewBudget("acme")
		if b.Project() != "acme" {
			t.Fatalf("project %q, want acme", b.Project())
		}
		if b.HasCap() {
			t.Fatal("a new budget has a cap")
		}
		if c := b.Caps(); c.Tokens != nil || c.Euros != nil {
			t.Fatalf("caps %+v, want both unset", c)
		}
		r := b.Evaluate(Spend{Tokens: 50_000_000, Model: 1_000 * euro}, december)
		if r.Tokens.State != CapUnset || r.Euros.State != CapUnset || r.State != CapUnset {
			t.Fatalf("states %q %q %q, want unset", r.Tokens.State, r.Euros.State, r.State)
		}
		if _, exhausted := r.Exhausted(); exhausted {
			t.Fatal("a budget without a cap reads exhausted")
		}
	})
}

func TestBudgetZeroCapIsInvalid(t *testing.T) {
	cases := []struct {
		name string
		caps Caps
		kind CapKind
	}{
		{"euros", Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(0)}, CapEuros},
		{"tokens", Caps{Tokens: tokensCap(0), Euros: eurosCap(50 * euro)}, CapTokens},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := cappedBudget(t, Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(50 * euro)})
			before := len(b.History())
			if before != 2 {
				t.Fatalf("history of %d entries before the change, want 2", before)
			}
			err := b.SetMonthly(c.caps, "local", time.Date(2026, time.December, 2, 9, 0, 0, 0, time.UTC))
			var invalid *InvalidCapError
			if !errors.As(err, &invalid) {
				t.Fatalf("error %v, want *InvalidCapError", err)
			}
			if invalid.Kind != c.kind {
				t.Fatalf("kind %q, want %q", invalid.Kind, c.kind)
			}
			got := b.Caps()
			if got.Tokens == nil || *got.Tokens != 1_000_000 || got.Euros == nil || *got.Euros != 50*euro {
				t.Fatalf("caps changed to %+v", got)
			}
			if len(b.History()) != before {
				t.Fatalf("history of %d entries, want %d", len(b.History()), before)
			}
		})
	}
}

func TestBudgetCapStates(t *testing.T) {
	cases := []struct {
		name   string
		tokens uint64
		want   CapState
		share  int
	}{
		{"79 % is ok", 799_999, CapOK, 79},
		{"80 % is warning", 800_000, CapWarning, 80},
		{"100 % is exhausted", 1_000_000, CapExhausted, 100},
		{"above the cap is exhausted", 1_200_000, CapExhausted, 120},
	}
	b := cappedBudget(t, Caps{Tokens: tokensCap(1_000_000)})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := b.Evaluate(Spend{Tokens: c.tokens}, december)
			if r.Tokens.State != c.want || r.Tokens.Share != c.share {
				t.Fatalf("state %q share %d, want %q %d", r.Tokens.State, r.Tokens.Share, c.want, c.share)
			}
			if r.State != c.want {
				t.Fatalf("budget state %q, want %q", r.State, c.want)
			}
		})
	}
	t.Run("unset cap is unset", func(t *testing.T) {
		r := b.Evaluate(Spend{Tokens: 10, Model: 500 * euro}, december)
		if r.Euros.State != CapUnset {
			t.Fatalf("euro state %q, want unset", r.Euros.State)
		}
	})
	t.Run("budget takes the worst of two", func(t *testing.T) {
		both := cappedBudget(t, Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(50 * euro)})
		r := both.Evaluate(Spend{Tokens: 820_000, Model: 10 * euro}, december)
		if r.Tokens.State != CapWarning || r.Euros.State != CapOK || r.State != CapWarning {
			t.Fatalf("states tokens %q euros %q budget %q, want warning ok warning", r.Tokens.State, r.Euros.State, r.State)
		}
		r = both.Evaluate(Spend{Tokens: 100_000, Model: 50 * euro}, december)
		if r.Tokens.State != CapOK || r.Euros.State != CapExhausted || r.State != CapExhausted {
			t.Fatalf("states tokens %q euros %q budget %q, want ok exhausted exhausted", r.Tokens.State, r.Euros.State, r.State)
		}
	})
}

func TestBudgetEuroCapFirst(t *testing.T) {
	b := cappedBudget(t, Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(10 * euro)})
	r := b.Evaluate(Spend{Tokens: 600_000, Model: 8 * euro, Cluster: 2 * euro}, december)
	if r.Euros.State != CapExhausted || r.Tokens.State != CapOK {
		t.Fatalf("states euros %q tokens %q, want exhausted ok", r.Euros.State, r.Tokens.State)
	}
	kind, exhausted := r.Exhausted()
	if !exhausted || kind != CapEuros {
		t.Fatalf("Exhausted gives %q %v, want euros true", kind, exhausted)
	}
}

func TestBudgetBothCapsReachedByOneSpend(t *testing.T) {
	b := cappedBudget(t, Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(10 * euro)})
	r := b.Evaluate(Spend{Tokens: 1_000_000, Model: 10 * euro}, december)
	if r.Tokens.State != CapExhausted || r.Euros.State != CapExhausted || r.State != CapExhausted {
		t.Fatalf("states tokens %q euros %q budget %q, want all exhausted", r.Tokens.State, r.Euros.State, r.State)
	}
	kind, exhausted := r.Exhausted()
	if !exhausted || kind != CapEuros {
		t.Fatalf("Exhausted gives %q %v, want euros true", kind, exhausted)
	}
}

func TestBudgetSetMonthlyRecordsOneChangePerMovedCap(t *testing.T) {
	b := cappedBudget(t, Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(50 * euro)})
	at := time.Date(2026, time.December, 12, 14, 5, 0, 0, time.UTC)
	if err := b.SetMonthly(Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(80 * euro)}, "local", at); err != nil {
		t.Fatalf("SetMonthly: %v", err)
	}
	h := b.History()
	if len(h) != 3 {
		t.Fatalf("history of %d entries, want 3", len(h))
	}
	want := Change{At: at, Author: "local", Kind: CapEuros, Old: microsValue(50 * euro), New: microsValue(80 * euro)}
	if !sameChange(h[0], want) {
		t.Fatalf("newest entry %+v, want %+v", h[0], want)
	}
	if *h[0].Old != 50_000_000 || *h[0].New != 80_000_000 {
		t.Fatalf("old %d new %d, want 50000000 80000000", *h[0].Old, *h[0].New)
	}
	if c := b.Caps(); c.Euros == nil || *c.Euros != 80*euro {
		t.Fatalf("euro cap %v, want 80 €", c.Euros)
	}
	t.Run("no cap moves", func(t *testing.T) {
		if err := b.SetMonthly(Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(80 * euro)}, "local", at.Add(time.Hour)); err != nil {
			t.Fatalf("SetMonthly: %v", err)
		}
		if len(b.History()) != 3 {
			t.Fatalf("history of %d entries, want 3", len(b.History()))
		}
	})
}

func TestBudgetHistoryNewestFirst(t *testing.T) {
	t1 := time.Date(2026, time.November, 3, 8, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, time.November, 20, 9, 30, 0, 0, time.UTC)
	t3 := time.Date(2026, time.December, 12, 14, 5, 0, 0, time.UTC)
	t4 := time.Date(2026, time.December, 15, 7, 45, 0, 0, time.UTC)
	b := NewBudget("acme")
	steps := []struct {
		caps   Caps
		author string
		at     time.Time
	}{
		{Caps{Tokens: tokensCap(1_000_000)}, "alice", t1},
		{Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(50 * euro)}, "local", t2},
		{Caps{Tokens: tokensCap(1_000_000), Euros: eurosCap(80 * euro)}, "local", t3},
		{Caps{Euros: eurosCap(80 * euro)}, "bob", t4},
	}
	for _, s := range steps {
		if err := b.SetMonthly(s.caps, s.author, s.at); err != nil {
			t.Fatalf("SetMonthly at %s: %v", s.at, err)
		}
	}
	want := []Change{
		{At: t4, Author: "bob", Kind: CapTokens, Old: tokensCap(1_000_000), New: nil},
		{At: t3, Author: "local", Kind: CapEuros, Old: microsValue(50 * euro), New: microsValue(80 * euro)},
		{At: t2, Author: "local", Kind: CapEuros, Old: nil, New: microsValue(50 * euro)},
		{At: t1, Author: "alice", Kind: CapTokens, Old: nil, New: tokensCap(1_000_000)},
	}
	h := b.History()
	if len(h) != len(want) {
		t.Fatalf("history of %d entries, want %d", len(h), len(want))
	}
	for i := range want {
		if !sameChange(h[i], want[i]) {
			t.Fatalf("entry %d is %+v, want %+v", i, h[i], want[i])
		}
	}
}

func TestBudgetNextMonth(t *testing.T) {
	last := time.Date(2026, time.December, 31, 23, 59, 59, 0, time.UTC)
	m := MonthOf(last)
	if want := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC); !m.Start().Equal(want) {
		t.Fatalf("start %s, want %s", m.Start(), want)
	}
	newYear := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	if !m.Next().Start().Equal(newYear) {
		t.Fatalf("next start %s, want %s", m.Next().Start(), newYear)
	}
	b := cappedBudget(t, Caps{Euros: eurosCap(50 * euro)})
	if r := b.Evaluate(Spend{Model: 52 * euro}, m); r.Euros.State != CapExhausted {
		t.Fatalf("December state %q, want exhausted", r.Euros.State)
	}
	r := b.Evaluate(Spend{}, MonthOf(newYear))
	if r.Euros.State != CapOK || r.Euros.Spent != 0 || !sameValue(r.Euros.Cap, microsValue(50*euro)) {
		t.Fatalf("January euro reading %+v, want ok, 0 spent, cap 50 €", r.Euros)
	}
	if _, exhausted := r.Exhausted(); exhausted {
		t.Fatal("January reads exhausted")
	}
	if !r.Month.Start().Equal(newYear) {
		t.Fatalf("reading month starts %s, want %s", r.Month.Start(), newYear)
	}
}

func TestBudgetOverrunShownAsMeasured(t *testing.T) {
	b := cappedBudget(t, Caps{Tokens: tokensCap(1_000_000)})
	r := b.Evaluate(Spend{Tokens: 990_000 + 30_000}, december)
	if r.Tokens.Remaining != -20_000 {
		t.Fatalf("remaining %d, want -20000", r.Tokens.Remaining)
	}
	if r.Tokens.Spent != 1_020_000 || r.Tokens.State != CapExhausted {
		t.Fatalf("spent %d state %q, want 1020000 exhausted", r.Tokens.Spent, r.Tokens.State)
	}
}

func TestBudgetReading(t *testing.T) {
	spend := Spend{Tokens: 200_000, Model: 30 * euro, Cluster: 10 * euro}
	if spend.Euros() != 40*euro {
		t.Fatalf("spend in euros %d, want 40 €", spend.Euros())
	}
	b := cappedBudget(t, Caps{Euros: eurosCap(50 * euro)})
	r := b.Evaluate(spend, december)
	e := r.Euros
	if e.Kind != CapEuros || e.Spent != 40_000_000 || !sameValue(e.Cap, microsValue(50*euro)) {
		t.Fatalf("euro reading %+v, want euros, 40 € of 50 €", e)
	}
	if e.Remaining != 10_000_000 || e.Share != 80 || e.State != CapWarning {
		t.Fatalf("remaining %d share %d state %q, want 10000000 80 warning", e.Remaining, e.Share, e.State)
	}
	if r.Tokens.Kind != CapTokens {
		t.Fatalf("token reading kind %q, want tokens", r.Tokens.Kind)
	}
	if want := time.Date(2026, time.December, 31, 23, 59, 59, 0, time.UTC); !r.Month.End().Equal(want) {
		t.Fatalf("end of month %s, want %s", r.Month.End(), want)
	}
}

func TestBudgetRestoreUnknownKind(t *testing.T) {
	s := BudgetSnapshot{
		Project: "acme",
		Caps:    Caps{Euros: eurosCap(50 * euro)},
		History: []Change{{At: time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC), Author: "local", Kind: "dollars", New: microsValue(50 * euro)}},
	}
	b, err := RestoreBudget(s)
	var invalid *InvalidBudgetError
	if !errors.As(err, &invalid) {
		t.Fatalf("error %v, want *InvalidBudgetError", err)
	}
	if b != nil {
		t.Fatal("a budget is restored from an unknown kind")
	}
}
