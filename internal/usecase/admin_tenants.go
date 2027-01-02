package usecase

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/money"
	"tunaique-cloud/internal/repository"
)

func (s *adminService) ListTenants(
	ctx context.Context, auth AuthInput, in TenantFilterInput,
) (TenantPage, error) {
	if err := requireSuperAdmin(auth.Actor); err != nil {
		return TenantPage{}, err
	}
	// An unrecognised filter value is a 400, not an empty page. A directory that answers "no
	// matches" for a typo'd filter is a directory an operator cannot trust.
	var fields []domain.FieldError
	if len(in.Search) > 120 {
		fields = append(fields, domain.FieldError{Field: "search", Message: "must be 120 characters or fewer"})
	}
	for _, f := range []struct {
		name, value string
		allowed     []string
	}{
		{"licenseState", in.LicenseState, licenseStates},
		{"mode", in.Mode, []string{string(domain.ModeOffline), string(domain.ModeOnline)}},
		{"syncStatus", in.SyncStatus, syncStates},
	} {
		if f.value != "" && !slices.Contains(f.allowed, f.value) {
			fields = append(fields, domain.FieldError{
				Field: f.name, Message: "must be " + strings.Join(f.allowed, ", "),
			})
		}
	}
	if len(fields) > 0 {
		return TenantPage{}, domain.NewValidation("invalid filter", fields...)
	}
	page, perPage := offsetPage(in.Page, in.PerPage)

	rows, total, err := s.repos.Admin.ListTenants(ctx, repository.TenantFilter{
		Search:       strPtrIfSet(in.Search),
		LicenseState: strPtrIfSet(in.LicenseState),
		Mode:         strPtrIfSet(in.Mode),
		IsActive:     in.IsActive,
		SyncStatus:   strPtrIfSet(in.SyncStatus),
		City:         strPtrIfSet(in.City),
		Province:     strPtrIfSet(in.Province),
		CreatedFrom:  in.CreatedFrom,
		CreatedTo:    in.CreatedTo,
		Limit:        perPage,
		Offset:       (page - 1) * perPage,
	})
	if err != nil {
		return TenantPage{}, err
	}
	data := make([]TenantSummary, 0, len(rows))
	for _, r := range rows {
		data = append(data, s.summaryFrom(r))
	}
	return TenantPage{
		Data: data, Total: total, Page: page, PerPage: perPage,
		HasMore: int64(page*perPage) < total,
	}, nil
}

func (s *adminService) GetTenant(
	ctx context.Context, auth AuthInput, storeID uuid.UUID,
) (TenantDetail, error) {
	if err := requireSuperAdmin(auth.Actor); err != nil {
		return TenantDetail{}, err
	}
	store, err := s.repos.Store.Get(ctx, storeID)
	if err != nil {
		return TenantDetail{}, err
	}
	// An exact id, not a name search. The directory's `search` is a LIKE, so looking a tenant up
	// by name would match every shop whose name contains it ("Toko Budi" and "Toko Budi
	// Cabang" are each other's first hit) and the detail would then show the wrong owner and
	// no licence at all.
	rows, _, err := s.repos.Admin.ListTenants(ctx, repository.TenantFilter{
		StoreID: &storeID, Limit: 1,
	})
	if err != nil {
		return TenantDetail{}, err
	}
	if len(rows) != 1 {
		// The store exists (Store.Get succeeded) but the directory projection did not return
		// it. Reporting zeros here would silently invent "no licence, no owner", so this is a
		// server bug and is surfaced as one.
		return TenantDetail{}, fmt.Errorf("tenant %s missing from the directory projection", storeID)
	}
	summary := s.summaryFrom(rows[0])

	devices, err := s.devicesWithSeats(ctx, storeID)
	if err != nil {
		return TenantDetail{}, err
	}
	// The per-store reads are exact where the directory row was a LIKE match, so the device
	// counts here win over whatever the summary carried.
	summary.Devices = deviceCounts(devices)

	entries, err := s.repos.Audit.List(ctx, storeID, repository.AuditFilter{Limit: 20})
	if err != nil {
		return TenantDetail{}, err
	}
	return TenantDetail{
		TenantSummary: summary,
		Store:         storeDetail(store),
		Devices:       devices,
		Audit:         auditDTOs(entries),
	}, nil
}

func (s *adminService) ListAudit(
	ctx context.Context, auth AuthInput, storeID uuid.UUID, in AuditQuery,
) (AuditPage, error) {
	if err := requireSuperAdmin(auth.Actor); err != nil {
		return AuditPage{}, err
	}
	if _, err := s.repos.Store.Get(ctx, storeID); err != nil {
		return AuditPage{}, err
	}
	entries, err := s.repos.Audit.List(ctx, storeID, repository.AuditFilter{
		Action:         strPtrIfSet(in.Action),
		EntityType:     strPtrIfSet(in.EntityType),
		ActorID:        in.ActorID,
		From:           in.From,
		To:             in.To,
		AfterCreatedAt: in.AfterTime,
		AfterID:        in.AfterID,
		Limit:          in.Limit,
	})
	if err != nil {
		return AuditPage{}, err
	}
	page := AuditPage{Data: auditDTOs(entries)}
	if n := len(entries); n > 0 && in.Limit > 0 && n == in.Limit {
		last := entries[n-1]
		page.NextCursor = &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

// UpdateTenant changes administrative metadata. It is separate from PATCH /stores/{id} because
// that one is store-scoped: an operator editing a tenant that is not theirs has no current store,
// and a route that resolved scope from the caller's token could not serve this at all.
func (s *adminService) UpdateTenant(
	ctx context.Context, auth AuthInput, storeID uuid.UUID, in UpdateTenantInput,
) (domain.Store, error) {
	if err := requireSuperAdmin(auth.Actor); err != nil {
		return domain.Store{}, err
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
		return domain.Store{}, domain.NewValidation("store name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	var name *string
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		name = &trimmed
	}
	var after domain.Store
	err := s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		before, err := repos.Store.Get(ctx, storeID)
		if err != nil {
			return err
		}
		// BR-003: a tenant must keep an active owner. Check before writing so a rejected
		// deactivation leaves the store untouched.
		if in.IsActive != nil && !*in.IsActive {
			if err := s.requireActiveOwner(ctx, repos, storeID); err != nil {
				return err
			}
		}
		patch := repository.StorePatch{
			Name: name, City: in.City, Province: in.Province, IsActive: in.IsActive,
		}
		after, err = repos.Store.Update(ctx, storeID, patch)
		if err != nil {
			return err
		}
		return s.auditAdminWith(ctx, repos, auth, storeID, "store.update", "store", &storeID,
			map[string]any{
				"name": before.Name, "city": before.City, "province": before.Province,
				"isActive": before.IsActive,
			},
			map[string]any{
				"name": after.Name, "city": after.City, "province": after.Province,
				"isActive": after.IsActive,
			}, "",
		)
	})
	if err != nil {
		return domain.Store{}, err
	}
	return after, nil
}

func (s *adminService) summaryFrom(r repository.TenantSummary) TenantSummary {
	sum := TenantSummary{
		ID: r.ID, Name: r.Name, City: r.City, Province: r.Province,
		Phone: r.Phone, Whatsapp: r.Whatsapp, IsActive: r.IsActive,
		RegistrationSource: r.RegistrationSource, CreatedAt: r.CreatedAt,
		Owner: TenantOwnerDTO{
			UserID: r.Owner.UserID, Username: r.Owner.Username, Email: r.Owner.Email,
			FullName: r.Owner.FullName, Phone: r.Owner.Phone, Status: r.Owner.Status,
			Role: "owner",
		},
	}
	sum.Devices = TenantDevDTO{
		Count: r.Devices.Count, BlockedCount: r.Devices.BlockedCount,
		StaleCount: r.Devices.StaleCount, LastSyncAt: r.Devices.LastSyncAt,
		SyncStatus: syncStatus(r.Devices),
	}
	if r.License.Present {
		sum.License = s.licenseDTO(TenantLicDTO{
			Present: true, Plan: r.License.Plan, Mode: r.License.Mode,
			StartsAt: r.License.StartsAt, ExpiresAt: r.License.ExpiresAt,
			AdminNote: r.License.AdminNote, DeviceSeats: r.License.DeviceSeats,
		}, int(r.License.ActiveSeats))
	} else {
		sum.License = s.licenseDTO(TenantLicDTO{}, 0)
	}
	return sum
}

// syncStatus is the vocabulary the directory filter and the badge share, so a row can never be
// filtered under one label and badged under another.
func syncStatus(d repository.TenantDevices) string {
	switch {
	case d.Count == 0:
		return "none"
	case d.BlockedCount > 0:
		return "blocked"
	case d.LastSyncAt == nil:
		return "never"
	case d.StaleCount > 0:
		return "stale"
	default:
		return "healthy"
	}
}

func deviceCounts(devices []DeviceView) TenantDevDTO {
	out := TenantDevDTO{}
	var last *time.Time
	for _, d := range devices {
		out.Count++
		if d.SyncBlocked {
			out.BlockedCount++
		}
		if d.Stale {
			out.StaleCount++
		}
		if d.LastSyncAt != nil && (last == nil || d.LastSyncAt.After(*last)) {
			last = d.LastSyncAt
		}
	}
	out.LastSyncAt = last
	out.SyncStatus = syncStatus(repository.TenantDevices{
		Count: out.Count, BlockedCount: out.BlockedCount,
		StaleCount: out.StaleCount, LastSyncAt: last,
	})
	return out
}

func storeDetail(s domain.Store) StoreDetail {
	rate := money.FormatRateBP(s.TaxRateBP)
	return StoreDetail{
		ID: s.ID, Name: s.Name, Address: s.Address, City: s.City, Province: s.Province,
		Phone: s.Phone, Whatsapp: s.Whatsapp, NPWP: s.NPWP, Timezone: s.Timezone,
		Currency: s.Currency, TaxRate: rate, PriceRounding: s.PriceRounding,
		InvoiceFormat: s.InvoiceFormat, InvoiceSeqWidth: s.InvoiceSeqWidth,
		IsActive: s.IsActive, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
}

func auditDTOs(entries []repository.AuditEntry) []AuditEntry {
	out := make([]AuditEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, AuditEntry{
			ID: e.ID, ActorID: e.ActorID, Action: e.Action, EntityType: e.EntityType,
			EntityID: e.EntityID, Before: decodeJSON(e.Before), After: decodeJSON(e.After),
			CreatedAt: e.CreatedAt,
		})
	}
	return out
}

func (s *adminService) auditAdmin(
	ctx context.Context, auth AuthInput, storeID uuid.UUID,
	action, entityType string, entityID *uuid.UUID,
	before, after map[string]any, reason string,
) error {
	return s.auditAdminWith(ctx, s.repos, auth, storeID, action, entityType, entityID, before, after, reason)
}

func (s *adminService) auditAdminWith(
	ctx context.Context, repos repository.Repository, auth AuthInput, storeID uuid.UUID,
	action, entityType string, entityID *uuid.UUID,
	before, after map[string]any, reason string,
) error {
	e := repository.AuditEntry{
		StoreID: &storeID, ActorID: &auth.Actor.UserID,
		Action: action, EntityType: entityType, EntityID: entityID,
		Before: jsonRaw(before), After: jsonRaw(after),
	}
	if reason != "" {
		// The reason rides in the after-diff so one row carries the whole story. A separate
		// column would be a second place to forget it.
		payload := map[string]any{"reason": reason}
		maps.Copy(payload, after)
		e.After = jsonRaw(payload)
	}
	return repos.Audit.Create(ctx, e)
}
