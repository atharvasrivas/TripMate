package trips

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/go-chi/chi/v5"
)

const maxRequestBodyBytes = 1 << 20 // 1 MiB

// Handler exposes authenticated REST endpoints for trips, stops, and lock toggling.
type Handler struct {
	store       Store
	members     auth.MembershipLookup
	broadcaster realtime.Broadcaster
	logger      *slog.Logger
}

// NewHandler creates a Handler for trip and stop routes.
func NewHandler(store Store, members auth.MembershipLookup, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Handler{
		store:   store,
		members: members,
		logger:  logger,
	}
}

// WithBroadcaster attaches an optional SSE broadcaster for live multi-phone sync.
func (h *Handler) WithBroadcaster(b realtime.Broadcaster) *Handler {
	h.broadcaster = b
	return h
}

func (h *Handler) broadcast(tripID string, eventType realtime.EventType, payload any) {
	if h.broadcaster == nil {
		return
	}
	h.broadcaster.Publish(tripID, realtime.Event{
		Type:    eventType,
		TripID:  tripID,
		Payload: payload,
	})
}

// RegisterRoutes mounts trip and stop endpoints onto an authenticated Chi router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Route("/trips", func(tr chi.Router) {
		tr.Get("/", h.listTrips)
		tr.Post("/", h.createTrip)
		tr.Post("/join", h.joinTrip)

		tr.Route("/{tripId}", func(one chi.Router) {
			one.Get("/", h.getTrip)
			one.Patch("/", h.updateTrip)
			one.Delete("/", h.deleteTrip)
			h.registerInviteRoutes(one)
			h.registerMemberRoutes(one)

			one.Route("/stops", func(sr chi.Router) {
				sr.Get("/", h.listStops)
				sr.Post("/", h.createStop)
				sr.Patch("/reorder", h.reorderStops)

				sr.Route("/{stopId}", func(so chi.Router) {
					so.Get("/", h.getStop)
					so.Patch("/", h.updateStop)
					so.Delete("/", h.deleteStop)
					so.Patch("/lock", h.toggleStopLock)
				})
			})
		})
	})
}

func (h *Handler) listTrips(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	trips, err := h.store.ListTripsByUser(r.Context(), userID)
	if err != nil {
		h.logger.Error("failed to list trips", "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to list trips")
		return
	}
	if trips == nil {
		trips = []TripDTO{}
	}
	writeJSON(w, http.StatusOK, trips)
}

func (h *Handler) createTrip(w http.ResponseWriter, r *http.Request) {
	identity, ok := auth.IdentityFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req CreateTripRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	params, err := validateCreateTrip(req, identity.UserID, identity.Name)
	if err != nil {
		writeStoreError(w, h.logger, "validate create trip", err)
		return
	}

	created, err := h.store.CreateTrip(r.Context(), params)
	if err != nil {
		writeStoreError(w, h.logger, "create trip", err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) getTrip(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleViewer)
	if !ok {
		return
	}

	trip, err := h.store.GetTripByID(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "get trip", err)
		return
	}
	stops, err := h.store.ListStopsByTrip(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "list stops", err)
		return
	}
	if stops == nil {
		stops = []StopDTO{}
	}

	writeJSON(w, http.StatusOK, TripDetailDTO{
		TripDTO: trip,
		Stops:   stops,
	})
}

func (h *Handler) updateTrip(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleOwner)
	if !ok {
		return
	}

	var req UpdateTripRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	existing, err := h.store.GetTripByID(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "get trip for update", err)
		return
	}

	params, err := applyTripUpdate(existing, req)
	if err != nil {
		writeStoreError(w, h.logger, "validate update trip", err)
		return
	}

	updated, err := h.store.UpdateTrip(r.Context(), params)
	if err != nil {
		writeStoreError(w, h.logger, "update trip", err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) deleteTrip(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleOwner)
	if !ok {
		return
	}

	if err := h.store.DeleteTrip(r.Context(), tripID); err != nil {
		writeStoreError(w, h.logger, "delete trip", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listStops(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleViewer)
	if !ok {
		return
	}

	stops, err := h.store.ListStopsByTrip(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "list stops", err)
		return
	}
	if stops == nil {
		stops = []StopDTO{}
	}
	writeJSON(w, http.StatusOK, stops)
}

func (h *Handler) getStop(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleViewer)
	if !ok {
		return
	}
	stopID, ok := requireUUIDParam(w, r, "stopId")
	if !ok {
		return
	}

	stop, err := h.store.GetStopByID(r.Context(), tripID, stopID)
	if err != nil {
		writeStoreError(w, h.logger, "get stop", err)
		return
	}
	writeJSON(w, http.StatusOK, stop)
}

func (h *Handler) createStop(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleEditor)
	if !ok {
		return
	}

	var req CreateStopRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	trip, err := h.store.GetTripByID(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "get trip for stop create", err)
		return
	}

	params, err := validateCreateStop(tripID, trip.Currency, req)
	if err != nil {
		writeStoreError(w, h.logger, "validate create stop", err)
		return
	}

	created, err := h.store.CreateStop(r.Context(), params)
	if err != nil {
		writeStoreError(w, h.logger, "create stop", err)
		return
	}
	h.broadcast(tripID, realtime.EventItineraryUpdated, map[string]any{"action": "stop_created", "stopId": created.ID})
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) updateStop(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleEditor)
	if !ok {
		return
	}
	stopID, ok := requireUUIDParam(w, r, "stopId")
	if !ok {
		return
	}

	var req UpdateStopRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	existing, err := h.store.GetStopByID(r.Context(), tripID, stopID)
	if err != nil {
		writeStoreError(w, h.logger, "get stop for update", err)
		return
	}

	params, err := applyStopUpdate(existing, req)
	if err != nil {
		writeStoreError(w, h.logger, "validate update stop", err)
		return
	}

	updated, err := h.store.UpdateStop(r.Context(), params)
	if err != nil {
		writeStoreError(w, h.logger, "update stop", err)
		return
	}
	h.broadcast(tripID, realtime.EventItineraryUpdated, map[string]any{"action": "stop_updated", "stopId": updated.ID})
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) deleteStop(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleEditor)
	if !ok {
		return
	}
	stopID, ok := requireUUIDParam(w, r, "stopId")
	if !ok {
		return
	}

	existing, err := h.store.GetStopByID(r.Context(), tripID, stopID)
	if err != nil {
		writeStoreError(w, h.logger, "get stop before delete", err)
		return
	}
	if existing.IsLocked {
		writeError(w, http.StatusConflict, "cannot delete a locked stop; unlock it first")
		return
	}

	if err := h.store.DeleteStop(r.Context(), tripID, stopID); err != nil {
		writeStoreError(w, h.logger, "delete stop", err)
		return
	}
	h.broadcast(tripID, realtime.EventItineraryUpdated, map[string]any{"action": "stop_deleted", "stopId": stopID})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) reorderStops(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleEditor)
	if !ok {
		return
	}

	var req ReorderStopsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	items, err := validateReorderRequest(req)
	if err != nil {
		writeStoreError(w, h.logger, "validate reorder stops", err)
		return
	}
	for _, item := range items {
		if _, err := parseUUID(item.StopID); err != nil {
			writeError(w, http.StatusBadRequest, "invalid stopId in reorder request")
			return
		}
	}

	stops, err := h.store.ReorderStops(r.Context(), tripID, items)
	if err != nil {
		writeStoreError(w, h.logger, "reorder stops", err)
		return
	}
	if stops == nil {
		stops = []StopDTO{}
	}
	h.broadcast(tripID, realtime.EventItineraryUpdated, map[string]any{"action": "stops_reordered"})
	writeJSON(w, http.StatusOK, stops)
}

func (h *Handler) toggleStopLock(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleEditor)
	if !ok {
		return
	}
	stopID, ok := requireUUIDParam(w, r, "stopId")
	if !ok {
		return
	}

	var req LockStopRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.IsLocked == nil {
		writeError(w, http.StatusBadRequest, "isLocked is required")
		return
	}

	updated, err := h.store.UpdateStopLock(r.Context(), tripID, stopID, *req.IsLocked)
	if err != nil {
		writeStoreError(w, h.logger, "toggle stop lock", err)
		return
	}
	h.broadcast(tripID, realtime.EventItineraryUpdated, map[string]any{"action": "stop_lock_toggled", "stopId": updated.ID, "isLocked": updated.IsLocked})
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) authorizeTrip(w http.ResponseWriter, r *http.Request, minRole auth.Role) (string, bool) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return "", false
	}
	tripID, ok := requireUUIDParam(w, r, "tripId")
	if !ok {
		return "", false
	}
	if h.members == nil {
		writeError(w, http.StatusServiceUnavailable, "membership lookup unavailable")
		return "", false
	}

	role, isMember, err := h.members.GetTripMemberRole(r.Context(), tripID, userID)
	if err != nil {
		writeStoreError(w, h.logger, "lookup trip membership", err)
		return "", false
	}
	if !isMember {
		writeError(w, http.StatusForbidden, "forbidden: not a member of this trip")
		return "", false
	}
	if !auth.HasAtLeastRole(role, minRole) {
		writeError(w, http.StatusForbidden, "forbidden: insufficient role for this action")
		return "", false
	}
	return tripID, true
}

func requireUUIDParam(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	val := chi.URLParam(r, name)
	if _, err := parseUUID(val); err != nil {
		writeError(w, http.StatusBadRequest, "invalid "+name)
		return "", false
	}
	return val, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("request body is required")
		}
		return errors.New("invalid JSON request body")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func writeStoreError(w http.ResponseWriter, logger *slog.Logger, op string, err error) {
	switch {
	case errors.Is(err, ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "resource not found")
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		logger.Error("trip handler error", "op", op, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
