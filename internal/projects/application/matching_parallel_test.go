package application_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// slowFacts answers like the operator does on the cluster: each call takes a while. It records how many calls overlap.
type slowFacts struct {
	mu       sync.Mutex
	inFlight int
	most     int
	started  map[domain.ItemID]bool
}

func (f *slowFacts) Facts(_ context.Context, i *domain.Item) (domain.Evidence, error) {
	f.mu.Lock()
	f.inFlight++
	f.most = max(f.most, f.inFlight)
	started := f.started[i.ID()]
	f.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	f.mu.Lock()
	f.inFlight--
	f.mu.Unlock()
	return domain.Evidence{Confirmed: started, Started: started}, nil
}

// The status of each item reads the facts of its runs from the operator, about 0.25 s a call on the cluster: the list reads
// them for several items at once, and keeps the order and the status of each item.
func TestListingItemsReadsTheFactsOfSeveralItemsAtOnce(t *testing.T) {
	e := newEnv(t)
	facts := &slowFacts{started: map[domain.ItemID]bool{}}
	e.svc.Facts = facts
	for i := range 12 {
		id := fmt.Sprintf("item-%02d", i)
		e.addItem(t, id, domain.Task)
		facts.started[domain.ItemID(id)] = i%2 == 0
	}

	views, err := e.svc.ListItems(context.Background(), application.ItemFilter{})

	if err != nil {
		t.Fatal(err)
	}
	if facts.most < 2 {
		t.Errorf("at most %d fact reads at once, want several", facts.most)
	}
	if len(views) != 13 {
		t.Fatalf("%d items, want 13", len(views))
	}
	for i, v := range views {
		if i > 0 && views[i-1].Item.ID() > v.Item.ID() {
			t.Errorf("order broken at %d: %s after %s", i, v.Item.ID(), views[i-1].Item.ID())
		}
		want, _ := e.svc.Status(context.Background(), v.Item.ID())
		if v.Status != want.Status {
			t.Errorf("%s: status %s, want %s", v.Item.ID(), v.Status, want.Status)
		}
	}
}
