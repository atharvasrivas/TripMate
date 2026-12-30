package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/cache"
)

func TestGeoapifyPlacesCacheMatrixRainBufferAndRouting(t *testing.T) {
	var placesHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/v2/places"):
			placesHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"features": []map[string]any{
					{
						"properties": map[string]any{
							"place_id":      "geo_museum_1",
							"name":          "Blanco Renaissance Museum",
							"lat":           -8.5062,
							"lon":           115.2543,
							"categories":    []string{"entertainment.museum"},
							"opening_hours": "Mo-Su 09:00-17:00",
						},
					},
					{
						"properties": map[string]any{
							"place_id":   "geo_cafe_2",
							"name":       "Ubud Coffee Roastery",
							"lat":        -8.5080,
							"lon":        115.2610,
							"categories": []string{"catering.cafe"},
							"datasource": map[string]any{
								"raw": map[string]any{
									"opening_hours": "Mo-Su 08:00-22:00",
									"fee":           "no",
								},
							},
						},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/routematrix"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sources_to_targets": [][]map[string]any{
					{
						{"distance": 1500, "time": 600, "source_index": 0, "target_index": 0},
						{"distance": 800, "time": 300, "source_index": 0, "target_index": 1},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/routing"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type": "FeatureCollection",
				"features": []map[string]any{
					{
						"type": "Feature",
						"geometry": map[string]any{
							"type":        "LineString",
							"coordinates": [][]float64{{115.2625, -8.5069}, {115.2543, -8.5062}},
						},
						"properties": map[string]any{
							"distance": 1500,
							"time":     600,
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mem := cache.NewMemoryCache()
	geo := NewGeoapifyClientWithBaseURL("test-key", srv.URL, srv.Client(), mem)
	ctx := context.Background()

	// Places 6h cache check
	p1, err := geo.SearchIndoorVenues(ctx, -8.5069, 115.2625, 5000, 15)
	if err != nil {
		t.Fatalf("SearchIndoorVenues failed: %v", err)
	}
	if len(p1) != 2 || !p1[1].FreeOSM {
		t.Fatalf("unexpected places: %+v", p1)
	}
	_, err = geo.SearchIndoorVenues(ctx, -8.5069, 115.2625, 5000, 15)
	if err != nil {
		t.Fatalf("second SearchIndoorVenues failed: %v", err)
	}
	if got := placesHits.Load(); got != 1 {
		t.Fatalf("expected 1 places HTTP call due to 6h cache, got %d", got)
	}

	// Matrix 1.35x rain buffer math: 600s * 1.35 = 810s = 14 mins (ceil(13.5))
	origin := []Coordinate{{Lat: -8.5069, Lng: 115.2625}}
	targets := []Coordinate{{Lat: -8.5062, Lng: 115.2543}, {Lat: -8.5080, Lng: 115.2610}}

	dryMatrix, err := geo.GetRouteMatrix(ctx, origin, targets, false)
	if err != nil {
		t.Fatalf("dry GetRouteMatrix failed: %v", err)
	}
	if dryMatrix[0][0].BufferedSeconds != 600 || dryMatrix[0][0].DurationMins != 10 {
		t.Errorf("unexpected dry matrix cell: %+v", dryMatrix[0][0])
	}

	rainMatrix, err := geo.GetRouteMatrix(ctx, origin, targets, true)
	if err != nil {
		t.Fatalf("rain GetRouteMatrix failed: %v", err)
	}
	if rainMatrix[0][0].BufferedSeconds != 810 || rainMatrix[0][0].DurationMins != 14 || !rainMatrix[0][0].RainBuffered {
		t.Errorf("unexpected rain matrix cell: %+v", rainMatrix[0][0])
	}
	// 300s * 1.35 = 405s = 7 mins (ceil(6.75))
	if rainMatrix[0][1].BufferedSeconds != 405 || rainMatrix[0][1].DurationMins != 7 {
		t.Errorf("unexpected second rain matrix cell: %+v", rainMatrix[0][1])
	}

	// Routing GeoJSON
	route, err := geo.GetRoute(ctx, []Coordinate{origin[0], targets[0]}, true)
	if err != nil {
		t.Fatalf("GetRoute failed: %v", err)
	}
	if route.BufferedSeconds != 810 || route.DurationMins != 14 {
		t.Errorf("unexpected route metrics: %+v", route)
	}
	var fc map[string]any
	if err := json.Unmarshal(route.GeoJSON, &fc); err != nil {
		t.Fatalf("route GeoJSON invalid: %v", err)
	}
	if fc["type"] != "FeatureCollection" {
		t.Errorf("expected FeatureCollection, got %v", fc["type"])
	}
}

func TestFetchRescueBundleConcurrentAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/forecast"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"latitude": -8.5, "longitude": 115.25, "timezone": "Asia/Makassar",
				"hourly": map[string]any{
					"time":                      []string{"2027-01-16T16:00"},
					"precipitation_probability": []int{90},
					"precipitation":             []float64{8.0},
					"temperature_2m":            []float64{26.0},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v2/places"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"features": []map[string]any{
					{
						"properties": map[string]any{
							"place_id":      "geo_museum_1",
							"name":          "Blanco Museum",
							"lat":           -8.5062,
							"lon":           115.2543,
							"categories":    []string{"entertainment.museum"},
							"opening_hours": "Mo-Su 09:00-17:00",
						},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/routematrix"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sources_to_targets": [][]map[string]any{
					{{"distance": 1500, "time": 600, "source_index": 0, "target_index": 0}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	weather := NewOpenMeteoClientWithBaseURL(srv.URL, srv.Client(), cache.NewMemoryCache())
	geo := NewGeoapifyClientWithBaseURL("test-key", srv.URL, srv.Client(), cache.NewMemoryCache())

	// Arrival 16:00 + 60m stay = 17:00; with 1.35x rain delay (+210s = 3m30s), departure is 17:03:30 > 17:00!
	arrival := time.Date(2027, 1, 16, 16, 0, 0, 0, time.UTC)
	bundle, err := FetchRescueBundle(
		context.Background(),
		weather,
		geo,
		Coordinate{Lat: -8.5069, Lng: 115.2625},
		arrival,
		60*time.Minute,
		true,
		2*time.Second,
	)
	if err != nil {
		t.Fatalf("FetchRescueBundle failed: %v", err)
	}
	if len(bundle.Candidates) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(bundle.Candidates))
	}
	c := bundle.Candidates[0]
	if c.Matrix == nil || c.Matrix.DurationMins != 14 {
		t.Errorf("expected 14m buffered travel time, got %+v", c.Matrix)
	}
	if !c.HoursStatus.ClosedOrClosing || !c.HoursStatus.ClosesBeforeDeparture {
		t.Errorf("expected rain spillover to flag ClosesBeforeDeparture, got %+v", c.HoursStatus)
	}

	// Verify per-call timeout cancels slow upstream calls.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(300 * time.Millisecond):
		}
	}))
	defer slowSrv.Close()

	slowWeather := NewOpenMeteoClientWithBaseURL(slowSrv.URL, slowSrv.Client(), nil)
	slowGeo := NewGeoapifyClientWithBaseURL("test-key", slowSrv.URL, slowSrv.Client(), nil)
	if _, err := FetchRescueBundle(
		context.Background(),
		slowWeather,
		slowGeo,
		Coordinate{Lat: -8.5069, Lng: 115.2625},
		arrival,
		60*time.Minute,
		true,
		50*time.Millisecond,
	); err == nil {
		t.Fatal("expected timeout error from slow server")
	}
}
