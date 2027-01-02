-- name: CreateBillingOrder :one
INSERT INTO billing_orders (
  id, order_code, store_id, created_by_user_id,
  plan_code, cycle, months, device_seats, amount_idr,
  status, provider, snap_token, payment_url,
  new_store_name, new_store_timezone, is_seat_addon
)
VALUES (
  $1, $2, $3, $4,
  $5, $6, $7, $8, $9,
  $10, $11, $12, $13,
  $14, $15, $16
)
RETURNING *;

-- name: GetBillingOrderByCodeForUpdate :one
SELECT * FROM billing_orders
WHERE order_code = $1
LIMIT 1
FOR UPDATE;

-- name: SetBillingOrderSnap :one
UPDATE billing_orders
SET snap_token = sqlc.arg('snap_token'),
    payment_url = sqlc.arg('payment_url'),
    updated_at = now()
WHERE store_id = sqlc.arg('store_id') AND id = sqlc.arg('id')
RETURNING *;

-- name: MarkBillingOrderPaid :one
UPDATE billing_orders
SET status = 'paid',
    provider_ref = sqlc.arg('provider_ref'),
    payment_type = sqlc.arg('payment_type'),
    paid_at = sqlc.arg('paid_at'),
    updated_at = now()
WHERE order_code = sqlc.arg('order_code') AND status NOT IN ('paid', 'refunded')
RETURNING *;

-- name: UpdateBillingOrderStatus :one
UPDATE billing_orders
SET status = sqlc.arg('status'),
    provider_ref = CASE WHEN sqlc.arg('provider_ref')::text <> '' THEN sqlc.arg('provider_ref')::text ELSE provider_ref END,
    payment_type = CASE WHEN sqlc.arg('payment_type')::text <> '' THEN sqlc.arg('payment_type')::text ELSE payment_type END,
    updated_at = now()
WHERE order_code = sqlc.arg('order_code')
  AND (status <> 'paid' OR sqlc.arg('status')::text = 'refunded')
RETURNING *;

-- name: SetBillingOrderCreatedStore :one
UPDATE billing_orders
SET created_store_id = sqlc.arg('created_store_id'),
    updated_at = now()
WHERE order_code = sqlc.arg('order_code') AND created_store_id IS NULL
RETURNING *;

-- name: ListBillingOrdersByStore :many
SELECT * FROM billing_orders
WHERE store_id = $1
ORDER BY created_at DESC
LIMIT $2;

-- name: CreateBillingOrderItem :one
INSERT INTO billing_order_items (order_id, store_id, device_seats, amount_idr)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: ListBillingOrderItemsByOrder :many
SELECT * FROM billing_order_items
WHERE order_id = $1
ORDER BY created_at ASC, id ASC;
