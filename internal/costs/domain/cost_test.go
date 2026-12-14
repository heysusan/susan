package domain

import (
	"testing"
	"time"
)

const gib = 1 << 30

var started = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func sonnetTable(t *testing.T) PriceTable {
	t.Helper()
	table, err := NewPriceTable([]Price{
		{Model: "claude-sonnet-5-5", Label: "Sonnet 5.5", Since: day("2026-11-01"), Input: 3_000_000, Output: 15_000_000, Cache: 300_000},
	})
	if err != nil {
		t.Fatalf("NewPriceTable error = %v", err)
	}
	return table
}

func finished(d time.Duration) RunFacts {
	return RunFacts{ID: "r1", Project: "susan", StartedAt: started, FinishedAt: started.Add(d)}
}

func line(c Cost, model string) (ModelLine, bool) {
	for _, l := range c.Models {
		if l.Model == model {
			return l, true
		}
	}
	return ModelLine{}, false
}

// Scenario « Known breakdown ».
func TestRunCostKnownBreakdown(t *testing.T) {
	r := finished(time.Hour)
	r.Usage = []ModelUsage{{Model: "claude-sonnet-5-5", Total: 110_000, Input: 100_000, Output: 10_000, BreakdownKnown: true}}

	c := RunCost(r, sonnetTable(t), nil, started.Add(2*time.Hour))

	if c.ModelAmount != 450_000 {
		t.Fatalf("ModelAmount = %d, want 450000", c.ModelAmount)
	}
	l, ok := line(c, "claude-sonnet-5-5")
	if !ok || !l.Priced || l.Estimated || l.Label != "Sonnet 5.5" || l.Amount != 450_000 || l.Tokens != 110_000 {
		t.Fatalf("line = %+v, %v, want Sonnet 5.5 priced at 450000 for 110000 tokens", l, ok)
	}
	if c.Estimated {
		t.Fatal("Estimated = true, want false")
	}
}

// Scenario « Total only ».
func TestRunCostTotalOnly(t *testing.T) {
	r := finished(time.Hour)
	r.Usage = []ModelUsage{{Model: "claude-sonnet-5-5", Total: 100_000}}

	c := RunCost(r, sonnetTable(t), nil, started.Add(2*time.Hour))

	if c.ModelAmount != 1_500_000 {
		t.Fatalf("ModelAmount = %d, want 1500000", c.ModelAmount)
	}
	if !c.Estimated {
		t.Fatal("Estimated = false, want true")
	}
	if l, ok := line(c, "claude-sonnet-5-5"); !ok || !l.Estimated {
		t.Fatalf("line = %+v, %v, want an estimated line", l, ok)
	}
}

// Scenario « Unknown model ».
func TestRunCostUnpricedModel(t *testing.T) {
	r := finished(time.Hour)
	r.Usage = []ModelUsage{
		{Model: "claude-sonnet-5-5", Total: 110_000, Input: 100_000, Output: 10_000, BreakdownKnown: true},
		{Model: "unknown", Total: 40_000},
	}

	c := RunCost(r, sonnetTable(t), nil, started.Add(2*time.Hour))

	if c.UnpricedTokens != 40_000 {
		t.Fatalf("UnpricedTokens = %d, want 40000", c.UnpricedTokens)
	}
	if c.Tokens != 150_000 {
		t.Fatalf("Tokens = %d, want 150000", c.Tokens)
	}
	if c.ModelAmount != 450_000 {
		t.Fatalf("ModelAmount = %d, want 450000 (claude-sonnet-5-5 only)", c.ModelAmount)
	}
	l, ok := line(c, "unknown")
	if !ok || l.Priced || l.Amount != 0 || l.Label != "unknown" || l.Tokens != 40_000 {
		t.Fatalf("line = %+v, %v, want an unpriced line of 40000 tokens labelled unknown", l, ok)
	}
}

// Scenario « Two-hour run ».
func TestRunCostCluster(t *testing.T) {
	r := finished(2 * time.Hour)
	r.Reserved = &Reservation{CPUMilli: 1_000, MemoryBytes: 2 * gib}

	c := RunCost(r, sonnetTable(t), &Rates{CoreHour: 40_000, GiBHour: 5_000}, started.Add(3*time.Hour))

	if c.Cluster.Status != ClusterPriced {
		t.Fatalf("Status = %q, want %q", c.Cluster.Status, ClusterPriced)
	}
	if c.Cluster.Amount != 100_000 {
		t.Fatalf("Amount = %d, want 100000", c.Cluster.Amount)
	}
	if c.Cluster.Seconds != 7_200 || c.Cluster.CPUMilli != 1_000 || c.Cluster.MemoryBytes != 2*gib || c.Cluster.Ongoing {
		t.Fatalf("Cluster = %+v, want 7200 s, 1000 m, 2 GiB, not ongoing", c.Cluster)
	}
}

// Scenario « Run still active ».
func TestRunCostActiveRun(t *testing.T) {
	now := started.Add(30 * time.Minute)
	r := RunFacts{ID: "r1", Project: "susan", StartedAt: started, Active: true,
		Reserved: &Reservation{CPUMilli: 1_000, MemoryBytes: 2 * gib}}

	c := RunCost(r, sonnetTable(t), &Rates{CoreHour: 40_000, GiBHour: 5_000}, now)

	if c.Cluster.Seconds != 1_800 {
		t.Fatalf("Seconds = %d, want 1800", c.Cluster.Seconds)
	}
	if !c.Cluster.Ongoing {
		t.Fatal("Ongoing = false, want true")
	}
	if c.Cluster.Amount != 25_000 {
		t.Fatalf("Amount = %d, want 25000", c.Cluster.Amount)
	}
}

// Scenario « Rates not configured ».
func TestRunCostNoRate(t *testing.T) {
	r := finished(time.Hour)
	r.Usage = []ModelUsage{{Model: "claude-sonnet-5-5", Total: 110_000, Input: 100_000, Output: 10_000, BreakdownKnown: true}}
	r.Reserved = &Reservation{CPUMilli: 1_000}

	c := RunCost(r, sonnetTable(t), nil, started.Add(2*time.Hour))

	if c.Cluster.Status != ClusterNoRate {
		t.Fatalf("Status = %q, want %q", c.Cluster.Status, ClusterNoRate)
	}
	if c.Cluster.Amount != 0 {
		t.Fatalf("Amount = %d, want 0", c.Cluster.Amount)
	}
	if c.ModelAmount != 450_000 || c.Total != c.ModelAmount {
		t.Fatalf("Total = %d, ModelAmount = %d, want both 450000", c.Total, c.ModelAmount)
	}
}

// Scenario « Run on Docker », and the same status when rates are set.
func TestRunCostNoReservation(t *testing.T) {
	for name, rates := range map[string]*Rates{
		"rates unset": nil,
		"rates set":   {CoreHour: 40_000, GiBHour: 5_000},
	} {
		t.Run(name, func(t *testing.T) {
			r := finished(time.Hour)
			r.Usage = []ModelUsage{{Model: "claude-sonnet-5-5", Total: 110_000, Input: 100_000, Output: 10_000, BreakdownKnown: true}}

			c := RunCost(r, sonnetTable(t), rates, started.Add(2*time.Hour))

			if c.Cluster.Status != ClusterNoReservation {
				t.Fatalf("Status = %q, want %q", c.Cluster.Status, ClusterNoReservation)
			}
			if c.Cluster.Amount != 0 {
				t.Fatalf("Amount = %d, want 0", c.Cluster.Amount)
			}
			if c.ModelAmount != 450_000 || c.Total != c.ModelAmount {
				t.Fatalf("Total = %d, ModelAmount = %d, want both 450000", c.Total, c.ModelAmount)
			}
		})
	}
}

// Scenario « Sum of the two costs ».
func TestRunCostSum(t *testing.T) {
	r := finished(time.Hour)
	r.Usage = []ModelUsage{{Model: "claude-sonnet-5-5", Total: 80_000, Output: 80_000, BreakdownKnown: true}}
	r.Reserved = &Reservation{CPUMilli: 1_000}

	c := RunCost(r, sonnetTable(t), &Rates{CoreHour: 40_000}, started.Add(2*time.Hour))

	if c.ModelAmount != 1_200_000 || c.Cluster.Amount != 40_000 {
		t.Fatalf("ModelAmount = %d, Cluster.Amount = %d, want 1200000 and 40000", c.ModelAmount, c.Cluster.Amount)
	}
	if c.Total != 1_240_000 {
		t.Fatalf("Total = %d, want 1240000", c.Total)
	}
	if c.Runs != 1 {
		t.Fatalf("Runs = %d, want 1", c.Runs)
	}
}

// 8 GiB x 2 592 000 s x 5 000 exceeds int64 before the division (D8).
func TestRunCostLargeDurationDoesNotOverflow(t *testing.T) {
	r := finished(30 * 24 * time.Hour)
	r.Reserved = &Reservation{MemoryBytes: 8 * gib}

	c := RunCost(r, sonnetTable(t), &Rates{GiBHour: 5_000}, started.Add(31*24*time.Hour))

	if c.Cluster.Amount != 28_800_000 {
		t.Fatalf("Amount = %d, want 28800000", c.Cluster.Amount)
	}
}

// PriceModels prices the table of TestRunCostKnownBreakdown at its start date.
func TestPriceModelsOnce(t *testing.T) {
	usage := []ModelUsage{{Model: "claude-sonnet-5-5", Total: 110_000, Input: 100_000, Output: 10_000, BreakdownKnown: true}}

	p := PriceModels(usage, sonnetTable(t), started)

	if p.Amount != 450_000 {
		t.Fatalf("Amount = %d, want 450000", p.Amount)
	}
	if len(p.Lines) != 1 {
		t.Fatalf("Lines = %+v, want one line", p.Lines)
	}
	if l := p.Lines[0]; l.Model != "claude-sonnet-5-5" || !l.Priced || l.Estimated || l.Amount != 450_000 || l.Tokens != 110_000 {
		t.Fatalf("line = %+v, want claude-sonnet-5-5 priced at 450000 for 110000 tokens", l)
	}
	if p.Tokens != 110_000 || p.Unpriced != 0 || p.Estimated {
		t.Fatalf("ModelPrice = %+v, want 110000 tokens, none unpriced, not estimated", p)
	}
}

func TestPriceModelsCountsUnpricedTokens(t *testing.T) {
	usage := []ModelUsage{
		{Model: "claude-sonnet-5-5", Total: 110_000, Input: 100_000, Output: 10_000, BreakdownKnown: true},
		{Model: "unknown", Total: 40_000},
	}

	p := PriceModels(usage, sonnetTable(t), started)

	if p.Tokens != 150_000 {
		t.Fatalf("Tokens = %d, want 150000", p.Tokens)
	}
	if p.Unpriced != 40_000 {
		t.Fatalf("Unpriced = %d, want 40000", p.Unpriced)
	}
	if p.Amount != 450_000 {
		t.Fatalf("Amount = %d, want 450000 (claude-sonnet-5-5 only)", p.Amount)
	}
}

func TestPriceClusterOfAnHour(t *testing.T) {
	c := PriceCluster(&Reservation{CPUMilli: 1_000}, &Rates{CoreHour: 40_000, GiBHour: 5_000}, 3_600)

	if c.Status != ClusterPriced {
		t.Fatalf("Status = %q, want %q", c.Status, ClusterPriced)
	}
	if c.Amount != 40_000 {
		t.Fatalf("Amount = %d, want 40000", c.Amount)
	}
	if c.Seconds != 3_600 || c.CPUMilli != 1_000 || c.MemoryBytes != 0 || c.Ongoing {
		t.Fatalf("Cluster = %+v, want 3600 s, 1000 m, 0 bytes, not ongoing", c)
	}
}

func TestPriceClusterWithoutReservation(t *testing.T) {
	c := PriceCluster(nil, &Rates{CoreHour: 40_000, GiBHour: 5_000}, 3_600)

	if c.Status != ClusterNoReservation {
		t.Fatalf("Status = %q, want %q", c.Status, ClusterNoReservation)
	}
	if c.Amount != 0 {
		t.Fatalf("Amount = %d, want 0", c.Amount)
	}
}
