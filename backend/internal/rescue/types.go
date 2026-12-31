package rescue

import (
	"encoding/json"

	"github.com/atharvasrivas/tripmate/backend/internal/trips"
)

// RescueRequest is the payload for POST /api/trips/{tripId}/rescue.
type RescueRequest struct {
	DayNumber        int32    `json:"dayNumber"`
	DisruptedStopIDs []string `json:"disruptedStopIds,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	IsRaining        *bool    `json:"isRaining,omitempty"`
	MemberCount      int      `json:"memberCount,omitempty"`
}

// RescueOption mirrors the RescueOption schema in docs/blueprint.md.
type RescueOption struct {
	ID                  string          `json:"id"` // "budget" | "proximity" | "dayswap" | "skip"
	Title               string          `json:"title"`
	Summary             string          `json:"summary"`
	BudgetDeltaMinor    int64           `json:"budgetDeltaMinor"`
	PerPersonDeltaMinor []int64         `json:"perPersonDeltaMinor"`
	TransitDeltaMins    int             `json:"transitDeltaMins"`
	RouteGeoJSON        json.RawMessage `json:"routeGeoJson,omitempty"`
	ReplacedStopIDs     []string        `json:"replacedStopIds"`
	NewStops            []trips.StopDTO `json:"newStops"`
	VerifiedAt          string          `json:"verifiedAt"`
}

// RescueResponse is returned by POST /api/trips/{tripId}/rescue.
type RescueResponse struct {
	TripID       string         `json:"tripId"`
	FallbackUsed bool           `json:"fallbackUsed"`
	Options      []RescueOption `json:"options"`
	VerifiedAt   string         `json:"verifiedAt"`
}

// ApplyRescueRequest is the payload for POST /api/trips/{tripId}/rescue/apply.
type ApplyRescueRequest struct {
	Option RescueOption `json:"option"`
}

// ApplyRescueResponse is returned by POST /api/trips/{tripId}/rescue/apply.
type ApplyRescueResponse struct {
	TripID      string          `json:"tripId"`
	OptionID    string          `json:"optionId"`
	AppliedAt   string          `json:"appliedAt"`
	UpdatedList []trips.StopDTO `json:"stops"`
}
