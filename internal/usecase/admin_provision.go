package usecase

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/pkg/validation"
	"tunaique-cloud/internal/repository"
)

// ProvisionTenant creates a tenant for an assisted or offline sale (BR-003).
//
// It is one transaction: store, owner identity (or an attachment to an existing one), owner
// membership, store defaults, the trial and any requested licence. A half-provisioned tenant is
// the failure this exists to prevent.
func (s *adminService) ProvisionTenant(
	ctx context.Context, auth AuthInput, in ProvisionTenantInput,
) (TenantDetail, error) {
	if err := requireSuperAdmin(auth.Actor); err != nil {
		return TenantDetail{}, err
	}
	name := strings.TrimSpace(in.Store.Name)
	if name == "" {
		return TenantDetail{}, domain.NewValidation("store name is required",
			domain.FieldError{Field: "store.name", Message: "is required"})
	}
	tz := cmp.Or(in.Store.Timezone, "Asia/Jakarta")
	if _, err := time.LoadLocation(tz); err != nil {
		return TenantDetail{}, domain.NewValidation("unknown timezone",
			domain.FieldError{Field: "store.timezone", Message: tz})
	}

	// The owner half: an existing identity is attached, never duplicated (BR-003).
	var owner domain.User
	var createUser bool
	if in.OwnerID != uuid.Nil() {
		found, err := s.repos.User.Get(ctx, in.OwnerID)
		if err != nil {
			return TenantDetail{}, err
		}
		owner = found
	} else {
		var fields []domain.FieldError
		if err := validation.ValidateUsername(in.Username); err != nil {
			fields = append(fields, domain.FieldError{Field: "owner.username", Message: err.Error()})
		}
		if err := validation.ValidateEmail(in.Email); err != nil {
			fields = append(fields, domain.FieldError{Field: "owner.email", Message: err.Error()})
		}
		if strings.TrimSpace(in.FullName) == "" {
			fields = append(fields, domain.FieldError{Field: "owner.fullName", Message: "is required"})
		}
		if err := validation.ValidatePassword(in.Password); err != nil {
			fields = append(fields, domain.FieldError{Field: "owner.password", Message: err.Error()})
		}
		if len(fields) > 0 {
			return TenantDetail{}, domain.NewValidation("invalid owner", fields...)
		}
		hash, err := s.tokens.HashPassword(in.Password)
		if err != nil {
			return TenantDetail{}, err
		}
		owner = domain.User{
			ID:       uuid.NewV7(),
			Username: strings.ToLower(strings.TrimSpace(in.Username)),
			Email:    strings.ToLower(strings.TrimSpace(in.Email)),
			FullName: strings.TrimSpace(in.FullName),
			Phone:    strings.TrimSpace(in.Phone),
			// Deliberately no password reset token and no email: this deployment has no mail
			// transport, so claiming one would be a lie. The operator hands the owner the
			// password out of band, or resets it later through the admin reset endpoint.
			PasswordHash: hash,
			Status:       "active",
			CreatedAt:    s.now(),
			UpdatedAt:    s.now(),
		}
		createUser = true
	}

	store := domain.Store{
		ID: uuid.NewV7(), Name: name,
		Address: strings.TrimSpace(in.Store.Address), City: strings.TrimSpace(in.Store.City),
		Province: strings.TrimSpace(in.Store.Province), Phone: in.Store.Phone,
		Whatsapp: in.Store.Whatsapp, NPWP: in.Store.NPWP,
		RegistrationSource: "manual",
		Timezone:           tz, Currency: "IDR",
		TaxRateBP: 1100, PriceRounding: in.Store.PriceRounding,
		InvoiceFormat:   firstNonEmpty(in.Store.InvoiceFormat, invoice.DefaultFormat),
		InvoiceSeqWidth: widthOrDefault(in.Store.InvoiceSeqWidth),
		IsActive:        true, CreatedAt: s.now(), UpdatedAt: s.now(),
	}
	if in.Store.IsActive {
		store.IsActive = true
	}
	if in.Store.TaxRate != "" {
		bp, err := validateTaxRate(in.Store.TaxRate)
		if err != nil {
			return TenantDetail{}, domain.NewValidation("invalid tax rate",
				domain.FieldError{Field: "store.taxRate", Message: err.Error()})
		}
		store.TaxRateBP = bp
	}

	// A provisioned tenant gets the same 30-day online trial a public signup gets,
	// unless the operator attached an entitlement.
	entitlement := domain.NewTrialLicense(store.ID, s.now())
	if in.License != nil {
		requested, err := buildLicense(store.ID, *in.License, s.now())
		if err != nil {
			return TenantDetail{}, err
		}
		entitlement = requested
	}

	ownerID := owner.ID
	err := s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		if createUser {
			created, err := repos.User.Create(ctx, owner)
			if err != nil {
				return err
			}
			ownerID = created.ID
		}
		if _, err := repos.Store.Create(ctx, store); err != nil {
			return err
		}
		if _, err := repos.Member.Create(ctx, domain.StoreMember{
			ID: uuid.NewV7(), StoreID: store.ID, UserID: ownerID,
			Role: domain.RoleOwner, Status: "active",
		}); err != nil {
			return err
		}
		if err := seedStore(ctx, repos, store.ID); err != nil {
			return err
		}
		if _, err := repos.License.Create(ctx, entitlement); err != nil {
			return fmt.Errorf("create entitlement: %w", err)
		}
		return audit(ctx, repos, auth, repository.AuditEntry{
			StoreID: &store.ID, ActorID: &auth.Actor.UserID,
			Action: "store.create", EntityType: "store", EntityID: &store.ID,
			After: jsonRaw(map[string]any{
				"name": store.Name, "owner": owner.Username, "source": "manual",
				// The entitlement rides in the same row rather than a second one: it was
				// written by the same commit, and an operator reading the trail wants one
				// answer about how this tenant came to exist.
				"license": map[string]any{
					"plan": string(entitlement.Plan), "mode": string(entitlement.Mode),
					"deviceSeats": entitlement.DeviceSeats,
					"expiresAt":   entitlement.ExpiresAt,
				},
			}),
		})
	})
	if err != nil {
		return TenantDetail{}, err
	}
	return s.GetTenant(ctx, auth, store.ID)
}

// requireActiveOwner enforces BR-003: an active tenant keeps at least one active owner.
func (s *adminService) requireActiveOwner(ctx context.Context, repos repository.Repository, storeID uuid.UUID) error {
	owners, err := repos.Member.CountActiveOwners(ctx, storeID)
	if err != nil {
		return err
	}
	if owners == 0 {
		return domain.NewValidation("a store must keep an active owner",
			domain.FieldError{Field: "isActive", Message: "no active owner membership"})
	}
	return nil
}
