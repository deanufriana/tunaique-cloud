-- name: CountStores :one
SELECT count(*) FROM stores WHERE deleted_at IS NULL;

-- Serializes first-run bootstrap so two concurrent signups cannot both see zero stores.
-- name: LockStoreBootstrap :exec
SELECT pg_advisory_xact_lock(hashtext('stores_bootstrap'));

-- RETURNING * / SELECT * is deliberate: it makes sqlc emit the canonical table model
-- (dbgen.Store), so the adapter needs one mapper instead of one per query.
-- name: CreateStore :one
INSERT INTO stores (
  id, name, address, phone, whatsapp, npwp, logo_url, timezone, currency,
  tax_rate, price_rounding, invoice_format, invoice_seq_width, city, province,
  registration_source
) VALUES (
  sqlc.arg('id')::uuid, sqlc.arg('name')::text, sqlc.arg('address')::text,
  sqlc.arg('phone')::text, sqlc.arg('whatsapp')::text, sqlc.arg('npwp')::text,
  sqlc.arg('logo_url')::text, sqlc.arg('timezone')::text, sqlc.arg('currency')::text,
  sqlc.arg('tax_rate')::numeric, sqlc.arg('price_rounding')::integer,
  sqlc.arg('invoice_format')::text, sqlc.arg('invoice_seq_width')::integer,
  sqlc.narg('city')::text, sqlc.narg('province')::text,
  sqlc.arg('registration_source')::text
)
RETURNING *;

-- name: GetStore :one
SELECT * FROM stores
WHERE id = $1 AND deleted_at IS NULL;

-- name: GetStoreBySlug :one
SELECT * FROM stores
WHERE lower(slug) = lower($1) AND deleted_at IS NULL;

-- name: ListStoresForUser :many
SELECT s.*, m.role, m.status AS member_status
FROM store_members m
JOIN stores s ON s.id = m.store_id
WHERE m.user_id = $1 AND m.deleted_at IS NULL AND s.deleted_at IS NULL
ORDER BY s.name;

-- name: ListAllStores :many
SELECT * FROM stores
WHERE deleted_at IS NULL
ORDER BY created_at;

-- name: UpdateStore :one
UPDATE stores SET
  name           = COALESCE(sqlc.narg('name'), name),
  address        = COALESCE(sqlc.narg('address'), address),
  city           = COALESCE(sqlc.narg('city'), city),
  province       = COALESCE(sqlc.narg('province'), province),
  phone          = COALESCE(sqlc.narg('phone'), phone),
  whatsapp       = COALESCE(sqlc.narg('whatsapp'), whatsapp),
  npwp           = COALESCE(sqlc.narg('npwp'), npwp),
  logo_url       = COALESCE(sqlc.narg('logo_url'), logo_url),
  timezone       = COALESCE(sqlc.narg('timezone'), timezone),
  slug           = CASE WHEN sqlc.arg('clear_slug')::boolean THEN NULL ELSE COALESCE(sqlc.narg('slug'), slug) END,
  tax_rate       = COALESCE(sqlc.narg('tax_rate'), tax_rate),
  price_rounding = COALESCE(sqlc.narg('price_rounding'), price_rounding),
  invoice_format = COALESCE(sqlc.narg('invoice_format'), invoice_format),
  invoice_seq_width = COALESCE(sqlc.narg('invoice_seq_width'), invoice_seq_width),
  is_active      = COALESCE(sqlc.narg('is_active'), is_active),
  updated_at     = now()
WHERE id = sqlc.arg('store_id') AND deleted_at IS NULL
RETURNING *;

-- name: SoftDeleteStore :exec
UPDATE stores SET deleted_at = now(), is_active = false, updated_at = now()
WHERE id = $1 AND deleted_at IS NULL;

-- name: GetStoreSettings :one
SELECT settings FROM stores
WHERE id = $1 AND deleted_at IS NULL;

-- name: UpsertStoreSettingKey :exec
UPDATE stores
SET settings = jsonb_set(
      CASE WHEN settings ? sqlc.arg('group_name')::text THEN settings
           ELSE jsonb_set(settings, ARRAY[sqlc.arg('group_name')::text], '{}'::jsonb, true)
      END,
      ARRAY[sqlc.arg('group_name')::text, sqlc.arg('key')::text],
      sqlc.arg('value')::jsonb,
      true
    ),
    updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND deleted_at IS NULL;

-- §6.6 guard 2 needs a sample of already-issued numbers so a template change can be
-- checked for shape compatibility before it can produce a duplicate invoice_no.
-- name: SampleInvoiceNos :many
SELECT invoice_no
FROM transactions
WHERE store_id = sqlc.arg('store_id')
ORDER BY created_at DESC
LIMIT sqlc.arg('limit');