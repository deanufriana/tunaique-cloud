-- 0007_simplify_schema:
-- 1. Drop unused/redundant indexes.
-- 2. Drop unused `customers` and write-only `sync_conflicts` tables.
-- 3. Collapse `settings` rows into a single `stores.settings` jsonb column.

-- ---------------------------------------------------------------- indexes --
DROP INDEX IF EXISTS global_products_name_trgm;
DROP INDEX IF EXISTS stock_movements_seq_idx;
DROP INDEX IF EXISTS transactions_device_seq_idx;
DROP INDEX IF EXISTS devices_store_idx;

-- ---------------------------------------------------------------- unused tables --
ALTER TABLE transactions
  DROP CONSTRAINT IF EXISTS transactions_store_id_customer_id_fkey;

DROP TABLE IF EXISTS customers;
DROP TABLE IF EXISTS sync_conflicts;

-- ---------------------------------------------------------------- collapse settings --
ALTER TABLE stores
  ADD COLUMN settings jsonb NOT NULL DEFAULT '{}'::jsonb;

UPDATE stores s
SET settings = COALESCE(sub.doc, '{}'::jsonb)
FROM (
  SELECT store_id, jsonb_object_agg(group_name, group_obj) AS doc
  FROM (
    SELECT store_id, group_name, jsonb_object_agg(key, value) AS group_obj
    FROM settings
    GROUP BY store_id, group_name
  ) g
  GROUP BY store_id
) sub
WHERE s.id = sub.store_id;

DROP TABLE settings;
