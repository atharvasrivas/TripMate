package realtime

import (
	"sync"
	"time"
)

// EventType identifies a real-time TripMate SSE broadcast event.
type EventType string

const (
	EventItineraryUpdated  EventType = "itinerary_updated"
	EventSentinelAlert     EventType = "sentinel_alert"
	EventRescueTrace       EventType = "rescue_trace"
	EventExpenseUpdated    EventType = "expense_updated"
	EventSettlementUpdated EventType = "settlement_updated"
	EventMemberJoined      EventType = "member_joined"
)

const defaultSubscriberBuffer = 32

// Event is the JSON envelope streamed over SSE to all connected phones in a trip room.
type Event struct {
	Type      EventType `json:"type"`
	TripID    string    `json:"tripId"`
	Timestamp string    `json:"timestamp"`
	Payload   any       `json:"payload,omitempty"`
}

// Broadcaster allows domain handlers to publish real-time updates to a trip room.
type Broadcaster interface {
	Publish(tripID string, event Event)
}

// Hub manages thread-safe SSE subscriber rooms keyed by tripId.
type Hub struct {
	mu      sync.RWMutex
	rooms   map[string]map[chan Event]struct{}
	bufSize int
}

// NewHub creates a new SSE Hub with a bounded per-client buffer.
func NewHub() *Hub {
	return NewHubWithBuffer(defaultSubscriberBuffer)
}

// NewHubWithBuffer creates a Hub with a custom per-subscriber channel buffer size.
func NewHubWithBuffer(bufSize int) *Hub {
	if bufSize <= 0 {
		bufSize = defaultSubscriberBuffer
	}
	return &Hub{
		rooms:   make(map[string]map[chan Event]struct{}),
		bufSize: bufSize,
	}
}

// Subscribe registers a new client channel for tripID and returns the channel and an idempotent unsubscribe function.
func (h *Hub) Subscribe(tripID string) (<-chan Event, func()) {
	ch := make(chan Event, h.bufSize)

	h.mu.Lock()
	room, ok := h.rooms[tripID]
	if !ok {
		room = make(map[chan Event]struct{})
		h.rooms[tripID] = room
	}
	room[ch] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if r, exists := h.rooms[tripID]; exists {
				delete(r, ch)
				if len(r) == 0 {
					delete(h.rooms, tripID)
				}
			}
			close(ch)
			h.mu.Unlock()
		})
	}

	return ch, unsubscribe
}

// Publish broadcasts an event to all subscribers in tripID without blocking on slow clients.
func (h *Hub) Publish(tripID string, event Event) {
	if event.TripID == "" {
		event.TripID = tripID
	}
	if event.Timestamp == "" {
		event.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}

	h.mu.RLock()
	defer h.mu.RUnlock()

	room, ok := h.rooms[tripID]
	if !ok {
		return
	}

	for ch := range room {
		select {
		case ch <- event:
		default:
			// Drop event for slow/stalled client so other connected phones are never blocked.
		}
	}
}

// SubscriberCount returns the number of active subscribers currently connected to tripID.
func (h *Hub) SubscriberCount(tripID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.rooms[tripID])
}
