package events

import (
	"sync"
	"testing"
)

func TestEverySubscriberGetsEveryEvent(t *testing.T) {
	var b Broker
	first, cancel1 := b.Subscribe()
	defer cancel1()
	second, cancel2 := b.Subscribe()
	defer cancel2()

	b.Publish(Event{Name: "sync", Data: SyncDone{New: 2}})

	for _, ch := range []<-chan Event{first, second} {
		got := <-ch
		if got.Name != "sync" || got.Data.(SyncDone).New != 2 {
			t.Errorf("got %+v, want the sync event", got)
		}
	}
}

func TestCancelStopsDelivery(t *testing.T) {
	var b Broker
	ch, cancel := b.Subscribe()
	cancel()

	b.Publish(Event{Name: "sync"})

	if _, open := <-ch; open {
		t.Error("a cancelled subscription still received an event")
	}
	cancel() // a second cancel is harmless
}

func TestSlowSubscriberDoesNotBlock(t *testing.T) {
	var b Broker
	_, cancel := b.Subscribe() // never reads
	defer cancel()

	// More events than the queue holds: Publish must still return.
	for range queueSize * 3 {
		b.Publish(Event{Name: "sync"})
	}
}

func TestCloseEndsSubscriptions(t *testing.T) {
	var b Broker
	ch, cancel := b.Subscribe()

	b.Close()

	if _, open := <-ch; open {
		t.Error("channel still open after Close")
	}
	cancel() // after Close: must not close the channel twice

	late, _ := b.Subscribe()
	if _, open := <-late; open {
		t.Error("a subscription after Close is open")
	}
}

func TestConcurrentUse(t *testing.T) {
	// Run with -race: subscribers come and go while events are published.
	var b Broker
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			ch, cancel := b.Subscribe()
			b.Publish(Event{Name: "sync"})
			<-ch
			cancel()
		})
	}
	wg.Wait()
}

func TestSyncDoneChanged(t *testing.T) {
	if (SyncDone{}).Changed() {
		t.Error("an empty sync reports a change")
	}
	if !(SyncDone{Removed: 1}).Changed() {
		t.Error("a removed message is no change")
	}
}
