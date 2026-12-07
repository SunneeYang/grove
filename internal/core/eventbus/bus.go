package eventbus

import (
	"sync"

	"grove/internal/core/model"
)

// Bus delivers events without blocking publishers. Its zero value is ready to use.
type Bus struct {
	mu   sync.RWMutex
	subs map[chan model.Event]struct{}
}

func New() *Bus {
	return &Bus{}
}

// Subscribe returns a stream and an idempotent function that closes it.
func (b *Bus) Subscribe(buffer int) (<-chan model.Event, func()) {
	ch := make(chan model.Event, max(0, buffer))
	b.mu.Lock()
	if b.subs == nil {
		b.subs = make(map[chan model.Event]struct{})
	}
	b.subs[ch] = struct{}{}
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[ch]; ok {
			delete(b.subs, ch)
			close(ch)
		}
	}
}

// Publish drops the event for subscribers that have no room for it.
// Publishers must keep data referenced by ev immutable after publishing it.
func (b *Bus) Publish(ev model.Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}
