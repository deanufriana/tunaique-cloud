-- Price audit trail and pricing updates (RBAC §6.3, §7.2).

-- name: CreateProductPriceAudit :one
INSERT INTO product_price_audits (
  store_id, product_id,
  old_price, new_price, old_buy_price, new_buy_price,
  reason, changed_by
) VALUES (
  $1, $2, $3, $4, $5, $6, $7, $8
)
RETURNING *;

-- name: ListProductPriceAudits :many
SELECT * FROM product_price_audits
WHERE store_id = $1 AND product_id = $2
ORDER BY created_at DESC
LIMIT $3;

-- name: UpdateProductPricing :one
UPDATE products SET
  sell_price = COALESCE(sqlc.narg('sell_price'), sell_price),
  buy_price  = COALESCE(sqlc.narg('buy_price'), buy_price),
  min_price  = COALESCE(sqlc.narg('min_price'), min_price),
  updated_at = now()
WHERE store_id = sqlc.arg('store_id') AND id = sqlc.arg('product_id') AND deleted_at IS NULL
RETURNING *;

-- name: ListStoreSupervisorsWithPIN :many
SELECT
  sm.user_id,
  u.full_name,
  sm.supervisor_pin_hash
FROM store_members sm
JOIN users u ON u.id = sm.user_id
WHERE sm.store_id = $1
  AND sm.status = 'active'
  AND u.status = 'active'
  AND (sm.role IN ('owner', 'admin') OR sm.can_override_price = true)
  AND sm.supervisor_pin_hash IS NOT NULL
  AND sm.supervisor_pin_hash <> '';
