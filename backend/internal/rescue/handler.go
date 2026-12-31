package rescue

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const maxRescueBodyBytes = 1 << 20 // 1 MiB

// Handler exposes POST /api/trips/{tripId}/rescue and POST /api/trips/{tripId}/rescue/apply.
type Handler struct {
	engine      *Engine
	tripStore   trips.Store
	members     auth.MembershipLookup
	broadcaster realtime.Broadcaster
	logger      *slog.Logger
}

// NewHandler creates an authenticated Chi handler for rescue plan generation and application.
func NewHandler(engine *Engine, tripStore trips.Store, members auth.MembershipLookup, broadcaster realtime.Broadcaster, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Handler{
		engine:      engine,
		tripStore:   tripStore,
		members:     members,
		broadcaster: broadcaster,
		logger:      logger,
	}
}

// HandleRescue serves POST /api/trips/{tripId}/rescue.
func (h *Handler) HandleRescue(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeEditor(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRescueBodyBytes)
	var req RescueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeRescueError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}

	trip, err := h.tripStore.GetTripByID(r.Context(), tripID)
	if err != nil {
		writeRescueStoreError(w, h.logger, "get trip", err)
		return
	}
	stops, err := h.tripStore.ListStopsByTrip(r.Context(), tripID)
	if err != nil {
		writeRescueStoreError(w, h.logger, "list stops", err)
		return
	}

	if req.MemberCount <= 0 {
		if ms, ok := h.tripStore.(trips.MemberStore); ok {
			if members, mErr := ms.ListTripMembers(r.Context(), tripID); mErr == nil && len(members) > 0 {
				req.MemberCount = len(members)
			}
		}
	}

	resp, err := h.engine.GenerateOptions(r.Context(), trip, stops, req)
	if err != nil {
		if errors.Is(err, trips.ErrInvalidInput) {
			writeRescueError(w, http.StatusBadRequest, err.Error())
			return
		}
		h.logger.Error("rescue option generation failed", "trip_id", tripID, "error", err)
		writeRescueError(w, http.StatusInternalServerError, "failed to generate rescue options")
		return
	}

	writeRescueJSON(w, http.StatusOK, resp)
}

// HandleApply serves POST /api/trips/{tripId}/rescue/apply.
func (h *Handler) HandleApply(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeEditor(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRescueBodyBytes)
	var req ApplyRescueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRescueError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}

	existingStops, err := h.tripStore.ListStopsByTrip(r.Context(), tripID)
	if err != nil {
		writeRescueStoreError(w, h.logger, "list stops before apply", err)
		return
	}

	if err := ValidateApplyOption(req.Option, existingStops); err != nil {
		if errors.Is(err, ErrLockedStopViolation) {
			writeRescueError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeRescueError(w, http.StatusBadRequest, err.Error())
		return
	}

	updatedStops, err := h.applyOption(r.Context(), tripID, req.Option)
	if err != nil {
		writeRescueStoreError(w, h.logger, "apply rescue option", err)
		return
	}

	if h.broadcaster != nil {
		h.broadcaster.Publish(tripID, realtime.Event{
			Type:   realtime.EventItineraryUpdated,
			TripID: tripID,
			Payload: map[string]any{
				"action":   "rescue_applied",
				"optionId": req.Option.ID,
			},
		})
	}

	writeRescueJSON(w, http.StatusOK, ApplyRescueResponse{
		TripID:      tripID,
		OptionID:    req.Option.ID,
		AppliedAt:   time.Now().UTC().Format(time.RFC3339),
		UpdatedList: updatedStops,
	})
}

func (h *Handler) applyOption(ctx context.Context, tripID string, opt RescueOption) ([]trips.StopDTO, error) {
	for _, stopID := range opt.ReplacedStopIDs {
		if err := h.tripStore.DeleteStop(ctx, tripID, stopID); err != nil && !errors.Is(err, trips.ErrNotFound) {
			return nil, err
		}
	}

	for _, ns := range opt.NewStops {
		orderCopy := ns.OrderIndex
		_, err := h.tripStore.CreateStop(ctx, trips.CreateStopParams{
			TripID:              tripID,
			DayNumber:           ns.DayNumber,
			Date:                ns.Date,
			OrderIndex:          &orderCopy,
			ExternalPlaceID:     ns.ExternalPlaceID,
			Name:                ns.Name,
			Lat:                 ns.Lat,
			Lng:                 ns.Lng,
			StartTime:           ns.StartTime,
			DurationMins:        ns.DurationMins,
			Category:            ns.Category,
			Environment:         ns.Environment,
			OpeningHoursRaw:     ns.OpeningHoursRaw,
			IsLocked:            ns.IsLocked,
			Currency:            ns.Currency,
			CostSource:          ns.CostSource,
			EstimatedCostMinor:  ns.EstimatedCostMinor,
			ActualCostMinor:     ns.ActualCostMinor,
			RefundedAmountMinor: ns.RefundedAmountMinor,
			Status:              ns.Status,
			DisruptionReason:    ns.DisruptionReason,
		})
		if err != nil {
			return nil, err
		}
	}

	return h.tripStore.ListStopsByTrip(ctx, tripID)
}

func (h *Handler) authorizeEditor(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeRescueError(w, http.StatusUnauthorized, "unauthorized")
		return "", false
	}
	tripID := chi.URLParam(r, "tripId")
	var parsed pgtype.UUID
	if err := parsed.Scan(tripID); err != nil || !parsed.Valid {
		writeRescueError(w, http.StatusBadRequest, "invalid tripId")
		return "", false
	}
	if h.members == nil || h.tripStore == nil || h.engine == nil {
		writeRescueError(w, http.StatusServiceUnavailable, "rescue service unavailable")
		return "", false
	}
	role, isMember, err := h.members.GetTripMemberRole(r.Context(), tripID, userID)
	if err != nil {
		h.logger.Error("rescue membership lookup failed", "trip_id", tripID, "user_id", userID, "error", err)
		writeRescueError(w, http.StatusInternalServerError, "failed to verify membership")
		return "", false
	}
	if !isMember || !auth.HasAtLeastRole(role, auth.RoleEditor) {
		writeRescueError(w, http.StatusForbidden, "forbidden: editor role required")
		return "", false
	}
	return tripID, true
}

func writeRescueStoreError(w http.ResponseWriter, logger *slog.Logger, op string, err error) {
	switch {
	case errors.Is(err, trips.ErrInvalidInput):
		writeRescueError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, trips.ErrNotFound):
		writeRescueError(w, http.StatusNotFound, "resource not found")
	default:
		logger.Error("rescue handler error", "op", op, "error", err)
		writeRescueError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeRescueJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeRescueError(w http.ResponseWriter, status int, msg string) {
	writeRescueJSON(w, status, map[string]string{"error": msg})
}
