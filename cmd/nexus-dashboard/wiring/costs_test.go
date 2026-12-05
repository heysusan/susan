package wiring_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	costsdomain "github.com/gplanchat/susan/internal/costs/domain"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
	rundomain "github.com/gplanchat/susan/internal/runs/domain"
	runmemory "github.com/gplanchat/susan/internal/runs/infrastructure/memory"
)

func TestCostRunsMapsTheRuns(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	repo := runmemory.NewRepository()
	snapshots := []rundomain.Snapshot{
		{
			ID: "running", Workflow: "apply", Project: "susan", Status: rundomain.RunRunning, StartedAt: start,
			UsageByModel: []rundomain.ModelUsage{
				{Model: "claude-sonnet-5-5", Usage: rundomain.Usage{Total: 100, Input: 60, Output: 30, Cache: 10, BreakdownKnown: true}},
				{Model: "unknown", Usage: rundomain.Usage{Total: 40}},
			},
			Reserved: &rundomain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648},
		},
		{ID: "done", Workflow: "apply", Project: "susan", Status: rundomain.RunCompleted, StartedAt: start, FinishedAt: end},
	}
	for _, s := range snapshots {
		run, err := rundomain.Open(s)
		if err != nil {
			t.Fatalf("open %s: %v", s.ID, err)
		}
		if err := repo.Save(ctx, run); err != nil {
			t.Fatalf("save %s: %v", s.ID, err)
		}
	}

	facts, err := wiring.CostRuns{Repo: repo}.All(ctx)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	byID := map[string]costsdomain.RunFacts{}
	for _, f := range facts {
		byID[f.ID] = f
	}

	want := map[string]costsdomain.RunFacts{
		"running": {
			ID: "running", Project: "susan", StartedAt: start, Active: true,
			Usage: []costsdomain.ModelUsage{
				{Model: "claude-sonnet-5-5", Total: 100, Input: 60, Output: 30, Cache: 10, BreakdownKnown: true},
				{Model: "unknown", Total: 40},
			},
			Reserved: &costsdomain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648},
		},
		"done": {ID: "done", Project: "susan", StartedAt: start, FinishedAt: end, Active: false},
	}
	if len(facts) != len(want) {
		t.Fatalf("facts = %+v, want %d runs", facts, len(want))
	}
	for id, w := range want {
		got := byID[id]
		if len(got.Usage) == 0 {
			got.Usage = nil
		}
		if len(w.Usage) == 0 {
			w.Usage = nil
		}
		if !reflect.DeepEqual(got, w) {
			t.Errorf("run %s = %+v, want %+v", id, got, w)
		}
	}
}

func TestCostItemsReadsTheLinks(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	item, err := projdomain.NewItem(projdomain.ItemSpec{
		ID: "a", Type: projdomain.Task, Title: "a", Priority: projdomain.P2, Change: "export-csv",
		Creator: projdomain.Creator{Kind: projdomain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Items().Save(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := store.Links().Link(ctx, "r1", "a", "r1", projdomain.WorkRun); err != nil {
		t.Fatal(err)
	}
	if err := store.Links().Link(ctx, "r2", "a", "r1", projdomain.WorkRun); err != nil {
		t.Fatal(err)
	}

	items, err := wiring.CostItems{Items: store.Items(), Links: store.Links()}.All(ctx)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	want := []costsdomain.ItemRuns{{ID: "a", Change: "export-csv", Runs: []string{"r1", "r2"}}}
	if !reflect.DeepEqual(items, want) {
		t.Fatalf("items = %+v, want %+v", items, want)
	}
}
