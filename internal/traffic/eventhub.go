package traffic

import "sync"

// EventHub fans out live traffic events to desktop panels and local test
// runners. Publishing is non-blocking: a slow subscriber is dropped for that
// event instead of stalling a phone's network connection.
type EventHub struct {
	mu   sync.RWMutex
	next int
	subs map[int]chan Event
}

func NewEventHub() *EventHub { return &EventHub{subs: map[int]chan Event{}} }

// Subscribe returns a buffered event channel and a cancellation function.
func (h *EventHub) Subscribe(buffer int) (<-chan Event, func()) {
	if h == nil {
		return nil, func() {}
	}
	if buffer <= 0 {
		buffer = 128
	}
	h.mu.Lock()
	if h.subs == nil {
		h.subs = map[int]chan Event{}
	}
	h.next++
	id := h.next
	ch := make(chan Event, buffer)
	h.subs[id] = ch
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if old, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(old)
		}
		h.mu.Unlock()
	}
}

func (h *EventHub) Publish(e *Event) {
	if h == nil || e == nil {
		return
	}
	h.mu.RLock()
	for _, ch := range h.subs {
		select {
		case ch <- *e:
		default:
		}
	}
	h.mu.RUnlock()
}
