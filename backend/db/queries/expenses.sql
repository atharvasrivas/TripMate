-- name: ListExpensesByTrip :many
SELECT *
FROM expenses
WHERE trip_id = $1
ORDER BY created_at DESC, id DESC;

-- name: GetExpenseByID :one
SELECT *
FROM expenses
WHERE trip_id = $1 AND id = $2;

-- name: CreateExpense :one
INSERT INTO expenses (
    trip_id,
    stop_id,
    paid_by_member_id,
    title,
    type,
    amount_minor,
    currency,
    split_type
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8
)
RETURNING *;

-- name: DeleteExpense :execrows
DELETE FROM expenses
WHERE trip_id = $1 AND id = $2;

-- name: ListExpenseSplitsByTrip :many
SELECT es.*
FROM expense_splits es
INNER JOIN expenses e ON e.id = es.expense_id
WHERE e.trip_id = $1
ORDER BY es.expense_id, es.member_id;

-- name: ListExpenseSplitsByExpense :many
SELECT *
FROM expense_splits
WHERE expense_id = $1
ORDER BY member_id;

-- name: CreateExpenseSplit :one
INSERT INTO expense_splits (
    expense_id,
    member_id,
    share_minor,
    percentage
) VALUES (
    $1, $2, $3, $4
)
RETURNING *;

-- name: CancelStop :one
UPDATE stops
SET
    status = 'cancelled',
    refunded_amount_minor = $3,
    disruption_reason = $4,
    updated_at = now()
WHERE trip_id = $1 AND id = $2
RETURNING *;
