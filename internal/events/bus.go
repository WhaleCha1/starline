package events

import (
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultRingCapacity bounds retained domain events for Last-Event-ID replay.
	DefaultRingCapacity = 256
	// DefaultSubscriberBufSize bounds each SSE client's pending event queue.
	DefaultSubscriberBufSize = 64
)

// Well-known control-plane event types emitted on the Starline event bus.
const (
	TypeSnapshot        = "snapshot"
	TypeKernelState     = "kernel_state"
	TypeRoutingMode     = "routing_mode"
	TypeSysProxyState   = "sysproxy_state"
	TypeServiceState    = "service_state"
	TypeProfileChanged  = "profile_changed"
	TypeConfigReloaded  = "config_reloaded"
	TypeProxySwitched   = "proxy_switched"
	TypeRecovery        = "recovery"
	TypeProbeFinished   = "probe_finished"
	TypeHealthHeartbeat = "health"
)

// Event is a monotonically ordered domain event delivered over GET /api/events.
type Event struct {
	ID   uint64 `json:"id"`
	Type string `json:"type"`
	TS   string `json:"ts"`
	Data any    `json:"data,omitempty"`
}

// Subscriber receives live events from a Bus with non-blocking drop accounting.
type Subscriber struct {
	ch      chan Event
	types   map[string]struct{}
	dropped atomic.Uint64
	closed  atomic.Bool
}

// C returns the read-only channel delivering matching events.
func (s *Subscriber) C() <-chan Event { return s.ch }

// TakeDropped atomically reads and resets the subscriber's dropped event count.
func (s *Subscriber) TakeDropped() uint64 { return s.dropped.Swap(0) }

// Bus is a thread-safe, bounded-memory domain event broker with replay support.
type Bus struct {
	mu       sync.RWMutex
	ring     []Event
	head     int
	count    int
	nextID   uint64
	subs     map[*Subscriber]struct{}
	closed   bool
	snapshot func() any
	dropped  atomic.Uint64
}

// NewBus constructs a Bus retaining up to capacity recent events for replay.
func NewBus(capacity int) *Bus {
	if capacity <= 0 {
		capacity = DefaultRingCapacity
	}
	return &Bus{
		ring: make([]Event, capacity),
		subs: make(map[*Subscriber]struct{}),
	}
}

// SetSnapshotFunc registers a callback invoked by Snapshot() to hydrate newly connected clients.
func (b *Bus) SetSnapshotFunc(fn func() any) {
	b.mu.Lock()
	b.snapshot = fn
	b.mu.Unlock()
}

// Snapshot returns the current full control-plane snapshot alongside the latest event ID.
func (b *Bus) Snapshot() (lastID uint64, payload any) {
	b.mu.RLock()
	lastID = b.nextID
	fn := b.snapshot
	b.mu.RUnlock()
	if fn != nil {
		payload = fn()
	}
	return lastID, payload
}

// LastID returns the most recently published event ID (0 if none emitted yet).
func (b *Bus) LastID() uint64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.nextID
}

// TotalDropped returns the cumulative count of events dropped across slow subscribers.
func (b *Bus) TotalDropped() uint64 {
	return b.dropped.Load()
}

// Publish records an event in the replay ring and fans it out without blocking.
func (b *Bus) Publish(eventType string, data any) Event {
	ev := Event{
		Type: eventType,
		TS:   time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Data: data,
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ev
	}
	b.nextID++
	ev.ID = b.nextID
	b.ring[b.head] = ev
	b.head = (b.head + 1) % len(b.ring)
	if b.count < len(b.ring) {
		b.count++
	}
	for sub := range b.subs {
		if sub.closed.Load() {
			continue
		}
		if len(sub.types) > 0 {
			if _, ok := sub.types[eventType]; !ok {
				continue
			}
		}
		select {
		case sub.ch <- ev:
		default:
			sub.dropped.Add(1)
			b.dropped.Add(1)
		}
	}
	b.mu.Unlock()
	return ev
}

// Subscribe attaches a live subscriber optionally filtered to specific event types.
// Always subscribe before calling ReplaySince (deduplicating by ID) to avoid missing events.
func (b *Bus) Subscribe(types ...string) (*Subscriber, func()) {
	var typeSet map[string]struct{}
	if len(types) > 0 {
		typeSet = make(map[string]struct{}, len(types))
		for _, t := range types {
			if t != "" {
				typeSet[t] = struct{}{}
			}
		}
	}
	sub := &Subscriber{
		ch:    make(chan Event, DefaultSubscriberBufSize),
		types: typeSet,
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		sub.closed.Store(true)
		close(sub.ch)
		return sub, func() {}
	}
	b.subs[sub] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			sub.closed.Store(true)
			b.mu.Lock()
			if _, exists := b.subs[sub]; exists {
				delete(b.subs, sub)
				close(sub.ch)
			}
			b.mu.Unlock()
		})
	}
	return sub, cancel
}

// ReplaySince returns retained events with ID > sinceID (oldest first) and reports
// whether a gap occurred (oldest retained ID > sinceID + 1).
func (b *Bus) ReplaySince(sinceID uint64, types ...string) ([]Event, bool) {
	var typeSet map[string]struct{}
	if len(types) > 0 {
		typeSet = make(map[string]struct{}, len(types))
		for _, t := range types {
			if t != "" {
				typeSet[t] = struct{}{}
			}
		}
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.count == 0 {
		return nil, sinceID > 0 && b.nextID > sinceID
	}

	start := (b.head - b.count + len(b.ring)) % len(b.ring)
	oldestID := b.ring[start].ID
	gap := sinceID > 0 && oldestID > sinceID+1

	out := make([]Event, 0, b.count)
	for i := 0; i < b.count; i++ {
		ev := b.ring[(start+i)%len(b.ring)]
		if ev.ID <= sinceID {
			continue
		}
		if len(typeSet) > 0 {
			if _, ok := typeSet[ev.Type]; !ok {
				continue
			}
		}
		out = append(out, ev)
	}
	return out, gap
}

// Close disconnects all active subscribers. Subsequent Publish calls are no-ops.
func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for sub := range b.subs {
		sub.closed.Store(true)
		close(sub.ch)
		delete(b.subs, sub)
	}
}
