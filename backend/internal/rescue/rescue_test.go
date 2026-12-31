package rescue

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/agent"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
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
