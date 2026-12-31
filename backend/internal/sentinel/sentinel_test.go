package sentinel

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/cache"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/rescue"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"github.com/go-chi/chi/v5"
)

func strPtr(s string) *string { return &s }

func TestEvaluateWeatherThresholdsAndIndoorImmunity(t *testing.T) {
	outdoorStop := trips.StopDTO{
		ID:          "stop_outdoor",
		Name:        "Tegalalang Rice Terrace",
		Date:        "2027-01-16",
		StartTime:   "10:00",
		Environment: "outdoor",
	}
	indoorStop := trips.StopDTO{
		ID:          "stop_indoor",
		Name:        "ARMA Museum",
		Date:        "2027-01-16",
		StartTime:   "10:00",
		Environment: "category_inferred_indoor",
	}

	cases := []struct {
		name         string
		stop         trips.StopDTO
		hourly       *providers.HourlyForecast
		simulateRain bool
		want         StopStatus
	}{
		{
			name:   "outdoor clear weather is GO",
			stop:   outdoorStop,
			hourly: &providers.HourlyForecast{PrecipitationProbability: 15, PrecipitationMM: 0, TemperatureC: 29},
			want:   StatusGo,
		},
		{
			name:   "outdoor moderate rain risk (45%) is CAUTION",
			stop:   outdoorStop,
			hourly: &providers.HourlyForecast{PrecipitationProbability: 45, PrecipitationMM: 1.0, TemperatureC: 28},
			want:   StatusCaution,
		},
		{
			name:   "outdoor rain probability > 60% is NO_GO",
			stop:   outdoorStop,
			hourly: &providers.HourlyForecast{PrecipitationProbability: 75, PrecipitationMM: 2.0, TemperatureC: 27},
			want:   StatusNoGo,
		},
		{
			name:   "outdoor heavy precipitation (>= 5mm/h) is NO_GO",
			stop:   outdoorStop,
			hourly: &providers.HourlyForecast{PrecipitationProbability: 50, PrecipitationMM: 6.2, TemperatureC: 27},
			want:   StatusNoGo,
		},
		{
			name:   "outdoor extreme heat (> 38C) is NO_GO",
			stop:   outdoorStop,
			hourly: &providers.HourlyForecast{PrecipitationProbability: 5, PrecipitationMM: 0, TemperatureC: 39.5},
			want:   StatusNoGo,
		},
		{
			name:   "indoor stop is immune to heavy rain (GO)",
			stop:   indoorStop,
			hourly: &providers.HourlyForecast{PrecipitationProbability: 95, PrecipitationMM: 20.0, TemperatureC: 26},
			want:   StatusGo,
		},
		{
			name:         "indoor stop remains GO even under simulateRain",
			stop:         indoorStop,
			simulateRain: true,
			want:         StatusGo,
		},
		{
			name:         "outdoor stop becomes NO_GO under simulateRain",
			stop:         outdoorStop,
			simulateRain: true,
			want:         StatusNoGo,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, _ := EvaluateWeather(tc.stop, tc.hourly, tc.simulateRain)
			if got != tc.want {
				t.Fatalf("EvaluateWeather() = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestClosingWatchdogDetectsRainBufferSpillover(t *testing.T) {
	// Museum closes at 17:00. Scheduled arrival 15:25 + 90m stay = 16:55 (fits in dry weather).
	// Under rain (30m base transit -> 1.35x adds +11m spillover -> effective arrival 15:36 + 90m = 17:06 > 17:00 -> conflict!).
	museum := trips.StopDTO{
		ID:              "stop_museum",
		Name:            "Neka Art Museum",
		Date:            "2027-01-16",
		StartTime:       "15:25",
		DurationMins:    90,
		Environment:     "category_inferred_indoor",
		OpeningHoursRaw: strPtr("Mo-Su 09:00-17:00"),
	}

	dryStatus := EvaluateClosingWatchdog(museum, 30, false)
	if dryStatus.ClosedOrClosing {
		t.Fatalf("expected museum to be open in dry weather, got conflict: %s", dryStatus.Reason)
	}

	rainStatus := EvaluateClosingWatchdog(museum, 30, true)
	if !rainStatus.ClosedOrClosing {
		t.Fatalf("expected 1.35x rain spillover to flag closing conflict, got open: %+v", rainStatus)
	}
	if !rainStatus.ClosesBeforeDeparture {
		t.Errorf("expected ClosesBeforeDeparture=true, got %+v", rainStatus)
	}
}

type stubWeather struct {
	forecast providers.WeatherForecast
	err      error
}

func (s stubWeather) GetForecast(_ context.Context, _, _ float64) (providers.WeatherForecast, error) {
	return s.forecast, s.err
}

type stubRescueGen struct {
	calls atomic.Int32
	resp  rescue.RescueResponse
	err   error
}

func (s *stubRescueGen) GenerateOptions(_ context.Context, trip trips.TripDTO, _ []trips.StopDTO, _ rescue.RescueRequest) (rescue.RescueResponse, error) {
	s.calls.Add(1)
	if s.err != nil {
		return rescue.RescueResponse{}, s.err
	}
	resp := s.resp
	if resp.TripID == "" {
		resp.TripID = trip.ID
	}
	return resp, nil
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

type stubActiveTrips struct {
	trips []trips.TripDTO
	calls atomic.Int32
}

func (s *stubActiveTrips) ListActiveTrips(_ context.Context) ([]trips.TripDTO, error) {
	s.calls.Add(1)
	return s.trips, nil
}

type stubMembership struct {
	role     auth.Role
	isMember bool
}

func (s stubMembership) GetTripMemberRole(_ context.Context, _, _ string) (auth.Role, bool, error) {
	return s.role, s.isMember, nil
}

func sampleTripAndStops() (trips.TripDTO, []trips.StopDTO) {
	trip := trips.TripDTO{
		ID:          "11111111-1111-1111-1111-111111111111",
		Title:       "Bali 5-Day Trip",
		Destination: "Ubud, Bali",
		StartDate:   "2027-01-15",
		EndDate:     "2027-01-19",
		Currency:    "INR",
	}
	stops := []trips.StopDTO{
		{
			ID:           "stop_rice_terrace",
			TripID:       trip.ID,
			DayNumber:    2,
			Date:         "2027-01-16",
			Name:         "Tegalalang Rice Terrace",
			Lat:          -8.4312,
			Lng:          115.2793,
			StartTime:    "10:00",
			DurationMins: 120,
			Environment:  "outdoor",
			IsLocked:     false,
			Status:       "ok",
		},
		{
			ID:              "stop_sunset_dinner",
			TripID:          trip.ID,
			DayNumber:       2,
			Date:            "2027-01-16",
			Name:            "Pre-booked Sunset Dinner",
			Lat:             -8.5069,
			Lng:             115.2625,
			StartTime:       "19:00",
			DurationMins:    120,
			Environment:     "category_inferred_indoor",
			OpeningHoursRaw: strPtr("Mo-Su 17:00-23:00"),
			IsLocked:        true,
			Status:          "ok",
		},
	}
	return trip, stops
}

func TestWatcherPrecomputesRescueCachesAndBroadcastsSSEAlert(t *testing.T) {
	trip, stops := sampleTripAndStops()
	hub := realtime.NewHub()
	subCh, unsub := hub.Subscribe(trip.ID)
	defer unsub()

	memCache := cache.NewMemoryCache()
	defer memCache.Close()

	rGen := &stubRescueGen{
		resp: rescue.RescueResponse{
			TripID: trip.ID,
			Options: []rescue.RescueOption{
				{ID: "budget", Title: "Budget Guardian"},
				{ID: "proximity", Title: "Minimum Friction"},
				{ID: "dayswap", Title: "Smart Day-Swap"},
				{ID: "skip", Title: "Skip & Keep Slot Free"},
			},
		},
	}
	weather := stubWeather{
		forecast: providers.WeatherForecast{
			Hourly: []providers.HourlyForecast{
				{Time: "2027-01-16T10:00", PrecipitationProbability: 85, PrecipitationMM: 9.0, TemperatureC: 27},
				{Time: "2027-01-16T19:00", PrecipitationProbability: 80, PrecipitationMM: 7.0, TemperatureC: 26},
			},
		},
	}

	w := NewWatcher(weather, rGen, stubTripStore{trip: trip, stops: stops}, nil, memCache, hub, nil)
	res, err := w.CheckTrip(context.Background(), trip, stops, CheckRequest{DayNumber: 2})
	if err != nil {
		t.Fatalf("CheckTrip failed: %v", err)
	}
	if res.OverallStatus != StatusNoGo {
		t.Fatalf("expected OverallStatus=NO_GO, got %s", res.OverallStatus)
	}
	if len(res.NoGoStopIDs) != 1 || res.NoGoStopIDs[0] != "stop_rice_terrace" {
		t.Fatalf("expected only outdoor stop_rice_terrace to be NO_GO, got %v", res.NoGoStopIDs)
	}
	if res.PrecomputedRescue == nil || len(res.PrecomputedRescue.Options) != 4 {
		t.Fatalf("expected 4 precomputed rescue options, got %+v", res.PrecomputedRescue)
	}
	if !res.AlertBroadcast {
		t.Error("expected AlertBroadcast=true")
	}

	// Verify rescue options were cached for 1-tap retrieval.
	cached, found, err := w.GetCachedRescue(context.Background(), trip.ID)
	if err != nil || !found || len(cached.Options) != 4 {
		t.Fatalf("expected 4 cached rescue options, found=%v err=%v", found, err)
	}

	// Verify SSE sentinel_alert event was broadcast to the trip room.
	select {
	case evt := <-subCh:
		if evt.Type != realtime.EventSentinelAlert {
			t.Fatalf("expected EventSentinelAlert, got %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("expected SSE sentinel_alert event")
	}
}

func TestWatcherTickerStartsAndShutsDownGracefully(t *testing.T) {
	trip, stops := sampleTripAndStops()
	active := &stubActiveTrips{trips: []trips.TripDTO{trip}}
	rGen := &stubRescueGen{}
	w := NewWatcher(
		stubWeather{forecast: providers.WeatherForecast{
			Hourly: []providers.HourlyForecast{{Time: "2027-01-16T10:00", PrecipitationProbability: 10, TemperatureC: 28}},
		}},
		rGen,
		stubTripStore{trip: trip, stops: stops},
		active,
		nil,
		nil,
		nil,
	)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Start(ctx, 20*time.Millisecond)
	}()

	time.Sleep(70 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Sentinel ticker did not shut down gracefully on context cancel")
	}

	if active.calls.Load() < 1 {
		t.Fatalf("expected background ticker to scan active trips at least once, got %d", active.calls.Load())
	}
}

func TestSentinelHTTPHandlerSimulateRainAndRBAC(t *testing.T) {
	trip, stops := sampleTripAndStops()
	hub := realtime.NewHub()
	memCache := cache.NewMemoryCache()
	defer memCache.Close()

	rGen := &stubRescueGen{
		resp: rescue.RescueResponse{
			TripID:  trip.ID,
			Options: []rescue.RescueOption{{ID: "budget"}, {ID: "proximity"}, {ID: "dayswap"}, {ID: "skip"}},
		},
	}
	store := stubTripStore{trip: trip, stops: stops}
	w := NewWatcher(nil, rGen, store, nil, memCache, hub, nil)

	newReq := func(method, path string, body []byte) *http.Request {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tripId", trip.ID)
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
		ctx = auth.WithIdentity(ctx, auth.Identity{UserID: "usr_1"})
		return req.WithContext(ctx)
	}

	t.Run("viewer gets 403 on manual check", func(t *testing.T) {
		h := NewHandler(w, store, stubMembership{role: auth.RoleViewer, isMember: true}, nil)
		rec := httptest.NewRecorder()
		h.HandleCheck(rec, newReq(http.MethodPost, "/api/trips/"+trip.ID+"/sentinel/check", []byte(`{"simulateRain":true}`)))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", rec.Code)
		}
	})

	t.Run("user-configurable rainProbThreshold overrides default 60%", func(t *testing.T) {
		customProb := 35
		th := ResolveThresholds(CheckRequest{RainProbThreshold: &customProb})
		outdoor := stops[0]
		got, _, _ := EvaluateWeatherWithThresholds(outdoor, &providers.HourlyForecast{PrecipitationProbability: 40, TemperatureC: 28}, false, th)
		if got != StatusNoGo {
			t.Fatalf("expected NO_GO when rainProb=40 > custom threshold 35, got %s", got)
		}
	})

	t.Run("editor triggers simulateRain and caches 4 rescue options", func(t *testing.T) {
		h := NewHandler(w, store, stubMembership{role: auth.RoleEditor, isMember: true}, nil)
		rec := httptest.NewRecorder()
		h.HandleCheck(rec, newReq(http.MethodPost, "/api/trips/"+trip.ID+"/sentinel/check", []byte(`{"dayNumber":2,"simulateRain":true}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
		}
		var res CheckResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !res.SimulatedRain || res.OverallStatus != StatusNoGo || res.PrecomputedRescue == nil {
			t.Fatalf("unexpected simulateRain result: %+v", res)
		}

		// Viewer can then fetch cached rescue options.
		viewerH := NewHandler(w, store, stubMembership{role: auth.RoleViewer, isMember: true}, nil)
		getRec := httptest.NewRecorder()
		viewerH.HandleGetCachedRescue(getRec, newReq(http.MethodGet, "/api/trips/"+trip.ID+"/sentinel/rescue", nil))
		if getRec.Code != http.StatusOK {
			t.Fatalf("expected 200 on cached rescue fetch, got %d (%s)", getRec.Code, getRec.Body.String())
		}
	})
}
