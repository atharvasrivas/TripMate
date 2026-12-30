package auth

import "context"

// Role mirrors the trip_members.role enum in Neon Postgres.
type Role string

const (
	RoleViewer Role = "viewer"
	RoleEditor Role = "editor"
	RoleOwner  Role = "owner"
)

// MembershipLookup abstracts fetching a user's role for a given tripId.
type MembershipLookup interface {
	GetTripMemberRole(ctx context.Context, tripID, userID string) (Role, bool, error)
}

// HasAtLeastRole returns true when actual satisfies the required minimum role.
func HasAtLeastRole(actual, required Role) bool {
	return roleRank(actual) >= roleRank(required) && roleRank(actual) > 0
}

func roleRank(r Role) int {
	switch r {
	case RoleViewer:
		return 1
	case RoleEditor:
		return 2
	case RoleOwner:
		return 3
	default:
		return 0
	}
}
