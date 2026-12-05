// Package prices reads the price table of the models from the JSON file embedded in the binary.
package prices

import (
	_ "embed"
	"encoding/json"
	"time"

	"github.com/gplanchat/susan/internal/costs/domain"
)

//go:embed prices.json
var embedded []byte

// PriceFileError is every failure to read the price table; Err is the cause.
type PriceFileError struct{ Err error }

func (*PriceFileError) Error() string { return "The price table of the models cannot be read." }

func (e *PriceFileError) Unwrap() error { return e.Err }

// UnsupportedCurrencyError names the currency of a price file that is not EUR.
type UnsupportedCurrencyError struct{ Currency string }

func (*UnsupportedCurrencyError) Error() string { return "The price table is not in euros." }

// Parse reads a price table file.
func Parse(data []byte) (domain.PriceTable, error) {
	var file struct {
		Currency string `json:"currency"`
		Models   []struct {
			Model, Label, Since, Input, Output, Cache, Source string
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return domain.PriceTable{}, &PriceFileError{Err: err}
	}
	if file.Currency != "EUR" {
		return domain.PriceTable{}, &PriceFileError{Err: &UnsupportedCurrencyError{Currency: file.Currency}}
	}
	entries := make([]domain.Price, 0, len(file.Models))
	for _, m := range file.Models {
		since, err := time.Parse(time.DateOnly, m.Since)
		if err != nil {
			return domain.PriceTable{}, &PriceFileError{Err: err}
		}
		p := domain.Price{Model: m.Model, Label: m.Label, Since: since}
		for _, f := range []struct {
			s   string
			dst *domain.Micros
		}{{m.Input, &p.Input}, {m.Output, &p.Output}, {m.Cache, &p.Cache}} {
			if *f.dst, err = domain.ParseEuros(f.s); err != nil {
				return domain.PriceTable{}, &PriceFileError{Err: err}
			}
		}
		entries = append(entries, p)
	}
	table, err := domain.NewPriceTable(entries)
	if err != nil {
		return domain.PriceTable{}, &PriceFileError{Err: err}
	}
	return table, nil
}

// Load parses the embedded price table.
func Load() (domain.PriceTable, error) {
	return Parse(embedded)
}
