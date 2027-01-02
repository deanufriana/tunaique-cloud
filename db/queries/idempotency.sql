-- Request-level idempotency (§8.5.1), separate from sync op_id (§8.5.2).

-- IS NOT DISTINCT FROM matches NULL store_id rows for pre-tenant signup.
-- name: GetIdempotencyKey :one
SELECT * FROM idempotency_keys
WHERE key = $1 AND endpoint = $2 AND store_id IS NOT DISTINCT FROM sqlc.narg('store_id')::uuid;

-- Insert is the concurrency guard; losers re-read the winner's row.
-- name: CreateIdempotencyKey :one
INSERT INTO idempotency_keys (key, store_id, endpoint, request_hash, status_code, response_body)
VALUES (sqlc.arg('key')::text, sqlc.narg('store_id')::uuid, sqlc.arg('endpoint')::text,
        sqlc.arg('request_hash')::text, sqlc.arg('status_code')::integer,
        sqlc.arg('response_body')::jsonb)
ON CONFLICT (store_id, key, endpoint) DO NOTHING
RETURNING *;

-- ReplaceIdempotencyKey overwrites an expired row so a key can be replayed against its new response.
-- name: ReplaceIdempotencyKey :exec
INSERT INTO idempotency_keys (key, store_id, endpoint, request_hash, status_code, response_body)
VALUES (sqlc.arg('key')::text, sqlc.narg('store_id')::uuid, sqlc.arg('endpoint')::text,
        sqlc.arg('request_hash')::text, sqlc.arg('status_code')::integer,
        sqlc.arg('response_body')::jsonb)
ON CONFLICT (store_id, key, endpoint) DO UPDATE SET
  request_hash = EXCLUDED.request_hash,
  status_code = EXCLUDED.status_code,
  response_body = EXCLUDED.response_body,
  created_at = now();

-- §8.5.1: rows older than 7 days are swept by the background job.
-- name: DeleteIdempotencyKeysBefore :execrows
DELETE FROM idempotency_keys WHERE created_at < $1;

-- name: CountIdempotencyKeys :one
SELECT count(*) FROM idempotency_keys WHERE store_id = $1 AND endpoint = $2;
