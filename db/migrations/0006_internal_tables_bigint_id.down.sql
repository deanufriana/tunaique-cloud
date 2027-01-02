-- 0006_internal_tables_bigint_id.down.sql
-- Converting bigint identity PKs back to original UUIDs is irreversible without a backup.
SELECT 1;
