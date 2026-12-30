package trips

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/atharvasrivas/tripmate/backend/db/sqlc"
	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// JoinTripRequest is the payload for POST /api/trips/join.
type JoinTripRequest struct {
	InviteCode string `json:"inviteCode"`
}

// JoinTripResponse is returned by POST /api/trips/join.
type JoinTripResponse struct {
	Trip          TripDTO       `json:"trip"`
	Member        TripMemberDTO `json:"member"`
	AlreadyMember bool          `json:"alreadyMember"`
}

// InviteCodeResponse is returned by invite code view and regenerate endpoints.
type InviteCodeResponse struct {
	TripID     string `json:"tripId"`
	InviteCode string `json:"inviteCode"`
}

// NormalizeInviteCode trims whitespace and uppercases user-entered invite codes.
func NormalizeInviteCode(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

func (h *Handler) registerInviteRoutes(one chi.Router) {
	one.Get("/invite", h.getInviteCode)
	one.Post("/invite/regenerate", h.regenerateInviteCode)
}

func (h *Handler) joinTrip(w http.ResponseWriter, r *http.Request) {
	identity, ok := auth.IdentityFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ms, ok := h.memberStore(w)
	if !ok {
		return
	}

	var req JoinTripRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	code := NormalizeInviteCode(req.InviteCode)
	if code == "" {
		writeError(w, http.StatusBadRequest, "inviteCode is required")
		return
	}

	trip, err := ms.GetTripByInviteCode(r.Context(), code)
	if err != nil {
		writeStoreError(w, h.logger, "lookup trip by invite code", err)
		return
	}

	displayName := strings.TrimSpace(identity.Name)
	if displayName == "" {
		displayName = "Traveler"
	}

	member, alreadyMember, err := ms.JoinTrip(r.Context(), trip.ID, identity.UserID, displayName, trip.InviteCode)
	if err != nil {
		writeStoreError(w, h.logger, "join trip", err)
		return
	}
	if !alreadyMember {
		h.broadcast(trip.ID, realtime.EventMemberJoined, map[string]any{"memberId": member.ID, "displayName": member.DisplayName})
	}

	writeJSON(w, http.StatusOK, JoinTripResponse{
		Trip:          trip,
		Member:        member,
		AlreadyMember: alreadyMember,
	})
}

func (h *Handler) getInviteCode(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleOwner)
	if !ok {
		return
	}

	trip, err := h.store.GetTripByID(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "get invite code", err)
		return
	}
	writeJSON(w, http.StatusOK, InviteCodeResponse{
		TripID:     trip.ID,
		InviteCode: trip.InviteCode,
	})
}

func (h *Handler) regenerateInviteCode(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleOwner)
	if !ok {
		return
	}
	ms, ok := h.memberStore(w)
	if !ok {
		return
	}

	code, err := ms.RegenerateTripInviteCode(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "regenerate invite code", err)
		return
	}
	writeJSON(w, http.StatusOK, InviteCodeResponse{
		TripID:     tripID,
		InviteCode: code,
	})
}

// GetTripByInviteCode looks up a trip by its invite code (case-insensitive, trimmed).
func (s *PGStore) GetTripByInviteCode(ctx context.Context, code string) (TripDTO, error) {
	normalized := NormalizeInviteCode(code)
	if normalized == "" {
		return TripDTO{}, fmt.Errorf("%w: inviteCode is required", ErrInvalidInput)
	}
	row, err := s.queries.GetTripByInviteCode(ctx, normalized)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripDTO{}, ErrNotFound
		}
		return TripDTO{}, err
	}
	return tripToDTO(row), nil
}

// RegenerateTripInviteCode assigns a new unique 6-character invite code to a trip.
func (s *PGStore) RegenerateTripInviteCode(ctx context.Context, tripID string) (string, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return "", fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}

	var lastErr error
	for attempt := 0; attempt < maxInviteRetries; attempt++ {
		code, err := generateInviteCode()
		if err != nil {
			return "", err
		}
		updated, err := s.queries.UpdateTripInviteCode(ctx, sqlc.UpdateTripInviteCodeParams{
			ID:         parsedTripID,
			InviteCode: code,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return "", ErrNotFound
			}
			if isUniqueViolation(err) {
				lastErr = err
				continue
			}
			return "", err
		}
		return updated, nil
	}
	return "", fmt.Errorf("%w: could not allocate unique invite code: %v", ErrConflict, lastErr)
}
