package splits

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

// Handler exposes authenticated REST endpoints for expenses, stop cancellations, and settlements.
type Handler struct {
	store       Store
	members     auth.MembershipLookup
	broadcaster realtime.Broadcaster
	logger      *slog.Logger
}

// NewHandler creates a Handler for expense, cancellation, and settlement routes.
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

// RegisterRoutes mounts expense, stop-cancel, and settlement routes onto an authenticated Chi router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Route("/trips/{tripId}", func(tr chi.Router) {
		tr.Get("/expenses", h.getLedger)
		tr.Post("/expenses", h.createExpense)
		tr.Delete("/expenses/{expenseId}", h.deleteExpense)
		tr.Post("/stops/{stopId}/cancel", h.cancelStop)
		tr.Get("/settlements", h.listSettlements)
		tr.Patch("/settlements/{transferId}", h.updateSettlementStatus)
	})
}

func (h *Handler) getLedger(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.requireTripRole(w, r, auth.RoleViewer)
	if !ok {
		return
	}

	ledger, err := h.store.GetLedger(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "get ledger", err)
		return
	}
	writeJSON(w, http.StatusOK, ledger)
}

func (h *Handler) createExpense(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.requireTripRole(w, r, auth.RoleEditor)
	if !ok {
		return
	}

	var req CreateExpenseRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	created, err := h.store.CreateExpense(r.Context(), tripID, req)
	if err != nil {
		writeStoreError(w, h.logger, "create expense", err)
		return
	}

	h.broadcast(tripID, realtime.EventExpenseUpdated, created)
	h.broadcast(tripID, realtime.EventSettlementUpdated, map[string]string{"tripId": tripID})
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) deleteExpense(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.requireTripRole(w, r, auth.RoleEditor)
	if !ok {
		return
	}
	expenseID, ok := requireUUIDParam(w, r, "expenseId")
	if !ok {
		return
	}

	if err := h.store.DeleteExpense(r.Context(), tripID, expenseID); err != nil {
		writeStoreError(w, h.logger, "delete expense", err)
		return
	}

	h.broadcast(tripID, realtime.EventExpenseUpdated, map[string]string{"deletedExpenseId": expenseID})
	h.broadcast(tripID, realtime.EventSettlementUpdated, map[string]string{"tripId": tripID})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) cancelStop(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.requireTripRole(w, r, auth.RoleEditor)
	if !ok {
		return
	}
	stopID, ok := requireUUIDParam(w, r, "stopId")
	if !ok {
		return
	}
	userID, _ := auth.UserIDFromContext(r.Context())

	var req CancelStopRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	res, err := h.store.CancelStop(r.Context(), tripID, stopID, userID, req)
	if err != nil {
		writeStoreError(w, h.logger, "cancel stop", err)
		return
	}

	h.broadcast(tripID, realtime.EventItineraryUpdated, res.Stop)
	h.broadcast(tripID, realtime.EventExpenseUpdated, res.Budget)
	h.broadcast(tripID, realtime.EventSettlementUpdated, res.Settlements)
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) listSettlements(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.requireTripRole(w, r, auth.RoleViewer)
	if !ok {
		return
	}

	items, err := h.store.ListSettlements(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "list settlements", err)
		return
	}
	if items == nil {
		items = []SettlementTransferDTO{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) updateSettlementStatus(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.requireTripRole(w, r, auth.RoleEditor)
	if !ok {
		return
	}
	transferID, ok := requireUUIDParam(w, r, "transferId")
	if !ok {
		return
	}

	var req UpdateSettlementStatusRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	updated, err := h.store.UpdateSettlementStatus(r.Context(), tripID, transferID, req.Status)
	if err != nil {
		writeStoreError(w, h.logger, "update settlement status", err)
		return
	}

	h.broadcast(tripID, realtime.EventSettlementUpdated, updated)
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) requireTripRole(w http.ResponseWriter, r *http.Request, required auth.Role) (string, bool) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return "", false
	}
	tripID, ok := requireUUIDParam(w, r, "tripId")
	if !ok {
		return "", false
	}
	role, isMember, err := h.members.GetTripMemberRole(r.Context(), tripID, userID)
	if err != nil {
		writeStoreError(w, h.logger, "lookup trip membership", err)
		return "", false
	}
	if !isMember {
		writeError(w, http.StatusForbidden, "not a member of this trip")
		return "", false
	}
	if !auth.HasAtLeastRole(role, required) {
		writeError(w, http.StatusForbidden, "insufficient trip role")
		return "", false
	}
	return tripID, true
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
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, err.Error())
	default:
		logger.Error("splits handler error", "op", op, "error", err)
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
