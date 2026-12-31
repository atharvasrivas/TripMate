package sentinel

import (
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/rescue"
)

// StopStatus classifies a stop's operational readiness under weather and opening-hours checks.
type StopStatus string

const (
	StatusGo      StopStatus = "GO"
	StatusCaution StopStatus = "CAUTION"
	StatusNoGo    StopStatus = "NO_GO"
)

// StopEvaluation captures both weather Go/No-Go and venue closing watchdog results for one stop.
type StopEvaluation struct {
	StopID                   string                `json:"stopId"`
	StopName                 string                `json:"stopName"`
	DayNumber                int32                 `json:"dayNumber"`
	Environment              string                `json:"environment"`
	IsLocked                 bool                  `json:"isLocked"`
	Status                   StopStatus            `json:"status"`
	WeatherStatus            StopStatus            `json:"weatherStatus"`
	WeatherReason            string                `json:"weatherReason"`
	PrecipitationProbability int                   `json:"precipitationProbability"`
	PrecipitationMM          float64               `json:"precipitationMm"`
	TemperatureC             float64               `json:"temperatureC"`
	HoursStatus              providers.HoursStatus `json:"hoursStatus"`
	ClosingConflict          bool                  `json:"closingConflict"`
	Reasons                  []string              `json:"reasons"`
}

// CheckRequest is the JSON body for POST /api/trips/{tripId}/sentinel/check.
type CheckRequest struct {
	DayNumber    int32  `json:"dayNumber,omitempty"`
	SimulateRain bool   `json:"simulateRain,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// CheckResult is returned by Sentinel.CheckTrip and POST /api/trips/{tripId}/sentinel/check.
type CheckResult struct {
	TripID            string                 `json:"tripId"`
	CheckedAt         string                 `json:"checkedAt"`
	OverallStatus     StopStatus             `json:"overallStatus"`
	SimulatedRain     bool                   `json:"simulatedRain"`
	Evaluations       []StopEvaluation       `json:"evaluations"`
	NoGoStopIDs       []string               `json:"noGoStopIds"`
	PrecomputedRescue *rescue.RescueResponse `json:"precomputedRescue,omitempty"`
	AlertBroadcast    bool                   `json:"alertBroadcast"`
}

// AlertPayload is broadcast over SSE as EventSentinelAlert when any stop hits NO_GO.
type AlertPayload struct {
	TripID            string                 `json:"tripId"`
	Severity          StopStatus             `json:"severity"`
	Summary           string                 `json:"summary"`
	DisruptedStopIDs  []string               `json:"disruptedStopIds"`
	Evaluations       []StopEvaluation       `json:"evaluations"`
	PrecomputedRescue *rescue.RescueResponse `json:"precomputedRescue,omitempty"`
	CheckedAt         string                 `json:"checkedAt"`
}
