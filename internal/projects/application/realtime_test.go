package application_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

type recordedEvents struct {
	mu   sync.Mutex
	got  []application.Event
	fail error
}

func (r *recordedEvents) Publish(_ context.Context, events []application.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, events...)
	return r.fail
}

func (r *recordedEvents) kinds() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.got {
		switch e.(type) {
		case application.RequestOpened:
			out = append(out, "opened")
		case application.RequestAnswered:
			out = append(out, "answered")
		case application.RequestOverdue:
			out = append(out, "overdue")
		case application.ItemStatusChanged:
			out = append(out, "status")
		}
	}
	return out
}

func TestADepositTellsTheDashboardsThatARequestOpenedAndTheItemWaits(t *testing.T) {
	r := newItemRig(t)
	events := &recordedEvents{}
	r.svc.Events = events

	q, _, _ := r.svc.Deposit(context.Background(), deposit("a"))

	if got := strings.Join(events.kinds(), ","); got != "opened,status" {
		t.Fatalf("événements : %s", got)
	}
	opened := events.got[0].(application.RequestOpened)
	status := events.got[1].(application.ItemStatusChanged)
	if opened.RequestID != q.ID() || opened.ItemID != "a" || opened.Question != "Quelle base ?" || !opened.Deadline.Equal(q.Deadline()) || status.Status != domain.AwaitingAnswer {
		t.Errorf("ouverture %+v, statut %+v", opened, status)
	}
}

func TestADuplicateDepositPublishesNothingMore(t *testing.T) {
	r := newItemRig(t)
	events := &recordedEvents{}
	r.svc.Events = events
	_, _, _ = r.svc.Deposit(context.Background(), deposit("a"))
	_, _, _ = r.svc.Deposit(context.Background(), deposit("a"))

	if got := strings.Join(events.kinds(), ","); got != "opened,status" {
		t.Fatalf("événements : %s", got)
	}
}

func TestAnAnswerTellsTheDashboardsAndTheItemLeavesTheWaitingStatus(t *testing.T) {
	r := newItemRig(t)
	ctx := context.Background()
	q, _, _ := r.svc.Deposit(ctx, deposit("a"))
	events := &recordedEvents{}
	r.svc.Events = events

	_ = r.svc.Answer(ctx, q.ID(), "sqlite")

	if got := strings.Join(events.kinds(), ","); got != "answered,status" {
		t.Fatalf("événements : %s", got)
	}
	if s := events.got[1].(application.ItemStatusChanged).Status; s == domain.AwaitingAnswer {
		t.Errorf("l'item attend encore : %s", s)
	}
}

func TestAnOverdueAlertIsPublishedOnceAndAConfirmationChangesTheStatusOfTheItem(t *testing.T) {
	r := newItemRig(t)
	ctx := context.Background()
	c := deposit("a")
	c.Kind = domain.Validation
	_, _, _ = r.svc.Deposit(ctx, c)
	events := &recordedEvents{}
	r.svc.Events = events
	r.now = now.Add(48 * time.Hour)

	_ = r.svc.ExpireDue(ctx)
	_ = r.svc.ExpireDue(ctx)

	if got := strings.Join(events.kinds(), ","); got != "overdue" {
		t.Fatalf("alertes : %s", got)
	}
	created, _ := r.svc.CreateItem(ctx, task("t"), you)
	events.got = nil
	_, _ = r.svc.ConfirmItem(ctx, created.Item.ID(), you)
	if got := strings.Join(events.kinds(), ","); got != "status" || events.got[0].(application.ItemStatusChanged).Status != domain.Ready {
		t.Fatalf("confirmation : %s", got)
	}
}

func TestAHubThatFailsNeverFailsTheUseCaseAndIsLogged(t *testing.T) {
	r := newItemRig(t)
	events := &recordedEvents{fail: errors.New("hub arrêté")}
	var logs bytes.Buffer
	r.svc.Events, r.svc.Log = events, slog.New(slog.NewTextHandler(&logs, nil))

	q, created, err := r.svc.Deposit(context.Background(), deposit("a"))

	if err != nil || !created || q == nil {
		t.Fatalf("créée %v, erreur %v", created, err)
	}
	if !strings.Contains(logs.String(), "real-time update not sent") {
		t.Errorf("journal : %q", logs.String())
	}
}
