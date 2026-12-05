package main

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestThePluginStopsWithinTheCheckIntervalOnceItsParentIsGone(t *testing.T) {
	var ppid atomic.Int64
	ppid.Store(100)
	orphaned := make(chan struct{})
	stop := watchParent(10*time.Millisecond, func() int { return int(ppid.Load()) }, func() { close(orphaned) })
	defer stop()

	select {
	case <-orphaned:
		t.Fatal("arrêt alors que le parent est vivant")
	case <-time.After(60 * time.Millisecond):
	}
	ppid.Store(1) // awf was killed: the plugin is adopted by init
	select {
	case <-orphaned:
	case <-time.After(time.Second):
		t.Fatal("le plugin ne s'arrête pas après la mort du parent")
	}
}

func TestStoppingTheWatchPreventsTheExit(t *testing.T) {
	var ppid atomic.Int64
	ppid.Store(100)
	var calls atomic.Int32
	stop := watchParent(5*time.Millisecond, func() int { return int(ppid.Load()) }, func() { calls.Add(1) })

	stop()
	ppid.Store(1)
	time.Sleep(50 * time.Millisecond)

	if calls.Load() != 0 {
		t.Fatal("arrêt après Shutdown")
	}
}
