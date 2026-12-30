-- name: GetTripByInviteCode :one
SELECT *
FROM trips
WHERE UPPER(TRIM(invite_code)) = UPPER(TRIM($1));

-- name: UpdateTripInviteCode :one
UPDATE trips
SET
    invite_code = $2,
    updated_at = now()
WHERE id = $1
RETURNING invite_code;

-- name: InsertTripMemberIfNotExists :one
INSERT INTO trip_members (
    trip_id,
    user_id,
    display_name,
    role,
    joined_via_code
) VALUES (
    $1, $2, $3, $4, $5
)
ON CONFLICT (trip_id, user_id) DO NOTHING
RETURNING *;

-- name: GetTripMemberByUser :one
SELECT *
FROM trip_members
WHERE trip_id = $1 AND user_id = $2;

-- name: GetTripMemberByID :one
SELECT *
FROM trip_members
WHERE trip_id = $1 AND id = $2;

-- name: ListTripMembers :many
SELECT *
FROM trip_members
WHERE trip_id = $1
ORDER BY
    CASE role
        WHEN 'owner' THEN 0
        WHEN 'editor' THEN 1
        ELSE 2
    END,
    created_at ASC,
    id ASC;

-- name: UpdateTripMemberProfile :one
UPDATE trip_members
SET
    display_name = $3,
    upi_id = $4
WHERE trip_id = $1 AND user_id = $2
RETURNING *;

-- name: UpdateTripMemberRole :one
UPDATE trip_members
SET
    role = $3
WHERE trip_id = $1 AND id = $2
RETURNING *;

-- name: CountTripOwners :one
SELECT COUNT(*)::int AS owner_count
FROM trip_members
WHERE trip_id = $1 AND role = 'owner';
