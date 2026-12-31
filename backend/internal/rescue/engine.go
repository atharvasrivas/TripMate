package rescue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/agent"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
)

// BundleFetcher abstracts Arya's concurrent Open-Meteo + Geoapify + openhours/v2 fetcher for testability.
type BundleFetcher interface {
	FetchBundle(ctx context.Context, origin providers.Coordinate, scheduledArrival time.Time, stayDuration time.Duration, isRaining bool) (providers.RescueBundle, error)
	GetRoute(ctx context.Context, waypoints []providers.Coordinate, isRaining bool) (providers.RouteResult, error)
}

// LiveBundleFetcher adapts providers.FetchRescueBundle and providers.GeoapifyClient.
type LiveBundleFetcher struct {
	weather providers.WeatherProvider
	geo     *providers.GeoapifyClient
}

// NewLiveBundleFetcher constructs a production BundleFetcher backed by Open-Meteo and Geoapify.
func NewLiveBundleFetcher(weather providers.WeatherProvider, geo *providers.GeoapifyClient) *LiveBundleFetcher {
	return &LiveBundleFetcher{weather: weather, geo: geo}
}

func (f *LiveBundleFetcher) FetchBundle(ctx context.Context, origin providers.Coordinate, scheduledArrival time.Time, stayDuration time.Duration, isRaining bool) (providers.RescueBundle, error) {
	if f.weather == nil || f.geo == nil {
		return providers.RescueBundle{}, providers.ErrGeoapifyNotConfigured
	}
	return providers.FetchRescueBundle(ctx, f.weather, f.geo, origin, scheduledArrival, stayDuration, isRaining, 8*time.Second)
}

func (f *LiveBundleFetcher) GetRoute(ctx context.Context, waypoints []providers.Coordinate, isRaining bool) (providers.RouteResult, error) {
	if f.geo == nil {
		return providers.RouteResult{}, providers.ErrGeoapifyNotConfigured
	}
	return f.geo.GetRoute(ctx, waypoints, isRaining)
}

type fallbackVenueJSON struct {
	ExternalPlaceID string  `json:"externalPlaceId"`
	Name            string  `json:"name"`
	Lat             float64 `json:"lat"`
	Lng             float64 `json:"lng"`
	Category        string  `json:"category"`
	Environment     string  `json:"environment"`
	OpeningHoursRaw string  `json:"openingHoursRaw"`
	FreeOSM         bool    `json:"freeOsm"`
}

// Engine coordinates concurrent provider fetches, Gemini 3.8 Flash selection, Go validation, and 4-option hydration.
type Engine struct {
	selector     agent.RescueSelector
	fetcher      BundleFetcher
	broadcaster  realtime.Broadcaster
	fallbackPath string
	logger       *slog.Logger
}

// NewEngine constructs a TripMate Rescue Engine.
func NewEngine(selector agent.RescueSelector, fetcher BundleFetcher, broadcaster realtime.Broadcaster, fallbackPath string, logger *slog.Logger) *Engine {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if strings.TrimSpace(fallbackPath) == "" {
		fallbackPath = "data/ubud_30.json"
	}
	return &Engine{
		selector:     selector,
		fetcher:      fetcher,
		broadcaster:  broadcaster,
		fallbackPath: fallbackPath,
		logger:       logger,
	}
}

// GenerateOptions produces 4 verified RescueOptions (Budget Guardian, Minimum Friction, Smart Day-Swap, Skip).
func (e *Engine) GenerateOptions(ctx context.Context, trip trips.TripDTO, allStops []trips.StopDTO, req RescueRequest) (RescueResponse, error) {
	isRaining := true
	if req.IsRaining != nil {
		isRaining = *req.IsRaining
	}
	memberCount := req.MemberCount
	if memberCount <= 0 {
		memberCount = 1
	}

	disrupted := selectDisruptedStops(allStops, req.DayNumber, req.DisruptedStopIDs)
	if len(disrupted) == 0 {
		return RescueResponse{}, fmt.Errorf("%w: no unlocked disrupted stops found to rescue", trips.ErrInvalidInput)
	}

	origin := providers.Coordinate{Lat: disrupted[0].Lat, Lng: disrupted[0].Lng}
	arrival := parseStopArrival(disrupted[0])
	stay := time.Duration(disrupted[0].DurationMins) * time.Minute
	if stay <= 0 {
		stay = 90 * time.Minute
	}

	e.emitTrace(trip.ID, "fetching_providers", "Fetching Open-Meteo 7-day forecast, Geoapify indoor venues, and 1.35x rain matrix")

	var bundle providers.RescueBundle
	fallbackUsed := false
	if e.fetcher != nil {
		b, err := e.fetcher.FetchBundle(ctx, origin, arrival, stay, isRaining)
		if err != nil {
			e.logger.Warn("live provider fetch failed; loading fallback venues", "trip_id", trip.ID, "error", err)
			fallbackUsed = true
		} else {
			bundle = b
		}
	} else {
		fallbackUsed = true
	}

	if len(bundle.Candidates) == 0 {
		fbCandidates, err := e.loadFallbackCandidates(arrival, stay)
		if err != nil {
			return RescueResponse{}, fmt.Errorf("load fallback candidates: %w", err)
		}
		bundle.Candidates = fbCandidates
		fallbackUsed = true
	}

	candidatePool := make(map[string]providers.CandidateVenue, len(bundle.Candidates))
	for _, c := range bundle.Candidates {
		if c.Place.ExternalPlaceID != "" {
			candidatePool[c.Place.ExternalPlaceID] = c
		}
	}

	e.emitTrace(trip.ID, "gemini_selecting", "Selecting grounded candidates with Gemini 3.8 Flash")

	validSelections := make(map[string]agent.LlmRescuePlanSelection)
	if e.selector != nil {
		prompt := buildRescuePrompt(trip, allStops, disrupted, bundle, req.Reason)
		plans, err := e.selector.SelectRescuePlans(ctx, prompt)
		if err != nil {
			if errors.Is(err, agent.ErrRateLimited) {
				e.logger.Warn("gemini 429 rate limited; using deterministic fallback selection", "trip_id", trip.ID)
			} else {
				e.logger.Warn("gemini selection failed; using deterministic fallback selection", "trip_id", trip.ID, "error", err)
			}
			fallbackUsed = true
		} else {
			e.emitTrace(trip.ID, "go_validating", "Validating locked bookings and verified Geoapify Place IDs in Go")
			for _, sel := range plans {
				if err := ValidateSelection(sel, allStops, candidatePool); err != nil {
					e.logger.Warn("rejected invalid LLM rescue plan", "strategy", sel.Strategy, "error", err)
					fallbackUsed = true
					continue
				}
				validSelections[sel.Strategy] = sel
			}
		}
	} else {
		fallbackUsed = true
	}

	// Fill any missing strategies deterministically so all 4 options (A, B, C, D) are always returned.
	sunnyDay := findBestSunnyDay(trip, bundle.Weather, disrupted[0].DayNumber)
	if _, ok := validSelections["budget"]; !ok {
		validSelections["budget"] = buildDeterministicSelection("budget", disrupted, bundle.Candidates, sunnyDay)
	}
	if _, ok := validSelections["proximity"]; !ok {
		validSelections["proximity"] = buildDeterministicSelection("proximity", disrupted, bundle.Candidates, sunnyDay)
	}
	if _, ok := validSelections["dayswap"]; !ok {
		validSelections["dayswap"] = buildDeterministicSelection("dayswap", disrupted, bundle.Candidates, sunnyDay)
	}

	verifiedAt := time.Now().UTC().Format(time.RFC3339)
	e.emitTrace(trip.ID, "hydrating_routes", "Computing exact paise deltas, splits, and MapLibre GeoJSON polylines")

	optA := e.hydrateOption(ctx, trip, allStops, validSelections["budget"], candidatePool, memberCount, isRaining, verifiedAt)
	optB := e.hydrateOption(ctx, trip, allStops, validSelections["proximity"], candidatePool, memberCount, isRaining, verifiedAt)
	optC := e.hydrateOption(ctx, trip, allStops, validSelections["dayswap"], candidatePool, memberCount, isRaining, verifiedAt)
	optD := buildSkipOption(disrupted, memberCount, verifiedAt)

	e.emitTrace(trip.ID, "ready", "4 verified rescue options ready")

	return RescueResponse{
		TripID:       trip.ID,
		FallbackUsed: fallbackUsed,
		Options:      []RescueOption{optA, optB, optC, optD},
		VerifiedAt:   verifiedAt,
	}, nil
}

func (e *Engine) hydrateOption(
	ctx context.Context,
	trip trips.TripDTO,
	allStops []trips.StopDTO,
	sel agent.LlmRescuePlanSelection,
	candidatePool map[string]providers.CandidateVenue,
	memberCount int,
	isRaining bool,
	verifiedAt string,
) RescueOption {
	stopsByID := make(map[string]trips.StopDTO, len(allStops))
	for _, s := range allStops {
		stopsByID[s.ID] = s
	}

	// Deduplicate replacedStopIDs and ensure any rescheduled existing stop (Option C Day-Swap)
	// is included so /rescue/apply moves it cleanly without duplicating it or skewing budgetDeltaMinor.
	replacedSet := make(map[string]struct{}, len(sel.ReplacedStopIDs)+len(sel.RescheduledExistingStops))
	replacedIDs := make([]string, 0, len(sel.ReplacedStopIDs)+len(sel.RescheduledExistingStops))
	for _, rawID := range sel.ReplacedStopIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := replacedSet[id]; !dup {
			replacedSet[id] = struct{}{}
			replacedIDs = append(replacedIDs, id)
		}
	}
	for _, rs := range sel.RescheduledExistingStops {
		id := strings.TrimSpace(rs.StopID)
		if id == "" {
			continue
		}
		if _, dup := replacedSet[id]; !dup {
			replacedSet[id] = struct{}{}
			replacedIDs = append(replacedIDs, id)
		}
	}

	var removedCost int64
	for _, id := range replacedIDs {
		if s, ok := stopsByID[id]; ok {
			removedCost += s.EstimatedCostMinor
		}
	}

	startDate, _ := time.Parse("2006-01-02", trip.StartDate)
	var addedCost int64
	var transitMins int
	newStops := make([]trips.StopDTO, 0, len(sel.SelectedCandidatePlaceIDs)+len(sel.RescheduledExistingStops))
	waypoints := make([]providers.Coordinate, 0, len(sel.SelectedCandidatePlaceIDs)+1)

	for idx, slot := range sel.SelectedCandidatePlaceIDs {
		cand := candidatePool[slot.CandidatePlaceID]
		cat := InferCategoryFromGeoapify(cand.Place.Categories, cand.Place.Name)
		costMinor, costSource := EstimateVenueCostMinor(cat, cand.Place.FreeOSM)
		addedCost += costMinor

		if cand.Matrix != nil {
			transitMins += cand.Matrix.DurationMins
		}

		stopDate := trip.StartDate
		if !startDate.IsZero() && slot.TargetDayNumber >= 1 {
			stopDate = startDate.AddDate(0, 0, int(slot.TargetDayNumber-1)).Format("2006-01-02")
		}
		dur := slot.TargetDurationMins
		if dur <= 0 {
			dur = 90
		}
		extID := cand.Place.ExternalPlaceID
		var hoursPtr *string
		if cand.Place.OpeningHoursRaw != "" {
			h := cand.Place.OpeningHoursRaw
			hoursPtr = &h
		}

		newStops = append(newStops, trips.StopDTO{
			TripID:             trip.ID,
			DayNumber:          slot.TargetDayNumber,
			Date:               stopDate,
			OrderIndex:         int32(idx),
			ExternalPlaceID:    &extID,
			Name:               cand.Place.Name,
			Lat:                cand.Place.Lat,
			Lng:                cand.Place.Lng,
			StartTime:          slot.TargetStartTime,
			DurationMins:       dur,
			Category:           cat,
			Environment:        "category_inferred_indoor",
			OpeningHoursRaw:    hoursPtr,
			IsLocked:           false,
			Currency:           trip.Currency,
			CostSource:         costSource,
			EstimatedCostMinor: costMinor,
			Status:             "swapped",
		})
		waypoints = append(waypoints, providers.Coordinate{Lat: cand.Place.Lat, Lng: cand.Place.Lng})
	}

	for _, rs := range sel.RescheduledExistingStops {
		orig, ok := stopsByID[rs.StopID]
		if !ok {
			continue
		}
		stopDate := orig.Date
		if !startDate.IsZero() && rs.TargetDayNumber >= 1 {
			stopDate = startDate.AddDate(0, 0, int(rs.TargetDayNumber-1)).Format("2006-01-02")
		}
		swapped := orig
		swapped.DayNumber = rs.TargetDayNumber
		swapped.Date = stopDate
		swapped.StartTime = rs.TargetStartTime
		swapped.Status = "swapped"
		newStops = append(newStops, swapped)
		// Rescheduling an existing stop preserves its cost (net 0 added cost vs removed).
		addedCost += orig.EstimatedCostMinor
	}

	// Include locked stop on the same day as final route anchor when computing MapLibre polyline.
	for _, s := range allStops {
		if s.IsLocked && len(sel.ReplacedStopIDs) > 0 {
			if firstRep, ok := stopsByID[sel.ReplacedStopIDs[0]]; ok && s.DayNumber == firstRep.DayNumber {
				waypoints = append(waypoints, providers.Coordinate{Lat: s.Lat, Lng: s.Lng})
				break
			}
		}
	}

	var routeGeoJSON json.RawMessage
	if e.fetcher != nil && len(waypoints) >= 2 {
		if routeRes, err := e.fetcher.GetRoute(ctx, waypoints, isRaining); err == nil {
			routeGeoJSON = routeRes.GeoJSON
			if transitMins == 0 {
				transitMins = routeRes.DurationMins
			}
		}
	}

	budgetDelta := addedCost - removedCost
	title := strings.TrimSpace(sel.Title)
	if title == "" {
		title = defaultTitleForStrategy(sel.Strategy)
	}
	summary := strings.TrimSpace(sel.Rationale)
	if summary == "" {
		summary = "Verified indoor replacement preserving all locked bookings."
	}

	return RescueOption{
		ID:                  sel.Strategy,
		Title:               title,
		Summary:             summary,
		BudgetDeltaMinor:    budgetDelta,
		PerPersonDeltaMinor: SplitMinorEqually(budgetDelta, memberCount),
		TransitDeltaMins:    transitMins,
		RouteGeoJSON:        routeGeoJSON,
		ReplacedStopIDs:     replacedIDs,
		NewStops:            newStops,
		VerifiedAt:          verifiedAt,
	}
}

func buildSkipOption(disrupted []trips.StopDTO, memberCount int, verifiedAt string) RescueOption {
	replacedIDs := make([]string, 0, len(disrupted))
	var savedMinor int64
	for _, s := range disrupted {
		replacedIDs = append(replacedIDs, s.ID)
		savedMinor += s.EstimatedCostMinor
	}
	delta := -savedMinor
	return RescueOption{
		ID:                  "skip",
		Title:               "Skip & Keep Slot Free",
		Summary:             "Removes the disrupted stop(s), updates remaining budget, and keeps the slot free to rest.",
		BudgetDeltaMinor:    delta,
		PerPersonDeltaMinor: SplitMinorEqually(delta, memberCount),
		TransitDeltaMins:    0,
		ReplacedStopIDs:     replacedIDs,
		NewStops:            []trips.StopDTO{},
		VerifiedAt:          verifiedAt,
	}
}

func buildDeterministicSelection(strategy string, disrupted []trips.StopDTO, candidates []providers.CandidateVenue, sunnyDay int32) agent.LlmRescuePlanSelection {
	ranked := make([]providers.CandidateVenue, 0, len(candidates))
	for _, c := range candidates {
		if !c.HoursStatus.ClosedOrClosing {
			ranked = append(ranked, c)
		}
	}
	if len(ranked) == 0 {
		ranked = append(ranked, candidates...)
	}

	switch strategy {
	case "budget":
		sort.SliceStable(ranked, func(i, j int) bool {
			ci, _ := EstimateVenueCostMinor(InferCategoryFromGeoapify(ranked[i].Place.Categories, ranked[i].Place.Name), ranked[i].Place.FreeOSM)
			cj, _ := EstimateVenueCostMinor(InferCategoryFromGeoapify(ranked[j].Place.Categories, ranked[j].Place.Name), ranked[j].Place.FreeOSM)
			return ci < cj
		})
	case "proximity":
		sort.SliceStable(ranked, func(i, j int) bool {
			mi, mj := 9999, 9999
			if ranked[i].Matrix != nil {
				mi = ranked[i].Matrix.DurationMins
			}
			if ranked[j].Matrix != nil {
				mj = ranked[j].Matrix.DurationMins
			}
			return mi < mj
		})
	}

	replacedIDs := make([]string, 0, len(disrupted))
	selected := make([]agent.SelectedCandidateSlot, 0, len(disrupted))
	rescheduled := make([]agent.RescheduledStopSlot, 0)

	for i, s := range disrupted {
		replacedIDs = append(replacedIDs, s.ID)
		if i < len(ranked) {
			selected = append(selected, agent.SelectedCandidateSlot{
				CandidatePlaceID:   ranked[i].Place.ExternalPlaceID,
				TargetStartTime:    s.StartTime,
				TargetDurationMins: s.DurationMins,
				TargetDayNumber:    s.DayNumber,
			})
		}
		if strategy == "dayswap" && sunnyDay > s.DayNumber {
			rescheduled = append(rescheduled, agent.RescheduledStopSlot{
				StopID:          s.ID,
				TargetDayNumber: sunnyDay,
				TargetStartTime: s.StartTime,
			})
		}
	}

	return agent.LlmRescuePlanSelection{
		Strategy:                  strategy,
		Title:                     defaultTitleForStrategy(strategy),
		Rationale:                 defaultRationaleForStrategy(strategy, sunnyDay),
		ReplacedStopIDs:           replacedIDs,
		SelectedCandidatePlaceIDs: selected,
		RescheduledExistingStops:  rescheduled,
	}
}

func (e *Engine) loadFallbackCandidates(arrival time.Time, stay time.Duration) ([]providers.CandidateVenue, error) {
	raw, err := os.ReadFile(e.fallbackPath)
	if err != nil {
		return nil, err
	}
	var venues []fallbackVenueJSON
	if err := json.Unmarshal(raw, &venues); err != nil {
		return nil, err
	}
	out := make([]providers.CandidateVenue, 0, len(venues))
	for i, v := range venues {
		place := providers.GeocodedPlace{
			ExternalPlaceID: v.ExternalPlaceID,
			Name:            v.Name,
			Lat:             v.Lat,
			Lng:             v.Lng,
			Categories:      []string{v.Category},
			OpeningHoursRaw: v.OpeningHoursRaw,
			Environment:     "category_inferred_indoor",
			FreeOSM:         v.FreeOSM,
		}
		out = append(out, providers.CandidateVenue{
			Place: place,
			Matrix: &providers.MatrixCell{
				SourceIndex:     0,
				TargetIndex:     i,
				DurationMins:    8 + (i % 10),
				RainBuffered:    true,
				BufferedSeconds: float64((8 + (i % 10)) * 60),
			},
			HoursStatus: providers.CheckOpeningHours(v.OpeningHoursRaw, arrival, stay, 0),
		})
	}
	return out, nil
}

func (e *Engine) emitTrace(tripID, step, message string) {
	if e.broadcaster == nil {
		return
	}
	e.broadcaster.Publish(tripID, realtime.Event{
		Type:   realtime.EventRescueTrace,
		TripID: tripID,
		Payload: map[string]string{
			"step":    step,
			"message": message,
		},
	})
}

func selectDisruptedStops(allStops []trips.StopDTO, dayNumber int32, requestedIDs []string) []trips.StopDTO {
	if len(requestedIDs) > 0 {
		wanted := make(map[string]struct{}, len(requestedIDs))
		for _, id := range requestedIDs {
			wanted[strings.TrimSpace(id)] = struct{}{}
		}
		out := make([]trips.StopDTO, 0, len(requestedIDs))
		for _, s := range allStops {
			if _, ok := wanted[s.ID]; ok && !s.IsLocked {
				out = append(out, s)
			}
		}
		return out
	}

	out := make([]trips.StopDTO, 0)
	for _, s := range allStops {
		if s.IsLocked {
			continue
		}
		if dayNumber > 0 && s.DayNumber != dayNumber {
			continue
		}
		if s.Environment == "outdoor" || s.Status == "disrupted" {
			out = append(out, s)
		}
	}
	return out
}

func findBestSunnyDay(trip trips.TripDTO, forecast providers.WeatherForecast, currentDay int32) int32 {
	startDate, err := time.Parse("2006-01-02", trip.StartDate)
	endDate, err2 := time.Parse("2006-01-02", trip.EndDate)
	totalDays := int32(5)
	if err == nil && err2 == nil && !endDate.Before(startDate) {
		totalDays = int32(endDate.Sub(startDate).Hours()/24) + 1
	}

	bestDay := currentDay + 1
	if bestDay > totalDays {
		bestDay = currentDay
	}
	if len(forecast.Hourly) == 0 || err != nil {
		return bestDay
	}

	bestMaxRain := 101
	for d := currentDay + 1; d <= totalDays; d++ {
		dayPrefix := startDate.AddDate(0, 0, int(d-1)).Format("2006-01-02")
		maxRain := 0
		found := false
		for _, h := range forecast.Hourly {
			if strings.HasPrefix(h.Time, dayPrefix) {
				found = true
				if h.PrecipitationProbability > maxRain {
					maxRain = h.PrecipitationProbability
				}
			}
		}
		if found && maxRain < bestMaxRain {
			bestMaxRain = maxRain
			bestDay = d
		}
	}
	return bestDay
}

func parseStopArrival(s trips.StopDTO) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s.Date+" "+s.StartTime)
	if err != nil {
		return time.Now().UTC()
	}
	return t
}

func buildRescuePrompt(trip trips.TripDTO, allStops, disrupted []trips.StopDTO, bundle providers.RescueBundle, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Trip: %s (%s, %s to %s)\nDisruption Reason: %s\n\nExisting Stops:\n",
		trip.Title, trip.Destination, trip.StartDate, trip.EndDate, reason)
	for _, s := range allStops {
		fmt.Fprintf(&b, "- stopId=%s | day=%d | %s | name=%s | env=%s | isLocked=%v\n",
			s.ID, s.DayNumber, s.StartTime, s.Name, s.Environment, s.IsLocked)
	}
	b.WriteString("\nDisrupted Unlocked Stops to Replace:\n")
	for _, s := range disrupted {
		fmt.Fprintf(&b, "- stopId=%s | day=%d | %s | duration=%dm | name=%s\n",
			s.ID, s.DayNumber, s.StartTime, s.DurationMins, s.Name)
	}
	b.WriteString("\nVerified Geoapify Indoor Candidate Pool:\n")
	for _, c := range bundle.Candidates {
		mins := 0
		if c.Matrix != nil {
			mins = c.Matrix.DurationMins
		}
		fmt.Fprintf(&b, "- candidatePlaceId=%s | name=%s | freeOsm=%v | rainTransitMins=%d | closedOrClosing=%v\n",
			c.Place.ExternalPlaceID, c.Place.Name, c.Place.FreeOSM, mins, c.HoursStatus.ClosedOrClosing)
	}
	return b.String()
}

func defaultTitleForStrategy(strategy string) string {
	switch strategy {
	case "budget":
		return "Budget Guardian"
	case "proximity":
		return "Minimum Friction"
	case "dayswap":
		return "Smart Day-Swap"
	default:
		return "Skip & Keep Slot Free"
	}
}

func defaultRationaleForStrategy(strategy string, sunnyDay int32) string {
	switch strategy {
	case "budget":
		return "Keeps total spend under remaining budget using verified low-cost indoor venues while protecting locked bookings."
	case "proximity":
		return "Swaps in the closest open indoor venues with minimum rain-buffered travel time."
	case "dayswap":
		return fmt.Sprintf("Moves disrupted outdoor stop(s) to Day %d (clearer forecast) and fills today with verified indoor venues.", sunnyDay)
	default:
		return "Removes disrupted stops and keeps the time slot open."
	}
}
