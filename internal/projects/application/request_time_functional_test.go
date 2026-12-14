package application_test

import (
	"context"
	"testing"
	"time"
)

func TestDepositRecordsTheTimeOfTheRequest(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	q, _, err := e.svc.Deposit(ctx, deposit("a"))
	if err != nil {
		t.Fatal(err)
	}

	stored, found, err := e.store.Requests().Find(ctx, q.ID())
	if err != nil || !found {
		t.Fatalf("request not found: %v", err)
	}
	if !stored.AskedAt().Equal(now) {
		t.Fatalf("asked at %v, want %v", stored.AskedAt(), now)
	}
}

func TestAnswerRecordsTheTimeOfTheAnswer(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, _, err := e.svc.Deposit(ctx, deposit("a"))
	if err != nil {
		t.Fatal(err)
	}
	e.now = now.Add(2 * time.Minute)

	if err := e.svc.Answer(ctx, q.ID(), "sqlite"); err != nil {
		t.Fatal(err)
	}

	stored, found, err := e.store.Requests().Find(ctx, q.ID())
	if err != nil || !found {
		t.Fatalf("request not found: %v", err)
	}
	if !stored.AnsweredAt().Equal(e.now) {
		t.Fatalf("answered at %v, want %v", stored.AnsweredAt(), e.now)
	}
}
