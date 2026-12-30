package realtime

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/go-chi/chi/v5"
)

type stubMembership struct {
	roles map[string]auth.Role
}

func (s stubMembership) GetTripMemberRole(_ context.Context, tripID, userID string) (auth.Role, bool, error) {
	r, ok := s.roles[tripID+":"+userID]
	return r, ok, nil
}

func TestHubRoomIsolationAndConcurrency(t *testing.T) {
	hub := NewHub()

	chA, unsubA := hub.Subscribe("trip-a")
	defer unsubA()
	chB, unsubB := hub.Subscribe("trip-b")
	defer unsubB()

	if hub.SubscriberCount("trip-a") != 1 || hub.SubscriberCount("trip-b") != 1 {
		t.Fatalf("unexpected subscriber counts: a=%d b=%d", hub.SubscriberCount("trip-a"), hub.SubscriberCount("trip-b"))
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		hub.Publish("trip-a", Event{
			Type:    EventItineraryUpdated,
			Payload: map[string]string{"action": "rescue_applied"},
		})
	}()
	wg.Wait()

	select {
	case evt := <-chA:
		if evt.Type != EventItineraryUpdated || evt.TripID != "trip-a" || evt.Timestamp == "" {
			t.Fatalf("unexpected event received on trip-a: %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event on trip-a")
	}

	select {
	case leaked := <-chB:
		t.Fatalf("event leaked from trip-a into trip-b: %+v", leaked)
	case <-time.After(50 * time.Millisecond):
	}

	unsubA()
	if hub.SubscriberCount("trip-a") != 0 {
		t.Errorf("expected 0 subscribers after unsubscribe, got %d", hub.SubscriberCount("trip-a"))
	}
}

func TestHubSlowClientNeverBlocksPublish(t *testing.T) {
	hub := NewHubWithBuffer(2)
	_, unsub := hub.Subscribe("trip-slow")
	defer unsub()

	done := make(chan struct{})
	go func() {
		for i := 0; i < 20; i++ {
			hub.Publish("trip-slow", Event{Type: EventRescueTrace, Payload: i})
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on slow subscriber")
	}
}

func TestSSEHandlerAuthorizationAndStreaming(t *testing.T) {
	const (
		tripID = "11111111-1111-1111-1111-111111111111"
		userID = "user_rahul"
	)

	hub := NewHub()
	members := stubMembership{
		roles: map[string]auth.Role{
			tripID + ":" + userID: auth.RoleEditor,
		},
	}
	handler := NewHandler(hub, members, nil).WithHeartbeatInterval(40 * time.Millisecond)

	r := chi.NewRouter()
	r.Get("/api/trips/{tripId}/events", handler.ServeHTTP)

	t.Run("rejects non-member with 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/trips/"+tripID+"/events", nil)
		req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{UserID: "outsider"}))
		rec := httptest.NewRecorder()

		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-member, got %d", rec.Code)
		}
	})

	t.Run("rejects invalid tripId with 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/trips/not-a-uuid/events", nil)
		req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{UserID: userID}))
		rec := httptest.NewRecorder()

		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid tripId, got %d", rec.Code)
		}
	})

	t.Run("streams live events and cleans up on disconnect", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{UserID: userID}))
			r.ServeHTTP(w, req)
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/trips/"+tripID+"/events", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("connect sse: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
			t.Fatalf("expected text/event-stream, got %q", ct)
		}

		reader := bufio.NewReader(resp.Body)
		firstLine, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read connected frame: %v", err)
		}
		if !strings.HasPrefix(firstLine, ": connected") {
			t.Fatalf("expected : connected frame, got %q", firstLine)
		}

		hub.Publish(tripID, Event{
			Type:    EventSentinelAlert,
			Payload: map[string]string{"severity": "NO_GO"},
		})

		var gotEvent, gotData bool
		for i := 0; i < 12 && !(gotEvent && gotData); i++ {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read sse stream: %v", err)
			}
			if strings.HasPrefix(line, "event: sentinel_alert") {
				gotEvent = true
			}
			if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"NO_GO"`) {
				gotData = true
			}
		}
		if !gotEvent || !gotData {
			t.Fatalf("did not receive expected sentinel_alert SSE event (event=%v, data=%v)", gotEvent, gotData)
		}

		cancel()
		_ = resp.Body.Close()

		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) && hub.SubscriberCount(tripID) > 0 {
			time.Sleep(10 * time.Millisecond)
		}
		if hub.SubscriberCount(tripID) != 0 {
			t.Errorf("expected subscriber cleanup after disconnect, still have %d", hub.SubscriberCount(tripID))
		}
	})
}
