package trips

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/atharvasrivas/tripmate/backend/db/sqlc"
	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

var upiIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+$`)

// TripMemberDTO mirrors the TripMember schema in docs/blueprint.md.
type TripMemberDTO struct {
	ID            string  `json:"id"`
	TripID        string  `json:"tripId"`
	UserID        string  `json:"userId"`
	DisplayName   string  `json:"displayName"`
	UpiID         *string `json:"upiId,omitempty"`
	Role          string  `json:"role"`
	JoinedViaCode string  `json:"joinedViaCode"`
}

// UpdateMemberProfileRequest defines the payload for PATCH /api/trips/{tripId}/members/me.
type UpdateMemberProfileRequest struct {
	DisplayName *string `json:"displayName"`
	UpiID       *string `json:"upiId"`
}

// UpdateMemberRoleRequest defines the payload for PATCH /api/trips/{tripId}/members/{memberId}/role.
type UpdateMemberRoleRequest struct {
	Role string `json:"role"`
}

// MemberStore extends persistence for invite codes and group member management.
type MemberStore interface {
	GetTripByInviteCode(ctx context.Context, code string) (TripDTO, error)
	RegenerateTripInviteCode(ctx context.Context, tripID string) (string, error)
	JoinTrip(ctx context.Context, tripID, userID, displayName, inviteCode string) (TripMemberDTO, bool, error)
	ListTripMembers(ctx context.Context, tripID string) ([]TripMemberDTO, error)
	UpdateMyMemberProfile(ctx context.Context, tripID, userID string, req UpdateMemberProfileRequest) (TripMemberDTO, error)
	UpdateMemberRole(ctx context.Context, tripID, memberID, role string) (TripMemberDTO, error)
}

func (h *Handler) memberStore(w http.ResponseWriter) (MemberStore, bool) {
	ms, ok := h.store.(MemberStore)
	if !ok || ms == nil {
		writeError(w, http.StatusServiceUnavailable, "member store unavailable")
		return nil, false
	}
	return ms, true
}

func (h *Handler) registerMemberRoutes(one chi.Router) {
	one.Route("/members", func(mr chi.Router) {
		mr.Get("/", h.listMembers)
		mr.Patch("/me", h.updateMyMemberProfile)
		mr.Patch("/{memberId}/role", h.updateMemberRole)
	})
}

func (h *Handler) listMembers(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleViewer)
	if !ok {
		return
	}
	ms, ok := h.memberStore(w)
	if !ok {
		return
	}

	members, err := ms.ListTripMembers(r.Context(), tripID)
	if err != nil {
		writeStoreError(w, h.logger, "list trip members", err)
		return
	}
	if members == nil {
		members = []TripMemberDTO{}
	}
	writeJSON(w, http.StatusOK, members)
}

func (h *Handler) updateMyMemberProfile(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleViewer)
	if !ok {
		return
	}
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ms, ok := h.memberStore(w)
	if !ok {
		return
	}

	var req UpdateMemberProfileRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	normalized, err := validateProfileUpdate(req)
	if err != nil {
		writeStoreError(w, h.logger, "validate member profile update", err)
		return
	}

	updated, err := ms.UpdateMyMemberProfile(r.Context(), tripID, userID, normalized)
	if err != nil {
		writeStoreError(w, h.logger, "update member profile", err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) updateMemberRole(w http.ResponseWriter, r *http.Request) {
	tripID, ok := h.authorizeTrip(w, r, auth.RoleOwner)
	if !ok {
		return
	}
	memberID, ok := requireUUIDParam(w, r, "memberId")
	if !ok {
		return
	}
	ms, ok := h.memberStore(w)
	if !ok {
		return
	}

	var req UpdateMemberRoleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	role := strings.TrimSpace(req.Role)
	if !isValidRole(role) {
		writeError(w, http.StatusBadRequest, "role must be one of owner, editor, viewer")
		return
	}

	updated, err := ms.UpdateMemberRole(r.Context(), tripID, memberID, role)
	if err != nil {
		writeStoreError(w, h.logger, "update member role", err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func validateProfileUpdate(req UpdateMemberProfileRequest) (UpdateMemberProfileRequest, error) {
	if req.DisplayName == nil && req.UpiID == nil {
		return UpdateMemberProfileRequest{}, fmt.Errorf("%w: displayName or upiId is required", ErrInvalidInput)
	}
	var out UpdateMemberProfileRequest
	if req.DisplayName != nil {
		name := strings.TrimSpace(*req.DisplayName)
		if name == "" {
			return UpdateMemberProfileRequest{}, fmt.Errorf("%w: displayName cannot be empty", ErrInvalidInput)
		}
		out.DisplayName = &name
	}
	if req.UpiID != nil {
		upi := strings.TrimSpace(*req.UpiID)
		if upi != "" && !upiIDPattern.MatchString(upi) {
			return UpdateMemberProfileRequest{}, fmt.Errorf("%w: invalid upiId format", ErrInvalidInput)
		}
		out.UpiID = &upi
	}
	return out, nil
}

func isValidRole(role string) bool {
	switch auth.Role(role) {
	case auth.RoleOwner, auth.RoleEditor, auth.RoleViewer:
		return true
	default:
		return false
	}
}

// JoinTrip adds a user to a trip as an editor, returning existing membership idempotently.
func (s *PGStore) JoinTrip(ctx context.Context, tripID, userID, displayName, inviteCode string) (TripMemberDTO, bool, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return TripMemberDTO{}, false, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}

	inserted, err := s.queries.InsertTripMemberIfNotExists(ctx, sqlc.InsertTripMemberIfNotExistsParams{
		TripID:        parsedTripID,
		UserID:        userID,
		DisplayName:   displayName,
		Role:          string(auth.RoleEditor),
		JoinedViaCode: NormalizeInviteCode(inviteCode),
	})
	if err == nil {
		return memberToDTO(inserted), false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return TripMemberDTO{}, false, err
	}

	existing, err := s.queries.GetTripMemberByUser(ctx, sqlc.GetTripMemberByUserParams{
		TripID: parsedTripID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripMemberDTO{}, false, ErrNotFound
		}
		return TripMemberDTO{}, false, err
	}
	return memberToDTO(existing), true, nil
}

// ListTripMembers returns all members belonging to a trip.
func (s *PGStore) ListTripMembers(ctx context.Context, tripID string) ([]TripMemberDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	rows, err := s.queries.ListTripMembers(ctx, parsedTripID)
	if err != nil {
		return nil, err
	}
	out := make([]TripMemberDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, memberToDTO(r))
	}
	return out, nil
}

// UpdateMyMemberProfile updates the authenticated member's displayName and/or upiId.
func (s *PGStore) UpdateMyMemberProfile(ctx context.Context, tripID, userID string, req UpdateMemberProfileRequest) (TripMemberDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return TripMemberDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	existing, err := s.queries.GetTripMemberByUser(ctx, sqlc.GetTripMemberByUserParams{
		TripID: parsedTripID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripMemberDTO{}, ErrNotFound
		}
		return TripMemberDTO{}, err
	}

	displayName := existing.DisplayName
	if req.DisplayName != nil {
		displayName = *req.DisplayName
	}
	upiID := existing.UpiID
	if req.UpiID != nil {
		if *req.UpiID == "" {
			upiID = toPGText(nil)
		} else {
			upiID = toPGText(req.UpiID)
		}
	}

	updated, err := s.queries.UpdateTripMemberProfile(ctx, sqlc.UpdateTripMemberProfileParams{
		TripID:      parsedTripID,
		UserID:      userID,
		DisplayName: displayName,
		UpiID:       upiID,
	})
	if err != nil {
		return TripMemberDTO{}, err
	}
	return memberToDTO(updated), nil
}

// UpdateMemberRole updates a member's role while preventing demotion of the sole trip owner.
func (s *PGStore) UpdateMemberRole(ctx context.Context, tripID, memberID, role string) (TripMemberDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return TripMemberDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	parsedMemberID, err := parseUUID(memberID)
	if err != nil {
		return TripMemberDTO{}, fmt.Errorf("%w: invalid memberId", ErrInvalidInput)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TripMemberDTO{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.queries.WithTx(tx)

	existing, err := qtx.GetTripMemberByID(ctx, sqlc.GetTripMemberByIDParams{
		TripID: parsedTripID,
		ID:     parsedMemberID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripMemberDTO{}, ErrNotFound
		}
		return TripMemberDTO{}, err
	}

	if existing.Role == string(auth.RoleOwner) && role != string(auth.RoleOwner) {
		count, err := qtx.CountTripOwners(ctx, parsedTripID)
		if err != nil {
			return TripMemberDTO{}, err
		}
		if count <= 1 {
			return TripMemberDTO{}, fmt.Errorf("%w: cannot demote the sole trip owner", ErrInvalidInput)
		}
	}

	updated, err := qtx.UpdateTripMemberRole(ctx, sqlc.UpdateTripMemberRoleParams{
		TripID: parsedTripID,
		ID:     parsedMemberID,
		Role:   role,
	})
	if err != nil {
		return TripMemberDTO{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TripMemberDTO{}, err
	}
	return memberToDTO(updated), nil
}

func memberToDTO(m sqlc.TripMember) TripMemberDTO {
	return TripMemberDTO{
		ID:            m.ID.String(),
		TripID:        m.TripID.String(),
		UserID:        m.UserID,
		DisplayName:   m.DisplayName,
		UpiID:         fromPGText(m.UpiID),
		Role:          m.Role,
		JoinedViaCode: m.JoinedViaCode,
	}
}
