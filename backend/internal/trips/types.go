package trips

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

var (
	// ErrNotFound indicates the requested trip or stop does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict indicates a uniqueness or state conflict.
	ErrConflict = errors.New("conflict")
	// ErrInvalidInput indicates a client-side validation failure.
	ErrInvalidInput = errors.New("invalid input")
)

var (
	validCategories = map[string]struct{}{
		"sightseeing": {},
		"food":        {},
		"hotel":       {},
		"activity":    {},
		"transit":     {},
	}
	validEnvironments = map[string]struct{}{
		"outdoor":                  {},
		"category_inferred_indoor": {},
	}
	validCostSources = map[string]struct{}{
		"user":                    {},
		"estimated_category_cost": {},
		"free_osm":                {},
	}
	validStatuses = map[string]struct{}{
		"ok":        {},
		"disrupted": {},
		"cancelled": {},
		"swapped":   {},
	}
)

// TripDTO is the camelCase JSON representation of a trip.
type TripDTO struct {
	ID               string `json:"id"`
	OwnerUserID      string `json:"ownerUserId"`
	Title            string `json:"title"`
	Destination      string `json:"destination"`
	Timezone         string `json:"timezone"`
	StartDate        string `json:"startDate"`
	EndDate          string `json:"endDate"`
	Currency         string `json:"currency"`
	TotalBudgetMinor int64  `json:"totalBudgetMinor"`
	InviteCode       string `json:"inviteCode"`
	CreatedAt        string `json:"createdAt"`
	UpdatedAt        string `json:"updatedAt"`
}

// TripDetailDTO returns a trip along with its deterministically ordered stops.
type TripDetailDTO struct {
	TripDTO
	Stops []StopDTO `json:"stops"`
}

// StopDTO mirrors the Stop schema in docs/blueprint.md.
type StopDTO struct {
	ID                  string  `json:"id"`
	TripID              string  `json:"tripId"`
	DayNumber           int32   `json:"dayNumber"`
	Date                string  `json:"date"`
	OrderIndex          int32   `json:"orderIndex"`
	ExternalPlaceID     *string `json:"externalPlaceId,omitempty"`
	Name                string  `json:"name"`
	Lat                 float64 `json:"lat"`
	Lng                 float64 `json:"lng"`
	StartTime           string  `json:"startTime"`
	DurationMins        int32   `json:"durationMins"`
	Category            string  `json:"category"`
	Environment         string  `json:"environment"`
	OpeningHoursRaw     *string `json:"openingHoursRaw,omitempty"`
	IsLocked            bool    `json:"isLocked"`
	Currency            string  `json:"currency"`
	CostSource          string  `json:"costSource"`
	EstimatedCostMinor  int64   `json:"estimatedCostMinor"`
	ActualCostMinor     *int64  `json:"actualCostMinor,omitempty"`
	RefundedAmountMinor *int64  `json:"refundedAmountMinor,omitempty"`
	Status              string  `json:"status"`
	DisruptionReason    *string `json:"disruptionReason,omitempty"`
}

// CreateTripRequest defines the payload for POST /api/trips.
type CreateTripRequest struct {
	Title            string `json:"title"`
	Destination      string `json:"destination"`
	Timezone         string `json:"timezone"`
	StartDate        string `json:"startDate"`
	EndDate          string `json:"endDate"`
	Currency         string `json:"currency"`
	TotalBudgetMinor int64  `json:"totalBudgetMinor"`
}

// UpdateTripRequest defines the partial payload for PATCH /api/trips/{tripId}.
type UpdateTripRequest struct {
	Title            *string `json:"title"`
	Destination      *string `json:"destination"`
	Timezone         *string `json:"timezone"`
	StartDate        *string `json:"startDate"`
	EndDate          *string `json:"endDate"`
	Currency         *string `json:"currency"`
	TotalBudgetMinor *int64  `json:"totalBudgetMinor"`
}

// CreateStopRequest defines the payload for POST /api/trips/{tripId}/stops.
type CreateStopRequest struct {
	DayNumber           int32   `json:"dayNumber"`
	Date                string  `json:"date"`
	OrderIndex          *int32  `json:"orderIndex"`
	ExternalPlaceID     *string `json:"externalPlaceId"`
	Name                string  `json:"name"`
	Lat                 float64 `json:"lat"`
	Lng                 float64 `json:"lng"`
	StartTime           string  `json:"startTime"`
	DurationMins        int32   `json:"durationMins"`
	Category            string  `json:"category"`
	Environment         string  `json:"environment"`
	OpeningHoursRaw     *string `json:"openingHoursRaw"`
	IsLocked            *bool   `json:"isLocked"`
	Currency            string  `json:"currency"`
	CostSource          string  `json:"costSource"`
	EstimatedCostMinor  int64   `json:"estimatedCostMinor"`
	ActualCostMinor     *int64  `json:"actualCostMinor"`
	RefundedAmountMinor *int64  `json:"refundedAmountMinor"`
	Status              string  `json:"status"`
	DisruptionReason    *string `json:"disruptionReason"`
}

// UpdateStopRequest defines the partial payload for PATCH /api/trips/{tripId}/stops/{stopId}.
type UpdateStopRequest struct {
	DayNumber           *int32   `json:"dayNumber"`
	Date                *string  `json:"date"`
	OrderIndex          *int32   `json:"orderIndex"`
	ExternalPlaceID     *string  `json:"externalPlaceId"`
	Name                *string  `json:"name"`
	Lat                 *float64 `json:"lat"`
	Lng                 *float64 `json:"lng"`
	StartTime           *string  `json:"startTime"`
	DurationMins        *int32   `json:"durationMins"`
	Category            *string  `json:"category"`
	Environment         *string  `json:"environment"`
	OpeningHoursRaw     *string  `json:"openingHoursRaw"`
	IsLocked            *bool    `json:"isLocked"`
	Currency            *string  `json:"currency"`
	CostSource          *string  `json:"costSource"`
	EstimatedCostMinor  *int64   `json:"estimatedCostMinor"`
	ActualCostMinor     *int64   `json:"actualCostMinor"`
	RefundedAmountMinor *int64   `json:"refundedAmountMinor"`
	Status              *string  `json:"status"`
	DisruptionReason    *string  `json:"disruptionReason"`
}

// ReorderStopItem represents a single stop position update.
type ReorderStopItem struct {
	StopID     string  `json:"stopId"`
	DayNumber  int32   `json:"dayNumber"`
	OrderIndex int32   `json:"orderIndex"`
	Date       *string `json:"date,omitempty"`
}

// ReorderStopsRequest defines the payload for PATCH /api/trips/{tripId}/stops/reorder.
type ReorderStopsRequest struct {
	Stops []ReorderStopItem `json:"stops"`
}

// LockStopRequest defines the payload for PATCH /api/trips/{tripId}/stops/{stopId}/lock.
type LockStopRequest struct {
	IsLocked *bool `json:"isLocked"`
}

// CreateTripParams are validated parameters passed to Store.CreateTrip.
type CreateTripParams struct {
	OwnerUserID      string
	OwnerDisplayName string
	Title            string
	Destination      string
	Timezone         string
	StartDate        string
	EndDate          string
	Currency         string
	TotalBudgetMinor int64
}

// UpdateTripParams are validated parameters passed to Store.UpdateTrip.
type UpdateTripParams struct {
	TripID           string
	Title            string
	Destination      string
	Timezone         string
	StartDate        string
	EndDate          string
	Currency         string
	TotalBudgetMinor int64
}

// CreateStopParams are validated parameters passed to Store.CreateStop.
type CreateStopParams struct {
	TripID              string
	DayNumber           int32
	Date                string
	OrderIndex          *int32
	ExternalPlaceID     *string
	Name                string
	Lat                 float64
	Lng                 float64
	StartTime           string
	DurationMins        int32
	Category            string
	Environment         string
	OpeningHoursRaw     *string
	IsLocked            bool
	Currency            string
	CostSource          string
	EstimatedCostMinor  int64
	ActualCostMinor     *int64
	RefundedAmountMinor *int64
	Status              string
	DisruptionReason    *string
}

// UpdateStopParams are validated parameters passed to Store.UpdateStop.
type UpdateStopParams struct {
	TripID              string
	StopID              string
	DayNumber           int32
	Date                string
	OrderIndex          int32
	ExternalPlaceID     *string
	Name                string
	Lat                 float64
	Lng                 float64
	StartTime           string
	DurationMins        int32
	Category            string
	Environment         string
	OpeningHoursRaw     *string
	IsLocked            bool
	Currency            string
	CostSource          string
	EstimatedCostMinor  int64
	ActualCostMinor     *int64
	RefundedAmountMinor *int64
	Status              string
	DisruptionReason    *string
}

// Store abstracts trip and stop persistence for HTTP handlers and unit tests.
type Store interface {
	CreateTrip(ctx context.Context, p CreateTripParams) (TripDTO, error)
	ListTripsByUser(ctx context.Context, userID string) ([]TripDTO, error)
	GetTripByID(ctx context.Context, tripID string) (TripDTO, error)
	UpdateTrip(ctx context.Context, p UpdateTripParams) (TripDTO, error)
	DeleteTrip(ctx context.Context, tripID string) error

	ListStopsByTrip(ctx context.Context, tripID string) ([]StopDTO, error)
	GetStopByID(ctx context.Context, tripID, stopID string) (StopDTO, error)
	CreateStop(ctx context.Context, p CreateStopParams) (StopDTO, error)
	UpdateStop(ctx context.Context, p UpdateStopParams) (StopDTO, error)
	DeleteStop(ctx context.Context, tripID, stopID string) error
	UpdateStopLock(ctx context.Context, tripID, stopID string, isLocked bool) (StopDTO, error)
	ReorderStops(ctx context.Context, tripID string, items []ReorderStopItem) ([]StopDTO, error)
}

func validateCreateTrip(req CreateTripRequest, ownerUserID, ownerDisplayName string) (CreateTripParams, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return CreateTripParams{}, fmt.Errorf("%w: title is required", ErrInvalidInput)
	}
	destination := strings.TrimSpace(req.Destination)
	if destination == "" {
		return CreateTripParams{}, fmt.Errorf("%w: destination is required", ErrInvalidInput)
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return CreateTripParams{}, fmt.Errorf("%w: invalid timezone %q", ErrInvalidInput, tz)
	}
	startDate, endDate, err := validateDateRange(req.StartDate, req.EndDate)
	if err != nil {
		return CreateTripParams{}, err
	}
	currency, err := normalizeCurrency(req.Currency, "INR")
	if err != nil {
		return CreateTripParams{}, err
	}
	if req.TotalBudgetMinor < 0 {
		return CreateTripParams{}, fmt.Errorf("%w: totalBudgetMinor must be non-negative", ErrInvalidInput)
	}

	displayName := strings.TrimSpace(ownerDisplayName)
	if displayName == "" {
		displayName = "Trip Owner"
	}

	return CreateTripParams{
		OwnerUserID:      ownerUserID,
		OwnerDisplayName: displayName,
		Title:            title,
		Destination:      destination,
		Timezone:         tz,
		StartDate:        startDate,
		EndDate:          endDate,
		Currency:         currency,
		TotalBudgetMinor: req.TotalBudgetMinor,
	}, nil
}

func applyTripUpdate(existing TripDTO, req UpdateTripRequest) (UpdateTripParams, error) {
	out := UpdateTripParams{
		TripID:           existing.ID,
		Title:            existing.Title,
		Destination:      existing.Destination,
		Timezone:         existing.Timezone,
		StartDate:        existing.StartDate,
		EndDate:          existing.EndDate,
		Currency:         existing.Currency,
		TotalBudgetMinor: existing.TotalBudgetMinor,
	}

	if req.Title != nil {
		v := strings.TrimSpace(*req.Title)
		if v == "" {
			return UpdateTripParams{}, fmt.Errorf("%w: title cannot be empty", ErrInvalidInput)
		}
		out.Title = v
	}
	if req.Destination != nil {
		v := strings.TrimSpace(*req.Destination)
		if v == "" {
			return UpdateTripParams{}, fmt.Errorf("%w: destination cannot be empty", ErrInvalidInput)
		}
		out.Destination = v
	}
	if req.Timezone != nil {
		v := strings.TrimSpace(*req.Timezone)
		if v == "" {
			return UpdateTripParams{}, fmt.Errorf("%w: timezone cannot be empty", ErrInvalidInput)
		}
		if _, err := time.LoadLocation(v); err != nil {
			return UpdateTripParams{}, fmt.Errorf("%w: invalid timezone %q", ErrInvalidInput, v)
		}
		out.Timezone = v
	}
	if req.StartDate != nil {
		out.StartDate = *req.StartDate
	}
	if req.EndDate != nil {
		out.EndDate = *req.EndDate
	}
	startDate, endDate, err := validateDateRange(out.StartDate, out.EndDate)
	if err != nil {
		return UpdateTripParams{}, err
	}
	out.StartDate = startDate
	out.EndDate = endDate

	if req.Currency != nil {
		curr, err := normalizeCurrency(*req.Currency, "")
		if err != nil {
			return UpdateTripParams{}, err
		}
		out.Currency = curr
	}
	if req.TotalBudgetMinor != nil {
		if *req.TotalBudgetMinor < 0 {
			return UpdateTripParams{}, fmt.Errorf("%w: totalBudgetMinor must be non-negative", ErrInvalidInput)
		}
		out.TotalBudgetMinor = *req.TotalBudgetMinor
	}

	return out, nil
}

func validateCreateStop(tripID, defaultCurrency string, req CreateStopRequest) (CreateStopParams, error) {
	if req.DayNumber < 1 {
		return CreateStopParams{}, fmt.Errorf("%w: dayNumber must be >= 1", ErrInvalidInput)
	}
	dateStr, err := validateISODate("date", req.Date)
	if err != nil {
		return CreateStopParams{}, err
	}
	if req.OrderIndex != nil && *req.OrderIndex < 0 {
		return CreateStopParams{}, fmt.Errorf("%w: orderIndex must be >= 0", ErrInvalidInput)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return CreateStopParams{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if err := validateCoords(req.Lat, req.Lng); err != nil {
		return CreateStopParams{}, err
	}
	startTime, err := validateStartTime(req.StartTime)
	if err != nil {
		return CreateStopParams{}, err
	}
	if req.DurationMins <= 0 {
		return CreateStopParams{}, fmt.Errorf("%w: durationMins must be > 0", ErrInvalidInput)
	}
	category := strings.TrimSpace(req.Category)
	if _, ok := validCategories[category]; !ok {
		return CreateStopParams{}, fmt.Errorf("%w: invalid category %q", ErrInvalidInput, req.Category)
	}
	environment := strings.TrimSpace(req.Environment)
	if _, ok := validEnvironments[environment]; !ok {
		return CreateStopParams{}, fmt.Errorf("%w: invalid environment %q", ErrInvalidInput, req.Environment)
	}
	currency, err := normalizeCurrency(req.Currency, defaultCurrency)
	if err != nil {
		return CreateStopParams{}, err
	}
	costSource := strings.TrimSpace(req.CostSource)
	if costSource == "" {
		costSource = "estimated_category_cost"
	}
	if _, ok := validCostSources[costSource]; !ok {
		return CreateStopParams{}, fmt.Errorf("%w: invalid costSource %q", ErrInvalidInput, req.CostSource)
	}
	if req.EstimatedCostMinor < 0 {
		return CreateStopParams{}, fmt.Errorf("%w: estimatedCostMinor must be non-negative", ErrInvalidInput)
	}
	if req.ActualCostMinor != nil && *req.ActualCostMinor < 0 {
		return CreateStopParams{}, fmt.Errorf("%w: actualCostMinor must be non-negative", ErrInvalidInput)
	}
	if req.RefundedAmountMinor != nil && *req.RefundedAmountMinor < 0 {
		return CreateStopParams{}, fmt.Errorf("%w: refundedAmountMinor must be non-negative", ErrInvalidInput)
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "ok"
	}
	if _, ok := validStatuses[status]; !ok {
		return CreateStopParams{}, fmt.Errorf("%w: invalid status %q", ErrInvalidInput, req.Status)
	}

	isLocked := false
	if req.IsLocked != nil {
		isLocked = *req.IsLocked
	}

	return CreateStopParams{
		TripID:              tripID,
		DayNumber:           req.DayNumber,
		Date:                dateStr,
		OrderIndex:          req.OrderIndex,
		ExternalPlaceID:     trimOptionalString(req.ExternalPlaceID),
		Name:                name,
		Lat:                 req.Lat,
		Lng:                 req.Lng,
		StartTime:           startTime,
		DurationMins:        req.DurationMins,
		Category:            category,
		Environment:         environment,
		OpeningHoursRaw:     trimOptionalString(req.OpeningHoursRaw),
		IsLocked:            isLocked,
		Currency:            currency,
		CostSource:          costSource,
		EstimatedCostMinor:  req.EstimatedCostMinor,
		ActualCostMinor:     req.ActualCostMinor,
		RefundedAmountMinor: req.RefundedAmountMinor,
		Status:              status,
		DisruptionReason:    trimOptionalString(req.DisruptionReason),
	}, nil
}

func applyStopUpdate(existing StopDTO, req UpdateStopRequest) (UpdateStopParams, error) {
	out := UpdateStopParams{
		TripID:              existing.TripID,
		StopID:              existing.ID,
		DayNumber:           existing.DayNumber,
		Date:                existing.Date,
		OrderIndex:          existing.OrderIndex,
		ExternalPlaceID:     existing.ExternalPlaceID,
		Name:                existing.Name,
		Lat:                 existing.Lat,
		Lng:                 existing.Lng,
		StartTime:           existing.StartTime,
		DurationMins:        existing.DurationMins,
		Category:            existing.Category,
		Environment:         existing.Environment,
		OpeningHoursRaw:     existing.OpeningHoursRaw,
		IsLocked:            existing.IsLocked,
		Currency:            existing.Currency,
		CostSource:          existing.CostSource,
		EstimatedCostMinor:  existing.EstimatedCostMinor,
		ActualCostMinor:     existing.ActualCostMinor,
		RefundedAmountMinor: existing.RefundedAmountMinor,
		Status:              existing.Status,
		DisruptionReason:    existing.DisruptionReason,
	}

	if req.DayNumber != nil {
		if *req.DayNumber < 1 {
			return UpdateStopParams{}, fmt.Errorf("%w: dayNumber must be >= 1", ErrInvalidInput)
		}
		out.DayNumber = *req.DayNumber
	}
	if req.Date != nil {
		d, err := validateISODate("date", *req.Date)
		if err != nil {
			return UpdateStopParams{}, err
		}
		out.Date = d
	}
	if req.OrderIndex != nil {
		if *req.OrderIndex < 0 {
			return UpdateStopParams{}, fmt.Errorf("%w: orderIndex must be >= 0", ErrInvalidInput)
		}
		out.OrderIndex = *req.OrderIndex
	}
	if req.ExternalPlaceID != nil {
		out.ExternalPlaceID = trimOptionalString(req.ExternalPlaceID)
	}
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		if v == "" {
			return UpdateStopParams{}, fmt.Errorf("%w: name cannot be empty", ErrInvalidInput)
		}
		out.Name = v
	}
	if req.Lat != nil {
		out.Lat = *req.Lat
	}
	if req.Lng != nil {
		out.Lng = *req.Lng
	}
	if err := validateCoords(out.Lat, out.Lng); err != nil {
		return UpdateStopParams{}, err
	}
	if req.StartTime != nil {
		st, err := validateStartTime(*req.StartTime)
		if err != nil {
			return UpdateStopParams{}, err
		}
		out.StartTime = st
	}
	if req.DurationMins != nil {
		if *req.DurationMins <= 0 {
			return UpdateStopParams{}, fmt.Errorf("%w: durationMins must be > 0", ErrInvalidInput)
		}
		out.DurationMins = *req.DurationMins
	}
	if req.Category != nil {
		v := strings.TrimSpace(*req.Category)
		if _, ok := validCategories[v]; !ok {
			return UpdateStopParams{}, fmt.Errorf("%w: invalid category %q", ErrInvalidInput, *req.Category)
		}
		out.Category = v
	}
	if req.Environment != nil {
		v := strings.TrimSpace(*req.Environment)
		if _, ok := validEnvironments[v]; !ok {
			return UpdateStopParams{}, fmt.Errorf("%w: invalid environment %q", ErrInvalidInput, *req.Environment)
		}
		out.Environment = v
	}
	if req.OpeningHoursRaw != nil {
		out.OpeningHoursRaw = trimOptionalString(req.OpeningHoursRaw)
	}
	if req.IsLocked != nil {
		out.IsLocked = *req.IsLocked
	}
	if req.Currency != nil {
		curr, err := normalizeCurrency(*req.Currency, "")
		if err != nil {
			return UpdateStopParams{}, err
		}
		out.Currency = curr
	}
	if req.CostSource != nil {
		v := strings.TrimSpace(*req.CostSource)
		if _, ok := validCostSources[v]; !ok {
			return UpdateStopParams{}, fmt.Errorf("%w: invalid costSource %q", ErrInvalidInput, *req.CostSource)
		}
		out.CostSource = v
	}
	if req.EstimatedCostMinor != nil {
		if *req.EstimatedCostMinor < 0 {
			return UpdateStopParams{}, fmt.Errorf("%w: estimatedCostMinor must be non-negative", ErrInvalidInput)
		}
		out.EstimatedCostMinor = *req.EstimatedCostMinor
	}
	if req.ActualCostMinor != nil {
		if *req.ActualCostMinor < 0 {
			return UpdateStopParams{}, fmt.Errorf("%w: actualCostMinor must be non-negative", ErrInvalidInput)
		}
		out.ActualCostMinor = req.ActualCostMinor
	}
	if req.RefundedAmountMinor != nil {
		if *req.RefundedAmountMinor < 0 {
			return UpdateStopParams{}, fmt.Errorf("%w: refundedAmountMinor must be non-negative", ErrInvalidInput)
		}
		out.RefundedAmountMinor = req.RefundedAmountMinor
	}
	if req.Status != nil {
		v := strings.TrimSpace(*req.Status)
		if _, ok := validStatuses[v]; !ok {
			return UpdateStopParams{}, fmt.Errorf("%w: invalid status %q", ErrInvalidInput, *req.Status)
		}
		out.Status = v
	}
	if req.DisruptionReason != nil {
		out.DisruptionReason = trimOptionalString(req.DisruptionReason)
	}

	return out, nil
}

func validateReorderRequest(req ReorderStopsRequest) ([]ReorderStopItem, error) {
	if len(req.Stops) == 0 {
		return nil, fmt.Errorf("%w: stops must not be empty", ErrInvalidInput)
	}
	seen := make(map[string]struct{}, len(req.Stops))
	items := make([]ReorderStopItem, 0, len(req.Stops))
	for i, item := range req.Stops {
		id := strings.TrimSpace(item.StopID)
		if id == "" {
			return nil, fmt.Errorf("%w: stops[%d].stopId is required", ErrInvalidInput, i)
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("%w: duplicate stopId %q in reorder request", ErrInvalidInput, id)
		}
		seen[id] = struct{}{}
		if item.DayNumber < 1 {
			return nil, fmt.Errorf("%w: stops[%d].dayNumber must be >= 1", ErrInvalidInput, i)
		}
		if item.OrderIndex < 0 {
			return nil, fmt.Errorf("%w: stops[%d].orderIndex must be >= 0", ErrInvalidInput, i)
		}
		var datePtr *string
		if item.Date != nil {
			d, err := validateISODate(fmt.Sprintf("stops[%d].date", i), *item.Date)
			if err != nil {
				return nil, err
			}
			datePtr = &d
		}
		items = append(items, ReorderStopItem{
			StopID:     id,
			DayNumber:  item.DayNumber,
			OrderIndex: item.OrderIndex,
			Date:       datePtr,
		})
	}
	return items, nil
}

func validateDateRange(startRaw, endRaw string) (string, string, error) {
	startStr, err := validateISODate("startDate", startRaw)
	if err != nil {
		return "", "", err
	}
	endStr, err := validateISODate("endDate", endRaw)
	if err != nil {
		return "", "", err
	}
	startTime, _ := time.Parse("2006-01-02", startStr)
	endTime, _ := time.Parse("2006-01-02", endStr)
	if endTime.Before(startTime) {
		return "", "", fmt.Errorf("%w: endDate must be on or after startDate", ErrInvalidInput)
	}
	return startStr, endStr, nil
}

func validateISODate(field, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if len(v) != len("2006-01-02") {
		return "", fmt.Errorf("%w: %s must be YYYY-MM-DD", ErrInvalidInput, field)
	}
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return "", fmt.Errorf("%w: %s must be a valid YYYY-MM-DD date", ErrInvalidInput, field)
	}
	return v, nil
}

func validateStartTime(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if len(v) != len("15:04") {
		return "", fmt.Errorf("%w: startTime must be HH:MM (24-hour)", ErrInvalidInput)
	}
	if _, err := time.Parse("15:04", v); err != nil {
		return "", fmt.Errorf("%w: startTime must be a valid HH:MM time", ErrInvalidInput)
	}
	return v, nil
}

func normalizeCurrency(raw, fallback string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		if fallback == "" {
			return "", fmt.Errorf("%w: currency cannot be empty", ErrInvalidInput)
		}
		return fallback, nil
	}
	if len(v) != 3 {
		return "", fmt.Errorf("%w: currency must be a 3-letter ISO code", ErrInvalidInput)
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 'A' || v[i] > 'Z' {
			return "", fmt.Errorf("%w: currency must be a 3-letter ISO code", ErrInvalidInput)
		}
	}
	return v, nil
}

func validateCoords(lat, lng float64) error {
	if math.IsNaN(lat) || math.IsInf(lat, 0) || lat < -90 || lat > 90 {
		return fmt.Errorf("%w: lat must be between -90 and 90", ErrInvalidInput)
	}
	if math.IsNaN(lng) || math.IsInf(lng, 0) || lng < -180 || lng > 180 {
		return fmt.Errorf("%w: lng must be between -180 and 180", ErrInvalidInput)
	}
	return nil
}

func trimOptionalString(v *string) *string {
	if v == nil {
		return nil
	}
	s := strings.TrimSpace(*v)
	if s == "" {
		return nil
	}
	return &s
}
