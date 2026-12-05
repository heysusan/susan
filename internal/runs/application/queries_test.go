package application_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/domain"
)

func seeded(t *testing.T) *memoryRepo {
	t.Helper()
	repo := newRepo()
	for i, s := range []domain.Snapshot{
		{ID: "old", Workflow: "build", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0.Add(time.Second)},
		{ID: "mid", Workflow: "deploy", Status: domain.RunFailed, StartedAt: t0.Add(time.Hour), FinishedAt: t0.Add(2 * time.Hour)},
		{ID: "new", Workflow: "build", Status: domain.RunRunning, StartedAt: t0.Add(2 * time.Hour)},
	} {
		run, err := domain.Open(s)
		if err != nil {
			t.Fatal(i, err)
		}
		_ = repo.Save(context.Background(), run)
	}
	return repo
}

func ids(runs []*domain.Run) []domain.RunID {
	out := make([]domain.RunID, len(runs))
	for i, r := range runs {
		out[i] = r.ID()
	}
	return out
}

func TestListRunsSortsByStartDescending(t *testing.T) {
	page, err := application.NewListRuns(seeded(t)).Execute(context.Background(), application.RunQuery{})
	if err != nil {
		t.Fatal(err)
	}
	got := ids(page.Runs)
	if len(got) != 3 || got[0] != "new" || got[2] != "old" || page.Total != 3 {
		t.Fatalf("got %v total %d", got, page.Total)
	}
}

func TestListRunsFiltersByStatusAndWorkflow(t *testing.T) {
	uc := application.NewListRuns(seeded(t))
	failed := domain.RunFailed
	page, _ := uc.Execute(context.Background(), application.RunQuery{Status: &failed})
	if got := ids(page.Runs); len(got) != 1 || got[0] != "mid" {
		t.Fatalf("by status: %v", got)
	}
	page, _ = uc.Execute(context.Background(), application.RunQuery{Workflow: "build"})
	if got := ids(page.Runs); len(got) != 2 {
		t.Fatalf("by workflow: %v", got)
	}
}

func TestListRunsFiltersByProject(t *testing.T) {
	repo := newRepo()
	for _, s := range []domain.Snapshot{
		{ID: "a", Workflow: "build", Project: "park", Status: domain.RunCompleted, StartedAt: t0},
		{ID: "b", Workflow: "build", Project: "dash", Status: domain.RunCompleted, StartedAt: t0.Add(time.Hour)},
		{ID: "c", Workflow: "build", Status: domain.RunCompleted, StartedAt: t0.Add(2 * time.Hour)},
	} {
		run, err := domain.Open(s)
		if err != nil {
			t.Fatal(err)
		}
		_ = repo.Save(context.Background(), run)
	}
	uc := application.NewListRuns(repo)
	page, _ := uc.Execute(context.Background(), application.RunQuery{Project: "park"})
	if got := ids(page.Runs); len(got) != 1 || got[0] != "a" || page.Total != 1 {
		t.Fatalf("by project: %v total %d", got, page.Total)
	}
	page, _ = uc.Execute(context.Background(), application.RunQuery{Project: "inconnu"})
	if len(page.Runs) != 0 || page.Total != 0 {
		t.Fatalf("unknown project: %v total %d", ids(page.Runs), page.Total)
	}
	page, _ = uc.Execute(context.Background(), application.RunQuery{})
	if page.Total != 3 {
		t.Fatalf("no filter keeps runs of unknown project: total %d", page.Total)
	}
}

func TestListRunsPaginatesAndKeepsTheTotal(t *testing.T) {
	page, _ := application.NewListRuns(seeded(t)).Execute(context.Background(), application.RunQuery{Limit: 1, Offset: 1})
	if got := ids(page.Runs); len(got) != 1 || got[0] != "mid" || page.Total != 3 {
		t.Fatalf("got %v total %d", got, page.Total)
	}
}

func TestGetRunReturnsTheRun(t *testing.T) {
	run, err := application.NewGetRun(seeded(t)).Execute(context.Background(), "mid")
	if err != nil || run.ID() != "mid" {
		t.Fatalf("run=%v err=%v", run, err)
	}
}

func TestGetRunReportsAnUnknownRunWithItsIdentifier(t *testing.T) {
	_, err := application.NewGetRun(seeded(t)).Execute(context.Background(), "nope")
	var notFound *application.RunNotFoundError
	if !errors.As(err, &notFound) || notFound.RunID != "nope" {
		t.Fatalf("err = %v", err)
	}
}
