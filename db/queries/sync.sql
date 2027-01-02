-- Delta sync feed (§7.4, §9.11).
-- All change queries filter `server_seq > since` and withhold rows newer than the
-- grace cutoff (`updated_at <= cutoff`) so uncommitted lower-seq writes cannot be skipped.

-- name: GetLatestStoreSeq :one
SELECT GREATEST(
  COALESCE((SELECT max(p.server_seq) FROM products p WHERE p.store_id = sqlc.arg('store_id')::uuid AND (sqlc.narg('cutoff')::timestamptz IS NULL OR p.updated_at <= sqlc.narg('cutoff')::timestamptz)), 0),
  COALESCE((SELECT max(sc.server_seq) FROM store_categories sc WHERE sc.store_id = sqlc.arg('store_id')::uuid AND (sqlc.narg('cutoff')::timestamptz IS NULL OR sc.updated_at <= sqlc.narg('cutoff')::timestamptz)), 0),
  COALESCE((SELECT max(su.server_seq) FROM store_units su WHERE su.store_id = sqlc.arg('store_id')::uuid AND (sqlc.narg('cutoff')::timestamptz IS NULL OR su.updated_at <= sqlc.narg('cutoff')::timestamptz)), 0),
  COALESCE((SELECT max(sec.server_seq) FROM store_expense_categories sec WHERE sec.store_id = sqlc.arg('store_id')::uuid AND (sqlc.narg('cutoff')::timestamptz IS NULL OR sec.updated_at <= sqlc.narg('cutoff')::timestamptz)), 0),
  COALESCE((SELECT max(e.server_seq) FROM expenses e WHERE e.store_id = sqlc.arg('store_id')::uuid AND (sqlc.narg('cutoff')::timestamptz IS NULL OR e.updated_at <= sqlc.narg('cutoff')::timestamptz)), 0),
  COALESCE((SELECT max(t.server_seq) FROM transactions t WHERE t.store_id = sqlc.arg('store_id')::uuid AND (sqlc.narg('cutoff')::timestamptz IS NULL OR t.updated_at <= sqlc.narg('cutoff')::timestamptz)), 0)
)::bigint AS latest_seq;

-- name: SyncProducts :many
SELECT * FROM products
WHERE store_id = sqlc.arg('store_id')
  AND server_seq > sqlc.arg('since')
  AND (sqlc.narg('cutoff')::timestamptz IS NULL OR updated_at <= sqlc.narg('cutoff')::timestamptz)
ORDER BY server_seq ASC
LIMIT sqlc.arg('limit');

-- name: SyncCategories :many
SELECT c.id, sc.store_id, c.name, c.slug, sc.is_active,
       sc.created_at, sc.updated_at, sc.deleted_at, sc.server_seq
FROM store_categories sc
JOIN categories c ON c.id = sc.category_id
WHERE sc.store_id = sqlc.arg('store_id')
  AND sc.server_seq > sqlc.arg('since')
  AND (sqlc.narg('cutoff')::timestamptz IS NULL OR sc.updated_at <= sqlc.narg('cutoff')::timestamptz)
ORDER BY sc.server_seq ASC
LIMIT sqlc.arg('limit');

-- name: SyncUnits :many
SELECT u.id, su.store_id, u.name,
       su.created_at, su.updated_at, su.deleted_at, su.server_seq
FROM store_units su
JOIN units u ON u.id = su.unit_id
WHERE su.store_id = sqlc.arg('store_id')
  AND su.server_seq > sqlc.arg('since')
  AND (sqlc.narg('cutoff')::timestamptz IS NULL OR su.updated_at <= sqlc.narg('cutoff')::timestamptz)
ORDER BY su.server_seq ASC
LIMIT sqlc.arg('limit');

-- name: SyncExpenseCategories :many
SELECT ec.id, sec.store_id, ec.name, ec.slug, sec.is_active,
       sec.created_at, sec.updated_at, sec.deleted_at, sec.server_seq
FROM store_expense_categories sec
JOIN expense_categories ec ON ec.id = sec.category_id
WHERE sec.store_id = sqlc.arg('store_id')
  AND sec.server_seq > sqlc.arg('since')
  AND (sqlc.narg('cutoff')::timestamptz IS NULL OR sec.updated_at <= sqlc.narg('cutoff')::timestamptz)
ORDER BY sec.server_seq ASC
LIMIT sqlc.arg('limit');

-- name: SyncExpenses :many
SELECT * FROM expenses
WHERE store_id = sqlc.arg('store_id')
  AND server_seq > sqlc.arg('since')
  AND (sqlc.narg('cutoff')::timestamptz IS NULL OR updated_at <= sqlc.narg('cutoff')::timestamptz)
ORDER BY server_seq ASC
LIMIT sqlc.arg('limit');

-- name: SyncTransactions :many
SELECT * FROM transactions
WHERE store_id = sqlc.arg('store_id')
  AND server_seq > sqlc.arg('since')
  AND (sqlc.narg('cutoff')::timestamptz IS NULL OR updated_at <= sqlc.narg('cutoff')::timestamptz)
ORDER BY server_seq ASC
LIMIT sqlc.arg('limit');
