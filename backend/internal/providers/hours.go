package providers

import (
	"fmt"
	"strings"
	"time"

	"github.com/chneau/openhours/v2"
)

// HoursStatus describes whether a venue is open at the buffered arrival time and for the planned stay.
type HoursStatus struct {
	Raw                   string     `json:"raw"`
	Parsed                bool       `json:"parsed"`
	EffectiveArrival      time.Time  `json:"effective_arrival"`
	IsOpenAtArrival       bool       `json:"is_open_at_arrival"`
	ClosesBeforeDeparture bool       `json:"closes_before_departure"`
	ClosedOrClosing       bool       `json:"closed_or_closing"`
	ShiftEnd              *time.Time `json:"shift_end,omitempty"`
	Reason                string     `json:"reason"`
}

// CheckOpeningHours evaluates an OSM opening_hours expression against scheduledArrival plus any travelDelay
// (such as 1.35x rain-buffer spillover) and planned stayDuration.
func CheckOpeningHours(raw string, scheduledArrival time.Time, stayDuration, travelDelay time.Duration) HoursStatus {
	effectiveArrival := scheduledArrival.Add(travelDelay)
	trimmed := strings.TrimSpace(raw)
	status := HoursStatus{
		Raw:              trimmed,
		EffectiveArrival: effectiveArrival,
	}

	if trimmed == "" {
		status.Reason = "no opening_hours metadata"
		return status
	}

	if strings.EqualFold(trimmed, "off") || strings.EqualFold(trimmed, "closed") {
		status.Parsed = true
		status.ClosedOrClosing = true
		status.Reason = "venue is closed"
		return status
	}

	oh := openhours.Parse(trimmed)
	if oh == nil || len(oh.Windows()) == 0 {
		status.Reason = "unrecognized opening_hours format"
		return status
	}

	status.Parsed = true
	status.IsOpenAtArrival = oh.IsOpen(effectiveArrival)
	if !status.IsOpenAtArrival {
		status.ClosedOrClosing = true
		status.Reason = fmt.Sprintf("closed at arrival (%s)", effectiveArrival.Format("15:04"))
		return status
	}

	shiftEnd := oh.GetCurrentShiftEnd(effectiveArrival)
	status.ShiftEnd = shiftEnd
	if shiftEnd != nil && stayDuration > 0 {
		departure := effectiveArrival.Add(stayDuration)
		if departure.After(*shiftEnd) {
			status.ClosesBeforeDeparture = true
			status.ClosedOrClosing = true
			status.Reason = fmt.Sprintf("closes at %s before departure at %s", shiftEnd.Format("15:04"), departure.Format("15:04"))
			return status
		}
	}

	status.Reason = "open"
	return status
}
