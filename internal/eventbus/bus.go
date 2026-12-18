// Package eventbus fans events out to live subscribers inside the process.
//
// It is deliberately lossy for slow consumers: a subscriber whose buffer is
// full is dropped (its channel closed) rather than blocking publishers. The
// WebSocket layer reacts by reconnecting and replaying persisted events from
// the store, so nothing durable is lost.
package eventbus

import (
	"sync"

	"github.com/minbx/collegent/internal/core"
)

const subscriberBuffer = 1024

type Bus struct {
	mu   sync.Mutex
	subs map[string]map[*Subscription]struct{} // key: run ID ("" = all runs)
}

type Subscription struct {
	C    <-chan core.Event
	ch   chan core.Event
	key  string
	bus  *Bus
	once sync.Once
}

func New() *Bus { return &Bus{subs: map[string]map[*Subscription]struct{}{}} }

// Subscribe receives every event of a run or conversation (by ID), or every
// event when runID is "".
func (b *Bus) Subscribe(runID string) *Subscription {
	ch := make(chan core.Event, subscriberBuffer)
	s := &Subscription{C: ch, ch: ch, key: runID, bus: b}
	b.mu.Lock()
	if b.subs[runID] == nil {
		b.subs[runID] = map[*Subscription]struct{}{}
	}
	b.subs[runID][s] = struct{}{}
	b.mu.Unlock()
	return s
}

// Close unsubscribes; safe to call more than once.
func (s *Subscription) Close() {
	s.once.Do(func() {
		s.bus.mu.Lock()
		delete(s.bus.subs[s.key], s)
		if len(s.bus.subs[s.key]) == 0 {
			delete(s.bus.subs, s.key)
		}
		s.bus.mu.Unlock()
		close(s.ch)
	})
}

func (b *Bus) Publish(ev core.Event) {
	b.mu.Lock()
	var dropped []*Subscription
	scope := ev.RunID
	if scope == "" {
		scope = ev.ConversationID
	}
	for _, key := range []string{scope, ""} {
		for s := range b.subs[key] {
			select {
			case s.ch <- ev:
			default:
				dropped = append(dropped, s)
			}
		}
		if scope == "" {
			break
		}
	}
	b.mu.Unlock()
	for _, s := range dropped {
		s.Close()
	}
}
