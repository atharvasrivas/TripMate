-- name: CreateTrip :one
INSERT INTO trips (
    owner_user_id,
    title,
    destination,
    timezone,
    start_date,
    end_date,
    currency,
    total_budget_minor,
    invite_code
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9
)
RETURNING *;

-- name: InsertTripOwner :one
INSERT INTO trip_members (
    trip_id,
    user_id,
    display_name,
    role,
    joined_via_code
) VALUES (
    $1, $2, $3, 'owner', $4
)
RETURNING *;

-- name: ListTripsByUser :many
SELECT t.*
FROM trips t
INNER JOIN trip_members tm ON tm.trip_id = t.id
WHERE tm.user_id = $1
ORDER BY t.start_date ASC, t.created_at DESC;

-- name: GetTripByID :one
SELECT *
FROM trips
WHERE id = $1;

-- name: UpdateTrip :one
UPDATE trips
SET
    title = $2,
    destination = $3,
    timezone = $4,
    start_date = $5,
    end_date = $6,
    currency = $7,
    total_budget_minor = $8,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: DeleteTrip :execrows
DELETE FROM trips
WHERE id = $1;

-- name: GetTripMemberRole :one
SELECT role
FROM trip_members
WHERE trip_id = $1 AND user_id = $2;
