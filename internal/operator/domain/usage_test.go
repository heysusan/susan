package domain_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

func day(d, h int) time.Time { return time.Date(2026, 10, d, h, 0, 0, 0, time.UTC) }

func TestATotalOnlyReportKeepsTheBreakdownUnknownAndZero(t *testing.T) {
	c := domain.NewConsumption(domain.Consumption{Total: 579, Input: 10, Output: 20})

	if c.BreakdownKnown || c.Input != 0 || c.Output != 0 || c.Cache != 0 {
		t.Fatalf("la répartition ne s'invente pas : %+v", c)
	}
	if c.Provider != domain.UnknownLabel || c.Model != domain.UnknownLabel {
		t.Fatalf("fournisseur et modèle absents : %+v", c)
	}
}

func TestAKnownBreakdownIsKept(t *testing.T) {
	c := domain.NewConsumption(domain.Consumption{Provider: "claude", Model: "haiku", Total: 100, Input: 60, Output: 30, Cache: 10, BreakdownKnown: true})

	if c.Input != 60 || c.Output != 30 || c.Cache != 10 || c.Model != "haiku" {
		t.Fatalf("%+v", c)
	}
}

func TestTwoProjectsOnTheSameDayStayApart(t *testing.T) {
	records := []domain.Consumption{
		{Project: "p", Model: "haiku", Total: 100, At: day(14, 9)},
		{Project: "q", Model: "haiku", Total: 40, At: day(14, 10)},
		{Project: "p", Model: "haiku", Total: 5, At: day(14, 11)},
	}

	got := domain.Aggregate(records, domain.UsageQuery{From: day(14, 0), Daily: true})

	if len(got) != 2 || got[0].Project != "p" || got[0].Total != 105 || got[0].Calls != 2 || got[1].Project != "q" || got[1].Total != 40 {
		t.Fatalf("%+v", got)
	}
}

func TestThePeriodIsHalfOpenAndSplitsByDay(t *testing.T) {
	records := []domain.Consumption{
		{Project: "p", Model: "m", Total: 1, At: day(13, 23)},
		{Project: "p", Model: "m", Total: 2, At: day(14, 0)},
		{Project: "p", Model: "m", Total: 4, At: day(15, 0)},
	}

	got := domain.Aggregate(records, domain.UsageQuery{From: day(14, 0), To: day(15, 0), Daily: true})

	if len(got) != 1 || got[0].Total != 2 || !got[0].Day.Equal(day(14, 0)) {
		t.Fatalf("%+v", got)
	}
	whole := domain.Aggregate(records, domain.UsageQuery{})
	if len(whole) != 1 || whole[0].Total != 7 {
		t.Fatalf("sans découpage par jour : %+v", whole)
	}
}

func TestTheBreakdownAddsUpOnlyKnownCalls(t *testing.T) {
	records := []domain.Consumption{
		{Project: "p", Model: "m", Total: 100, Input: 60, Output: 40, BreakdownKnown: true, At: day(14, 9)},
		{Project: "p", Model: "m", Total: 30, At: day(14, 10)},
	}

	got := domain.Aggregate(records, domain.UsageQuery{})

	if got[0].Total != 130 || got[0].Input != 60 || got[0].Output != 40 || got[0].UnknownBreakdown != 30 {
		t.Fatalf("%+v", got[0])
	}
}

func TestAProjectFilterKeepsOneProject(t *testing.T) {
	records := []domain.Consumption{{Project: "p", Model: "m", Total: 1, At: day(14, 9)}, {Project: "q", Model: "m", Total: 2, At: day(14, 9)}}

	got := domain.Aggregate(records, domain.UsageQuery{Project: "q"})

	if len(got) != 1 || got[0].Project != "q" {
		t.Fatalf("%+v", got)
	}
}

func TestABucketCountsTheDistinctRunsAndNotTheCalls(t *testing.T) {
	rows := []domain.Consumption{
		domain.NewConsumption(domain.Consumption{Run: "r1", Project: "p", Seq: 1, Model: "haiku", Total: 10, At: day(10, 9)}),
		domain.NewConsumption(domain.Consumption{Run: "r1", Project: "p", Seq: 2, Model: "haiku", Total: 20, At: day(10, 10)}),
		domain.NewConsumption(domain.Consumption{Run: "r2", Project: "p", Seq: 1, Model: "haiku", Total: 30, At: day(10, 11)}),
		domain.NewConsumption(domain.Consumption{Run: "r3", Project: "p", Seq: 1, Model: "opus", Total: 40, At: day(10, 12)}),
	}

	buckets := domain.Aggregate(rows, domain.UsageQuery{From: day(10, 0)})

	if len(buckets) != 2 || buckets[0].Model != "haiku" || buckets[0].Calls != 3 || buckets[0].Runs != 2 || buckets[1].Runs != 1 {
		t.Errorf("got %+v", buckets)
	}
}

func TestUsageByModelGroupsTheCallsOfARun(t *testing.T) {
	records := []domain.Consumption{
		domain.NewConsumption(domain.Consumption{Run: "r1", Seq: 1, Model: "claude-sonnet-5-5", Total: 110, Input: 100, Output: 10, BreakdownKnown: true}),
		domain.NewConsumption(domain.Consumption{Run: "r1", Seq: 2, Model: "claude-haiku-5-5", Total: 300}),
		domain.NewConsumption(domain.Consumption{Run: "r1", Seq: 3, Model: "claude-sonnet-5-5", Total: 75, Input: 50, Output: 5, Cache: 20, BreakdownKnown: true}),
		domain.NewConsumption(domain.Consumption{Run: "r2", Seq: 1, Model: "claude-haiku-5-5", Total: 40}),
	}

	got := domain.UsageByModel(records)

	want := []domain.ModelUsage{
		{Model: "claude-haiku-5-5", Total: 300},
		{Model: "claude-sonnet-5-5", Total: 185, Input: 150, Output: 15, Cache: 20, BreakdownKnown: true},
	}
	if !reflect.DeepEqual(got["r1"], want) {
		t.Fatalf("r1: got %+v, want %+v", got["r1"], want)
	}
	if len(got["r2"]) != 1 {
		t.Fatalf("r2: got %+v, want one entry", got["r2"])
	}
}

func TestUsageByModelUnknownBreakdownWins(t *testing.T) {
	records := []domain.Consumption{
		domain.NewConsumption(domain.Consumption{Run: "r1", Seq: 1, Model: "m", Total: 100, Input: 60, Output: 30, Cache: 10, BreakdownKnown: true}),
		domain.NewConsumption(domain.Consumption{Run: "r1", Seq: 2, Model: "m", Total: 50}),
	}

	got := domain.UsageByModel(records)["r1"]

	if len(got) != 1 || got[0].BreakdownKnown || got[0].Input != 0 || got[0].Output != 0 || got[0].Cache != 0 || got[0].Total != 150 {
		t.Fatalf("got %+v, want one entry with total 150 and an unknown breakdown", got)
	}
}
