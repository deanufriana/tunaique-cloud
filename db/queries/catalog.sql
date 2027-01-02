-- Seed-time catalogue count (§9.2). List/read/update/attach queries live in catalogue_crud.sql.

-- §6.3: the auto-generated product code retries on a unique violation, so the usecase
-- needs a cheap count of existing codes in the store.
-- name: CountProducts :one
SELECT count(*) FROM products WHERE store_id = $1 AND deleted_at IS NULL;
