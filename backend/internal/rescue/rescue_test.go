package rescue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/agent"
	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"github.com/go-chi/chi/v5"
)

type stubSelector struct {
	plans []agent.LlmRescuePlanSelection
	err   error
}

func (s stubSelector) SelectRescuePlans(_ context.Context, _ string) ([]agent.LlmRescuePlanSelection, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.plans, nil
}

type stubFetcher struct {
	bundle providers.RescueBundle
	route  providers.RouteResult
	err    error
}

func (s stubFetcher) FetchBundle(_ context.Context, _ providers.Coordinate, _ time.Time, _ time.Duration, _ bool) (providers.RescueBundle, error) {
	if s.err != nil {
		return providers.RescueBundle{}, s.err
	}
	return s.bundle, nil
}

func (s stubFetcher) GetRoute(_ context.Context, _ []providers.Coordinate, _ bool) (providers.RouteResult, error) {
	return s.route, nil
}

func sampleUbudTripAndStops() (trips.TripDTO, []trips.StopDTO) {
	trip := trips.TripDTO{
		ID:               "11111111-1111-1111-1111-111111111111",
		Title:            "Bali 5-Day Trip",
		Destination:      "Ubud, Bali",
		Timezone:         "Asia/Makassar",
		StartDate:        "2027-01-15",
		EndDate:          "2027-01-19",
		Currency:         "INR",
		TotalBudgetMinor: 12000000,
	}
	stops := []trips.StopDTO{
		{
			ID:                 "stop_rice_terrace",
			TripID:             trip.ID,
			DayNumber:          2,
			Date:               "2027-01-16",
			OrderIndex:         0,
			Name:               "Tegalalang Rice Terrace",
			Lat:                -8.4312,
			Lng:                115.2793,
			StartTime:          "09:00",
			DurationMins:       210,
			Category:           "sightseeing",
			Environment:        "outdoor",
			IsLocked:           false,
			Currency:           "INR",
			CostSource:         "user",
			EstimatedCostMinor: 65000,
			Status:             "disrupted",
		},
		{
			ID:                 "stop_sunset_dinner",
			TripID:             trip.ID,
			DayNumber:          2,
			Date:               "2027-01-16",
			OrderIndex:         1,
			Name:               "Pre-booked Sunset Dinner",
			Lat:                -8.5069,
			Lng:                115.2625,
			StartTime:          "19:00",
			DurationMins:       120,
			Category:           "food",
			Environment:        "category_inferred_indoor",
			IsLocked:           true,
			Currency:           "INR",
			CostSource:         "user",
			EstimatedCostMinor: 300000,
			Status:             "ok",
		},
	}
	return trip, stops
}

func TestValidateSelectionRejectsLockedStopsAndHallucinatedIDs(t *testing.T) {
	_, stops := sampleUbudTripAndStops()
	pool := map[string]providers.CandidateVenue{
		"geo_arma": {
			Place: providers.GeocodedPlace{ExternalPlaceID: "geo_arma", Name: "ARMA Museum"},
		},
	}

	t.Run("rejects replacing a locked stop", func(t *testing.T) {
		sel := agent.LlmRescuePlanSelection{
			Strategy:        "budget",
			ReplacedStopIDs: []string{"stop_sunset_dinner"},
			SelectedCandidatePlaceIDs: []agent.SelectedCandidateSlot{
				{CandidatePlaceID: "geo_arma", TargetStartTime: "19:00", TargetDurationMins: 90, TargetDayNumber: 2},
			},
		}
		if err := ValidateSelection(sel, stops, pool); !errors.Is(err, ErrLockedStopViolation) {
			t.Fatalf("expected ErrLockedStopViolation, got %v", err)
		}
	})

	t.Run("rejects day-swapping a locked stop", func(t *testing.T) {
		sel := agent.LlmRescuePlanSelection{
			Strategy:        "dayswap",
			ReplacedStopIDs: []string{"stop_rice_terrace"},
			RescheduledExistingStops: []agent.RescheduledStopSlot{
				{StopID: "stop_sunset_dinner", TargetDayNumber: 4, TargetStartTime: "19:00"},
			},
		}
		if err := ValidateSelection(sel, stops, pool); !errors.Is(err, ErrLockedStopViolation) {
			t.Fatalf("expected ErrLockedStopViolation on day-swap, got %v", err)
		}
	})

	t.Run("rejects hallucinated candidatePlaceId", func(t *testing.T) {
		sel := agent.LlmRescuePlanSelection{
			Strategy:        "proximity",
			ReplacedStopIDs: []string{"stop_rice_terrace"},
			SelectedCandidatePlaceIDs: []agent.SelectedCandidateSlot{
				{CandidatePlaceID: "hallucinated_place_999", TargetStartTime: "09:00", TargetDurationMins: 90, TargetDayNumber: 2},
			},
		}
		if err := ValidateSelection(sel, stops, pool); !errors.Is(err, ErrUnverifiedPlaceID) {
			t.Fatalf("expected ErrUnverifiedPlaceID, got %v", err)
		}
	})
}

func TestSplitMinorEquallyExactPaisaSums(t *testing.T) {
	// -₹650 (-65000 paise) across 3 friends -> [-21667, -21667, -21666]
	negShares := SplitMinorEqually(-65000, 3)
	if len(negShares) != 3 || negShares[0] != -21667 || negShares[1] != -21667 || negShares[2] != -21666 {
		t.Fatalf("unexpected negative split: %v", negShares)
	}
	var sum int64
	for _, s := range negShares {
		sum += s
	}
	if sum != -65000 {
		t.Fatalf("expected sum -65000, got %d", sum)
	}

	posShares := SplitMinorEqually(10000, 3)
	if posShares[0] != 3334 || posShares[1] != 3333 || posShares[2] != 3333 {
		t.Fatalf("unexpected positive split: %v", posShares)
	}
}

func TestEngineReturns4VerifiedOptionsAndHandles429Fallback(t *testing.T) {
	trip, stops := sampleUbudTripAndStops()
	hub := realtime.NewHub()
	traceCh, unsub := hub.Subscribe(trip.ID)
	defer unsub()

	fallbackPath := filepath.Join("..", "..", "data", "ubud_30.json")
	eng := NewEngine(
		stubSelector{err: agent.ErrRateLimited},
		stubFetcher{
			err: errors.New("provider timeout"),
			route: providers.RouteResult{
				GeoJSON:      json.RawMessage(`{"type":"FeatureCollection","features":[]}`),
				DurationMins: 12,
			},
		},
		hub,
		fallbackPath,
		nil,
	)

	resp, err := eng.GenerateOptions(context.Background(), trip, stops, RescueRequest{
		DayNumber:   2,
		Reason:      "Heavy monsoon rain",
		MemberCount: 3,
	})
	if err != nil {
		t.Fatalf("GenerateOptions failed on 429 fallback: %v", err)
	}
	if !resp.FallbackUsed {
		t.Error("expected FallbackUsed=true on Gemini 429")
	}
	if len(resp.Options) != 4 {
		t.Fatalf("expected 4 rescue options (A/B/C/D), got %d", len(resp.Options))
	}

	expectedIDs := []string{"budget", "proximity", "dayswap", "skip"}
	for i, wantID := range expectedIDs {
		opt := resp.Options[i]
		if opt.ID != wantID {
			t.Errorf("option[%d].ID = %q, want %q", i, opt.ID, wantID)
		}
		// Never touch locked sunset dinner.
		for _, repID := range opt.ReplacedStopIDs {
			if repID == "stop_sunset_dinner" {
				t.Fatalf("option %q violated locked stop invariant!", opt.ID)
			}
		}
		// Exact paisa split sum check.
		var sum int64
		for _, share := range opt.PerPersonDeltaMinor {
			sum += share
		}
		if sum != opt.BudgetDeltaMinor {
			t.Errorf("option %q split sum %d != budgetDeltaMinor %d", opt.ID, sum, opt.BudgetDeltaMinor)
		}
	}

	// Verify SSE rescue_trace events were broadcast.
	select {
	case evt := <-traceCh:
		if evt.Type != realtime.EventRescueTrace {
			t.Errorf("expected rescue_trace event, got %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("expected SSE rescue_trace broadcast")
	}
}

func TestInferCategoryRecognizesCanonicalFallbackCategories(t *testing.T) {
	if got := InferCategoryFromGeoapify([]string{"food"}, "Tukies Coconut Shop Ubud"); got != "food" {
		t.Fatalf("expected food, got %q", got)
	}
	if got := InferCategoryFromGeoapify([]string{"activity"}, "Threads of Life Textile Gallery"); got != "activity" {
		t.Fatalf("expected activity, got %q", got)
	}
	if got := InferCategoryFromGeoapify([]string{"catering.cafe"}, "Some Place"); got != "food" {
		t.Fatalf("expected food for catering.cafe, got %q", got)
	}
}

func TestDaySwapDeduplicatesRescheduledStopAndPreservesBudgetDelta(t *testing.T) {
	trip, stops := sampleUbudTripAndStops()
	eng := NewEngine(
		stubSelector{
			plans: []agent.LlmRescuePlanSelection{
				{
					Strategy:        "dayswap",
					Title:           "Smart Day-Swap",
					Rationale:       "Move rice terrace to sunny day 4",
					ReplacedStopIDs: []string{}, // Intentionally omitted by LLM; engine must include rescheduled stop.
					SelectedCandidatePlaceIDs: []agent.SelectedCandidateSlot{
						{CandidatePlaceID: "geo_arma", TargetStartTime: "09:00", TargetDurationMins: 120, TargetDayNumber: 2},
					},
					RescheduledExistingStops: []agent.RescheduledStopSlot{
						{StopID: "stop_rice_terrace", TargetDayNumber: 4, TargetStartTime: "09:00"},
					},
				},
			},
		},
		stubFetcher{
			bundle: providers.RescueBundle{
				Candidates: []providers.CandidateVenue{
					{
						Place: providers.GeocodedPlace{
							ExternalPlaceID: "geo_arma",
							Name:            "ARMA Museum",
							Lat:             -8.5234,
							Lng:             115.2625,
							Categories:      []string{"entertainment.museum"},
						},
						Matrix: &providers.MatrixCell{DurationMins: 10},
					},
				},
			},
		},
		nil,
		filepath.Join("..", "..", "data", "ubud_30.json"),
		nil,
	)

	resp, err := eng.GenerateOptions(context.Background(), trip, stops, RescueRequest{DayNumber: 2, MemberCount: 2})
	if err != nil {
		t.Fatalf("GenerateOptions failed: %v", err)
	}

	optC := resp.Options[2]
	if optC.ID != "dayswap" {
		t.Fatalf("expected option[2] dayswap, got %q", optC.ID)
	}
	if len(optC.ReplacedStopIDs) != 1 || optC.ReplacedStopIDs[0] != "stop_rice_terrace" {
		t.Fatalf("expected ReplacedStopIDs=[stop_rice_terrace], got %v", optC.ReplacedStopIDs)
	}
	// ARMA Museum (sightseeing = 50000) + rescheduled rice terrace (65000) - removed rice terrace (65000) = +50000.
	if optC.BudgetDeltaMinor != 50000 {
		t.Fatalf("expected BudgetDeltaMinor=50000, got %d", optC.BudgetDeltaMinor)
	}
}

type stubTripStore struct {
	trips.Store
	trip  trips.TripDTO
	stops []trips.StopDTO
}

func (s stubTripStore) GetTripByID(_ context.Context, _ string) (trips.TripDTO, error) {
	return s.trip, nil
}

func (s stubTripStore) ListStopsByTrip(_ context.Context, _ string) ([]trips.StopDTO, error) {
	return s.stops, nil
}

type stubMembership struct {
	role     auth.Role
	isMember bool
}

func (s stubMembership) GetTripMemberRole(_ context.Context, _, _ string) (auth.Role, bool, error) {
	return s.role, s.isMember, nil
}

type stubApplier struct {
	result []trips.StopDTO
	err    error
	called bool
}

func (s *stubApplier) ApplyRescueOption(_ context.Context, _ string, _ RescueOption) ([]trips.StopDTO, error) {
	s.called = true
	if s.err != nil {
		return nil, s.err
	}
	return s.result, nil
}

func newRescueTestRequest(method, path, tripID string, body []byte) *http.Request {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tripId", tripID)
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	ctx = auth.WithIdentity(ctx, auth.Identity{UserID: "usr_editor"})
	return req.WithContext(ctx)
}

func TestRescueHandlersRBACLockProtectionAndSSE(t *testing.T) {
	trip, stops := sampleUbudTripAndStops()
	hub := realtime.NewHub()
	eng := NewEngine(stubSelector{err: agent.ErrRateLimited}, stubFetcher{err: errors.New("offline")}, hub, filepath.Join("..", "..", "data", "ubud_30.json"), nil)

	t.Run("viewer is forbidden from triggering rescue", func(t *testing.T) {
		h := NewHandler(eng, stubTripStore{trip: trip, stops: stops}, &stubApplier{}, stubMembership{role: auth.RoleViewer, isMember: true}, hub, nil)
		req := newRescueTestRequest(http.MethodPost, "/api/trips/"+trip.ID+"/rescue", trip.ID, []byte(`{"dayNumber":2}`))
		rec := httptest.NewRecorder()
		h.HandleRescue(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for viewer, got %d (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("apply rejects locked stop with 422 and never calls applier", func(t *testing.T) {
		applier := &stubApplier{}
		h := NewHandler(eng, stubTripStore{trip: trip, stops: stops}, applier, stubMembership{role: auth.RoleEditor, isMember: true}, hub, nil)
		payload, _ := json.Marshal(ApplyRescueRequest{
			Option: RescueOption{
				ID:              "budget",
				ReplacedStopIDs: []string{"stop_sunset_dinner"},
			},
		})
		req := newRescueTestRequest(http.MethodPost, "/api/trips/"+trip.ID+"/rescue/apply", trip.ID, payload)
		rec := httptest.NewRecorder()
		h.HandleApply(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 on locked stop, got %d (%s)", rec.Code, rec.Body.String())
		}
		if applier.called {
			t.Fatal("expected applier NOT to be called on locked stop violation")
		}
	})

	t.Run("apply persists atomically and broadcasts itinerary_updated", func(t *testing.T) {
		subCh, unsub := hub.Subscribe(trip.ID)
		defer unsub()

		applier := &stubApplier{result: stops}
		h := NewHandler(eng, stubTripStore{trip: trip, stops: stops}, applier, stubMembership{role: auth.RoleEditor, isMember: true}, hub, nil)
		payload, _ := json.Marshal(ApplyRescueRequest{
			Option: RescueOption{
				ID:              "skip",
				ReplacedStopIDs: []string{"stop_rice_terrace"},
				NewStops:        []trips.StopDTO{},
			},
		})
		req := newRescueTestRequest(http.MethodPost, "/api/trips/"+trip.ID+"/rescue/apply", trip.ID, payload)
		rec := httptest.NewRecorder()
		h.HandleApply(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on valid apply, got %d (%s)", rec.Code, rec.Body.String())
		}
		if !applier.called {
			t.Fatal("expected atomic applier to be called")
		}
		select {
		case evt := <-subCh:
			if evt.Type != realtime.EventItineraryUpdated {
				t.Fatalf("expected itinerary_updated SSE event, got %s", evt.Type)
			}
		case <-time.After(time.Second):
			t.Fatal("expected itinerary_updated SSE broadcast")
		}
	})

	t.Run("apply error returns 500 and emits no SSE broadcast", func(t *testing.T) {
		subCh, unsub := hub.Subscribe(trip.ID)
		defer unsub()

		applier := &stubApplier{err: errors.New("tx rolled back")}
		h := NewHandler(eng, stubTripStore{trip: trip, stops: stops}, applier, stubMembership{role: auth.RoleEditor, isMember: true}, hub, nil)
		payload, _ := json.Marshal(ApplyRescueRequest{
			Option: RescueOption{
				ID:              "skip",
				ReplacedStopIDs: []string{"stop_rice_terrace"},
			},
		})
		req := newRescueTestRequest(http.MethodPost, "/api/trips/"+trip.ID+"/rescue/apply", trip.ID, payload)
		rec := httptest.NewRecorder()
		h.HandleApply(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 on applier failure, got %d", rec.Code)
		}
		select {
		case evt := <-subCh:
			t.Fatalf("unexpected SSE broadcast on rollback: %+v", evt)
		case <-time.After(100 * time.Millisecond):
		}
	})
}
