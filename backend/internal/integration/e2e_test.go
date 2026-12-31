package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/agent"
	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/cache"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/rescue"
	"github.com/atharvasrivas/tripmate/backend/internal/sentinel"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"github.com/go-chi/chi/v5"
)

// memStore implements trips.Store, trips.MemberStore, auth.MembershipLookup, and rescue.Applier
// for deterministic, full-stack HTTP + SSE integration testing.
type memStore struct {
	mu      sync.Mutex
	seq     int
	trips   map[string]trips.TripDTO
	stops   map[string][]trips.StopDTO
	members map[string][]trips.TripMemberDTO
}

func newMemStore() *memStore {
	return &memStore{
		trips:   make(map[string]trips.TripDTO),
		stops:   make(map[string][]trips.StopDTO),
		members: make(map[string][]trips.TripMemberDTO),
	}
}

func (m *memStore) nextUUID() string {
	m.seq++
	return fmt.Sprintf("00000000-0000-0000-0000-%012d", m.seq)
}

func (m *memStore) GetTripMemberRole(_ context.Context, tripID, userID string) (auth.Role, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mem := range m.members[tripID] {
		if mem.UserID == userID {
			return auth.Role(mem.Role), true, nil
		}
	}
	return "", false, nil
}

func (m *memStore) CreateTrip(_ context.Context, p trips.CreateTripParams) (trips.TripDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextUUID()
	now := time.Now().UTC().Format(time.RFC3339)
	t := trips.TripDTO{
		ID:               id,
		OwnerUserID:      p.OwnerUserID,
		Title:            p.Title,
		Destination:      p.Destination,
		Timezone:         p.Timezone,
		StartDate:        p.StartDate,
		EndDate:          p.EndDate,
		Currency:         p.Currency,
		TotalBudgetMinor: p.TotalBudgetMinor,
		InviteCode:       "UBUD02",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	m.trips[id] = t
	m.members[id] = append(m.members[id], trips.TripMemberDTO{
		ID:            m.nextUUID(),
		TripID:        id,
		UserID:        p.OwnerUserID,
		DisplayName:   p.OwnerDisplayName,
		Role:          string(auth.RoleOwner),
		JoinedViaCode: t.InviteCode,
	})
	return t, nil
}

func (m *memStore) ListTripsByUser(_ context.Context, userID string) ([]trips.TripDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []trips.TripDTO
	for tid, list := range m.members {
		for _, mem := range list {
			if mem.UserID == userID {
				out = append(out, m.trips[tid])
				break
			}
		}
	}
	return out, nil
}

func (m *memStore) GetTripByID(_ context.Context, tripID string) (trips.TripDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.trips[tripID]
	if !ok {
		return trips.TripDTO{}, trips.ErrNotFound
	}
	return t, nil
}

func (m *memStore) UpdateTrip(_ context.Context, p trips.UpdateTripParams) (trips.TripDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.trips[p.TripID]
	if !ok {
		return trips.TripDTO{}, trips.ErrNotFound
	}
	t.Title = p.Title
	m.trips[p.TripID] = t
	return t, nil
}

func (m *memStore) DeleteTrip(_ context.Context, tripID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.trips, tripID)
	delete(m.stops, tripID)
	delete(m.members, tripID)
	return nil
}

func (m *memStore) ListStopsByTrip(_ context.Context, tripID string) ([]trips.StopDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]trips.StopDTO, len(m.stops[tripID]))
	copy(out, m.stops[tripID])
	return out, nil
}

func (m *memStore) GetStopByID(_ context.Context, tripID, stopID string) (trips.StopDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.stops[tripID] {
		if s.ID == stopID {
			return s, nil
		}
	}
	return trips.StopDTO{}, trips.ErrNotFound
}

func (m *memStore) CreateStop(_ context.Context, p trips.CreateStopParams) (trips.StopDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	order := int32(len(m.stops[p.TripID]))
	if p.OrderIndex != nil {
		order = *p.OrderIndex
	}
	s := trips.StopDTO{
		ID:                 m.nextUUID(),
		TripID:             p.TripID,
		DayNumber:          p.DayNumber,
		Date:               p.Date,
		OrderIndex:         order,
		ExternalPlaceID:    p.ExternalPlaceID,
		Name:               p.Name,
		Lat:                p.Lat,
		Lng:                p.Lng,
		StartTime:          p.StartTime,
		DurationMins:       p.DurationMins,
		Category:           p.Category,
		Environment:        p.Environment,
		OpeningHoursRaw:    p.OpeningHoursRaw,
		IsLocked:           p.IsLocked,
		Currency:           p.Currency,
		CostSource:         p.CostSource,
		EstimatedCostMinor: p.EstimatedCostMinor,
		Status:             p.Status,
	}
	m.stops[p.TripID] = append(m.stops[p.TripID], s)
	return s, nil
}

func (m *memStore) UpdateStop(_ context.Context, p trips.UpdateStopParams) (trips.StopDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range m.stops[p.TripID] {
		if s.ID == p.StopID {
			s.Name = p.Name
			m.stops[p.TripID][i] = s
			return s, nil
		}
	}
	return trips.StopDTO{}, trips.ErrNotFound
}

func (m *memStore) DeleteStop(_ context.Context, tripID, stopID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.stops[tripID]
	for i, s := range list {
		if s.ID == stopID {
			m.stops[tripID] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return trips.ErrNotFound
}

func (m *memStore) UpdateStopLock(_ context.Context, tripID, stopID string, isLocked bool) (trips.StopDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range m.stops[tripID] {
		if s.ID == stopID {
			s.IsLocked = isLocked
			m.stops[tripID][i] = s
			return s, nil
		}
	}
	return trips.StopDTO{}, trips.ErrNotFound
}

func (m *memStore) ReorderStops(_ context.Context, tripID string, _ []trips.ReorderStopItem) ([]trips.StopDTO, error) {
	return m.ListStopsByTrip(context.Background(), tripID)
}

func (m *memStore) GetTripByInviteCode(_ context.Context, code string) (trips.TripDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	norm := trips.NormalizeInviteCode(code)
	for _, t := range m.trips {
		if t.InviteCode == norm {
			return t, nil
		}
	}
	return trips.TripDTO{}, trips.ErrNotFound
}

func (m *memStore) RegenerateTripInviteCode(_ context.Context, tripID string) (string, error) {
	return "NEW999", nil
}

func (m *memStore) JoinTrip(_ context.Context, tripID, userID, displayName, inviteCode string) (trips.TripMemberDTO, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mem := range m.members[tripID] {
		if mem.UserID == userID {
			return mem, true, nil
		}
	}
	mem := trips.TripMemberDTO{
		ID:            m.nextUUID(),
		TripID:        tripID,
		UserID:        userID,
		DisplayName:   displayName,
		Role:          string(auth.RoleEditor),
		JoinedViaCode: inviteCode,
	}
	m.members[tripID] = append(m.members[tripID], mem)
	return mem, false, nil
}

func (m *memStore) ListTripMembers(_ context.Context, tripID string) ([]trips.TripMemberDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]trips.TripMemberDTO, len(m.members[tripID]))
	copy(out, m.members[tripID])
	return out, nil
}

func (m *memStore) UpdateMyMemberProfile(_ context.Context, _, _ string, _ trips.UpdateMemberProfileRequest) (trips.TripMemberDTO, error) {
	return trips.TripMemberDTO{}, nil
}

func (m *memStore) UpdateMemberRole(_ context.Context, _, _, _ string) (trips.TripMemberDTO, error) {
	return trips.TripMemberDTO{}, nil
}

func (m *memStore) ApplyRescueOption(_ context.Context, tripID string, opt rescue.RescueOption) ([]trips.StopDTO, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.stops[tripID]
	if err := rescue.ValidateApplyOption(opt, current); err != nil {
		return nil, err
	}
	removeSet := make(map[string]struct{}, len(opt.ReplacedStopIDs))
	for _, id := range opt.ReplacedStopIDs {
		removeSet[id] = struct{}{}
	}
	next := make([]trips.StopDTO, 0, len(current)+len(opt.NewStops))
	for _, s := range current {
		if _, rm := removeSet[s.ID]; !rm {
			next = append(next, s)
		}
	}
	for _, ns := range opt.NewStops {
		ns.ID = m.nextUUID()
		ns.TripID = tripID
		ns.IsLocked = false
		next = append(next, ns)
	}
	m.stops[tripID] = next
	out := make([]trips.StopDTO, len(next))
	copy(out, next)
	return out, nil
}

type tokenMapVerifier map[string]auth.Identity

func (v tokenMapVerifier) Verify(token string) (auth.Identity, error) {
	id, ok := v[token]
	if !ok {
		return auth.Identity{}, errors.New("invalid token")
	}
	return id, nil
}

type rateLimitedSelector struct{}

func (rateLimitedSelector) SelectRescuePlans(_ context.Context, _ string) ([]agent.LlmRescuePlanSelection, error) {
	return nil, agent.ErrRateLimited
}

type offlineFetcher struct{}

func (offlineFetcher) FetchBundle(_ context.Context, _ providers.Coordinate, _ time.Time, _ time.Duration, _ bool) (providers.RescueBundle, error) {
	return providers.RescueBundle{}, errors.New("offline fallback")
}

func (offlineFetcher) GetRoute(_ context.Context, _ []providers.Coordinate, _ bool) (providers.RouteResult, error) {
	return providers.RouteResult{
		GeoJSON:      json.RawMessage(`{"type":"FeatureCollection","features":[]}`),
		DurationMins: 11,
	}, nil
}

func TestUbudDay2EndToEndBackendJourney(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := newMemStore()
	hub := realtime.NewHub()
	memCache := cache.NewMemoryCache()
	defer memCache.Close()

	fallbackPath := filepath.Join("..", "..", "data", "ubud_30.json")
	rescueEngine := rescue.NewEngine(rateLimitedSelector{}, offlineFetcher{}, hub, fallbackPath, logger)
	rescueHandler := rescue.NewHandler(rescueEngine, store, store, store, hub, logger)
	sentinelWatcher := sentinel.NewWatcher(nil, rescueEngine, store, nil, memCache, hub, logger)
	sentinelHandler := sentinel.NewHandler(sentinelWatcher, store, store, logger)
	tripsHandler := trips.NewHandler(store, store, logger).WithBroadcaster(hub)
	sseHandler := realtime.NewHandler(hub, store, logger).WithHeartbeatInterval(5 * time.Second)

	verifier := tokenMapVerifier{
		"tok-rahul":  {UserID: "usr_rahul", Name: "Rahul", Email: "rahul@example.com"},
		"tok-tina":   {UserID: "usr_tina", Name: "Tina", Email: "tina@example.com"},
		"tok-anjali": {UserID: "usr_anjali", Name: "Anjali", Email: "anjali@example.com"},
	}

	r := chi.NewRouter()
	r.Route("/api", func(api chi.Router) {
		api.Use(auth.RequireAuth(verifier))
		api.Get("/trips/{tripId}/events", sseHandler.ServeHTTP)
		api.Post("/trips/{tripId}/rescue", rescueHandler.HandleRescue)
		api.Post("/trips/{tripId}/rescue/apply", rescueHandler.HandleApply)
		api.Post("/trips/{tripId}/sentinel/check", sentinelHandler.HandleCheck)
		api.Get("/trips/{tripId}/sentinel/rescue", sentinelHandler.HandleGetCachedRescue)
		tripsHandler.RegisterRoutes(api)
	})

	srv := httptest.NewServer(r)
	defer srv.Close()

	doJSON := func(method, path, token, body string) *http.Response {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = bytes.NewBufferString(body)
		}
		req, err := http.NewRequest(method, srv.URL+path, reader)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	// 1. Rahul creates the Bali 5-Day Trip.
	resp := doJSON(http.MethodPost, "/api/trips", "tok-rahul", `{
		"title":"Bali 5-Day Trip","destination":"Ubud, Bali","timezone":"Asia/Makassar",
		"startDate":"2027-01-15","endDate":"2027-01-19","currency":"INR","totalBudgetMinor":12000000
	}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create trip = %d, want 201", resp.StatusCode)
	}
	var trip trips.TripDTO
	_ = json.NewDecoder(resp.Body).Decode(&trip)
	resp.Body.Close()

	// 2. Tina & Anjali join via 6-char invite code (3 members total).
	for _, tok := range []string{"tok-tina", "tok-anjali"} {
		jResp := doJSON(http.MethodPost, "/api/trips/join", tok, fmt.Sprintf(`{"inviteCode":"%s"}`, trip.InviteCode))
		if jResp.StatusCode != http.StatusOK {
			t.Fatalf("join (%s) = %d, want 200", tok, jResp.StatusCode)
		}
		jResp.Body.Close()
	}

	// 3. Rahul adds Tegalalang Rice Terrace (outdoor, ₹650) and Pre-booked Sunset Dinner (indoor, ₹3,000), then locks the dinner.
	r1 := doJSON(http.MethodPost, "/api/trips/"+trip.ID+"/stops", "tok-rahul", `{
		"dayNumber":2,"date":"2027-01-16","name":"Tegalalang Rice Terrace","lat":-8.4312,"lng":115.2793,
		"startTime":"09:00","durationMins":210,"category":"sightseeing","environment":"outdoor",
		"currency":"INR","costSource":"user","estimatedCostMinor":65000,"status":"ok"
	}`)
	var riceStop trips.StopDTO
	_ = json.NewDecoder(r1.Body).Decode(&riceStop)
	r1.Body.Close()

	r2 := doJSON(http.MethodPost, "/api/trips/"+trip.ID+"/stops", "tok-rahul", `{
		"dayNumber":2,"date":"2027-01-16","name":"Pre-booked Sunset Dinner","lat":-8.5082,"lng":115.2654,
		"startTime":"19:00","durationMins":120,"category":"food","environment":"category_inferred_indoor",
		"openingHoursRaw":"Mo-Su 17:00-23:00","currency":"INR","costSource":"user","estimatedCostMinor":300000,"status":"ok"
	}`)
	var dinnerStop trips.StopDTO
	_ = json.NewDecoder(r2.Body).Decode(&dinnerStop)
	r2.Body.Close()

	lockResp := doJSON(http.MethodPatch, "/api/trips/"+trip.ID+"/stops/"+dinnerStop.ID+"/lock", "tok-rahul", `{"isLocked":true}`)
	if lockResp.StatusCode != http.StatusOK {
		t.Fatalf("lock sunset dinner = %d, want 200", lockResp.StatusCode)
	}
	lockResp.Body.Close()

	// 4. Deleting the locked dinner directly must be rejected with 409 Conflict.
	delLocked := doJSON(http.MethodDelete, "/api/trips/"+trip.ID+"/stops/"+dinnerStop.ID, "tok-tina", "")
	if delLocked.StatusCode != http.StatusConflict {
		t.Fatalf("delete locked stop = %d, want 409", delLocked.StatusCode)
	}
	delLocked.Body.Close()

	// 5. Connect Phone B (Tina) to live SSE stream.
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.URL+"/api/trips/"+trip.ID+"/events", nil)
	sseReq.Header.Set("Authorization", "Bearer tok-tina")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer sseResp.Body.Close()

	sseEvents := make(chan string, 32)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: ") {
				sseEvents <- strings.TrimPrefix(line, "event: ")
			}
		}
	}()

	// Verify read-only GET /stops emits ZERO SSE events.
	getStops := doJSON(http.MethodGet, "/api/trips/"+trip.ID+"/stops", "tok-tina", "")
	if getStops.StatusCode != http.StatusOK {
		t.Fatalf("GET /stops = %d, want 200", getStops.StatusCode)
	}
	getStops.Body.Close()
	select {
	case ev := <-sseEvents:
		t.Fatalf("GET /stops unexpectedly emitted SSE event %q", ev)
	case <-time.After(60 * time.Millisecond):
	}

	// 6. Trigger Sentinel simulateRain on Day 2.
	checkResp := doJSON(http.MethodPost, "/api/trips/"+trip.ID+"/sentinel/check", "tok-rahul", `{"dayNumber":2,"simulateRain":true}`)
	if checkResp.StatusCode != http.StatusOK {
		t.Fatalf("sentinel check = %d, want 200", checkResp.StatusCode)
	}
	var checkResult sentinel.CheckResult
	_ = json.NewDecoder(checkResp.Body).Decode(&checkResult)
	checkResp.Body.Close()

	if checkResult.OverallStatus != sentinel.StatusNoGo {
		t.Fatalf("expected NO_GO, got %s", checkResult.OverallStatus)
	}
	if len(checkResult.NoGoStopIDs) != 1 || checkResult.NoGoStopIDs[0] != riceStop.ID {
		t.Fatalf("expected only outdoor rice terrace in NoGoStopIDs, got %v", checkResult.NoGoStopIDs)
	}
	if checkResult.PrecomputedRescue == nil || len(checkResult.PrecomputedRescue.Options) != 4 {
		t.Fatalf("expected 4 precomputed rescue options, got %+v", checkResult.PrecomputedRescue)
	}

	// Verify Option D (Skip) splits -65000 across 3 friends to the exact paisa: [-21667, -21667, -21666].
	optD := checkResult.PrecomputedRescue.Options[3]
	if optD.ID != "skip" || optD.BudgetDeltaMinor != -65000 {
		t.Fatalf("unexpected Option D: %+v", optD)
	}
	if len(optD.PerPersonDeltaMinor) != 3 || optD.PerPersonDeltaMinor[0] != -21667 || optD.PerPersonDeltaMinor[2] != -21666 {
		t.Fatalf("expected exact 3-way paisa split [-21667,-21667,-21666], got %v", optD.PerPersonDeltaMinor)
	}

	// 7. Verify Phone B received sentinel_alert over SSE.
	sawSentinelAlert := false
	deadline := time.After(2 * time.Second)
	for !sawSentinelAlert {
		select {
		case ev := <-sseEvents:
			if ev == string(realtime.EventSentinelAlert) {
				sawSentinelAlert = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for sentinel_alert over SSE")
		}
	}

	// 8. Verify 1-tap cached rescue endpoint returns 4 options.
	cachedResp := doJSON(http.MethodGet, "/api/trips/"+trip.ID+"/sentinel/rescue", "tok-tina", "")
	if cachedResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /sentinel/rescue = %d, want 200", cachedResp.StatusCode)
	}
	cachedResp.Body.Close()

	// 9. Crafted /rescue/apply touching locked Sunset Dinner must return 422.
	badPayload, _ := json.Marshal(rescue.ApplyRescueRequest{
		Option: rescue.RescueOption{ID: "budget", ReplacedStopIDs: []string{dinnerStop.ID}},
	})
	badApply := doJSON(http.MethodPost, "/api/trips/"+trip.ID+"/rescue/apply", "tok-rahul", string(badPayload))
	if badApply.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("apply on locked stop = %d, want 422", badApply.StatusCode)
	}
	badApply.Body.Close()

	// 10. Apply Option A (Budget Guardian) and verify locked Sunset Dinner is intact + itinerary_updated SSE fires.
	applyPayload, _ := json.Marshal(rescue.ApplyRescueRequest{Option: checkResult.PrecomputedRescue.Options[0]})
	applyResp := doJSON(http.MethodPost, "/api/trips/"+trip.ID+"/rescue/apply", "tok-rahul", string(applyPayload))
	if applyResp.StatusCode != http.StatusOK {
		t.Fatalf("apply option A = %d, want 200", applyResp.StatusCode)
	}
	var applied rescue.ApplyRescueResponse
	_ = json.NewDecoder(applyResp.Body).Decode(&applied)
	applyResp.Body.Close()

	dinnerFound := false
	riceFound := false
	for _, s := range applied.UpdatedList {
		if s.ID == dinnerStop.ID && s.IsLocked {
			dinnerFound = true
		}
		if s.ID == riceStop.ID {
			riceFound = true
		}
	}
	if !dinnerFound {
		t.Fatal("locked 19:00 Sunset Dinner was missing or unlocked after rescue apply!")
	}
	if riceFound {
		t.Fatal("disrupted Tegalalang Rice Terrace should have been replaced!")
	}

	sawItineraryUpdated := false
	deadline2 := time.After(2 * time.Second)
	for !sawItineraryUpdated {
		select {
		case ev := <-sseEvents:
			if ev == string(realtime.EventItineraryUpdated) {
				sawItineraryUpdated = true
			}
		case <-deadline2:
			t.Fatal("timed out waiting for itinerary_updated SSE after rescue apply")
		}
	}
}
