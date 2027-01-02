-- 0005_global_catalogue_and_int_ids.down.sql
-- Global deduplication and integer ID conversion cannot be safely reversed to original UUIDs.
-- Restore from backup if a rollback is required.
SELECT 1;
