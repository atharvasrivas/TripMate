package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/atharvasrivas/tripmate/backend/internal/cache"
)

func TestOpenMeteoForecastAndCacheHit(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		q := r.URL.Query()
		if q.Get("timezone") != "auto" {
			t.Errorf("expected timezone=auto, got %q", q.Get("timezone"))
		}
		if q.Get("forecast_days") != "7" {
			t.Errorf("expected forecast_days=7, got %q", q.Get("forecast_days"))
		}
		if q.Get("hourly") != "precipitation_probability,precipitation,temperature_2m" {
			t.Errorf("unexpected hourly param: %q", q.Get("hourly"))
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"latitude":           -8.5,
			"longitude":          115.25,
			"timezone":           "Asia/Makassar",
			"utc_offset_seconds": 28800,
			"hourly": map[string]any{
				"time":                      []string{"2027-01-16T09:00", "2027-01-16T10:00"},
				"precipitation_probability": []int{85, 75},
				"precipitation":             []float64{6.4, 3.2},
				"temperature_2m":            []float64{26.5, 27.1},
			},
		})
	}))
	defer srv.Close()

	mem := cache.NewMemoryCache()
	client := NewOpenMeteoClientWithBaseURL(srv.URL, srv.Client(), mem)

	ctx := context.Background()
	f1, err := client.GetForecast(ctx, -8.5069, 115.2625)
	if err != nil {
		t.Fatalf("GetForecast failed: %v", err)
	}
	if f1.Timezone != "Asia/Makassar" || len(f1.Hourly) != 2 {
		t.Fatalf("unexpected forecast: %+v", f1)
	}
	if f1.Hourly[0].PrecipitationProbability != 85 || f1.Hourly[0].PrecipitationMM != 6.4 {
		t.Errorf("unexpected first hour: %+v", f1.Hourly[0])
	}

	// Second call within 30m TTL must hit cache.
	f2, err := client.GetForecast(ctx, -8.5069, 115.2625)
	if err != nil {
		t.Fatalf("second GetForecast failed: %v", err)
	}
	if len(f2.Hourly) != 2 {
		t.Fatalf("unexpected cached forecast: %+v", f2)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 1 HTTP call due to 30m cache, got %d", got)
	}
}
