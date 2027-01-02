-- Catalogue CRUD (§9.4, offset pagination §8.4).
-- Categories, units, and expense_categories are global canonical tables with integer identity PKs;
-- per-store membership, soft-delete tombstones, and server_seq live on store_* join tables.

-- ---------------------------------------------------------------- categories --

-- name: UpsertGlobalCategory :one
INSERT INTO categories (name, slug)
VALUES ($1, $2)
ON CONFLICT (slug) DO UPDATE SET name = categories.name
RETURNING *;

-- name: AttachStoreCategory :one
INSERT INTO store_categories (store_id, category_id)
VALUES ($1, $2)
ON CONFLICT (store_id, category_id) DO UPDATE
SET deleted_at = NULL,
    is_active = true,
    server_seq = nextval('global_seq'),
    updated_at = now()
RETURNING *;

-- name: GetCategory :one
SELECT c.id, sc.store_id, c.name, c.slug, sc.is_active,
       sc.created_at, sc.updated_at, sc.deleted_at, sc.server_seq
FROM store_categories sc
JOIN categories c ON c.id = sc.category_id
WHERE sc.store_id = $1 AND c.id = $2 AND sc.deleted_at IS NULL;

-- name: GetCategoryBySlug :one
SELECT c.id, sc.store_id, c.name, c.slug, sc.is_active,
       sc.created_at, sc.updated_at, sc.deleted_at, sc.server_seq
FROM store_categories sc
JOIN categories c ON c.id = sc.category_id
WHERE sc.store_id = $1 AND c.slug = $2 AND sc.deleted_at IS NULL;

-- name: GetCategoryByName :one
SELECT c.id, sc.store_id, c.name, c.slug, sc.is_active,
       sc.created_at, sc.updated_at, sc.deleted_at, sc.server_seq
FROM store_categories sc
JOIN categories c ON c.id = sc.category_id
WHERE sc.store_id = $1 AND lower(c.name) = lower($2) AND sc.deleted_at IS NULL;

-- name: ListCategories :many
SELECT c.id, sc.store_id, c.name, c.slug, sc.is_active,
       sc.created_at, sc.updated_at, sc.deleted_at, sc.server_seq
FROM store_categories sc
JOIN categories c ON c.id = sc.category_id
WHERE sc.store_id = sqlc.arg('store_id') AND sc.deleted_at IS NULL
  AND (sqlc.narg('search')::text IS NULL OR c.name ILIKE '%' || sqlc.narg('search')::text || '%')
ORDER BY c.name, c.id
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: CountCategories :one
SELECT count(*)
FROM store_categories sc
JOIN categories c ON c.id = sc.category_id
WHERE sc.store_id = sqlc.arg('store_id') AND sc.deleted_at IS NULL
  AND (sqlc.narg('search')::text IS NULL OR c.name ILIKE '%' || sqlc.narg('search')::text || '%');

-- Soft delete detaches the store link and bumps server_seq so offline devices receive a tombstone (§7.4).
-- name: SoftDeleteCategory :one
UPDATE store_categories sc
SET deleted_at = now(), is_active = false,
    server_seq = nextval('global_seq'), updated_at = now()
FROM categories c
WHERE sc.store_id = $1 AND sc.category_id = $2 AND sc.deleted_at IS NULL AND c.id = sc.category_id
RETURNING c.id, sc.store_id, c.name, c.slug, sc.is_active,
          sc.created_at, sc.updated_at, sc.deleted_at, sc.server_seq;

-- name: ReassignProductsCategory :exec
UPDATE products
SET category_id = $3,
    server_seq = nextval('global_seq'),
    updated_at = now()
WHERE store_id = $1 AND category_id = $2 AND deleted_at IS NULL;

-- §9.4: deleting a category that still has products is 409 STATE_CONFLICT.
-- name: CountProductsInCategory :one
SELECT count(*) FROM products
WHERE store_id = sqlc.arg('store_id') AND category_id = sqlc.arg('category_id')::integer
  AND deleted_at IS NULL;

-- Cross-store suggestion pool: global canonical table, no tenant/store IDs.
-- name: SuggestCategoryNames :many
SELECT name
FROM categories
WHERE (sqlc.narg('search')::text IS NULL OR name ILIKE '%' || sqlc.narg('search')::text || '%')
ORDER BY name ASC
LIMIT sqlc.arg('limit');

-- ---------------------------------------------------------------- units --

-- name: UpsertGlobalUnit :one
INSERT INTO units (name)
VALUES ($1)
ON CONFLICT (lower(name)) DO UPDATE SET name = units.name
RETURNING *;

-- name: AttachStoreUnit :one
INSERT INTO store_units (store_id, unit_id)
VALUES ($1, $2)
ON CONFLICT (store_id, unit_id) DO UPDATE
SET deleted_at = NULL,
    server_seq = nextval('global_seq'),
    updated_at = now()
RETURNING *;

-- name: GetUnit :one
SELECT u.id, su.store_id, u.name,
       su.created_at, su.updated_at, su.deleted_at, su.server_seq
FROM store_units su
JOIN units u ON u.id = su.unit_id
WHERE su.store_id = $1 AND u.id = $2 AND su.deleted_at IS NULL;

-- name: GetUnitByName :one
SELECT u.id, su.store_id, u.name,
       su.created_at, su.updated_at, su.deleted_at, su.server_seq
FROM store_units su
JOIN units u ON u.id = su.unit_id
WHERE su.store_id = $1 AND lower(u.name) = lower($2) AND su.deleted_at IS NULL;

-- name: ListUnits :many
SELECT u.id, su.store_id, u.name,
       su.created_at, su.updated_at, su.deleted_at, su.server_seq
FROM store_units su
JOIN units u ON u.id = su.unit_id
WHERE su.store_id = sqlc.arg('store_id') AND su.deleted_at IS NULL
  AND (sqlc.narg('search')::text IS NULL OR u.name ILIKE '%' || sqlc.narg('search')::text || '%')
ORDER BY u.name, u.id
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: CountUnits :one
SELECT count(*)
FROM store_units su
JOIN units u ON u.id = su.unit_id
WHERE su.store_id = sqlc.arg('store_id') AND su.deleted_at IS NULL
  AND (sqlc.narg('search')::text IS NULL OR u.name ILIKE '%' || sqlc.narg('search')::text || '%');

-- name: SoftDeleteUnit :one
UPDATE store_units su
SET deleted_at = now(),
    server_seq = nextval('global_seq'), updated_at = now()
FROM units u
WHERE su.store_id = $1 AND su.unit_id = $2 AND su.deleted_at IS NULL AND u.id = su.unit_id
RETURNING u.id, su.store_id, u.name,
          su.created_at, su.updated_at, su.deleted_at, su.server_seq;

-- name: ReassignProductsUnit :exec
UPDATE products
SET unit_id = $3,
    server_seq = nextval('global_seq'),
    updated_at = now()
WHERE store_id = $1 AND unit_id = $2 AND deleted_at IS NULL;

-- name: CountProductsInUnit :one
SELECT count(*) FROM products
WHERE store_id = sqlc.arg('store_id') AND unit_id = sqlc.arg('unit_id')::integer AND deleted_at IS NULL;

-- Cross-store suggestion pool: global canonical table, no tenant/store IDs.
-- name: SuggestUnitNames :many
SELECT name
FROM units
WHERE (sqlc.narg('search')::text IS NULL OR name ILIKE '%' || sqlc.narg('search')::text || '%')
ORDER BY name ASC
LIMIT sqlc.arg('limit');

-- ---------------------------------------------------------------- expense_categories --

-- name: UpsertGlobalExpenseCategory :one
INSERT INTO expense_categories (name, slug)
VALUES ($1, $2)
ON CONFLICT (slug) DO UPDATE SET name = expense_categories.name
RETURNING *;

-- name: AttachStoreExpenseCategory :one
INSERT INTO store_expense_categories (store_id, category_id)
VALUES ($1, $2)
ON CONFLICT (store_id, category_id) DO UPDATE
SET deleted_at = NULL,
    is_active = true,
    server_seq = nextval('global_seq'),
    updated_at = now()
RETURNING *;

-- name: ListExpenseCategories :many
SELECT ec.id, sec.store_id, ec.name, ec.slug, sec.is_active,
       sec.created_at, sec.updated_at, sec.deleted_at, sec.server_seq
FROM store_expense_categories sec
JOIN expense_categories ec ON ec.id = sec.category_id
WHERE sec.store_id = $1 AND sec.deleted_at IS NULL
ORDER BY ec.name, ec.id;

-- name: GetExpenseCategoryBySlug :one
SELECT ec.id, sec.store_id, ec.name, ec.slug, sec.is_active,
       sec.created_at, sec.updated_at, sec.deleted_at, sec.server_seq
FROM store_expense_categories sec
JOIN expense_categories ec ON ec.id = sec.category_id
WHERE sec.store_id = $1 AND ec.slug = $2 AND sec.deleted_at IS NULL;
