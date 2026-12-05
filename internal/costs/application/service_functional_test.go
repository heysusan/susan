package application_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/costs/application"
	"github.com/gplanchat/susan/internal/costs/domain"
)

var now = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

type memRuns struct {
	runs []domain.RunFacts
	err  error
}

func (m memRuns) All(context.Context) ([]domain.RunFacts, error) { return m.runs, m.err }

type memItems struct {
	items []domain.ItemRuns
	err   error
}

func (m memItems) All(context.Context) ([]domain.ItemRuns, error) { return m.items, m.err }

// unitTable prices the model `m` at 1 euro per million tokens: n tokens cost n micros.
func unitTable(t *testing.T) domain.PriceTable {
	t.Helper()
	table, err := domain.NewPriceTable([]domain.Price{{
		Model: "m", Label: "M", Since: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Input: 1_000_000, Output: 1_000_000, Cache: 1_000_000,
	}})
	if err != nil {
		t.Fatalf("NewPriceTable error = %v", err)
	}
	return table
}

func run(id, project string, at time.Time, tokens int64) domain.RunFacts {
	return domain.RunFacts{
		ID: id, Project: project, StartedAt: at, FinishedAt: at.Add(time.Hour),
		Usage: []domain.ModelUsage{{Model: "m", Total: tokens}},
	}
}

var (
	nov = time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	oct = time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	// r4 is still running, started 30 minutes before the clock, with a reservation.
	active = domain.RunFacts{
		ID: "r4", Project: "susan", StartedAt: now.Add(-30 * time.Minute), Active: true,
		Usage:    []domain.ModelUsage{{Model: "m", Total: 10_000}},
		Reserved: &domain.Reservation{CPUMilli: 1000, MemoryBytes: 2 << 30},
	}
	runs = []domain.RunFacts{
		run("r1", "susan", nov, 1_000_000),
		run("r2", "susan", nov, 500_000),
		run("r3", "susan", nov, 250_000),
		run("r0", "other", oct, 300_000),
	}
	items = []domain.ItemRuns{
		{ID: "a", Change: "export-csv", Runs: []string{"r1", "r2"}},
		{ID: "b", Change: "export-csv", Runs: []string{"r3"}},
	}
)

func service(t *testing.T, r application.Runs, i application.Items, rates *domain.Rates) *application.Service {
	t.Helper()
	return &application.Service{Runs: r, Items: i, Prices: unitTable(t), Rates: rates, Now: func() time.Time { return now }}
}

func wantStorageError(t *testing.T, err, cause error) {
	t.Helper()
	var se *application.StorageError
	if !errors.As(err, &se) {
		t.Fatalf("error = %v, want *StorageError", err)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("error = %v, want the port error as cause", err)
	}
}

func TestServiceRunCost(t *testing.T) {
	rates := &domain.Rates{CoreHour: 40_000, GiBHour: 5_000}

	t.Run("an active run is costed up to the clock of the service", func(t *testing.T) {
		svc := service(t, memRuns{runs: append([]domain.RunFacts{active}, runs...)}, memItems{items: items}, rates)
		got, err := svc.Run(context.Background(), "r4")
		if err != nil {
			t.Fatalf("Run error = %v", err)
		}
		want := domain.RunCost(active, unitTable(t), rates, now)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Run = %+v, want %+v", got, want)
		}
		if got.Cluster.Seconds != 1800 || !got.Cluster.Ongoing {
			t.Fatalf("Cluster = %+v, want 1800 seconds, ongoing", got.Cluster)
		}
	})

	t.Run("an unknown run gives RunNotFoundError", func(t *testing.T) {
		_, err := service(t, memRuns{runs: runs}, memItems{items: items}, nil).Run(context.Background(), "nope")
		var nf *application.RunNotFoundError
		if !errors.As(err, &nf) || nf.Run != "nope" {
			t.Fatalf("error = %v, want *RunNotFoundError for nope", err)
		}
	})

	t.Run("a failing runs port gives StorageError", func(t *testing.T) {
		cause := errors.New("operator down")
		_, err := service(t, memRuns{err: cause}, memItems{items: items}, nil).Run(context.Background(), "r1")
		wantStorageError(t, err, cause)
	})
}

func TestServiceItemCost(t *testing.T) {
	t.Run("Item with two runs", func(t *testing.T) {
		got, err := service(t, memRuns{runs: runs}, memItems{items: items}, nil).Item(context.Background(), "a")
		if err != nil {
			t.Fatalf("Item error = %v", err)
		}
		if got.Total != 1_500_000 || got.Runs != 2 {
			t.Fatalf("Item = %+v, want total 1500000 over 2 runs", got)
		}
	})

	t.Run("an unknown item gives ItemNotFoundError", func(t *testing.T) {
		_, err := service(t, memRuns{runs: runs}, memItems{items: items}, nil).Item(context.Background(), "nope")
		var nf *application.ItemNotFoundError
		if !errors.As(err, &nf) || nf.Item != "nope" {
			t.Fatalf("error = %v, want *ItemNotFoundError for nope", err)
		}
	})

	t.Run("a failing items port gives StorageError", func(t *testing.T) {
		cause := errors.New("store down")
		_, err := service(t, memRuns{runs: runs}, memItems{err: cause}, nil).Item(context.Background(), "a")
		wantStorageError(t, err, cause)
	})

	t.Run("a failing runs port gives StorageError", func(t *testing.T) {
		cause := errors.New("operator down")
		_, err := service(t, memRuns{err: cause}, memItems{items: items}, nil).Item(context.Background(), "a")
		wantStorageError(t, err, cause)
	})
}

func TestServiceMonth(t *testing.T) {
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	t.Run("Two items of one change", func(t *testing.T) {
		got, err := service(t, memRuns{runs: runs}, memItems{items: items}, nil).Month(context.Background(), month)
		if err != nil {
			t.Fatalf("Month error = %v", err)
		}
		if !got.Month.Equal(month) || got.Total.Total != 1_750_000 {
			t.Fatalf("Month = %v total %d, want 2026-11 at 1750000", got.Month, got.Total.Total)
		}
		if len(got.Changes) != 1 || got.Changes[0].Change != "export-csv" || got.Changes[0].Cost.Total != 1_750_000 {
			t.Fatalf("Changes = %+v, want export-csv at 1750000", got.Changes)
		}
		if len(got.Projects) != 1 || got.Projects[0].Project != "susan" {
			t.Fatalf("Projects = %+v, want susan only", got.Projects)
		}
	})

	t.Run("a failing runs port gives StorageError", func(t *testing.T) {
		cause := errors.New("operator down")
		_, err := service(t, memRuns{err: cause}, memItems{items: items}, nil).Month(context.Background(), month)
		wantStorageError(t, err, cause)
	})

	t.Run("a failing items port gives StorageError", func(t *testing.T) {
		cause := errors.New("store down")
		_, err := service(t, memRuns{runs: runs}, memItems{err: cause}, nil).Month(context.Background(), month)
		wantStorageError(t, err, cause)
	})
}
