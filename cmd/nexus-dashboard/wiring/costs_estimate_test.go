package wiring_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	costsdomain "github.com/gplanchat/susan/internal/costs/domain"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	rundomain "github.com/gplanchat/susan/internal/runs/domain"
	runmemory "github.com/gplanchat/susan/internal/runs/infrastructure/memory"
)

func TestEstimateCosts(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	now := start.Add(24 * time.Hour)
	const model = "claude-sonnet-5-5"
	table, err := costsdomain.NewPriceTable([]costsdomain.Price{
		{Model: model, Label: "Sonnet", Since: start.Add(-time.Hour), Input: 3_000_000, Output: 15_000_000, Cache: 300_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	rates := &costsdomain.Rates{CoreHour: 20_000, GiBHour: 5_000}
	reserved := &rundomain.Reservation{CPUMilli: 1000, MemoryBytes: 1 << 30}
	usage := func(in, out, cache int64) []rundomain.ModelUsage {
		return []rundomain.ModelUsage{{Model: model, Usage: rundomain.Usage{
			Total: int(in + out + cache), Input: int(in), Output: int(out), Cache: int(cache), BreakdownKnown: true,
		}}}
	}
	run := func(id, project, workflow string, status rundomain.RunStatus, finished time.Duration, by []rundomain.ModelUsage) rundomain.Snapshot {
		s := rundomain.Snapshot{
			ID: rundomain.RunID(id), Project: project, Workflow: workflow, Status: status, StartedAt: start,
			UsageByModel: by, Reserved: reserved,
		}
		if status.IsTerminal() {
			s.FinishedAt = start.Add(finished)
		}
		return s
	}
	const apply, propose = "openspec-tdd/flow-apply", "openspec-tdd/flow-propose"
	// Saved out of order: the newest is "new", then "mid", then "old".
	snapshots := []rundomain.Snapshot{
		run("mid", "susan", apply, rundomain.RunCompleted, 2*time.Hour, usage(2000, 500, 100)),
		run("old", "susan", apply, rundomain.RunCompleted, 1*time.Hour, usage(1000, 200, 0)),
		run("new", "susan", apply, rundomain.RunCompleted, 3*time.Hour, usage(4000, 900, 300)),
		run("no-tokens", "susan", apply, rundomain.RunCompleted, 4*time.Hour, nil),
		run("failed", "susan", apply, rundomain.RunFailed, 5*time.Hour, usage(9000, 9000, 0)),
		run("running", "susan", apply, rundomain.RunRunning, 0, usage(9000, 9000, 0)),
		run("propose", "susan", propose, rundomain.RunCompleted, 6*time.Hour, usage(9000, 9000, 0)),
		run("other-project", "gladia", apply, rundomain.RunCompleted, 7*time.Hour, usage(9000, 9000, 0)),
	}
	repo := runmemory.NewRepository()
	for _, s := range snapshots {
		r, err := rundomain.Open(s)
		if err != nil {
			t.Fatalf("open %s: %v", s.ID, err)
		}
		if err := repo.Save(ctx, r); err != nil {
			t.Fatalf("save %s: %v", s.ID, err)
		}
	}

	// The expected costs are priced by RunCost on the facts CostRuns maps, so the adapter prices a run as usage-costing does.
	facts, err := wiring.CostRuns{Repo: repo}.All(ctx)
	if err != nil {
		t.Fatalf("CostRuns.All: %v", err)
	}
	priced := map[string]projapp.PastCost{}
	for _, f := range facts {
		c := costsdomain.RunCost(f, table, rates, now)
		priced[f.ID] = projapp.PastCost{TotalMicros: int64(c.Total), Tokens: c.Tokens}
	}
	if priced["new"] == priced["mid"] || priced["mid"] == priced["old"] || priced["new"].TotalMicros == 0 {
		t.Fatalf("fixture gives indistinct costs: %+v", priced)
	}

	estimate := wiring.EstimateCosts{Repo: repo, Prices: table, Rates: rates, Now: func() time.Time { return now }}

	t.Run("the completed runs of the workflow on the project with tokens, newest first, priced as RunCost prices them", func(t *testing.T) {
		got, err := estimate.Recent(ctx, "susan", apply, 20)
		if err != nil {
			t.Fatalf("Recent: %v", err)
		}
		want := []projapp.PastCost{priced["new"], priced["mid"], priced["old"]}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Recent = %+v, want %+v", got, want)
		}
	})

	t.Run("a limit of 2 keeps the two newest", func(t *testing.T) {
		got, err := estimate.Recent(ctx, "susan", apply, 2)
		if err != nil {
			t.Fatalf("Recent: %v", err)
		}
		want := []projapp.PastCost{priced["new"], priced["mid"]}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Recent = %+v, want %+v", got, want)
		}
	})
}
