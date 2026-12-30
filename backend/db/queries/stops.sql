-- name: ListStopsByTrip :many
SELECT *
FROM stops
WHERE trip_id = $1
ORDER BY day_number ASC, order_index ASC, start_time ASC, id ASC;

-- name: GetStopByID :one
SELECT *
FROM stops
WHERE trip_id = $1 AND id = $2;

-- name: GetNextStopOrderIndex :one
SELECT COALESCE(MAX(order_index) + 1, 0)::int AS next_index
FROM stops
WHERE trip_id = $1 AND day_number = $2;

-- name: CreateStop :one
INSERT INTO stops (
    trip_id,
    day_number,
    date,
    order_index,
    external_place_id,
    name,
    lat,
    lng,
    start_time,
    duration_mins,
    category,
    environment,
    opening_hours_raw,
    is_locked,
    currency,
    cost_source,
    estimated_cost_minor,
    actual_cost_minor,
    refunded_amount_minor,
    status,
    disruption_reason
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21
)
RETURNING *;

-- name: UpdateStop :one
UPDATE stops
SET
    day_number = $3,
    date = $4,
    order_index = $5,
    external_place_id = $6,
    name = $7,
    lat = $8,
    lng = $9,
    start_time = $10,
    duration_mins = $11,
    category = $12,
    environment = $13,
    opening_hours_raw = $14,
    is_locked = $15,
    currency = $16,
    cost_source = $17,
    estimated_cost_minor = $18,
    actual_cost_minor = $19,
    refunded_amount_minor = $20,
    status = $21,
    disruption_reason = $22,
    updated_at = now()
WHERE trip_id = $1 AND id = $2
RETURNING *;

-- name: DeleteStop :execrows
DELETE FROM stops
WHERE trip_id = $1 AND id = $2;

-- name: UpdateStopLock :one
UPDATE stops
SET
    is_locked = $3,
    updated_at = now()
WHERE trip_id = $1 AND id = $2
RETURNING *;

-- name: ReorderStop :one
UPDATE stops
SET
    day_number = $3,
    order_index = $4,
    date = COALESCE(sqlc.narg(date), date),
    updated_at = now()
WHERE trip_id = $1 AND id = $2
RETURNING *;
