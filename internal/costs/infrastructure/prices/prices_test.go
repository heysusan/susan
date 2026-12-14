package prices

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/costs/domain"
)

func TestParseValidTable(t *testing.T) {
	data := []byte(`{
  "currency": "EUR",
  "models": [
    { "model": "claude-sonnet-5-5", "label": "Sonnet 5.5", "since": "2026-11-01",
      "input": "3.00", "output": "15.00", "cache": "0.30", "source": "price page, ECB rate of 2026-11-01" },
    { "model": "claude-sonnet-5-5", "label": "Sonnet 5.5", "since": "2026-11-15",
      "input": "2.50", "output": "12", "cache": "0.25", "source": "price page, ECB rate of 2026-11-15" }
  ]
}`)
	table, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	got, ok := table.Lookup("claude-sonnet-5-5", time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC))
	if !ok {
		t.Fatal("Lookup on 2026-11-20 found no entry")
	}
	want := domain.Price{
		Model: "claude-sonnet-5-5", Label: "Sonnet 5.5",
		Since: time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC),
		Input: 2_500_000, Output: 12_000_000, Cache: 250_000,
	}
	if got.Model != want.Model || got.Label != want.Label || !got.Since.Equal(want.Since) ||
		got.Input != want.Input || got.Output != want.Output || got.Cache != want.Cache {
		t.Fatalf("Lookup on 2026-11-20 = %+v, want %+v", got, want)
	}

	first, ok := table.Lookup("claude-sonnet-5-5", time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC))
	if !ok || first.Input != 3_000_000 {
		t.Fatalf("Lookup on 2026-11-02 = %+v, %v, want the entry of 2026-11-01", first, ok)
	}
}

func entry(model, label, since, input string) string {
	return `{ "model": "` + model + `", "label": "` + label + `", "since": "` + since +
		`", "input": "` + input + `", "output": "15", "cache": "0.30", "source": "s" }`
}

func file(currency string, entries ...string) []byte {
	models := ""
	for i, e := range entries {
		if i > 0 {
			models += ","
		}
		models += e
	}
	return []byte(`{ "currency": "` + currency + `", "models": [` + models + `] }`)
}

func TestParseRefuses(t *testing.T) {
	valid := entry("claude-sonnet-5-5", "Sonnet 5.5", "2026-11-01", "3")
	cases := []struct {
		name  string
		data  []byte
		cause func(error) bool
	}{
		{"malformed JSON", []byte(`{ "currency": "EUR", "models": [`), func(err error) bool {
			var syntax *json.SyntaxError
			return errors.As(err, &syntax)
		}},
		{"currency other than EUR", file("USD", valid), func(err error) bool {
			var currency *UnsupportedCurrencyError
			return errors.As(err, &currency) && currency.Currency == "USD"
		}},
		{"since not YYYY-MM-DD", file("EUR", entry("claude-sonnet-5-5", "Sonnet 5.5", "01/11/2026", "3")), func(err error) bool {
			var parse *time.ParseError
			return errors.As(err, &parse)
		}},
		{"price refused by ParseEuros", file("EUR", entry("claude-sonnet-5-5", "Sonnet 5.5", "2026-11-01", "3,5")), func(err error) bool {
			var amount *domain.InvalidAmountError
			return errors.As(err, &amount)
		}},
		{"incomplete entry refused by NewPriceTable", file("EUR", valid, entry("claude-haiku-5-5", "", "2026-11-01", "1")), func(err error) bool {
			var incomplete *domain.IncompletePriceError
			return errors.As(err, &incomplete) && incomplete.Index == 1
		}},
		{"duplicate entry refused by NewPriceTable", file("EUR", valid, valid), func(err error) bool {
			var duplicate *domain.DuplicatePriceError
			return errors.As(err, &duplicate) && duplicate.Model == "claude-sonnet-5-5" &&
				duplicate.Since.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse(c.data)
			var fileErr *PriceFileError
			if !errors.As(err, &fileErr) {
				t.Fatalf("Parse() error = %v, want *PriceFileError", err)
			}
			if !c.cause(err) {
				t.Fatalf("Parse() cause = %#v, want the cause of %s", fileErr.Err, c.name)
			}
		})
	}
}

func TestEmbeddedTableLoads(t *testing.T) {
	if _, err := Load(); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
}

// The runner pays Claude by a subscription (CLAUDE_CODE_OAUTH_TOKEN): a token has no marginal price. awf gives no model,
// so its usage is recorded under "unknown", priced at 0 € so that a cap in euros does not stop every run.
func TestTheEmbeddedTablePricesTheUnknownModelOfTheSubscriptionAtZero(t *testing.T) {
	table, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	// awf v0.13.2-susan.1 gives the model of a step: the models of the subscription are priced at 0 € too.
	for _, model := range []string{"unknown", "claude-fable-5-2", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"} {
		p, ok := table.Lookup(model, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
		if !ok {
			t.Errorf("Lookup(%q) found no entry: its runs are unpriced and a cap in euros stops every run", model)
			continue
		}
		if p.Input != 0 || p.Output != 0 || p.Cache != 0 {
			t.Errorf("price of %s = %+v, want 0 for each kind of token", model, p)
		}
	}
}
