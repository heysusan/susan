package domain

import "time"

// Micros is an amount in millionths of a euro.
type Micros int64

// Month is a calendar month in UTC, held as its first instant.
type Month time.Time

// MonthOf gives the UTC calendar month that holds t.
func MonthOf(t time.Time) Month {
	u := t.UTC()
	return Month(time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC))
}

// Start is the first instant of the month.
func (m Month) Start() time.Time { return time.Time(m) }

// End is the last second of the month.
func (m Month) End() time.Time { return m.Next().Start().Add(-time.Second) }

// Next is the month that follows.
func (m Month) Next() Month { return Month(m.Start().AddDate(0, 1, 0)) }

type CapKind string

const (
	CapTokens CapKind = "tokens"
	CapEuros  CapKind = "euros"
)

// Caps holds the monthly caps of a project; nil is unset. Euros are micros.
type Caps struct {
	Tokens *uint64
	Euros  *Micros
}

func (c Caps) clone() Caps {
	var out Caps
	if c.Tokens != nil {
		v := *c.Tokens
		out.Tokens = &v
	}
	if c.Euros != nil {
		v := *c.Euros
		out.Euros = &v
	}
	return out
}

// euros gives the euro cap as micros cast to uint64, nil when unset.
func (c Caps) euros() *uint64 {
	if c.Euros == nil {
		return nil
	}
	v := uint64(*c.Euros)
	return &v
}

// Change is one entry of the history of the caps. Euro values are micros cast to uint64.
type Change struct {
	At     time.Time
	Author string
	Kind   CapKind
	Old    *uint64
	New    *uint64
}

type Spend struct {
	Tokens   uint64
	Model    Micros
	Cluster  Micros
	Unpriced uint64
}

// Euros is the priced spend, model and cluster, in micros.
func (s Spend) Euros() Micros { return s.Model + s.Cluster }

type CapState string

const (
	CapUnset     CapState = "unset"
	CapOK        CapState = "ok"
	CapWarning   CapState = "warning"
	CapExhausted CapState = "exhausted"
)

// WarningShare is the share of a cap, in percent, from which the cap reads warning.
const WarningShare = 80

var stateRank = map[CapState]int{CapUnset: 0, CapOK: 1, CapWarning: 2, CapExhausted: 3}

type CapReading struct {
	Kind      CapKind
	Spent     uint64
	Cap       *uint64
	Remaining int64
	Share     int
	State     CapState
}

func readCap(kind CapKind, spent uint64, limit *uint64) CapReading {
	r := CapReading{Kind: kind, Spent: spent, Cap: limit, State: CapUnset}
	if limit == nil {
		return r
	}
	r.Remaining = int64(*limit) - int64(spent)
	r.Share = int(spent * 100 / *limit)
	switch {
	case spent >= *limit:
		r.State = CapExhausted
	case spent*100 >= *limit*WarningShare:
		r.State = CapWarning
	default:
		r.State = CapOK
	}
	return r
}

type Reading struct {
	Month  Month
	Tokens CapReading
	Euros  CapReading
	State  CapState
}

// Exhausted gives the exhausted cap, the euro cap first when both are.
func (r Reading) Exhausted() (CapKind, bool) {
	if r.Euros.State == CapExhausted {
		return CapEuros, true
	}
	if r.Tokens.State == CapExhausted {
		return CapTokens, true
	}
	return "", false
}

type BudgetSnapshot struct {
	Project ProjectID
	Caps    Caps
	History []Change
}

// Budget holds the monthly caps of a project and their history, newest first.
type Budget struct {
	project ProjectID
	caps    Caps
	history []Change
}

func NewBudget(project ProjectID) *Budget { return &Budget{project: project} }

// RestoreBudget rebuilds a budget from its snapshot and rejects one that contradicts the model.
func RestoreBudget(s BudgetSnapshot) (*Budget, error) {
	if s.Caps.Tokens != nil && *s.Caps.Tokens == 0 {
		return nil, &InvalidBudgetError{Field: "caps.tokens"}
	}
	if s.Caps.Euros != nil && *s.Caps.Euros <= 0 {
		return nil, &InvalidBudgetError{Field: "caps.euros"}
	}
	for _, c := range s.History {
		if c.Kind != CapTokens && c.Kind != CapEuros {
			return nil, &InvalidBudgetError{Field: "history.kind"}
		}
	}
	return &Budget{project: s.Project, caps: s.Caps.clone(), history: append([]Change(nil), s.History...)}, nil
}

func (b *Budget) Project() ProjectID { return b.project }

func (b *Budget) Snapshot() BudgetSnapshot {
	return BudgetSnapshot{Project: b.project, Caps: b.caps.clone(), History: b.History()}
}

func (b *Budget) HasCap() bool { return b.caps.Tokens != nil || b.caps.Euros != nil }

func (b *Budget) Caps() Caps { return b.caps.clone() }

// Evaluate reads the spend of a month against the caps.
func (b *Budget) Evaluate(spend Spend, month Month) Reading {
	r := Reading{
		Month:  month,
		Tokens: readCap(CapTokens, spend.Tokens, b.caps.Tokens),
		Euros:  readCap(CapEuros, uint64(max(spend.Euros(), 0)), b.caps.euros()),
	}
	r.State = r.Tokens.State
	if stateRank[r.Euros.State] > stateRank[r.State] {
		r.State = r.Euros.State
	}
	return r
}

// SetMonthly replaces the caps and records one change per cap that moves.
func (b *Budget) SetMonthly(caps Caps, author string, now time.Time) error {
	if caps.Tokens != nil && *caps.Tokens == 0 {
		return &InvalidCapError{Kind: CapTokens}
	}
	if caps.Euros != nil && *caps.Euros <= 0 {
		return &InvalidCapError{Kind: CapEuros}
	}
	next := caps.clone()
	moves := []struct {
		kind     CapKind
		old, new *uint64
	}{
		{CapTokens, b.caps.Tokens, next.Tokens},
		{CapEuros, b.caps.euros(), next.euros()},
	}
	for _, m := range moves {
		if !sameCap(m.old, m.new) {
			b.history = append([]Change{{At: now, Author: author, Kind: m.kind, Old: m.old, New: m.new}}, b.history...)
		}
	}
	b.caps = next
	return nil
}

func sameCap(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// History gives the changes of the caps, newest first.
func (b *Budget) History() []Change { return append([]Change(nil), b.history...) }
