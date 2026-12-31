package sentinel

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/cache"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/rescue"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ActiveTripLister discovers active/upcoming trips for the periodic Sentinel background ticker.
type ActiveTripLister interface {
	ListActiveTrips(ctx context.Context) ([]trips.TripDTO, error)
}

// RescueGenerator abstracts rescue.Engine.GenerateOptions for testability.
type RescueGenerator interface {
	GenerateOptions(ctx context.Context, trip trips.TripDTO, allStops []trips.StopDTO, req rescue.RescueRequest) (rescue.RescueResponse, error)
}

// PGActiveTripLister queries Neon Postgres for active/upcoming trips (end_date >= CURRENT_DATE).
type PGActiveTripLister struct {
	pool *pgxpool.Pool
}

// NewPGActiveTripLister constructs a Postgres-backed ActiveTripLister.
func NewPGActiveTripLister(pool *pgxpool.Pool) *PGActiveTripLister {
	return &PGActiveTripLister{pool: pool}
}

// ListActiveTrips returns up to 50 upcoming or currently active trips.
func (l *PGActiveTripLister) ListActiveTrips(ctx context.Context) ([]trips.TripDTO, error) {
	if l == nil || l.pool == nil {
		return nil, nil
	}
	const q = `
		SELECT id::text, owner_user_id, title, destination, timezone,
		       to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'),
		       currency, total_budget_minor, invite_code
		FROM trips
		WHERE end_date >= CURRENT_DATE
		ORDER BY start_date ASC
		LIMIT 50
	`
	rows, err := l.pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []trips.TripDTO
	for rows.Next() {
		var t trips.TripDTO
		if err := rows.Scan(
			&t.ID, &t.OwnerUserID, &t.Title, &t.Destination, &t.Timezone,
			&t.StartDate, &t.EndDate, &t.Currency, &t.TotalBudgetMinor, &t.InviteCode,
		); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Watcher runs proactive weather Go/No-Go and venue closing checks, triggers background rescue pre-search,
// caches pre-computed 4-option rescue plans, and broadcasts live sentinel_alert SSE events.
type Watcher struct {
	weather     providers.WeatherProvider
	rescueGen   RescueGenerator
	tripStore   trips.Store
	activeTrips ActiveTripLister
	cache       cache.Cache
	broadcaster realtime.Broadcaster
	logger      *slog.Logger
}

// NewWatcher constructs a Proactive Sentinel Watcher.
func NewWatcher(
	weather providers.WeatherProvider,
	rescueGen RescueGenerator,
	tripStore trips.Store,
	activeTrips ActiveTripLister,
	c cache.Cache,
	broadcaster realtime.Broadcaster,
	logger *slog.Logger,
) *Watcher {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Watcher{
		weather:     weather,
		rescueGen:   rescueGen,
		tripStore:   tripStore,
		activeTrips: activeTrips,
		cache:       c,
		broadcaster: broadcaster,
		logger:      logger,
	}
}

// RescueCacheKey returns the cache key storing pre-computed rescue options for a trip.
func RescueCacheKey(tripID string) string {
	return "sentinel:rescue:" + strings.TrimSpace(tripID)
}

// GetCachedRescue returns the most recently pre-computed 4-option rescue plan for tripID if cached.
func (w *Watcher) GetCachedRescue(ctx context.Context, tripID string) (rescue.RescueResponse, bool, error) {
	return cache.GetJSON[rescue.RescueResponse](ctx, w.cache, RescueCacheKey(tripID))
}

// CheckTrip evaluates a trip's stops for weather & closing conflicts, pre-computes 4 rescue options
// on any NO_GO conflict, caches them, and pushes a live sentinel_alert over SSE.
func (w *Watcher) CheckTrip(ctx context.Context, trip trips.TripDTO, allStops []trips.StopDTO, req CheckRequest) (CheckResult, error) {
	checkedAt := time.Now().UTC().Format(time.RFC3339)

	targetStops := make([]trips.StopDTO, 0, len(allStops))
	for _, s := range allStops {
		if s.Status == "cancelled" {
			continue
		}
		if req.DayNumber > 0 && s.DayNumber != req.DayNumber {
			continue
		}
		targetStops = append(targetStops, s)
	}

	var forecast providers.WeatherForecast
	if !req.SimulateRain && w.weather != nil && len(targetStops) > 0 {
		f, err := w.weather.GetForecast(ctx, targetStops[0].Lat, targetStops[0].Lng)
		if err != nil {
			w.logger.Warn("sentinel weather fetch failed; continuing with closing watchdog only", "trip_id", trip.ID, "error", err)
		} else {
			forecast = f
		}
	}

	evaluations := make([]StopEvaluation, 0, len(targetStops))
	noGoIDs := make([]string, 0)
	unlockedNoGoIDs := make([]string, 0)
	overall := StatusGo
	anyRain := req.SimulateRain

	thresholds := ResolveThresholds(req)
	for _, s := range targetStops {
		ev := EvaluateStopWithThresholds(s, forecast, thresholds, req.SimulateRain)
		evaluations = append(evaluations, ev)
		if ev.PrecipitationProbability > thresholds.RainProbNoGo || ev.PrecipitationMM >= thresholds.RainMMCaution {
			anyRain = true
		}
		if ev.Status == StatusNoGo {
			overall = StatusNoGo
			noGoIDs = append(noGoIDs, s.ID)
			if !s.IsLocked {
				unlockedNoGoIDs = append(unlockedNoGoIDs, s.ID)
			}
		} else if ev.Status == StatusCaution && overall == StatusGo {
			overall = StatusCaution
		}
	}

	result := CheckResult{
		TripID:        trip.ID,
		CheckedAt:     checkedAt,
		OverallStatus: overall,
		SimulatedRain: req.SimulateRain,
		Evaluations:   evaluations,
		NoGoStopIDs:   noGoIDs,
	}

	if len(noGoIDs) == 0 {
		return result, nil
	}

	summary := strings.TrimSpace(req.Reason)
	if summary == "" {
		if req.SimulateRain {
			summary = fmt.Sprintf("Simulated monsoon rain disrupted %d stop(s)", len(noGoIDs))
		} else {
			summary = fmt.Sprintf("Proactive Sentinel detected %d NO_GO stop(s)", len(noGoIDs))
		}
	}

	if len(unlockedNoGoIDs) > 0 && w.rescueGen != nil {
		memberCount := 1
		if ms, ok := w.tripStore.(trips.MemberStore); ok && w.tripStore != nil {
			if members, mErr := ms.ListTripMembers(ctx, trip.ID); mErr == nil && len(members) > 0 {
				memberCount = len(members)
			}
		}

		isRaining := anyRain
		precomputed, err := w.rescueGen.GenerateOptions(ctx, trip, allStops, rescue.RescueRequest{
			DayNumber:        req.DayNumber,
			DisruptedStopIDs: unlockedNoGoIDs,
			Reason:           summary,
			IsRaining:        &isRaining,
			MemberCount:      memberCount,
		})
		if err != nil {
			w.logger.Warn("sentinel rescue pre-search failed", "trip_id", trip.ID, "error", err)
		} else {
			result.PrecomputedRescue = &precomputed
			if err := cache.SetJSON(ctx, w.cache, RescueCacheKey(trip.ID), precomputed, cache.WeatherTTL); err != nil {
				w.logger.Warn("sentinel failed to cache precomputed rescue", "trip_id", trip.ID, "error", err)
			}
		}
	}

	if w.broadcaster != nil {
		w.broadcaster.Publish(trip.ID, realtime.Event{
			Type:   realtime.EventSentinelAlert,
			TripID: trip.ID,
			Payload: AlertPayload{
				TripID:            trip.ID,
				Severity:          StatusNoGo,
				Summary:           summary,
				DisruptedStopIDs:  noGoIDs,
				Evaluations:       evaluations,
				PrecomputedRescue: result.PrecomputedRescue,
				CheckedAt:         checkedAt,
			},
		})
		result.AlertBroadcast = true
	}

	return result, nil
}

// RunOnce scans all active trips once and evaluates each trip's itinerary.
func (w *Watcher) RunOnce(ctx context.Context) error {
	if w.activeTrips == nil || w.tripStore == nil {
		return nil
	}
	active, err := w.activeTrips.ListActiveTrips(ctx)
	if err != nil {
		return fmt.Errorf("list active trips: %w", err)
	}
	for _, trip := range active {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		stops, err := w.tripStore.ListStopsByTrip(ctx, trip.ID)
		if err != nil {
			w.logger.Warn("sentinel failed to list stops", "trip_id", trip.ID, "error", err)
			continue
		}
		if len(stops) == 0 {
			continue
		}
		if _, err := w.CheckTrip(ctx, trip, stops, CheckRequest{}); err != nil {
			w.logger.Warn("sentinel trip check failed", "trip_id", trip.ID, "error", err)
		}
	}
	return nil
}

// Start runs the background Sentinel ticker loop until ctx is cancelled.
func (w *Watcher) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	w.logger.Info("proactive sentinel background watcher started", "interval", interval.String())
	for {
		select {
		case <-ctx.Done():
			w.logger.Info("proactive sentinel background watcher stopped")
			return
		case <-ticker.C:
			tickCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			if err := w.RunOnce(tickCtx); err != nil && ctx.Err() == nil {
				w.logger.Warn("sentinel periodic scan error", "error", err)
			}
			cancel()
		}
	}
}
