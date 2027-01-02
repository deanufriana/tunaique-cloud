-- §5.4: before_data/after_data hold a DIFF of changed fields, never a full row copy.
-- Named args are required here so sqlc keeps the column names instead of Column7..9.
-- name: InsertAuditLog :one
INSERT INTO audit_logs (
  store_id, actor_id, action, entity_type, entity_id,
  before_data, after_data, ip_address, user_agent
) VALUES (
  $1, $2, $3, $4, $5,
  sqlc.arg('before_data')::jsonb, sqlc.arg('after_data')::jsonb,
  sqlc.narg('ip_address')::inet, sqlc.arg('user_agent')
)
RETURNING *;

-- name: ListAuditLogs :many
SELECT id, store_id, actor_id, action, entity_type, entity_id, before_data, after_data,
  created_at
FROM audit_logs
WHERE store_id = sqlc.arg('store_id')
  AND (sqlc.narg('entity_type')::text IS NULL OR entity_type = sqlc.narg('entity_type')::text)
  AND (sqlc.narg('entity_id')::uuid IS NULL OR entity_id = sqlc.narg('entity_id')::uuid)
  AND (sqlc.narg('actor_id')::uuid IS NULL OR actor_id = sqlc.narg('actor_id')::uuid)
  AND (sqlc.narg('action')::text IS NULL OR action = sqlc.narg('action')::text)
  AND (sqlc.narg('from')::date IS NULL OR created_at >= sqlc.narg('from')::date)
  AND (sqlc.narg('to')::date IS NULL OR created_at < (sqlc.narg('to')::date + 1))
  AND (sqlc.narg('after_created_at')::timestamptz IS NULL
       OR (created_at, id) < (
            sqlc.narg('after_created_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg('limit');

-- name: GetAuditLog :one
SELECT id, store_id, actor_id, action, entity_type, entity_id, before_data, after_data,
  created_at
FROM audit_logs
WHERE store_id = $1 AND id = $2;
