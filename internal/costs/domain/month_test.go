package domain

import (
	"testing"
	"time"
)

// unitTable prices the model `m` at 1 € per million tokens: a run of n tokens costs n micros.
func unitTable(t *testing.T) PriceTable {
	t.Helper()
	table, err := NewPriceTable([]Price{
		{Model: "m", Label: "M", Since: day("2026-01-01"), Input: 1_000_000, Output: 1_000_000, Cache: 1_000_000},
	})
	if err != nil {
		t.Fatalf("NewPriceTable error = %v", err)
	}
	return table
}

func runOf(id, project string, at time.Time, micros int64) RunFacts {
	return RunFacts{
		ID: id, Project: project, StartedAt: at, FinishedAt: at.Add(time.Hour),
		Usage: []ModelUsage{{Model: "m", Total: micros}},
	}
}

func costOf(micros Micros) Cost {
	return Cost{
		Models:      []ModelLine{{Model: "m", Label: "M", Tokens: int64(micros), Amount: micros, Priced: true}},
		ModelAmount: micros, Total: micros, Tokens: int64(micros), Runs: 1,
		Cluster: ClusterCost{Status: ClusterNoReservation},
	}
}

func TestSumMergesModelsAndStatuses(t *testing.T) {
	table := unitTable(t)
	now := started.Add(48 * time.Hour)

	t.Run("two runs of the same model give one line", func(t *testing.T) {
		c := Sum([]Cost{
			RunCost(runOf("r1", "susan", started, 100_000), table, nil, now),
			RunCost(runOf("r2", "susan", started, 50_000), table, nil, now),
		})
		if len(c.Models) != 1 {
			t.Fatalf("Models = %+v, want one line", c.Models)
		}
		if l := c.Models[0]; l.Model != "m" || l.Tokens != 150_000 || l.Amount != 150_000 || !l.Priced {
			t.Fatalf("line = %+v, want m priced at 150000 for 150000 tokens", l)
		}
		if c.Total != 150_000 || c.ModelAmount != 150_000 || c.Tokens != 150_000 || c.Runs != 2 {
			t.Fatalf("Sum = %+v, want total 150000, 150000 tokens, 2 runs", c)
		}
	})

	t.Run("priced and no-reservation give priced", func(t *testing.T) {
		c := Sum([]Cost{
			{Cluster: ClusterCost{Status: ClusterPriced, Amount: 40_000}, Total: 40_000, Runs: 1},
			{Cluster: ClusterCost{Status: ClusterNoReservation}, Runs: 1},
		})
		if c.Cluster.Status != ClusterPriced || c.Cluster.Amount != 40_000 || c.Total != 40_000 {
			t.Fatalf("Cluster = %+v, Total = %d, want priced at 40000", c.Cluster, c.Total)
		}
	})

	t.Run("no-rate and no-reservation give no-rate", func(t *testing.T) {
		c := Sum([]Cost{
			{Cluster: ClusterCost{Status: ClusterNoRate}, Runs: 1},
			{Cluster: ClusterCost{Status: ClusterNoReservation}, Runs: 1},
		})
		if c.Cluster.Status != ClusterNoRate {
			t.Fatalf("Cluster.Status = %q, want no-rate", c.Cluster.Status)
		}
	})

	t.Run("ongoing and estimated when one run is", func(t *testing.T) {
		c := Sum([]Cost{
			{Cluster: ClusterCost{Status: ClusterNoRate, Ongoing: true}, Runs: 1},
			{Cluster: ClusterCost{Status: ClusterNoRate}, Estimated: true, Runs: 1},
		})
		if !c.Cluster.Ongoing || !c.Estimated {
			t.Fatalf("Sum = %+v, want ongoing and estimated", c)
		}
	})
}

func TestItemAndChangeCosts(t *testing.T) {
	costs := map[string]Cost{"r1": costOf(1_000_000), "r2": costOf(500_000), "r3": costOf(250_000)}

	// Scenario « Item with two runs ».
	t.Run("item with two runs", func(t *testing.T) {
		c := ItemCost(ItemRuns{ID: "a", Change: "export-csv", Runs: []string{"r1", "r2"}}, costs)
		if c.Total != 1_500_000 || c.Runs != 2 {
			t.Fatalf("ItemCost = %+v, want total 1500000 over 2 runs", c)
		}
	})

	t.Run("a run the dashboard no longer reads counts for nothing", func(t *testing.T) {
		c := ItemCost(ItemRuns{ID: "a", Runs: []string{"r1", "gone"}}, costs)
		if c.Total != 1_000_000 || c.Runs != 1 {
			t.Fatalf("ItemCost = %+v, want total 1000000 over 1 run", c)
		}
	})

	// Scenario « Two items of one change ».
	t.Run("two items of one change", func(t *testing.T) {
		got := ChangeCosts([]ItemRuns{
			{ID: "a", Change: "export-csv", Runs: []string{"r1", "r2"}},
			{ID: "b", Change: "export-csv", Runs: []string{"r3"}},
			{ID: "c", Runs: []string{"r1"}},
		}, costs)
		if len(got) != 1 || got[0].Change != "export-csv" || got[0].Cost.Total != 1_750_000 {
			t.Fatalf("ChangeCosts = %+v, want only export-csv at 1750000", got)
		}
	})

	t.Run("a run linked to two items of the same change counts once", func(t *testing.T) {
		got := ChangeCosts([]ItemRuns{
			{ID: "a", Change: "export-csv", Runs: []string{"r1", "r2"}},
			{ID: "b", Change: "export-csv", Runs: []string{"r3", "r1"}},
		}, costs)
		if len(got) != 1 || got[0].Cost.Total != 1_750_000 || got[0].Cost.Runs != 3 {
			t.Fatalf("ChangeCosts = %+v, want export-csv at 1750000 over 3 runs", got)
		}
	})

	t.Run("a run without reservation stays no-reservation even with rates set", func(t *testing.T) {
		rates := &Rates{CoreHour: 40_000, GiBHour: 5_000}
		run := runOf("r9", "susan", started, 100_000)
		c := ItemCost(ItemRuns{ID: "a", Runs: []string{"r9"}},
			map[string]Cost{"r9": RunCost(run, unitTable(t), rates, started.Add(2*time.Hour))})
		if c.Cluster.Status != ClusterNoReservation || c.Cluster.Amount != 0 || c.Total != 100_000 {
			t.Fatalf("ItemCost = %+v, want no-reservation, total 100000", c)
		}
	})
}

// Scenario « Run started at the end of a month ».
func TestMonthCountsRunsByStartDate(t *testing.T) {
	table := unitTable(t)
	paris := time.FixedZone("UTC+1", 3600)
	late := RunFacts{
		ID: "late", Project: "susan",
		StartedAt:  time.Date(2026, 10, 31, 23, 50, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 11, 1, 0, 30, 0, 0, time.UTC),
		Usage:      []ModelUsage{{Model: "m", Total: 300_000}},
	}
	// 00:50 at UTC+1 on 2026-11-01 is 23:50 UTC on 2026-10-31.
	zoned := runOf("zoned", "susan", time.Date(2026, 11, 1, 0, 50, 0, 0, paris), 200_000)
	november := runOf("nov", "susan", time.Date(2026, 11, 1, 0, 10, 0, 0, time.UTC), 100_000)
	runs := []RunFacts{late, zoned, november}
	now := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)

	oct := Month(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), runs, nil, table, nil, now)
	if oct.Total.Total != 500_000 || oct.Total.Runs != 2 {
		t.Fatalf("October = %+v, want total 500000 over 2 runs", oct.Total)
	}
	nov := Month(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), runs, nil, table, nil, now)
	if nov.Total.Total != 100_000 || nov.Total.Runs != 1 {
		t.Fatalf("November = %+v, want total 100000 over 1 run", nov.Total)
	}
}

// Scenario « Changes ordered by cost ».
func TestMonthOrdersChanges(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	runs := []RunFacts{
		runOf("r1", "susan", at, 1_000_000),
		runOf("r2", "susan", at, 500_000),
		runOf("r3", "zeta", at, 250_000),
		runOf("r4", "alpha", at, 3_000_000),
		runOf("r5", "susan", at, 100_000),
		runOf("r6", "susan", at, 100_000),
		runOf("old", "susan", time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC), 9_000_000),
	}
	items := []ItemRuns{
		{ID: "a", Change: "export-csv", Runs: []string{"r1", "r2", "old"}},
		{ID: "b", Change: "export-csv", Runs: []string{"r3"}},
		{ID: "c", Change: "audit", Runs: []string{"r4"}},
		{ID: "d", Change: "zebra", Runs: []string{"r5"}},
		{ID: "e", Change: "billing", Runs: []string{"r6"}},
		{ID: "f", Change: "idle", Runs: []string{"old"}},
	}

	m := Month(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), runs, items, unitTable(t), nil, at.Add(time.Hour))

	want := []struct {
		change string
		total  Micros
	}{{"audit", 3_000_000}, {"export-csv", 1_750_000}, {"billing", 100_000}, {"zebra", 100_000}}
	if len(m.Changes) != len(want) {
		t.Fatalf("Changes = %+v, want %v", m.Changes, want)
	}
	for i, w := range want {
		if m.Changes[i].Change != w.change || m.Changes[i].Cost.Total != w.total {
			t.Fatalf("Changes[%d] = %s at %d, want %s at %d", i, m.Changes[i].Change, m.Changes[i].Cost.Total, w.change, w.total)
		}
	}
	if m.Total.Total != 4_950_000 {
		t.Fatalf("Total = %d, want 4950000", m.Total.Total)
	}
	projects := []string{"alpha", "susan", "zeta"}
	if len(m.Projects) != len(projects) {
		t.Fatalf("Projects = %+v, want %v", m.Projects, projects)
	}
	for i, p := range projects {
		if m.Projects[i].Project != p {
			t.Fatalf("Projects[%d] = %s, want %s", i, m.Projects[i].Project, p)
		}
	}
}
