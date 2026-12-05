package main

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// queueSize is how many events wait for a slow control plane. AWF drops events when HandleEvent is slow (finding 54), so
// HandleEvent only enqueues; past this size the plugin drops the newest event itself and nexus-agent catches it up.
const queueSize = 1024

// Dispatcher sends the messages one by one, in order, from its own goroutine.
type Dispatcher struct {
	queue   chan Message
	sender  Sender
	dropped atomic.Int64
	done    chan struct{}
	once    sync.Once
}

func newDispatcher(s Sender, size int) *Dispatcher {
	d := &Dispatcher{queue: make(chan Message, size), sender: s, done: make(chan struct{})}
	go d.run()
	return d
}

func (d *Dispatcher) run() {
	defer close(d.done)
	for m := range d.queue {
		if err := d.sender.Send(context.Background(), m); err != nil {
			// A lost event is caught up by nexus-agent from the state file: report it and go on.
			fmt.Fprintln(os.Stderr, "nexus-plugin:", err)
		}
	}
}

// Enqueue never blocks. It returns false, and counts the loss, when the queue is full.
func (d *Dispatcher) Enqueue(m Message) bool {
	select {
	case d.queue <- m:
		return true
	default:
		d.dropped.Add(1)
		return false
	}
}

// Dropped is how many events the full queue refused.
func (d *Dispatcher) Dropped() int64 { return d.dropped.Load() }

// Close stops accepting events and waits up to timeout for the queue to empty, so the last events of the run, workflow.completed
// among them, are sent. It returns false when the timeout cut the flush short.
func (d *Dispatcher) Close(timeout time.Duration) bool {
	d.once.Do(func() { close(d.queue) })
	select {
	case <-d.done:
		return true
	case <-time.After(timeout):
		return false
	}
}
