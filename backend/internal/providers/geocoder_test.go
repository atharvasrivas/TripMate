package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeoapifyGeocoderAndPOI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/geocode/search"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"features": []map[string]any{
					{
						"properties": map[string]any{
							"place_id":      "geo_ubud_museum",
							"name":          "Agung Rai Museum of Art",
							"lat":           -8.5234,
							"lon":           115.2625,
							"categories":    []string{"entertainment.museum"},
							"opening_hours": "Mo-Su 09:00-18:00",
						},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v2/places"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"features": []map[string]any{
					{
						"properties": map[string]any{
							"place_id":   "geo_cafe_1",
							"name":       "Seniman Coffee Studio",
							"lat":        -8.5069,
							"lon":        115.2624,
							"categories": []string{"catering.cafe"},
							"datasource": map[string]any{
								"raw": map[string]any{
									"opening_hours": "07:30-22:00",
									"fee":           "no",
								},
							},
						},
					},
					{
						"properties": map[string]any{
							"place_id":   "geo_terrace_1",
							"name":       "Tegalalang Rice Terrace",
							"lat":        -8.4312,
							"lon":        115.2793,
							"categories": []string{"tourism.sights"},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gc := NewGeoapifyGeocoderWithBaseURL("test-key", srv.URL, srv.Client())

	place, err := gc.GeocodePlace(context.Background(), "Agung Rai Museum", "Ubud")
	if err != nil {
		t.Fatalf("GeocodePlace failed: %v", err)
	}
	if place.ExternalPlaceID != "geo_ubud_museum" {
		t.Errorf("expected geo_ubud_museum, got %q", place.ExternalPlaceID)
	}
	if place.Environment != "category_inferred_indoor" {
		t.Errorf("expected category_inferred_indoor, got %q", place.Environment)
	}
	if place.OpeningHoursRaw != "Mo-Su 09:00-18:00" {
		t.Errorf("unexpected opening hours: %q", place.OpeningHoursRaw)
	}

	pois, err := gc.SearchCityPOIs(context.Background(), -8.5069, 115.2625, "chill", 10)
	if err != nil {
		t.Fatalf("SearchCityPOIs failed: %v", err)
	}
	if len(pois) != 2 {
		t.Fatalf("expected 2 POIs, got %d", len(pois))
	}
	if !pois[0].FreeOSM || pois[0].Environment != "category_inferred_indoor" {
		t.Errorf("unexpected first POI: %+v", pois[0])
	}
	if pois[1].Environment != "outdoor" {
		t.Errorf("expected second POI outdoor, got %q", pois[1].Environment)
	}
}
