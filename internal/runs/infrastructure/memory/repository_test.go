package memory_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
	"github.com/gplanchat/susan/internal/runs/infrastructure/memory"
)

var t0 = time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)

func newRun(t *testing.T, id string) *domain.Run {
	t.Helper()
	r, err := domain.Open(domain.Snapshot{ID: domain.RunID(id), Workflow: "wf", Status: domain.RunRunning, StartedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFindReturnsWhatWasSaved(t *testing.T) {
	repo := memory.NewRepository()
	_ = repo.Save(context.Background(), newRun(t, "a"))

	run, ok, err := repo.Find(context.Background(), "a")
	if err != nil || !ok || run.ID() != "a" || run.Status() != domain.RunRunning {
		t.Fatalf("run=%v ok=%v err=%v", run, ok, err)
	}
	if _, ok, _ := repo.Find(context.Background(), "zzz"); ok {
		t.Fatal("unknown run found")
	}
}

func TestStoredRunIsIsolatedFromTheCaller(t *testing.T) {
	repo := memory.NewRepository()
	run := newRun(t, "a")
	_ = repo.Save(context.Background(), run)
	_ = run.Finish(domain.RunFailed, t0.Add(time.Second))

	stored, _, _ := repo.Find(context.Background(), "a")
	if stored.Status() != domain.RunRunning {
		t.Fatalf("a change made after Save leaked into the repository: %v", stored.Status())
	}
}

func TestPendingEventsAreNotStored(t *testing.T) {
	repo := memory.NewRepository()
	_ = repo.Save(context.Background(), newRun(t, "a"))

	stored, _, _ := repo.Find(context.Background(), "a")
	if n := len(stored.PullEvents()); n != 0 {
		t.Fatalf("events = %d: they would be published twice", n)
	}
}

func TestAllListsEveryRunAndSurvivesConcurrentUse(t *testing.T) {
	repo := memory.NewRepository()
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = repo.Save(context.Background(), newRun(t, id))
			_, _ = repo.All(context.Background())
		}()
	}
	wg.Wait()
	if all, _ := repo.All(context.Background()); len(all) != 4 {
		t.Fatalf("runs = %d", len(all))
	}
}
