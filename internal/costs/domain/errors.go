package domain

import "time"

// Messages are stable; the context is in the typed fields.

// InvalidAmountError is returned by ParseEuros for a string that is not a decimal number of euros.
type InvalidAmountError struct{}

func (*InvalidAmountError) Error() string {
	return "The amount is not a decimal number of euros with at most 6 decimals."
}

// IncompletePriceError names the entry of the table that lacks a model, a label or a date.
type IncompletePriceError struct{ Index int }

func (*IncompletePriceError) Error() string { return "A price entry lacks its model, label or date." }

// DuplicatePriceError names the model and the date given twice in the table.
type DuplicatePriceError struct {
	Model string
	Since time.Time
}

func (*DuplicatePriceError) Error() string { return "Two price entries share a model and a date." }
