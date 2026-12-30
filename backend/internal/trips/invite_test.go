package trips

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/go-chi/chi/v5"
)

type fakeMemberStore struct {
	*fakeStore
	memberRecords map[string]map[string]TripMemberDTO // tripID -> userID -> member
}

func newFakeMemberStore() *fakeMemberStore {
	return &fakeMemberStore{
		fakeStore:     newFakeStore(),
		memberRecords: make(map[string]map[string]TripMemberDTO),
	}
}

func (f *fakeMemberStore) CreateTrip(ctx context.Context, p CreateTripParams) (TripDTO, error) {
	trip, err := f.fakeStore.CreateTrip(ctx, p)
	if err != nil {
		return TripDTO{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextUUID()
	f.memberRecords[trip.ID] = map[string]TripMemberDTO{
		p.OwnerUserID: {
			ID:            id,
			TripID:        trip.ID,
			UserID:        p.OwnerUserID,
			DisplayName:   p.OwnerDisplayName,
			Role:          string(auth.RoleOwner),
			JoinedViaCode: trip.InviteCode,
		},
	}
	return trip, nil
}

func (f *fakeMemberStore) GetTripByInviteCode(_ context.Context, code string) (TripDTO, error) {
	norm := NormalizeInviteCode(code)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.trips {
		if NormalizeInviteCode(t.InviteCode) == norm {
			return t, nil
		}
	}
	return TripDTO{}, ErrNotFound
}

func (f *fakeMemberStore) RegenerateTripInviteCode(_ context.Context, tripID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.trips[tripID]
	if !ok {
		return "", ErrNotFound
	}
	existing := make(map[string]struct{}, len(f.trips))
	for id, other := range f.trips {
		if id != tripID {
			existing[other.InviteCode] = struct{}{}
		}
	}
	for i := 0; i < maxInviteRetries; i++ {
		code, err := generateInviteCode()
		if err != nil {
			return "", err
		}
		if _, dup := existing[code]; !dup && code != t.InviteCode {
			t.InviteCode = code
			f.trips[tripID] = t
			return code, nil
		}
	}
	return "", ErrConflict
}

func (f *fakeMemberStore) JoinTrip(_ context.Context, tripID, userID, displayName, inviteCode string) (TripMemberDTO, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.trips[tripID]; !ok {
		return TripMemberDTO{}, false, ErrNotFound
	}
	if f.memberRecords[tripID] == nil {
		f.memberRecords[tripID] = make(map[string]TripMemberDTO)
	}
	if existing, ok := f.memberRecords[tripID][userID]; ok {
		return existing, true, nil
	}
	member := TripMemberDTO{
		ID:            f.nextUUID(),
		TripID:        tripID,
		UserID:        userID,
		DisplayName:   displayName,
		Role:          string(auth.RoleEditor),
		JoinedViaCode: NormalizeInviteCode(inviteCode),
	}
	f.memberRecords[tripID][userID] = member
	if f.members[tripID] == nil {
		f.members[tripID] = make(map[string]auth.Role)
	}
	f.members[tripID][userID] = auth.RoleEditor
	return member, false, nil
}

func (f *fakeMemberStore) ListTripMembers(_ context.Context, tripID string) ([]TripMemberDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]TripMemberDTO, 0, len(f.memberRecords[tripID]))
	for _, m := range f.memberRecords[tripID] {
		out = append(out, m)
	}
	return out, nil
}

func (f *fakeMemberStore) UpdateMyMemberProfile(_ context.Context, tripID, userID string, req UpdateMemberProfileRequest) (TripMemberDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.memberRecords[tripID][userID]
	if !ok {
		return TripMemberDTO{}, ErrNotFound
	}
	if req.DisplayName != nil {
		m.DisplayName = *req.DisplayName
	}
	if req.UpiID != nil {
		if *req.UpiID == "" {
			m.UpiID = nil
		} else {
			v := *req.UpiID
			m.UpiID = &v
		}
	}
	f.memberRecords[tripID][userID] = m
	return m, nil
}

func (f *fakeMemberStore) UpdateMemberRole(_ context.Context, tripID, memberID, role string) (TripMemberDTO, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var targetKey string
	var target TripMemberDTO
	ownerCount := 0
	for uid, m := range f.memberRecords[tripID] {
		if m.Role == string(auth.RoleOwner) {
			ownerCount++
		}
		if m.ID == memberID {
			targetKey = uid
			target = m
		}
	}
	if targetKey == "" {
		return TripMemberDTO{}, ErrNotFound
	}
	if target.Role == string(auth.RoleOwner) && role != string(auth.RoleOwner) && ownerCount <= 1 {
		return TripMemberDTO{}, fmt.Errorf("%w: cannot demote the sole trip owner", ErrInvalidInput)
	}
	target.Role = role
	f.memberRecords[tripID][targetKey] = target
	f.members[tripID][targetKey] = auth.Role(role)
	return target, nil
}

func newInviteTestRouter(store *fakeMemberStore) http.Handler {
	verifier := mapVerifier{
		"owner-tok":  {UserID: "usr_owner", Name: "Rahul"},
		"friend-tok": {UserID: "usr_friend", Name: "Tina"},
		"viewer-tok": {UserID: "usr_viewer", Name: "Anjali"},
	}
	r := chi.NewRouter()
	r.Route("/api", func(api chi.Router) {
		api.Use(auth.RequireAuth(verifier))
		NewHandler(store, store, nil).RegisterRoutes(api)
	})
	return r
}

func TestInviteCodeUniquenessAndRegenerate(t *testing.T) {
	seen := make(map[string]struct{}, 100)
	for i := 0; i < 100; i++ {
		code, err := generateInviteCode()
		if err != nil {
			t.Fatalf("generateInviteCode: %v", err)
		}
		if len(code) != inviteCodeLength || code != strings.ToUpper(code) {
			t.Fatalf("invalid invite code %q", code)
		}
		seen[code] = struct{}{}
	}
	if len(seen) < 99 {
		t.Fatalf("expected near-unique invite codes, got %d/100 unique", len(seen))
	}

	store := newFakeMemberStore()
	router := newInviteTestRouter(store)

	rec := doJSON(t, router, http.MethodPost, "/api/trips", "owner-tok", map[string]any{
		"title":       "Bali",
		"destination": "Ubud",
		"startDate":   "2027-01-15",
		"endDate":     "2027-01-19",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create trip: expected 201, got %d", rec.Code)
	}
	var trip TripDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &trip); err != nil {
		t.Fatalf("decode trip: %v", err)
	}

	// Owner can view invite code
	rec = doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID+"/invite", "owner-tok", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get invite: expected 200, got %d", rec.Code)
	}
	var inv InviteCodeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &inv); err != nil || inv.InviteCode != trip.InviteCode {
		t.Fatalf("unexpected invite response: %+v (err=%v)", inv, err)
	}

	// Friend joins, cannot view or regenerate invite code
	rec = doJSON(t, router, http.MethodPost, "/api/trips/join", "friend-tok", map[string]any{
		"inviteCode": " " + strings.ToLower(trip.InviteCode) + " ",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("join trip: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if r := doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID+"/invite", "friend-tok", nil); r.Code != http.StatusForbidden {
		t.Errorf("editor get invite: expected 403, got %d", r.Code)
	}
	if r := doJSON(t, router, http.MethodPost, "/api/trips/"+trip.ID+"/invite/regenerate", "friend-tok", nil); r.Code != http.StatusForbidden {
		t.Errorf("editor regenerate invite: expected 403, got %d", r.Code)
	}

	// Owner regenerates invite code
	rec = doJSON(t, router, http.MethodPost, "/api/trips/"+trip.ID+"/invite/regenerate", "owner-tok", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner regenerate invite: expected 200, got %d", rec.Code)
	}
	var regen InviteCodeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &regen); err != nil || regen.InviteCode == "" || regen.InviteCode == trip.InviteCode {
		t.Fatalf("expected new invite code, got %+v (err=%v)", regen, err)
	}

	// Old code no longer works
	if r := doJSON(t, router, http.MethodPost, "/api/trips/join", "viewer-tok", map[string]any{"inviteCode": trip.InviteCode}); r.Code != http.StatusNotFound {
		t.Errorf("old invite code: expected 404, got %d", r.Code)
	}
}

func TestJoinIdempotencyInvalidCodeAndProfile(t *testing.T) {
	store := newFakeMemberStore()
	router := newInviteTestRouter(store)

	rec := doJSON(t, router, http.MethodPost, "/api/trips", "owner-tok", map[string]any{
		"title":       "Goa",
		"destination": "Panaji",
		"startDate":   "2027-02-01",
		"endDate":     "2027-02-04",
	})
	var trip TripDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &trip); err != nil {
		t.Fatalf("decode trip: %v", err)
	}

	// Invalid code -> 404; empty code -> 400
	if r := doJSON(t, router, http.MethodPost, "/api/trips/join", "friend-tok", map[string]any{"inviteCode": "NOPE99"}); r.Code != http.StatusNotFound {
		t.Errorf("unknown code: expected 404, got %d", r.Code)
	}
	if r := doJSON(t, router, http.MethodPost, "/api/trips/join", "friend-tok", map[string]any{"inviteCode": "   "}); r.Code != http.StatusBadRequest {
		t.Errorf("empty code: expected 400, got %d", r.Code)
	}

	// First join adds friend as editor (case-insensitive + trimmed)
	rec = doJSON(t, router, http.MethodPost, "/api/trips/join", "friend-tok", map[string]any{
		"inviteCode": "  " + strings.ToLower(trip.InviteCode) + "\t",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("first join: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var joined JoinTripResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &joined); err != nil {
		t.Fatalf("decode join: %v", err)
	}
	if joined.AlreadyMember || joined.Member.Role != string(auth.RoleEditor) || joined.Trip.ID != trip.ID {
		t.Fatalf("unexpected join response: %+v", joined)
	}

	// Rejoin is idempotent
	rec = doJSON(t, router, http.MethodPost, "/api/trips/join", "friend-tok", map[string]any{
		"inviteCode": trip.InviteCode,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("rejoin: expected 200, got %d", rec.Code)
	}
	var rejoined JoinTripResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rejoined); err != nil {
		t.Fatalf("decode rejoin: %v", err)
	}
	if !rejoined.AlreadyMember || rejoined.Member.ID != joined.Member.ID {
		t.Fatalf("expected idempotent rejoin, got %+v", rejoined)
	}

	// Update displayName and upiId
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/members/me", "friend-tok", map[string]any{
		"displayName": "Tina V",
		"upiId":       "tina.v@okicici",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("profile update: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var updated TripMemberDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated profile: %v", err)
	}
	if updated.DisplayName != "Tina V" || updated.UpiID == nil || *updated.UpiID != "tina.v@okicici" {
		t.Fatalf("unexpected profile: %+v", updated)
	}

	// Reject bad UPI ID & empty payload
	if r := doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/members/me", "friend-tok", map[string]any{"upiId": "not-a-upi"}); r.Code != http.StatusBadRequest {
		t.Errorf("invalid upiId: expected 400, got %d", r.Code)
	}
	if r := doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/members/me", "friend-tok", map[string]any{}); r.Code != http.StatusBadRequest {
		t.Errorf("empty profile update: expected 400, got %d", r.Code)
	}

	// Non-member cannot list members or update profile
	if r := doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID+"/members", "viewer-tok", nil); r.Code != http.StatusForbidden {
		t.Errorf("non-member list members: expected 403, got %d", r.Code)
	}

	// Owner demotes friend to viewer; viewer can list members & update own profile but cannot change roles
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/members/"+joined.Member.ID+"/role", "owner-tok", map[string]any{
		"role": "viewer",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner change role: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if r := doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/members/"+joined.Member.ID+"/role", "friend-tok", map[string]any{"role": "editor"}); r.Code != http.StatusForbidden {
		t.Errorf("viewer change role: expected 403, got %d", r.Code)
	}
	if r := doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID+"/members", "friend-tok", nil); r.Code != http.StatusOK {
		t.Errorf("viewer list members: expected 200, got %d", r.Code)
	}

	// Cannot demote sole owner
	membersRec := doJSON(t, router, http.MethodGet, "/api/trips/"+trip.ID+"/members", "owner-tok", nil)
	var members []TripMemberDTO
	if err := json.Unmarshal(membersRec.Body.Bytes(), &members); err != nil {
		t.Fatalf("decode members: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("expected 2 members, got %d", len(members))
	}
	var ownerMemberID string
	for _, m := range members {
		if m.UserID == "usr_owner" {
			ownerMemberID = m.ID
		}
	}
	if r := doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/members/"+ownerMemberID+"/role", "owner-tok", map[string]any{"role": "editor"}); r.Code != http.StatusBadRequest {
		t.Errorf("sole owner demotion: expected 400, got %d", r.Code)
	}

	// Clear upiId with empty string
	rec = doJSON(t, router, http.MethodPatch, "/api/trips/"+trip.ID+"/members/me", "friend-tok", map[string]any{"upiId": ""})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear upiId: expected 200, got %d", rec.Code)
	}
	var cleared TripMemberDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil || cleared.UpiID != nil {
		t.Fatalf("expected cleared upiId, got %+v (err=%v)", cleared, err)
	}
}
