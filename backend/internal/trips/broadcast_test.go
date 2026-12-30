package trips

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/go-chi/chi/v5"
)

func TestTripsMutationsBroadcastSSEEvents(t *testing.T) {
	store := newFakeMemberStore()
	hub := realtime.NewHub()
	handler := NewHandler(store, store, nil).WithBroadcaster(hub)

	r := chi.NewRouter()
	handler.RegisterRoutes(r)

	// Create a trip as owner.
	createTripReq := httptest.NewRequest(http.MethodPost, "/trips", bytes.NewBufferString(`{
		"title":"Bali",
		"destination":"Ubud",
		"timezone":"Asia/Makassar",
		"startDate":"2027-01-15",
		"endDate":"2027-01-19",
		"currency":"INR",
		"totalBudgetMinor":12000000
	}`))
	createTripReq = createTripReq.WithContext(auth.WithIdentity(createTripReq.Context(), auth.Identity{UserID: "u_owner", Name: "Rahul"}))
	createTripRec := httptest.NewRecorder()
	r.ServeHTTP(createTripRec, createTripReq)
	if createTripRec.Code != http.StatusCreated {
		t.Fatalf("create trip failed: %d %s", createTripRec.Code, createTripRec.Body.String())
	}

	var createdTrip TripDTO
	if err := json.Unmarshal(createTripRec.Body.Bytes(), &createdTrip); err != nil {
		t.Fatalf("decode trip: %v", err)
	}

	// Subscribe Phone B to the trip's SSE room.
	eventsCh, unsub := hub.Subscribe(createdTrip.ID)
	defer unsub()

	// Create a stop -> expects itinerary_updated.
	createStopReq := httptest.NewRequest(http.MethodPost, "/trips/"+createdTrip.ID+"/stops", bytes.NewBufferString(`{
		"dayNumber":1,
		"date":"2027-01-15",
		"name":"Sunset Dinner",
		"lat":-8.51,
		"lng":115.26,
		"startTime":"19:00",
		"durationMins":120,
		"category":"food",
		"environment":"category_inferred_indoor",
		"estimatedCostMinor":200000
	}`))
	createStopReq = createStopReq.WithContext(auth.WithIdentity(createStopReq.Context(), auth.Identity{UserID: "u_owner"}))
	createStopRec := httptest.NewRecorder()
	r.ServeHTTP(createStopRec, createStopReq)
	if createStopRec.Code != http.StatusCreated {
		t.Fatalf("create stop failed: %d %s", createStopRec.Code, createStopRec.Body.String())
	}
	var createdStop StopDTO
	if err := json.Unmarshal(createStopRec.Body.Bytes(), &createdStop); err != nil {
		t.Fatalf("decode stop: %v", err)
	}

	select {
	case evt := <-eventsCh:
		if evt.Type != realtime.EventItineraryUpdated {
			t.Fatalf("expected itinerary_updated, got %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for stop_created SSE event")
	}

	// Toggle lock -> expects itinerary_updated.
	lockReq := httptest.NewRequest(http.MethodPatch, "/trips/"+createdTrip.ID+"/stops/"+createdStop.ID+"/lock", bytes.NewBufferString(`{"isLocked":true}`))
	lockReq = lockReq.WithContext(auth.WithIdentity(lockReq.Context(), auth.Identity{UserID: "u_owner"}))
	lockRec := httptest.NewRecorder()
	r.ServeHTTP(lockRec, lockReq)
	if lockRec.Code != http.StatusOK {
		t.Fatalf("lock toggle failed: %d %s", lockRec.Code, lockRec.Body.String())
	}

	select {
	case evt := <-eventsCh:
		if evt.Type != realtime.EventItineraryUpdated {
			t.Fatalf("expected itinerary_updated on lock toggle, got %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for stop_lock_toggled SSE event")
	}

	// New member joins via invite code -> expects member_joined.
	joinReq := httptest.NewRequest(http.MethodPost, "/trips/join", bytes.NewBufferString(`{"inviteCode":"`+createdTrip.InviteCode+`"}`))
	joinReq = joinReq.WithContext(auth.WithIdentity(joinReq.Context(), auth.Identity{UserID: "u_tina", Name: "Tina"}))
	joinRec := httptest.NewRecorder()
	r.ServeHTTP(joinRec, joinReq)
	if joinRec.Code != http.StatusOK {
		t.Fatalf("join failed: %d %s", joinRec.Code, joinRec.Body.String())
	}

	select {
	case evt := <-eventsCh:
		if evt.Type != realtime.EventMemberJoined {
			t.Fatalf("expected member_joined, got %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for member_joined SSE event")
	}
}
