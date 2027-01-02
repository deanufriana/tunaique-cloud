-- Expenses and expense categories CRUD (§9.8, offset pagination §8.4).

-- name: GetExpenseCategory :one
SELECT ec.id, sec.store_id, ec.name, ec.slug, sec.is_active,
       sec.created_at, sec.updated_at, sec.deleted_at, sec.server_seq
FROM store_expense_categories sec
JOIN expense_categories ec ON ec.id = sec.category_id
WHERE sec.store_id = $1 AND ec.id = $2 AND sec.deleted_at IS NULL;

-- name: SoftDeleteExpenseCategory :one
UPDATE store_expense_categories sec
SET deleted_at = now(),
    is_active = false,
    server_seq = nextval('global_seq'),
    updated_at = now()
FROM expense_categories ec
WHERE sec.store_id = $1 AND sec.category_id = $2 AND sec.deleted_at IS NULL AND ec.id = sec.category_id
RETURNING ec.id, sec.store_id, ec.name, ec.slug, sec.is_active,
          sec.created_at, sec.updated_at, sec.deleted_at, sec.server_seq;

-- name: ReassignExpensesCategory :exec
UPDATE expenses
SET category_id = $3,
    category_name = $4,
    server_seq = nextval('global_seq'),
    updated_at = now()
WHERE store_id = $1 AND category_id = $2 AND deleted_at IS NULL;

-- name: CountExpensesInCategory :one
SELECT count(*) FROM expenses
WHERE store_id = sqlc.arg('store_id')
  AND category_id = sqlc.arg('category_id')::integer
  AND deleted_at IS NULL;

-- name: CreateExpense :one
INSERT INTO expenses (
  id, store_id, category_id, category_name, description, amount,
  spent_on, paid_from, receipt_image_url, created_by, created_by_name,
  client_created_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING *;

-- name: GetExpense :one
SELECT * FROM expenses
WHERE store_id = $1 AND id = $2 AND deleted_at IS NULL;

-- name: ListExpenses :many
SELECT * FROM expenses
WHERE store_id = sqlc.arg('store_id') AND deleted_at IS NULL
  AND (sqlc.narg('from_date')::date IS NULL OR spent_on >= sqlc.narg('from_date')::date)
  AND (sqlc.narg('to_date')::date IS NULL OR spent_on <= sqlc.narg('to_date')::date)
  AND (sqlc.narg('category_id')::integer IS NULL OR category_id = sqlc.narg('category_id')::integer)
  AND (
    sqlc.narg('search')::text IS NULL
    OR description ILIKE '%' || sqlc.narg('search')::text || '%'
    OR category_name ILIKE '%' || sqlc.narg('search')::text || '%'
  )
ORDER BY spent_on DESC, created_at DESC, id DESC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: CountExpenses :one
SELECT count(*) FROM expenses
WHERE store_id = sqlc.arg('store_id') AND deleted_at IS NULL
  AND (sqlc.narg('from_date')::date IS NULL OR spent_on >= sqlc.narg('from_date')::date)
  AND (sqlc.narg('to_date')::date IS NULL OR spent_on <= sqlc.narg('to_date')::date)
  AND (sqlc.narg('category_id')::integer IS NULL OR category_id = sqlc.narg('category_id')::integer)
  AND (
    sqlc.narg('search')::text IS NULL
    OR description ILIKE '%' || sqlc.narg('search')::text || '%'
    OR category_name ILIKE '%' || sqlc.narg('search')::text || '%'
  );

-- name: UpdateExpense :one
UPDATE expenses
SET category_id = $3,
    category_name = $4,
    description = $5,
    amount = $6,
    spent_on = $7,
    paid_from = $8,
    server_seq = nextval('global_seq'),
    updated_at = now()
WHERE store_id = $1 AND id = $2 AND deleted_at IS NULL
RETURNING *;

-- Soft delete bumps server_seq so offline devices receive a tombstone (§7.4).
-- name: SoftDeleteExpense :one
UPDATE expenses
SET deleted_at = now(),
    server_seq = nextval('global_seq'),
    updated_at = now()
WHERE store_id = $1 AND id = $2 AND deleted_at IS NULL
RETURNING *;
