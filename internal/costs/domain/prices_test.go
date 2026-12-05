package domain

import (
	"errors"
	"testing"
	"time"
)

func day(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestParseEuros(t *testing.T) {
	accepted := []struct {
		in   string
		want Micros
	}{
		{"3", 3_000_000},
		{"0.30", 300_000},
		{"0.000001", 1},
	}
	for _, c := range accepted {
		t.Run("accepts "+c.in, func(t *testing.T) {
			got, err := ParseEuros(c.in)
			if err != nil {
				t.Fatalf("ParseEuros(%q) error = %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("ParseEuros(%q) = %d, want %d", c.in, got, c.want)
			}
		})
	}
	for _, in := range []string{"-1", "1,5", "0.0000001", ""} {
		t.Run("refuses "+in, func(t *testing.T) {
			_, err := ParseEuros(in)
			var invalid *InvalidAmountError
			if !errors.As(err, &invalid) {
				t.Fatalf("ParseEuros(%q) error = %v, want *InvalidAmountError", in, err)
			}
		})
	}
}

func TestPriceLookupByDate(t *testing.T) {
	table, err := NewPriceTable([]Price{
		{Model: "claude-sonnet-5-5", Label: "Sonnet 5.5", Since: day("2026-11-15"), Input: 4_000_000, Output: 16_000_000, Cache: 400_000},
		{Model: "claude-sonnet-5-5", Label: "Sonnet 5.5", Since: day("2026-11-01"), Input: 3_000_000, Output: 15_000_000, Cache: 300_000},
	})
	if err != nil {
		t.Fatalf("NewPriceTable error = %v", err)
	}

	t.Run("Price changed during the month", func(t *testing.T) {
		started := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
		p, ok := table.Lookup("claude-sonnet-5-5", started)
		if !ok {
			t.Fatal("Lookup found no entry")
		}
		if !p.Since.Equal(day("2026-11-15")) || p.Input != 4_000_000 {
			t.Fatalf("Lookup = %+v, want the entry of 2026-11-15", p)
		}
	})

	t.Run("Run started before the first entry", func(t *testing.T) {
		started := time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)
		if p, ok := table.Lookup("claude-sonnet-5-5", started); ok {
			t.Fatalf("Lookup = %+v, want no entry", p)
		}
	})

	t.Run("entry applies from 00:00 UTC of its date", func(t *testing.T) {
		// 00:30 in UTC+1 is 23:30 UTC on 2026-11-14: the entry of 2026-11-15 does not apply yet.
		started := time.Date(2026, 11, 15, 0, 30, 0, 0, time.FixedZone("UTC+1", 3600))
		p, ok := table.Lookup("claude-sonnet-5-5", started)
		if !ok || !p.Since.Equal(day("2026-11-01")) {
			t.Fatalf("Lookup = %+v, %v, want the entry of 2026-11-01", p, ok)
		}
	})
}

func TestNewPriceTableRefuses(t *testing.T) {
	t.Run("empty label", func(t *testing.T) {
		_, err := NewPriceTable([]Price{
			{Model: "claude-sonnet-5-5", Label: "Sonnet 5.5", Since: day("2026-11-01")},
			{Model: "claude-haiku-5-5", Label: "", Since: day("2026-11-01")},
		})
		var incomplete *IncompletePriceError
		if !errors.As(err, &incomplete) {
			t.Fatalf("error = %v, want *IncompletePriceError", err)
		}
		if incomplete.Index != 1 {
			t.Fatalf("Index = %d, want 1", incomplete.Index)
		}
	})

	t.Run("duplicate model and date", func(t *testing.T) {
		_, err := NewPriceTable([]Price{
			{Model: "claude-sonnet-5-5", Label: "Sonnet 5.5", Since: day("2026-11-01")},
			{Model: "claude-sonnet-5-5", Label: "Sonnet 5.5", Since: day("2026-11-01")},
		})
		var dup *DuplicatePriceError
		if !errors.As(err, &dup) {
			t.Fatalf("error = %v, want *DuplicatePriceError", err)
		}
		if dup.Model != "claude-sonnet-5-5" || !dup.Since.Equal(day("2026-11-01")) {
			t.Fatalf("DuplicatePriceError = %+v, want claude-sonnet-5-5 on 2026-11-01", dup)
		}
	})
}
