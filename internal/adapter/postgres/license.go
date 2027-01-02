package postgres

import (
	"context"
	"time"
	"uuid"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

type licenseRepo struct {
	q *dbgen.Queries
}

var _ repository.LicenseRepo = (*licenseRepo)(nil)

func (r *licenseRepo) GetLive(ctx context.Context, storeID uuid.UUID) (domain.License, error) {
	row, err := r.q.GetLiveLicense(ctx, toUUID(storeID))
	if err != nil {
		return domain.License{}, toDBErr(err)
	}
	return licenseFrom(row), nil
}

func (r *licenseRepo) GetLiveForUpdate(ctx context.Context, storeID uuid.UUID) (domain.License, error) {
	row, err := r.q.GetLiveLicenseForUpdate(ctx, toUUID(storeID))
	if err != nil {
		return domain.License{}, toDBErr(err)
	}
	return licenseFrom(row), nil
}

func (r *licenseRepo) Create(ctx context.Context, l domain.License) (domain.License, error) {
	row, err := r.q.CreateLicense(ctx, dbgen.CreateLicenseParams{
		ID:          toUUID(l.ID),
		StoreID:     toUUID(l.StoreID),
		Plan:        string(l.Plan),
		Mode:        string(l.Mode),
		DeviceSeats: int32(l.DeviceSeats),
		StartsAt:    toTimestamptz(l.StartsAt),
		ExpiresAt:   tsOrNil(l.ExpiresAt),
	})
	if err != nil {
		return domain.License{}, toDBErr(err)
	}
	return licenseFrom(row), nil
}

func (r *licenseRepo) Renew(
	ctx context.Context, storeID uuid.UUID, plan domain.Plan, mode domain.LicenseMode,
	seats int, expiresAt *time.Time,
) (domain.License, error) {
	row, err := r.q.RenewLicense(ctx, dbgen.RenewLicenseParams{
		Plan:        string(plan),
		Mode:        string(mode),
		DeviceSeats: int32(seats),
		ExpiresAt:   tsOrNil(expiresAt),
		StoreID:     toUUID(storeID),
	})
	if err != nil {
		return domain.License{}, toDBErr(err)
	}
	return licenseFrom(row), nil
}

func (r *licenseRepo) Revoke(ctx context.Context, storeID uuid.UUID) error {
	return toDBErr(r.q.RevokeLicense(ctx, toUUID(storeID)))
}

func (r *licenseRepo) CountSeats(ctx context.Context, licenseID uuid.UUID) (int, error) {
	n, err := r.q.CountActiveSeats(ctx, toUUID(licenseID))
	if err != nil {
		return 0, toDBErr(err)
	}
	return int(n), nil
}

func (r *licenseRepo) GetSeat(
	ctx context.Context, licenseID, deviceID uuid.UUID,
) (domain.LicenseSeat, error) {
	row, err := r.q.GetSeat(ctx, dbgen.GetSeatParams{
		LicenseID: toUUID(licenseID),
		DeviceID:  toUUID(deviceID),
	})
	if err != nil {
		return domain.LicenseSeat{}, toDBErr(err)
	}
	return licenseSeatFrom(row), nil
}

func (r *licenseRepo) IsSeatRevoked(
	ctx context.Context, licenseID, deviceID uuid.UUID,
) (bool, error) {
	revoked, err := r.q.IsSeatRevoked(ctx, dbgen.IsSeatRevokedParams{
		LicenseID: toUUID(licenseID),
		DeviceID:  toUUID(deviceID),
	})
	return revoked, toDBErr(err)
}

// UpsertSeat is what makes a licence check idempotent. A terminal that boots fifty times a
// day still holds exactly one seat, so the allowance is not spent by checking it.
func (r *licenseRepo) UpsertSeat(
	ctx context.Context, licenseID, storeID, deviceID uuid.UUID,
) (domain.LicenseSeat, error) {
	row, err := r.q.UpsertSeat(ctx, dbgen.UpsertSeatParams{
		LicenseID: toUUID(licenseID),
		StoreID:   toUUID(storeID),
		DeviceID:  toUUID(deviceID),
	})
	if err != nil {
		return domain.LicenseSeat{}, toDBErr(err)
	}
	return licenseSeatFrom(row), nil
}

func licenseFrom(row dbgen.License) domain.License {
	return domain.License{
		ID:          mustUUID(row.ID),
		StoreID:     mustUUID(row.StoreID),
		Plan:        domain.Plan(row.Plan),
		Mode:        domain.LicenseMode(row.Mode),
		DeviceSeats: int(row.DeviceSeats),
		StartsAt:    row.StartsAt.Time.UTC(),
		ExpiresAt:   tsPtr(row.ExpiresAt),
		RevokedAt:   tsPtr(row.RevokedAt),
		AdminNote:   row.AdminNote,
		CreatedAt:   row.CreatedAt.Time.UTC(),
		UpdatedAt:   row.UpdatedAt.Time.UTC(),
	}
}

func (r *licenseRepo) CreateKey(ctx context.Context, k domain.LicenseKey) (domain.LicenseKey, error) {
	row, err := r.q.CreateLicenseKey(ctx, dbgen.CreateLicenseKeyParams{
		ID:          toUUID(k.ID),
		KeyHash:     k.KeyHash,
		Plan:        string(k.Plan),
		Mode:        string(k.Mode),
		Months:      int32(k.Months),
		DeviceSeats: int32(k.DeviceSeats),
	})
	if err != nil {
		return domain.LicenseKey{}, toDBErr(err)
	}
	return licenseKeyFrom(row), nil
}

func (r *licenseRepo) GetKeyByHash(ctx context.Context, hash string) (domain.LicenseKey, error) {
	row, err := r.q.GetLicenseKeyByHash(ctx, hash)
	if err != nil {
		return domain.LicenseKey{}, toDBErr(err)
	}
	return licenseKeyFrom(row), nil
}

// RedeemKey marks the key used, but only while it is unused: the guard is in the SQL, so two
// concurrent redemptions leave one of them with no rows rather than both succeeding.
func (r *licenseRepo) RedeemKey(
	ctx context.Context, hash string, storeID uuid.UUID,
) (domain.LicenseKey, error) {
	row, err := r.q.RedeemLicenseKey(ctx, dbgen.RedeemLicenseKeyParams{
		KeyHash:     hash,
		UsedStoreID: toUUID(storeID),
	})
	if err != nil {
		return domain.LicenseKey{}, toDBErr(err)
	}
	return licenseKeyFrom(row), nil
}

func licenseKeyFrom(row dbgen.LicenseKey) domain.LicenseKey {
	return domain.LicenseKey{
		ID:          mustUUID(row.ID),
		KeyHash:     row.KeyHash,
		Plan:        domain.Plan(row.Plan),
		Mode:        domain.LicenseMode(row.Mode),
		Months:      int(row.Months),
		DeviceSeats: int(row.DeviceSeats),
		UsedAt:      tsPtr(row.UsedAt),
		UsedStoreID: uuidPtr(row.UsedStoreID),
		CreatedAt:   row.CreatedAt.Time.UTC(),
	}
}

func licenseSeatFrom(row dbgen.LicenseSeat) domain.LicenseSeat {
	return domain.LicenseSeat{
		ID:          row.ID.Int64,
		LicenseID:   mustUUID(row.LicenseID),
		StoreID:     mustUUID(row.StoreID),
		DeviceID:    mustUUID(row.DeviceID),
		FirstSeenAt: row.FirstSeenAt.Time.UTC(),
		LastSeenAt:  row.LastSeenAt.Time.UTC(),
		RevokedAt:   tsPtr(row.RevokedAt),
	}
}
