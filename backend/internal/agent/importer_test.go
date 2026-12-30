package agent

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"google.golang.org/genai"
)

type stubGenerator struct {
	resp []byte
	err  error
}

func (s stubGenerator) GenerateJSON(_ context.Context, _, _, _ string, _ *genai.Schema) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.resp, nil
}

type stubGeocoder struct {
	places map[string]providers.GeocodedPlace
	pois   []providers.GeocodedPlace
}

func (s stubGeocoder) GeocodePlace(_ context.Context, query, _ string) (providers.GeocodedPlace, error) {
	if p, ok := s.places[query]; ok {
		return p, nil
	}
	return providers.GeocodedPlace{}, providers.ErrPlaceNotFound
}

func (s stubGeocoder) SearchCityPOIs(_ context.Context, _, _ float64, _ string, _ int) ([]providers.GeocodedPlace, error) {
	return s.pois, nil
}

type stubPersister struct {
	lastDraft ImportedTripDraft
	err       error
}

func (s *stubPersister) PersistImportedTrip(_ context.Context, draft ImportedTripDraft) (trips.TripDetailDTO, error) {
	s.lastDraft = draft
	if s.err != nil {
		return trips.TripDetailDTO{}, s.err
	}
	stops := make([]trips.StopDTO, 0, len(draft.Stops))
	for i, st := range draft.Stops {
		stops = append(stops, trips.StopDTO{
			ID:                 "stop-" + string(rune('1'+i)),
			TripID:             "trip-1",
			DayNumber:          st.DayNumber,
			Date:               st.Date,
			OrderIndex:         *st.OrderIndex,
			ExternalPlaceID:    st.ExternalPlaceID,
			Name:               st.Name,
			Lat:                st.Lat,
			Lng:                st.Lng,
			StartTime:          st.StartTime,
			DurationMins:       st.DurationMins,
			Category:           st.Category,
			Environment:        st.Environment,
			OpeningHoursRaw:    st.OpeningHoursRaw,
			IsLocked:           st.IsLocked,
			Currency:           st.Currency,
			CostSource:         st.CostSource,
			EstimatedCostMinor: st.EstimatedCostMinor,
			Status:             st.Status,
		})
	}
	return trips.TripDetailDTO{
		TripDTO: trips.TripDTO{
			ID:               "trip-1",
			OwnerUserID:      draft.Trip.OwnerUserID,
			Title:            draft.Trip.Title,
			Destination:      draft.Trip.Destination,
			Timezone:         draft.Trip.Timezone,
			StartDate:        draft.Trip.StartDate,
			EndDate:          draft.Trip.EndDate,
			Currency:         draft.Trip.Currency,
			TotalBudgetMinor: draft.Trip.TotalBudgetMinor,
			InviteCode:       "BALI7X",
		},
		Stops: stops,
	}, nil
}

func TestImportMode1RawTextAutoLockAndNormalization(t *testing.T) {
	llmJSON := `{
		"title": "Ubud Getaway",
		"destination": "Ubud, Bali",
		"timezone": "Asia/Makassar",
		"startDate": "2027-01-15",
		"endDate": "2027-01-17",
		"currency": "INR",
		"totalBudgetMinor": 12000000,
		"stops": [
			{
				"dayNumber": 2,
				"name": "Tegalalang Rice Terrace",
				"startTime": "09:00",
				"durationMins": 180,
				"category": "sightseeing",
				"environment": "outdoor",
				"isLocked": false,
				"estimatedCostMinor": 0
			},
			{
				"dayNumber": 2,
				"name": "Pre-booked Sunset Dinner",
				"startTime": "7:00 PM",
				"durationMins": 120,
				"category": "food",
				"environment": "category_inferred_indoor",
				"isLocked": false,
				"estimatedCostMinor": 250000,
				"notes": "non-refundable reservation"
			}
		]
	}`

	geo := stubGeocoder{
		places: map[string]providers.GeocodedPlace{
			"Ubud, Bali": {ExternalPlaceID: "city_ubud", Name: "Ubud", Lat: -8.5069, Lng: 115.2625, Environment: "outdoor"},
			"Tegalalang Rice Terrace": {
				ExternalPlaceID: "geo_terrace",
				Name:            "Tegalalang Rice Terrace",
				Lat:             -8.4312,
				Lng:             115.2793,
				Environment:     "outdoor",
			},
		},
	}
	persister := &stubPersister{}
	im := NewImporter(stubGenerator{resp: []byte(llmJSON)}, geo, persister, nil)

	detail, err := im.ImportTrip(context.Background(), auth.Identity{UserID: "usr_1", Name: "Rahul"}, ImportTripRequest{
		RawText: "Day 2 Ubud: 9am Tegalalang Rice Terrace, 7pm non-refundable Sunset Dinner",
	})
	if err != nil {
		t.Fatalf("ImportTrip failed: %v", err)
	}
	if len(detail.Stops) != 2 {
		t.Fatalf("expected 2 stops, got %d", len(detail.Stops))
	}
	// First stop should use deterministic category-cost fallback since estimatedCostMinor was 0.
	if detail.Stops[0].CostSource != "estimated_category_cost" || detail.Stops[0].EstimatedCostMinor != DefaultCategoryCostMinor["sightseeing"] {
		t.Errorf("expected category cost fallback, got source=%s cost=%d", detail.Stops[0].CostSource, detail.Stops[0].EstimatedCostMinor)
	}
	if detail.Stops[0].IsLocked {
		t.Error("expected sightseeing stop to stay unlocked")
	}
	// Second stop should be auto-locked by keyword safety net + time normalized to 19:00.
	if !detail.Stops[1].IsLocked {
		t.Error("expected pre-booked non-refundable dinner to be auto-locked")
	}
	if detail.Stops[1].StartTime != "19:00" {
		t.Errorf("expected normalized 24h startTime 19:00, got %q", detail.Stops[1].StartTime)
	}
	if detail.Stops[1].CostSource != "user" || detail.Stops[1].EstimatedCostMinor != 250000 {
		t.Errorf("expected user cost 250000, got source=%s cost=%d", detail.Stops[1].CostSource, detail.Stops[1].EstimatedCostMinor)
	}
}

func TestImportMode2ParametersDropsUnverifiedPOIs(t *testing.T) {
	llmJSON := `{
		"title": "Ubud Chill",
		"destination": "Ubud",
		"stops": [
			{
				"dayNumber": 1,
				"candidatePlaceId": "geo_cafe_1",
				"name": "Seniman Coffee Studio",
				"startTime": "10:00",
				"durationMins": 90,
				"category": "food",
				"environment": "category_inferred_indoor",
				"isLocked": false,
				"estimatedCostMinor": 0
			},
			{
				"dayNumber": 1,
				"candidatePlaceId": "invented_hallucination_id",
				"name": "Fake Rooftop",
				"startTime": "14:00",
				"durationMins": 90,
				"category": "food",
				"environment": "outdoor",
				"isLocked": false,
				"estimatedCostMinor": 0
			}
		]
	}`

	geo := stubGeocoder{
		places: map[string]providers.GeocodedPlace{
			"Ubud": {ExternalPlaceID: "city_ubud", Name: "Ubud", Lat: -8.5069, Lng: 115.2625, Environment: "outdoor"},
		},
		pois: []providers.GeocodedPlace{
			{ExternalPlaceID: "geo_cafe_1", Name: "Seniman Coffee Studio", Lat: -8.5069, Lng: 115.2624, Environment: "category_inferred_indoor", FreeOSM: true},
		},
	}
	persister := &stubPersister{}
	im := NewImporter(stubGenerator{resp: []byte(llmJSON)}, geo, persister, nil)

	detail, err := im.ImportTrip(context.Background(), auth.Identity{UserID: "usr_1", Name: "Rahul"}, ImportTripRequest{
		Destination:      "Ubud",
		StartDate:        "2027-01-15",
		EndDate:          "2027-01-17",
		TotalBudgetMinor: 4000000,
		Vibe:             "chill cafes",
	})
	if err != nil {
		t.Fatalf("ImportTrip Mode 2 failed: %v", err)
	}
	if len(detail.Stops) != 1 {
		t.Fatalf("expected unverified hallucinated POI to be dropped, got %d stops", len(detail.Stops))
	}
	if detail.Stops[0].CostSource != "free_osm" || detail.Stops[0].EstimatedCostMinor != 0 {
		t.Errorf("expected free_osm ₹0 cost, got source=%s cost=%d", detail.Stops[0].CostSource, detail.Stops[0].EstimatedCostMinor)
	}
}

func TestHandleImportRateLimitReturns429(t *testing.T) {
	geo := stubGeocoder{
		places: map[string]providers.GeocodedPlace{
			"Ubud": {ExternalPlaceID: "city_ubud", Name: "Ubud", Lat: -8.5069, Lng: 115.2625},
		},
		pois: []providers.GeocodedPlace{
			{ExternalPlaceID: "geo_1", Name: "Museum", Lat: -8.51, Lng: 115.26, Environment: "category_inferred_indoor"},
		},
	}
	im := NewImporter(stubGenerator{err: ErrRateLimited}, geo, &stubPersister{}, nil)

	body := bytes.NewBufferString(`{"rawText":"Day 1 Ubud museum"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/trips/import", body)
	req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{UserID: "usr_1"}))
	rec := httptest.NewRecorder()

	im.HandleImport(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 on Gemini rate limit, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleImportRejectsEmptyPayloadWith400(t *testing.T) {
	im := NewImporter(stubGenerator{}, stubGeocoder{}, &stubPersister{}, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/trips/import", bytes.NewBufferString(`{}`))
	req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{UserID: "usr_1"}))
	rec := httptest.NewRecorder()

	im.HandleImport(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for empty payload, got %d", rec.Code)
	}
}

func TestImportPropagatesPersisterRollbackError(t *testing.T) {
	llmJSON := `{"title":"Bali","destination":"Ubud","stops":[{"dayNumber":1,"name":"Museum","startTime":"10:00","durationMins":60,"category":"sightseeing","environment":"category_inferred_indoor","isLocked":false}]}`
	geo := stubGeocoder{
		places: map[string]providers.GeocodedPlace{
			"Ubud": {ExternalPlaceID: "city_ubud", Name: "Ubud", Lat: -8.5069, Lng: 115.2625},
		},
	}
	persister := &stubPersister{err: errors.New("tx rollback")}
	im := NewImporter(stubGenerator{resp: []byte(llmJSON)}, geo, persister, nil)

	if _, err := im.ImportTrip(context.Background(), auth.Identity{UserID: "usr_1"}, ImportTripRequest{RawText: "Ubud Museum"}); err == nil {
		t.Fatal("expected persister error to propagate")
	}
}
