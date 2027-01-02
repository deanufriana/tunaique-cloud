-- name: GetLiveLicense :one
SELECT * FROM licenses
WHERE store_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL
LIMIT 1;

-- name: GetLiveLicenseForUpdate :one
SELECT * FROM licenses
WHERE store_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL
LIMIT 1
FOR UPDATE;

-- name: CreateLicense :one
INSERT INTO licenses (id, store_id, plan, mode, device_seats, starts_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: RenewLicense :one
UPDATE licenses SET
  plan         = sqlc.arg('plan'),
  mode         = sqlc.arg('mode'),
  device_seats = sqlc.arg('device_seats'),
  expires_at   = sqlc.arg('expires_at'),
  updated_at   = now()
WHERE store_id = sqlc.arg('store_id') AND revoked_at IS NULL AND deleted_at IS NULL
RETURNING *;

-- name: RevokeLicense :exec
UPDATE licenses SET revoked_at = now(), updated_at = now()
WHERE store_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL;

-- name: CountActiveSeats :one
SELECT COUNT(*) FROM license_seats
WHERE license_id = $1 AND revoked_at IS NULL;

-- name: GetSeat :one
SELECT * FROM license_seats
WHERE license_id = $1 AND device_id = $2 AND revoked_at IS NULL;

-- name: IsSeatRevoked :one
SELECT EXISTS(
  SELECT 1 FROM license_seats
  WHERE license_id = $1 AND device_id = $2 AND revoked_at IS NOT NULL
);

-- name: UpsertSeat :one
INSERT INTO license_seats (license_id, store_id, device_id)
VALUES ($1, $2, $3)
ON CONFLICT (license_id, device_id) DO UPDATE SET last_seen_at = now(), updated_at = now(), revoked_at = NULL
RETURNING *;

-- name: CreateLicenseKey :one
INSERT INTO license_keys (id, key_hash, plan, mode, months, device_seats)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: GetLicenseKeyByHash :one
SELECT * FROM license_keys WHERE key_hash = $1 LIMIT 1;

-- name: RedeemLicenseKey :one
-- WHERE used_at IS NULL enforces single-use redemption.
UPDATE license_keys SET used_at = now(), used_store_id = $2
WHERE key_hash = $1 AND used_at IS NULL
RETURNING *;
