package realtime

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const defaultHeartbeatInterval = 20 * time.Second

// Handler serves authenticated Server-Sent Events streams for trip rooms.
type Handler struct {
	hub               *Hub
	members           auth.MembershipLookup
	logger            *slog.Logger
	heartbeatInterval time.Duration
}

// NewHandler creates an SSE HTTP handler backed by Hub and trip membership authorization.
func NewHandler(hub *Hub, members auth.MembershipLookup, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Handler{
		hub:               hub,
		members:           members,
		logger:            logger,
		heartbeatInterval: defaultHeartbeatInterval,
	}
}

// WithHeartbeatInterval overrides the SSE keepalive comment interval (primarily for tests).
func (h *Handler) WithHeartbeatInterval(d time.Duration) *Handler {
	if d > 0 {
		h.heartbeatInterval = d
	}
	return h
}

// ServeHTTP handles GET /api/trips/{tripId}/events.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	tripID := chi.URLParam(r, "tripId")
	var parsed pgtype.UUID
	if err := parsed.Scan(tripID); err != nil || !parsed.Valid {
		writeJSONError(w, http.StatusBadRequest, "invalid tripId")
		return
	}

	if h.members == nil || h.hub == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "realtime sync unavailable")
		return
	}

	role, isMember, err := h.members.GetTripMemberRole(r.Context(), tripID, userID)
	if err != nil {
		h.logger.Error("sse membership lookup failed", "trip_id", tripID, "user_id", userID, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to verify trip membership")
		return
	}
	if !isMember || !auth.HasAtLeastRole(role, auth.RoleViewer) {
		writeJSONError(w, http.StatusForbidden, "forbidden: not a member of this trip")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	eventsCh, unsubscribe := h.hub.Subscribe(tripID)
	defer unsubscribe()

	// Initial comment frame opens the stream immediately across proxies/Render.
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	ticker := time.NewTicker(h.heartbeatInterval)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case evt, open := <-eventsCh:
			if !open {
				return
			}
			data, err := json.Marshal(evt)
			if err != nil {
				h.logger.Error("failed to marshal sse event", "trip_id", tripID, "type", evt.Type, "error", err)
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt.Type, data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
