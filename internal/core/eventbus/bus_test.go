package eventbus

import (
	"sync"
	"testing"
	"time"

	"grove/internal/core/model"
)

func TestPublishDoesNotWaitForSlowSubscribers(t *testing.T) {
	bus := New()
	slow, stopSlow := bus.Subscribe(1)
	defer stopSlow()
	fast, stopFast := bus.Subscribe(2)
	defer stopFast()

	start := model.Event{Type: model.EventScanStarted}
	end := model.Event{Type: model.EventScanCompleted}
	done := make(chan struct{})
	go func() {
		bus.Publish(start)
		bus.Publish(end)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("publishing blocked on a full subscriber")
	}
	if got := <-slow; got != start || len(slow) != 0 {
		t.Fatalf("slow subscriber got %+v and has %d pending events", got, len(slow))
	}
	if first, second := <-fast, <-fast; first != start || second != end {
		t.Fatalf("fast subscriber got %+v and %+v", first, second)
	}
}

func TestConcurrentPublishAndUnsubscribe(t *testing.T) {
	var bus Bus
	var workers sync.WaitGroup
	for range 16 {
		workers.Go(func() {
			for range 100 {
				stream, stop := bus.Subscribe(1)
				bus.Publish(model.Event{Type: model.EventRepoUpdated})
				stop()
				stop()
				for range stream {
				}
			}
		})
	}
	workers.Wait()
	if len(bus.subs) != 0 {
		t.Fatalf("%d subscriptions left after unsubscribe", len(bus.subs))
	}
}
