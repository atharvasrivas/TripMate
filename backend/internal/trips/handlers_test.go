package trips

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/go-chi/chi/v5"
)

type fakeStore struct {
	mu      sync.Mutex
	seq     int
	trips   map[string]TripDTO
	stops   map[string]map[string]StopDTO
	members map[string]map[string]auth.Role
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		trips:   make(map[string]TripDTO),
		stops:   make(map[string]map[string]StopDTO),
		members: make(map[string]map[string]auth.Role),
	}
}

func (f *fakeStore) nextUUID() string {
	f.seq++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", f.seq)
}

func (f *fakeStore) setMember(tripID, userID string, role auth.Role) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.members[tripID] == nil {
		f.members[tripID] = make(map[string]auth.Role)
	}
	f.members[tripID][userID] = role
}

func (f *fakeStore) GetTripMemberRole(_ context.Context, tripID, userID string) (auth.Role, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	roles, ok := f.members[tripID]
	if !ok {
		return "", false, nil
	}
	r, ok := roles[userID]
	return r, ok, nil
}

func (f *fakeStore) CreateTrip(_ context.Context, p CreateTripParams) (TripDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextUUID()
	now := time.Now().UTC().Format(time.RFC3339)
	t := TripDTO{
		ID:               id,
		OwnerUserID:      p.OwnerUserID,
		Title:            p.Title,
		Destination:      p.Destination,
		Timezone:         p.Timezone,
		StartDate:        p.StartDate,
		EndDate:          p.EndDate,
		Currency:         p.Currency,
		TotalBudgetMinor: p.TotalBudgetMinor,
		InviteCode:       "ABC234",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	f.trips[id] = t
	f.stops[id] = make(map[string]StopDTO)
	f.members[id] = map[string]auth.Role{p.OwnerUserID: auth.RoleOwner}
	return t, nil
}

func (f *fakeStore) ListTripsByUser(_ context.Context, userID string) ([]TripDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []TripDTO{}
	for id, t := range f.trips {
		if _, ok := f.members[id][userID]; ok {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].StartDate < out[j].StartDate
	})
	return out, nil
}

func (f *fakeStore) GetTripByID(_ context.Context, tripID string) (TripDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.trips[tripID]
	if !ok {
		return TripDTO{}, ErrNotFound
	}
	return t, nil
}

func (f *fakeStore) UpdateTrip(_ context.Context, p UpdateTripParams) (TripDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.trips[p.TripID]
	if !ok {
		return TripDTO{}, ErrNotFound
	}
	t.Title = p.Title
	t.Destination = p.Destination
	t.Timezone = p.Timezone
	t.StartDate = p.StartDate
	t.EndDate = p.EndDate
	t.Currency = p.Currency
	t.TotalBudgetMinor = p.TotalBudgetMinor
	t.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	f.trips[p.TripID] = t
	return t, nil
}

func (f *fakeStore) DeleteTrip(_ context.Context, tripID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.trips[tripID]; !ok {
		return ErrNotFound
	}
	delete(f.trips, tripID)
	delete(f.stops, tripID)
	delete(f.members, tripID)
	return nil
}

func (f *fakeStore) sortedStopsLocked(tripID string) []StopDTO {
	out := []StopDTO{}
	for _, s := range f.stops[tripID] {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DayNumber != out[j].DayNumber {
			return out[i].DayNumber < out[j].DayNumber
		}
		if out[i].OrderIndex != out[j].OrderIndex {
			return out[i].OrderIndex < out[j].OrderIndex
		}
		if out[i].StartTime != out[j].StartTime {
			return out[i].StartTime < out[j].StartTime
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (f *fakeStore) ListStopsByTrip(_ context.Context, tripID string) ([]StopDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.trips[tripID]; !ok {
		return []StopDTO{}, nil
	}
	return f.sortedStopsLocked(tripID), nil
}

func (f *fakeStore) GetStopByID(_ context.Context, tripID, stopID string) (StopDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.stops[tripID][stopID]
	if !ok {
		return StopDTO{}, ErrNotFound
	}
	return s, nil
}

func (f *fakeStore) CreateStop(_ context.Context, p CreateStopParams) (StopDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.trips[p.TripID]; !ok {
		return StopDTO{}, ErrNotFound
	}
	var orderIdx int32
	if p.OrderIndex != nil {
		orderIdx = *p.OrderIndex
	} else {
		maxIdx := int32(-1)
		for _, s := range f.stops[p.TripID] {
			if s.DayNumber == p.DayNumber && s.OrderIndex > maxIdx {
				maxIdx = s.OrderIndex
			}
		}
		orderIdx = maxIdx + 1
	}

	id := f.nextUUID()
	s := StopDTO{
		ID:                  id,
		TripID:              p.TripID,
		DayNumber:           p.DayNumber,
		Date:                p.Date,
		OrderIndex:          orderIdx,
		ExternalPlaceID:     p.ExternalPlaceID,
		Name:                p.Name,
		Lat:                 p.Lat,
		Lng:                 p.Lng,
		StartTime:           p.StartTime,
		DurationMins:        p.DurationMins,
		Category:            p.Category,
		Environment:         p.Environment,
		OpeningHoursRaw:     p.OpeningHoursRaw,
		IsLocked:            p.IsLocked,
		Currency:            p.Currency,
		CostSource:          p.CostSource,
		EstimatedCostMinor:  p.EstimatedCostMinor,
		ActualCostMinor:     p.ActualCostMinor,
		RefundedAmountMinor: p.RefundedAmountMinor,
		Status:              p.Status,
		DisruptionReason:    p.DisruptionReason,
	}
	f.stops[p.TripID][id] = s
	return s, nil
}

func (f *fakeStore) UpdateStop(_ context.Context, p UpdateStopParams) (StopDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.stops[p.TripID][p.StopID]; !ok {
		return StopDTO{}, ErrNotFound
	}
	s := StopDTO{
		ID:                  p.StopID,
		TripID:              p.TripID,
		DayNumber:           p.DayNumber,
		Date:                p.Date,
		OrderIndex:          p.OrderIndex,
		ExternalPlaceID:     p.ExternalPlaceID,
		Name:                p.Name,
		Lat:                 p.Lat,
		Lng:                 p.Lng,
		StartTime:           p.StartTime,
		DurationMins:        p.DurationMins,
		Category:            p.Category,
		Environment:         p.Environment,
		OpeningHoursRaw:     p.OpeningHoursRaw,
		IsLocked:            p.IsLocked,
		Currency:            p.Currency,
		CostSource:          p.CostSource,
		EstimatedCostMinor:  p.EstimatedCostMinor,
		ActualCostMinor:     p.ActualCostMinor,
		RefundedAmountMinor: p.RefundedAmountMinor,
		Status:              p.Status,
		DisruptionReason:    p.DisruptionReason,
	}
	f.stops[p.TripID][p.StopID] = s
	return s, nil
}

func (f *fakeStore) DeleteStop(_ context.Context, tripID, stopID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.stops[tripID][stopID]; !ok {
		return ErrNotFound
	}
	delete(f.stops[tripID], stopID)
	return nil
}

func (f *fakeStore) UpdateStopLock(_ context.Context, tripID, stopID string, isLocked bool) (StopDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.stops[tripID][stopID]
	if !ok {
		return StopDTO{}, ErrNotFound
	}
	s.IsLocked = isLocked
	f.stops[tripID][stopID] = s
	return s, nil
}

func (f *fakeStore) ReorderStops(_ context.Context, tripID string, items []ReorderStopItem) ([]StopDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.trips[tripID]; !ok {
		return nil, ErrNotFound
	}
	for _, item := range items {
		if _, ok := f.stops[tripID][item.StopID]; !ok {
			return nil, ErrNotFound
		}
	}
	for _, item := range items {
		s := f.stops[tripID][item.StopID]
		s.DayNumber = item.DayNumber
		s.OrderIndex = item.OrderIndex
		if item.Date != nil {
			s.Date = *item.Date
		}
		f.stops[tripID][item.StopID] = s
	}
	return f.sortedStopsLocked(tripID), nil
}

type mapVerifier map[string]auth.Identity

func (m mapVerifier) Verify(token string) (auth.Identity, error) {
	id, ok := m[token]
	if !ok {
		return auth.Identity{}, fmt.Errorf("invalid token")
	}
	return id, nil
}

func newTestRouter(store *fakeStore) http.Handler {
	verifier := mapVerifier{
		"owner-tok":    {UserID: "usr_owner", Name: "Rahul"},
		"editor-tok":   {UserID: "usr_editor", Name: "Tina"},
		"viewer-tok":   {UserID: "usr_viewer", Name: "Anjali"},
		"outsider-tok": {UserID: "usr_outsider", Name: "Stranger"},
	}
	r := chi.NewRouter()
	r.Route("/api", func(api chi.Router) {
		api.Use(auth.RequireAuth(verifier))
		NewHandler(store, store, nil).RegisterRoutes(api)
	})
	return r
}

func doJSON(t *testing.T, handler http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestTripAndStopCRUDAndOrdering(t *testing.T) {
	store := newFakeStore()
	router := newTestRouter(store)

	// Create trip
	rec := doJSON(t, router, http.MethodPost, "/api/trips", "owner-tok", map[string]any{
		"title":            "Bali Getaway",
		"destination":      "Ubud, Bali",
		"timezone":         "Asia/Makassar",
		"startDate":        "2027-01-15",
		"endDate":          "2027-01-19",
		"currency":         "inr",
		"totalBudgetMinor": 12000000,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create trip: expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	var trip TripDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &trip); err != nil {
		t.Fatalf("decode trip: %v", err)
	}
	if trip.Currency != "INR" || trip.TotalBudgetMinor != 12000000 || trip.InviteCode == "" {
		t.Fatalf("unexpected trip fields: %+v", trip)
	}

	// List trips returns created trip
	rec = doJSON(t, router, http.MethodGet, "/api/trips", "owner-tok", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list trips: expected 200, got %d", rec.Code)
	}
	var listed []TripDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode listed trips: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != trip.ID {
		t.Fatalf("expected 1 trip matching %s, got %+v", trip.ID, listed)
	}

	// Create stops out of order across days 1 and 2
	rec = doJSON(t, router, http.MethodPost, "/api/trips/"+trip.ID+"/stops", "owner-tok", map[string]any{
		"dayNumber":          2,
		"date":               "2027-01-16",
		"orderIndex":         1,
		"name":               "Sunset Dinner",
		"lat":                -8.5069,
		"lng":                115.2625,
		"startTime":          "19:00",
		"durationMins":       120,
		"category":           "food",
		"environment":        "outdoor",
		"isLocked":           true,
		"costSource":         "user",
		"estimatedCostMinor": 450000,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stop 1: expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	var rawStop map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rawStop); err != nil {
		t.Fatalf("decode raw stop: %v", err)
	}
	for _, key := range []string{"id", "tripId", "dayNumber", "orderIndex", "startTime", "durationMins", "isLocked", "costSource", "estimatedCostMinor", "status"} {
		if _, exists := rawStop[key]; !exists {
			t.Errorf("missing expected camelCase JSON key %q", key)
		}
	}
	for _, forbidden := range []string{"trip_id", "day_number", "order_index", "is_locked", "estimated_cost_minor"} {
		if _, exists := rawStop[forbidden]; exists {
			t.Errorf("unexpected snake_case JSON key %q", forbidden)
		}
	}
	var dinner StopDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &dinner); err != nil {
		t.Fatalf("decode dinner stop: %v", err)
	}

	rec = doJSON(t, router, http.MethodPost, "/api/trips/"+trip.ID+"/stops", "owner-tok", map[string]any{
		"dayNumber":          2,
		"date":               "2027-01-16",
		"orderIndex":         0,
		"name":               "Tegalalang Rice Terrace",
		"lat":                -8.4312,
		"lng":                115.2793,
		"startTime":          "09:00",
		"durationMins":       210,
		"category":           "sightseeing",
		"environment":        "outdoor",
		"estimatedCostMinor": 65000,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stop 2: expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	var rice StopDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &rice); err != nil {
		t.Fatalf("decode rice stop: %v", err)
	}

	// Auto-assign orderIndex at end of day 2 (should be 2)
	rec = doJSON(t, router, http.MethodPost, "/api/trips/"+trip.ID+"/stops", "owner-tok", map[string]any{
		"dayNumber":          2,
		"date":               "2027-01-16",
		"name":               "Coffee Roastery",
		"lat":                -8.5081,
		"lng":                115.2633,
		"startTime":          "14:00",
		"durationMins":       90,
		"category":           "food",
		"environment":        "category_inferred_indoor",
		"estimatedCostMinor": 80000,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stop 3: expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	var coffee StopDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &coffee); err != nil {
		t.Fatalf("decode coffee stop: %v", err)
	}
	if coffee.OrderIndex != 2 {
		t.Fatalf("expected auto orderIndex 2, got %d", coffee.OrderIndex)
	}

	// Fetch trip detail and assert deterministic order
	rec = doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID, "owner-tok", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get trip: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var detail TripDetailDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.Stops) != 3 {
		t.Fatalf("expected 3 stops, got %d", len(detail.Stops))
	}
	if detail.Stops[0].ID != rice.ID || detail.Stops[1].ID != dinner.ID || detail.Stops[2].ID != coffee.ID {
		t.Fatalf("unexpected stop order: [%s, %s, %s]", detail.Stops[0].Name, detail.Stops[1].Name, detail.Stops[2].Name)
	}

	// Reorder stops
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/stops/reorder", "owner-tok", map[string]any{
		"stops": []map[string]any{
			{"stopId": coffee.ID, "dayNumber": 2, "orderIndex": 0},
			{"stopId": rice.ID, "dayNumber": 2, "orderIndex": 1},
			{"stopId": dinner.ID, "dayNumber": 2, "orderIndex": 2},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("reorder stops: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var reordered []StopDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &reordered); err != nil {
		t.Fatalf("decode reordered: %v", err)
	}
	if reordered[0].ID != coffee.ID || reordered[1].ID != rice.ID || reordered[2].ID != dinner.ID {
		t.Fatalf("unexpected reordered sequence: %+v", reordered)
	}

	// Update stop
	newName := "Specialty Coffee Roastery"
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/stops/"+coffee.ID, "owner-tok", map[string]any{
		"name": newName,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update stop: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var updatedCoffee StopDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &updatedCoffee); err != nil {
		t.Fatalf("decode updated coffee: %v", err)
	}
	if updatedCoffee.Name != newName {
		t.Errorf("expected name %q, got %q", newName, updatedCoffee.Name)
	}

	// Delete stop
	rec = doJSON(t, router, http.MethodDelete, "/api/trips/"+trip.ID+"/stops/"+rice.ID, "owner-tok", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete stop: expected 204, got %d", rec.Code)
	}
	rec = doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID+"/stops/"+rice.ID, "owner-tok", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted stop: expected 404, got %d", rec.Code)
	}
}

func TestLockToggleAndAuthorization(t *testing.T) {
	store := newFakeStore()
	router := newTestRouter(store)

	rec := doJSON(t, router, http.MethodPost, "/api/trips", "owner-tok", map[string]any{
		"title":            "Ubud Trip",
		"destination":      "Ubud",
		"startDate":        "2027-01-15",
		"endDate":          "2027-01-18",
		"totalBudgetMinor": 5000000,
	})
	var trip TripDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &trip); err != nil {
		t.Fatalf("decode trip: %v", err)
	}

	store.setMember(trip.ID, "usr_editor", auth.RoleEditor)
	store.setMember(trip.ID, "usr_viewer", auth.RoleViewer)

	rec = doJSON(t, router, http.MethodPost, "/api/trips/"+trip.ID+"/stops", "editor-tok", map[string]any{
		"dayNumber":          1,
		"date":               "2027-01-15",
		"name":               "Pre-booked Dinner",
		"lat":                -8.5,
		"lng":                115.26,
		"startTime":          "19:00",
		"durationMins":       120,
		"category":           "food",
		"environment":        "outdoor",
		"estimatedCostMinor": 250000,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("editor create stop: expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	var stop StopDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &stop); err != nil {
		t.Fatalf("decode stop: %v", err)
	}
	if stop.IsLocked {
		t.Fatalf("expected default isLocked=false")
	}

	// Editor locks stop
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/stops/"+stop.ID+"/lock", "editor-tok", map[string]any{
		"isLocked": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("lock stop: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stop); err != nil || !stop.IsLocked {
		t.Fatalf("expected isLocked=true, got %+v (err=%v)", stop, err)
	}

	// Editor unlocks stop
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/stops/"+stop.ID+"/lock", "editor-tok", map[string]any{
		"isLocked": false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("unlock stop: expected 200, got %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stop); err != nil || stop.IsLocked {
		t.Fatalf("expected isLocked=false, got %+v (err=%v)", stop, err)
	}

	// Missing isLocked -> 400
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/stops/"+stop.ID+"/lock", "editor-tok", map[string]any{})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing isLocked: expected 400, got %d", rec.Code)
	}

	// Unauthenticated -> 401
	rec = doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID, "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated: expected 401, got %d", rec.Code)
	}

	// Non-member -> 403 on read & mutations
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/trips/" + trip.ID, nil},
		{http.MethodPatch, "/api/trips/" + trip.ID, map[string]any{"title": "Hijacked"}},
		{http.MethodDelete, "/api/trips/" + trip.ID, nil},
		{http.MethodGet, "/api/trips/" + trip.ID + "/stops", nil},
		{http.MethodPatch, "/api/trips/" + trip.ID + "/stops/" + stop.ID + "/lock", map[string]any{"isLocked": true}},
	} {
		r := doJSON(t, router, tc.method, tc.path, "outsider-tok", tc.body)
		if r.Code != http.StatusForbidden {
			t.Errorf("outsider %s %s: expected 403, got %d (%s)", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// Viewer can read, cannot mutate
	if r := doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID, "viewer-tok", nil); r.Code != http.StatusOK {
		t.Errorf("viewer GET trip: expected 200, got %d", r.Code)
	}
	if r := doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/stops/"+stop.ID+"/lock", "viewer-tok", map[string]any{"isLocked": true}); r.Code != http.StatusForbidden {
		t.Errorf("viewer lock stop: expected 403, got %d", r.Code)
	}

	// Editor cannot delete trip (owner only)
	if r := doJSON(t, router, http.MethodDelete, "/api/trips/"+trip.ID, "editor-tok", nil); r.Code != http.StatusForbidden {
		t.Errorf("editor DELETE trip: expected 403, got %d", r.Code)
	}
}

func TestValidationErrors(t *testing.T) {
	store := newFakeStore()
	router := newTestRouter(store)

	// Invalid trip payloads
	for name, body := range map[string]any{
		"negative budget":  map[string]any{"title": "T", "destination": "D", "startDate": "2027-01-15", "endDate": "2027-01-16", "totalBudgetMinor": -100},
		"end before start": map[string]any{"title": "T", "destination": "D", "startDate": "2027-01-20", "endDate": "2027-01-16", "totalBudgetMinor": 0},
		"invalid timezone": map[string]any{"title": "T", "destination": "D", "timezone": "Mars/Phobos", "startDate": "2027-01-15", "endDate": "2027-01-16"},
		"invalid currency": map[string]any{"title": "T", "destination": "D", "currency": "RUPEE", "startDate": "2027-01-15", "endDate": "2027-01-16"},
	} {
		rec := doJSON(t, router, http.MethodPost, "/api/trips", "owner-tok", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d (%s)", name, rec.Code, rec.Body.String())
		}
	}

	rec := doJSON(t, router, http.MethodPost, "/api/trips", "owner-tok", map[string]any{
		"title":       "Valid",
		"destination": "Bali",
		"startDate":   "2027-01-15",
		"endDate":     "2027-01-18",
	})
	var trip TripDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &trip); err != nil {
		t.Fatalf("decode trip: %v", err)
	}

	// Invalid UUID param
	if r := doJSON(t, router, http.MethodGet, "/api/trips/not-a-uuid", "owner-tok", nil); r.Code != http.StatusBadRequest {
		t.Errorf("invalid tripId: expected 400, got %d", r.Code)
	}

	// Invalid stop payloads
	for name, body := range map[string]any{
		"dayNumber zero": map[string]any{"dayNumber": 0, "date": "2027-01-15", "name": "S", "lat": 0, "lng": 0, "startTime": "09:00", "durationMins": 60, "category": "food", "environment": "outdoor"},
		"negative cost":  map[string]any{"dayNumber": 1, "date": "2027-01-15", "name": "S", "lat": 0, "lng": 0, "startTime": "09:00", "durationMins": 60, "category": "food", "environment": "outdoor", "estimatedCostMinor": -5},
		"bad category":   map[string]any{"dayNumber": 1, "date": "2027-01-15", "name": "S", "lat": 0, "lng": 0, "startTime": "09:00", "durationMins": 60, "category": "spa", "environment": "outdoor"},
		"bad env":        map[string]any{"dayNumber": 1, "date": "2027-01-15", "name": "S", "lat": 0, "lng": 0, "startTime": "09:00", "durationMins": 60, "category": "food", "environment": "indoor"},
		"bad status":     map[string]any{"dayNumber": 1, "date": "2027-01-15", "name": "S", "lat": 0, "lng": 0, "startTime": "09:00", "durationMins": 60, "category": "food", "environment": "outdoor", "status": "pending"},
		"bad startTime":  map[string]any{"dayNumber": 1, "date": "2027-01-15", "name": "S", "lat": 0, "lng": 0, "startTime": "25:00", "durationMins": 60, "category": "food", "environment": "outdoor"},
		"bad lat":        map[string]any{"dayNumber": 1, "date": "2027-01-15", "name": "S", "lat": 99, "lng": 0, "startTime": "09:00", "durationMins": 60, "category": "food", "environment": "outdoor"},
	} {
		rec := doJSON(t, router, http.MethodPost, "/api/trips/"+trip.ID+"/stops", "owner-tok", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d (%s)", name, rec.Code, rec.Body.String())
		}
	}

	// Reorder referencing missing stop returns 404
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/stops/reorder", "owner-tok", map[string]any{
		"stops": []map[string]any{
			{"stopId": "00000000-0000-4000-8000-999999999999", "dayNumber": 1, "orderIndex": 0},
		},
	})
	if rec.Code != http.StatusNotFound {
		t.Errorf("reorder missing stop: expected 404, got %d (%s)", rec.Code, rec.Body.String())
	}
}
