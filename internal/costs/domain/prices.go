package domain

import (
	"sort"
	"time"
)

// Price is an entry of the price table, in euros per million tokens.
type Price struct {
	Model, Label         string
	Since                time.Time
	Input, Output, Cache Micros
}

// PriceTable holds the entries of each model, sorted by Since.
type PriceTable struct {
	byModel map[string][]Price
}

// NewPriceTable checks the entries and indexes them by model.
func NewPriceTable(entries []Price) (PriceTable, error) {
	byModel := make(map[string][]Price)
	for i, p := range entries {
		if p.Model == "" || p.Label == "" || p.Since.IsZero() {
			return PriceTable{}, &IncompletePriceError{Index: i}
		}
		for _, q := range byModel[p.Model] {
			if q.Since.Equal(p.Since) {
				return PriceTable{}, &DuplicatePriceError{Model: p.Model, Since: p.Since}
			}
		}
		byModel[p.Model] = append(byModel[p.Model], p)
	}
	for _, ps := range byModel {
		sort.Slice(ps, func(i, j int) bool { return ps[i].Since.Before(ps[j].Since) })
	}
	return PriceTable{byModel: byModel}, nil
}

// Lookup returns the latest entry of the model whose Since is on or before at, in UTC.
func (t PriceTable) Lookup(model string, at time.Time) (Price, bool) {
	ps := t.byModel[model]
	for i := len(ps) - 1; i >= 0; i-- {
		if !ps[i].Since.After(at) {
			return ps[i], true
		}
	}
	return Price{}, false
}
