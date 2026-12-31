package sentinel

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
)

const (
	rainProbNoGoThreshold    = 60
	rainProbCautionThreshold = 40
	rainMMNoGoThreshold      = 5.0
	rainMMCautionThreshold   = 1.5
	heatNoGoThresholdC       = 38.0
	heatCautionThresholdC    = 35.0
	defaultBaseTransitMins   = 20
)

// IsIndoorEnvironment returns true when a stop is classified as enclosed/indoor.
func IsIndoorEnvironment(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "category_inferred_indoor", "indoor":
		return true
	default:
		return false
	}
}

// DefaultThresholds returns TripMate's baseline Go/No-Go weather and transit thresholds.
func DefaultThresholds() Thresholds {
	return Thresholds{
		RainProbNoGo:    rainProbNoGoThreshold,
		RainProbCaution: rainProbCautionThreshold,
		RainMMNoGo:      rainMMNoGoThreshold,
		RainMMCaution:   rainMMCautionThreshold,
		HeatNoGoC:       heatNoGoThresholdC,
		HeatCautionC:    heatCautionThresholdC,
		BaseTransitMins: defaultBaseTransitMins,
	}
}

// ResolveThresholds applies optional user overrides from CheckRequest onto DefaultThresholds.
func ResolveThresholds(req CheckRequest) Thresholds {
	t := DefaultThresholds()
	if req.RainProbThreshold != nil && *req.RainProbThreshold > 0 && *req.RainProbThreshold <= 100 {
		t.RainProbNoGo = *req.RainProbThreshold
		if t.RainProbCaution >= t.RainProbNoGo {
			t.RainProbCaution = max(1, t.RainProbNoGo-15)
		}
	}
	if req.HeatThresholdC != nil && *req.HeatThresholdC >= 20 && *req.HeatThresholdC <= 55 {
		t.HeatNoGoC = *req.HeatThresholdC
		if t.HeatCautionC >= t.HeatNoGoC {
			t.HeatCautionC = t.HeatNoGoC - 3.0
		}
	}
	if req.BaseTransitMins != nil && *req.BaseTransitMins > 0 && *req.BaseTransitMins <= 180 {
		t.BaseTransitMins = *req.BaseTransitMins
	}
	return t
}

// EvaluateWeather scores a stop as GO, CAUTION, or NO_GO using default thresholds.
func EvaluateWeather(stop trips.StopDTO, hourly *providers.HourlyForecast, simulateRain bool) (StopStatus, string, providers.HourlyForecast) {
	return EvaluateWeatherWithThresholds(stop, hourly, simulateRain, DefaultThresholds())
}

// EvaluateWeatherWithThresholds scores a stop using configurable Thresholds and indoor immunity.
func EvaluateWeatherWithThresholds(stop trips.StopDTO, hourly *providers.HourlyForecast, simulateRain bool, t Thresholds) (StopStatus, string, providers.HourlyForecast) {
	var used providers.HourlyForecast
	if simulateRain {
		used = providers.HourlyForecast{
			Time:                     stop.Date + "T" + hourPrefix(stop.StartTime) + ":00",
			PrecipitationProbability: 92,
			PrecipitationMM:          14.5,
			TemperatureC:             27.0,
		}
	} else if hourly != nil {
		used = *hourly
	}

	if IsIndoorEnvironment(stop.Environment) {
		return StatusGo, "indoor venue protected from weather", used
	}

	if !simulateRain && hourly == nil {
		return StatusGo, "no forecast available for slot", used
	}

	if used.PrecipitationProbability > t.RainProbNoGo {
		return StatusNoGo, fmt.Sprintf("heavy rain probability (%d%% > %d%%)", used.PrecipitationProbability, t.RainProbNoGo), used
	}
	if used.PrecipitationMM >= t.RainMMNoGo {
		return StatusNoGo, fmt.Sprintf("heavy precipitation (%.1f mm/h)", used.PrecipitationMM), used
	}
	if used.TemperatureC > t.HeatNoGoC {
		return StatusNoGo, fmt.Sprintf("extreme heat (%.1f°C > %.0f°C)", used.TemperatureC, t.HeatNoGoC), used
	}

	if used.PrecipitationProbability >= t.RainProbCaution {
		return StatusCaution, fmt.Sprintf("moderate rain risk (%d%%)", used.PrecipitationProbability), used
	}
	if used.PrecipitationMM >= t.RainMMCaution {
		return StatusCaution, fmt.Sprintf("light-to-moderate rain (%.1f mm/h)", used.PrecipitationMM), used
	}
	if used.TemperatureC >= t.HeatCautionC {
		return StatusCaution, fmt.Sprintf("high heat advisory (%.1f°C)", used.TemperatureC), used
	}

	return StatusGo, "clear weather conditions", used
}

// EvaluateClosingWatchdog checks a stop's opening_hours_raw via openhours/v2 against scheduled arrival
// plus 1.35x rain-buffer transit spillover and planned stay duration.
func EvaluateClosingWatchdog(stop trips.StopDTO, baseTransitMins int, isRaining bool) providers.HoursStatus {
	raw := ""
	if stop.OpeningHoursRaw != nil {
		raw = *stop.OpeningHoursRaw
	}
	arrival := parseStopDateTime(stop.Date, stop.StartTime)
	stay := time.Duration(stop.DurationMins) * time.Minute
	if stay <= 0 {
		stay = 90 * time.Minute
	}

	var travelDelay time.Duration
	if isRaining {
		if baseTransitMins <= 0 {
			baseTransitMins = defaultBaseTransitMins
		}
		spilloverMins := int(math.Round(float64(baseTransitMins) * (providers.RainBufferMultiplier - 1.0)))
		if spilloverMins < 1 {
			spilloverMins = 1
		}
		travelDelay = time.Duration(spilloverMins) * time.Minute
	}

	return providers.CheckOpeningHours(raw, arrival, stay, travelDelay)
}

// EvaluateStop runs both weather Go/No-Go and venue closing watchdog checks for a stop.
func EvaluateStop(stop trips.StopDTO, forecast providers.WeatherForecast, baseTransitMins int, simulateRain bool) StopEvaluation {
	t := DefaultThresholds()
	if baseTransitMins > 0 {
		t.BaseTransitMins = baseTransitMins
	}
	return EvaluateStopWithThresholds(stop, forecast, t, simulateRain)
}

// EvaluateStopWithThresholds runs weather Go/No-Go and closing watchdog using custom Thresholds.
func EvaluateStopWithThresholds(stop trips.StopDTO, forecast providers.WeatherForecast, t Thresholds, simulateRain bool) StopEvaluation {
	hourly := matchHourlyForecast(forecast, stop.Date, stop.StartTime)
	wStatus, wReason, used := EvaluateWeatherWithThresholds(stop, hourly, simulateRain, t)

	isRaining := simulateRain ||
		used.PrecipitationProbability > t.RainProbNoGo ||
		used.PrecipitationMM >= t.RainMMCaution
	hours := EvaluateClosingWatchdog(stop, t.BaseTransitMins, isRaining)

	overall := wStatus
	reasons := make([]string, 0, 2)
	if wStatus != StatusGo {
		reasons = append(reasons, wReason)
	}
	if hours.ClosedOrClosing {
		overall = StatusNoGo
		reasons = append(reasons, "venue closing conflict: "+hours.Reason)
	}
	if len(reasons) == 0 {
		reasons = append(reasons, wReason)
	}

	return StopEvaluation{
		StopID:                   stop.ID,
		StopName:                 stop.Name,
		DayNumber:                stop.DayNumber,
		Environment:              stop.Environment,
		IsLocked:                 stop.IsLocked,
		Status:                   overall,
		WeatherStatus:            wStatus,
		WeatherReason:            wReason,
		PrecipitationProbability: used.PrecipitationProbability,
		PrecipitationMM:          used.PrecipitationMM,
		TemperatureC:             used.TemperatureC,
		HoursStatus:              hours,
		ClosingConflict:          hours.ClosedOrClosing,
		Reasons:                  reasons,
	}
}

func matchHourlyForecast(forecast providers.WeatherForecast, dateStr, startTime string) *providers.HourlyForecast {
	if len(forecast.Hourly) == 0 || strings.TrimSpace(dateStr) == "" {
		return nil
	}
	targetPrefix := strings.TrimSpace(dateStr) + "T" + hourPrefix(startTime)
	for i := range forecast.Hourly {
		if strings.HasPrefix(forecast.Hourly[i].Time, targetPrefix) {
			return &forecast.Hourly[i]
		}
	}
	// Fallback to any entry on the same date.
	dayPrefix := strings.TrimSpace(dateStr) + "T"
	for i := range forecast.Hourly {
		if strings.HasPrefix(forecast.Hourly[i].Time, dayPrefix) {
			return &forecast.Hourly[i]
		}
	}
	return nil
}

func hourPrefix(startTime string) string {
	trimmed := strings.TrimSpace(startTime)
	if len(trimmed) >= 2 {
		return trimmed[:2]
	}
	return "09"
}

func parseStopDateTime(dateStr, startTime string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", strings.TrimSpace(dateStr)+" "+strings.TrimSpace(startTime))
	if err != nil {
		return time.Now().UTC()
	}
	return t
}
