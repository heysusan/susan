package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/awf-project/cli/pkg/plugin/sdk"
)

type slowSender struct {
	delay time.Duration
	mu    sync.Mutex
	got   []Message
}

func (s *slowSender) Send(_ context.Context, m Message) error {
	time.Sleep(s.delay)
	s.mu.Lock()
	s.got = append(s.got, m)
	s.mu.Unlock()
	return nil
}
func (s *slowSender) Ask(context.Context, AskMessage) error      { return nil }
func (s *slowSender) Report(context.Context, UsageMessage) error { return nil }

func TestTwentyEventsPerSecondToA100msReceiverAreAllSentAndNeverBlockHandleEvent(t *testing.T) {
	s := &slowSender{delay: 100 * time.Millisecond}
	p := &Dashboard{sender: s}
	const events = 30 // 1.5 s at 20 per second; the receiver takes 3 s to drain them
	var slowest time.Duration
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for i := 0; i < events; i++ {
		<-tick.C
		start := time.Now()
		_, _ = p.HandleEvent(context.Background(), sdk.Event{Type: "step.completed", Metadata: map[string]string{"workflow_id": "run-1", "step_name": "s", "attempt": "1"}})
		if d := time.Since(start); d > slowest {
			slowest = d
		}
	}

	flushed := p.dispatch.Close(10 * time.Second)

	if !flushed || len(s.got) != events || p.dispatch.Dropped() != 0 {
		t.Fatalf("vidé %v, envoyés %d sur %d, perdus %d", flushed, len(s.got), events, p.dispatch.Dropped())
	}
	if slowest > 20*time.Millisecond {
		t.Errorf("HandleEvent a attendu %s", slowest)
	}
	for i := 1; i < len(s.got); i++ {
		if s.got[i].Seq != s.got[i-1].Seq+1 {
			t.Fatalf("ordre rompu en %d : %d après %d", i, s.got[i].Seq, s.got[i-1].Seq)
		}
	}
}

func TestAFullQueueDropsTheNewEventsAndCountsThemWithoutBlocking(t *testing.T) {
	block := make(chan struct{})
	d := newDispatcher(blockingSender{block}, 2)

	start := time.Now()
	accepted := 0
	for i := 0; i < 10; i++ {
		if d.Enqueue(Message{Seq: uint64(i)}) {
			accepted++
		}
	}

	if time.Since(start) > 100*time.Millisecond {
		t.Error("Enqueue a bloqué")
	}
	if accepted < 2 || accepted > 3 || d.Dropped() != int64(10-accepted) {
		t.Errorf("acceptés %d, perdus %d", accepted, d.Dropped())
	}
	close(block)
	d.Close(time.Second)
}

type blockingSender struct{ release chan struct{} }

func (b blockingSender) Send(context.Context, Message) error        { <-b.release; return nil }
func (b blockingSender) Ask(context.Context, AskMessage) error      { return nil }
func (b blockingSender) Report(context.Context, UsageMessage) error { return nil }

func TestCloseGivesUpAfterItsTimeoutWhenTheReceiverIsStuck(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	d := newDispatcher(blockingSender{block}, 4)
	d.Enqueue(Message{})

	if d.Close(50 * time.Millisecond) {
		t.Fatal("Close annonce un vidage alors que le récepteur est bloqué")
	}
}
