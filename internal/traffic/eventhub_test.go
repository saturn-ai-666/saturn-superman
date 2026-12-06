package traffic

import (
	"testing"
	"time"
)

func TestEventHubPublishesWithoutBlockingAndCancels(t *testing.T) {
	h := NewEventHub()
	ch, cancel := h.Subscribe(1)
	h.Publish(&Event{Kind: EventRequestHeaders})
	select {
	case event := <-ch:
		if event.Kind != EventRequestHeaders {
			t.Fatalf("event %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("event not published")
	}
	// The buffer is full, so this must return immediately.
	h.Publish(&Event{Kind: EventResponse})
	<-ch
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("subscription was not closed")
		}
	case <-time.After(time.Second):
		t.Fatal("subscription cancellation did not close channel")
	}
}
