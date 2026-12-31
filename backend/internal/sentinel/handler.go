package sentinel

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const maxSentinelBodyBytes = 1 << 20 // 1 MiB

// Handler exposes authenticated manual/demo Sentinel triggers and cached pre-search retrieval.
type Handler struct {
	watcher   *Watcher
	tripStore trips.Store
	members   auth.MembershipLookup
	logger    *slog.Logger
}

// NewHandler constructs an HTTP handler for Sentinel endpoints.
func NewHandler(watcher *Watcher, tripStore trips.Store, members auth.MembershipLookup, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Handler{
		watcher:   watcher,
		tripStore: tripStore,
		members:   members,
		logger:    logger,
	}
}

// HandleCheck serves POST /api/trips/{tripId}/sentinel/check (supports optional simulateRain flag).
func (h *Handler) HandleCheck(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeRole(w, r, auth.RoleEditor)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxSentinelBodyBytes)
	var req CheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeSentinelError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}

	trip, err := h.tripStore.GetTripByID(r.Context(), tripID)
	if err != nil {
		writeSentinelStoreError(w, h.logger, "get trip", err)
		return
	}
	stops, err := h.tripStore.ListStopsByTrip(r.Context(), tripID)
	if err != nil {
		writeSentinelStoreError(w, h.logger, "list stops", err)
		return
	}

	res, err := h.watcher.CheckTrip(r.Context(), trip, stops, req)
	if err != nil {
		h.logger.Error("sentinel manual check failed", "trip_id", tripID, "error", err)
		writeSentinelError(w, http.StatusInternalServerError, "sentinel check failed")
		return
	}

	writeSentinelJSON(w, http.StatusOK, res)
}

// HandleGetCachedRescue serves GET /api/trips/{tripId}/sentinel/rescue to fetch pre-computed options.
func (h *Handler) HandleGetCachedRescue(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeRole(w, r, auth.RoleViewer)
	if !ok {
		return
	}

	cached, found, err := h.watcher.GetCachedRescue(r.Context(), tripID)
	if err != nil {
		h.logger.Error("sentinel cache lookup failed", "trip_id", tripID, "error", err)
		writeSentinelError(w, http.StatusInternalServerError, "failed to load cached rescue")
		return
	}
	if !found {
		writeSentinelError(w, http.StatusNotFound, "no precomputed rescue options cached")
		return
	}

	writeSentinelJSON(w, http.StatusOK, cached)
}

func (h *Handler) authorizeRole(w http.ResponseWriter, r *http.Request, minRole auth.Role) (string, bool) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeSentinelError(w, http.StatusUnauthorized, "unauthorized")
		return "", false
	}
	tripID := chi.URLParam(r, "tripId")
	var parsed pgtype.UUID
	if err := parsed.Scan(tripID); err != nil || !parsed.Valid {
		writeSentinelError(w, http.StatusBadRequest, "invalid tripId")
		return "", false
	}
	if h.members == nil || h.tripStore == nil || h.watcher == nil {
		writeSentinelError(w, http.StatusServiceUnavailable, "sentinel service unavailable")
		return "", false
	}
	role, isMember, err := h.members.GetTripMemberRole(r.Context(), tripID, userID)
	if err != nil {
		h.logger.Error("sentinel membership lookup failed", "trip_id", tripID, "user_id", userID, "error", err)
		writeSentinelError(w, http.StatusInternalServerError, "failed to verify membership")
		return "", false
	}
	if !isMember || !auth.HasAtLeastRole(role, minRole) {
		writeSentinelError(w, http.StatusForbidden, "forbidden: insufficient trip role")
		return "", false
	}
	return tripID, true
}

func writeSentinelStoreError(w http.ResponseWriter, logger *slog.Logger, op string, err error) {
	switch {
	case errors.Is(err, trips.ErrInvalidInput):
		writeSentinelError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, trips.ErrNotFound):
		writeSentinelError(w, http.StatusNotFound, "resource not found")
	default:
		logger.Error("sentinel handler error", "op", op, "error", err)
		writeSentinelError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeSentinelJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeSentinelError(w http.ResponseWriter, status int, msg string) {
	writeSentinelJSON(w, status, map[string]string{"error": msg})
}
