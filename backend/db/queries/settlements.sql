-- name: ListSettlementTransfersByTrip :many
SELECT *
FROM settlement_transfers
WHERE trip_id = $1
ORDER BY amount_minor DESC, from_member_id ASC, to_member_id ASC;

-- name: GetSettlementTransferByID :one
SELECT *
FROM settlement_transfers
WHERE trip_id = $1 AND id = $2;

-- name: DeleteSettlementTransfersByTrip :exec
DELETE FROM settlement_transfers
WHERE trip_id = $1;

-- name: CreateSettlementTransfer :one
INSERT INTO settlement_transfers (
    trip_id,
    from_member_id,
    to_member_id,
    amount_minor,
    status
) VALUES (
    $1, $2, $3, $4, $5
)
RETURNING *;

-- name: UpdateSettlementTransferStatus :one
UPDATE settlement_transfers
SET
    status = $3,
    updated_at = now()
WHERE trip_id = $1 AND id = $2
RETURNING *;
