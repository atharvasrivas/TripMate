package rescue

import (
	"errors"
	"fmt"
	"strings"

	"github.com/atharvasrivas/tripmate/backend/internal/agent"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
)

var (
	// ErrLockedStopViolation indicates a plan attempted to modify, cancel, or move a locked booking.
	ErrLockedStopViolation = errors.New("locked stop violation")
	// ErrUnverifiedPlaceID indicates a plan referenced a candidatePlaceId not in the verified Geoapify pool.
	ErrUnverifiedPlaceID = errors.New("unverified candidate place id")
	// ErrUnknownStopID indicates a plan referenced a stopId that does not exist in the trip.
	ErrUnknownStopID = errors.New("unknown stop id")
)

// ValidateSelection programmatically enforces TripMate's non-negotiable invariants on any LLM rescue selection.
func ValidateSelection(
	sel agent.LlmRescuePlanSelection,
	existingStops []trips.StopDTO,
	candidatePool map[string]providers.CandidateVenue,
) error {
	stopsByID := make(map[string]trips.StopDTO, len(existingStops))
	for _, s := range existingStops {
		stopsByID[s.ID] = s
	}

	switch sel.Strategy {
	case "budget", "proximity", "dayswap":
	default:
		return fmt.Errorf("invalid rescue strategy %q", sel.Strategy)
	}

	// 1. Every replacedStopId must exist in the trip and MUST NOT be locked.
	for _, rawID := range sel.ReplacedStopIDs {
		id := strings.TrimSpace(rawID)
		stop, exists := stopsByID[id]
		if !exists {
			return fmt.Errorf("%w: replacedStopId %q", ErrUnknownStopID, id)
		}
		if stop.IsLocked {
			return fmt.Errorf("%w: cannot replace locked stop %q (%s)", ErrLockedStopViolation, stop.Name, stop.ID)
		}
	}

	// 2. Every selectedCandidatePlaceId must exist in the verified candidate pool.
	for _, slot := range sel.SelectedCandidatePlaceIDs {
		cid := strings.TrimSpace(slot.CandidatePlaceID)
		if _, ok := candidatePool[cid]; !ok {
			return fmt.Errorf("%w: %q", ErrUnverifiedPlaceID, cid)
		}
		if slot.TargetDayNumber < 1 {
			return fmt.Errorf("invalid targetDayNumber %d for candidate %q", slot.TargetDayNumber, cid)
		}
	}

	// 3. Every rescheduledExistingStop (Option C Day-Swap) must exist and MUST NOT be locked.
	for _, rs := range sel.RescheduledExistingStops {
		sid := strings.TrimSpace(rs.StopID)
		stop, exists := stopsByID[sid]
		if !exists {
			return fmt.Errorf("%w: rescheduled stopId %q", ErrUnknownStopID, sid)
		}
		if stop.IsLocked {
			return fmt.Errorf("%w: cannot reschedule locked stop %q (%s)", ErrLockedStopViolation, stop.Name, stop.ID)
		}
		if rs.TargetDayNumber < 1 {
			return fmt.Errorf("invalid targetDayNumber %d for stop %q", rs.TargetDayNumber, sid)
		}
	}

	return nil
}

// ValidateApplyOption verifies an option submitted to /rescue/apply never touches a locked stop.
func ValidateApplyOption(opt RescueOption, existingStops []trips.StopDTO) error {
	stopsByID := make(map[string]trips.StopDTO, len(existingStops))
	for _, s := range existingStops {
		stopsByID[s.ID] = s
	}
	for _, id := range opt.ReplacedStopIDs {
		stop, exists := stopsByID[strings.TrimSpace(id)]
		if !exists {
			return fmt.Errorf("%w: %q", ErrUnknownStopID, id)
		}
		if stop.IsLocked {
			return fmt.Errorf("%w: cannot touch locked stop %q (%s)", ErrLockedStopViolation, stop.Name, stop.ID)
		}
	}
	return nil
}
