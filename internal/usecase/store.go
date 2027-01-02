package usecase

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"golang.org/x/crypto/bcrypt"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/pkg/money"
	"tunaique-cloud/internal/repository"
)

// StoreUsecase covers §9.2 plus the invoice-template guards of §6.6.
type StoreUsecase interface {
	ListForUser(ctx context.Context, userID uuid.UUID) ([]domain.StoreWithRole, error)
	ListAll(ctx context.Context) ([]domain.Store, error)
	Get(ctx context.Context, actor domain.Actor, storeID uuid.UUID) (domain.Store, error)
	Create(ctx context.Context, actor domain.Actor, in CreateStoreInput) (domain.Store, error)
	Update(ctx context.Context, actor domain.Actor, storeID uuid.UUID, in UpdateStoreInput) (domain.Store, error)
	// PreviewInvoiceFormat renders a candidate template so the operator sees the output
	// before saving (§6.6 guard 1).
	PreviewInvoiceFormat(ctx context.Context, actor domain.Actor, format string) (string, error)
	VerifySupervisorPIN(ctx context.Context, actor domain.Actor, storeID uuid.UUID, pin string) (domain.SupervisorAuthResult, error)
}

// CreateStoreInput is the super-admin store creation body.
type CreateStoreInput struct {
	Name     string
	Address  string
	Phone    string
	Whatsapp string
	NPWP     string
	City     string
	Province string
	Timezone string
}

// UpdateStoreInput is a partial store update.
type UpdateStoreInput struct {
	Name            *string
	Address         *string
	City            *string
	Province        *string
	Phone           *string
	Whatsapp        *string
	NPWP            *string
	LogoURL         *string
	Timezone        *string
	TaxRate         *string // decimal fraction as sent by the client, e.g. "0.1100"
	PriceRounding   *int64
	InvoiceFormat   *string
	InvoiceSeqWidth *int
	IsActive        *bool
}

type storeService struct {
	repos repository.Repository
	txm   repository.TxManager
	// clock is injected so invoice previews are deterministic in tests.
	clock func() time.Time
}

func NewStoreService(repos repository.Repository, txm repository.TxManager) *storeService {
	return &storeService{repos: repos, txm: txm, clock: func() time.Time { return time.Now().UTC() }}
}

func (s *storeService) ListForUser(ctx context.Context, userID uuid.UUID) ([]domain.StoreWithRole, error) {
	return s.repos.Store.ListForUser(ctx, userID)
}

func (s *storeService) ListAll(ctx context.Context) ([]domain.Store, error) {
	return s.repos.Store.ListAll(ctx)
}

// Get returns a store the actor can see. A store the actor is not a member of is
// reported as 404, not 403, so the API cannot be used to probe which store ids exist.
func (s *storeService) Get(ctx context.Context, actor domain.Actor, storeID uuid.UUID) (domain.Store, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, storeID); err != nil {
		return domain.Store{}, err
	}
	return s.repos.Store.Get(ctx, storeID)
}

func (s *storeService) Create(ctx context.Context, actor domain.Actor, in CreateStoreInput) (domain.Store, error) {
	if !actor.IsSuperAdmin {
		return domain.Store{}, domain.ErrForbidden
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return domain.Store{}, domain.NewValidation("store name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	tz := cmp.Or(in.Timezone, "Asia/Jakarta")
	if _, err := time.LoadLocation(tz); err != nil {
		return domain.Store{}, domain.NewValidation("unknown timezone",
			domain.FieldError{Field: "timezone", Message: tz})
	}

	store := domain.Store{
		ID: uuid.NewV7(), Name: name,
		Address: strings.TrimSpace(in.Address), Phone: in.Phone, Whatsapp: in.Whatsapp, NPWP: in.NPWP,
		City: strings.TrimSpace(in.City), Province: strings.TrimSpace(in.Province),
		Timezone: tz, Currency: "IDR", TaxRateBP: 1100,
		PriceRounding: 0, InvoiceFormat: invoice.DefaultFormat,
		InvoiceSeqWidth: invoice.DefaultSeqWidth, IsActive: true,
	}

	err := s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		if _, err := repos.Store.Create(ctx, store); err != nil {
			return err
		}
		// The creator becomes the owner so the new store is immediately usable.
		if _, err := repos.Member.Create(ctx, domain.StoreMember{
			ID: uuid.NewV7(), StoreID: store.ID, UserID: actor.UserID,
			Role: domain.RoleOwner, Status: "active",
		}); err != nil {
			return err
		}
		return seedStore(ctx, repos, store.ID)
	})
	if err != nil {
		return domain.Store{}, err
	}
	return s.repos.Store.Get(ctx, store.ID)
}

// Update applies a partial update. Two guards from §6.6 apply when the invoice template
// changes: the new template must be valid, and it must not change the SHAPE of numbers
// already issued, because a shape change can produce a colliding invoice number and trip
// transactions_store_invoice_key in production.
func (s *storeService) Update(ctx context.Context, actor domain.Actor, storeID uuid.UUID, in UpdateStoreInput) (domain.Store, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, storeID); err != nil {
		return domain.Store{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.Store{}, domain.ErrForbidden
	}

	if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
		return domain.Store{}, domain.NewValidation("store name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		in.Name = &trimmed
	}

	patch := repository.StorePatch{
		Name: in.Name, Address: in.Address, City: in.City, Province: in.Province,
		Phone: in.Phone, Whatsapp: in.Whatsapp,
		NPWP: in.NPWP, LogoURL: in.LogoURL, Timezone: in.Timezone,
		InvoiceFormat: in.InvoiceFormat, InvoiceSeqWidth: int64OrNil(in.InvoiceSeqWidth),
		// PriceRounding was validated below and then never put in the patch, so the settings
		// screen's rounding control saved nothing and the response echoed the old value.
		PriceRounding: in.PriceRounding,
		IsActive:      in.IsActive,
	}

	if in.Timezone != nil {
		if _, err := time.LoadLocation(*in.Timezone); err != nil {
			return domain.Store{}, domain.NewValidation("unknown timezone",
				domain.FieldError{Field: "timezone", Message: *in.Timezone})
		}
	}
	if in.PriceRounding != nil {
		switch *in.PriceRounding {
		case 0, 10, 50, 100, 1000:
		default:
			return domain.Store{}, domain.NewValidation("invalid rounding step",
				domain.FieldError{Field: "priceRounding", Message: "must be 0, 10, 50, 100 or 1000"})
		}
	}
	if in.TaxRate != nil {
		bp, err := validateTaxRate(*in.TaxRate)
		if err != nil {
			return domain.Store{}, domain.NewValidation("invalid tax rate",
				domain.FieldError{Field: "taxRate", Message: err.Error()})
		}
		patch.TaxRateBP = &bp
	}

	if in.InvoiceSeqWidth != nil && (*in.InvoiceSeqWidth < 1 || *in.InvoiceSeqWidth > 10) {
		return domain.Store{}, domain.NewValidation("invalid invoice sequence width",
			domain.FieldError{Field: "invoiceSeqWidth", Message: "must be between 1 and 10"})
	}
	current, err := s.repos.Store.Get(ctx, storeID)
	if err != nil {
		return domain.Store{}, err
	}
	if in.IsActive != nil && !*in.IsActive {
		owners, err := s.repos.Member.CountActiveOwners(ctx, storeID)
		if err != nil {
			return domain.Store{}, err
		}
		if owners == 0 {
			return domain.Store{}, domain.NewValidation("a store must keep an active owner",
				domain.FieldError{Field: "isActive", Message: "no active owner membership"})
		}
	}
	if in.InvoiceFormat != nil && *in.InvoiceFormat != current.InvoiceFormat {
		if err := invoice.Validate(*in.InvoiceFormat); err != nil {
			return domain.Store{}, domain.NewValidation("invalid invoice format",
				domain.FieldError{Field: "invoiceFormat", Message: err.Error()})
		}
		if err := assertInvoiceShapeCompatible(ctx, s.repos.Store, storeID, *in.InvoiceFormat); err != nil {
			return domain.Store{}, err
		}
	}

	updated, err := s.repos.Store.Update(ctx, storeID, patch)
	if err != nil {
		return domain.Store{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &storeID, ActorID: &actor.UserID,
		Action: "store.update", EntityType: "store", EntityID: &storeID,
		Before: jsonRaw(map[string]any{
			"name": current.Name, "timezone": current.Timezone,
			"taxRateBp": current.TaxRateBP, "priceRounding": current.PriceRounding,
			"invoiceFormat": current.InvoiceFormat, "invoiceSeqWidth": current.InvoiceSeqWidth,
			"isActive": current.IsActive,
		}),
		After: jsonRaw(map[string]any{
			"name": updated.Name, "timezone": updated.Timezone,
			"taxRateBp": updated.TaxRateBP, "priceRounding": updated.PriceRounding,
			"invoiceFormat": updated.InvoiceFormat, "invoiceSeqWidth": updated.InvoiceSeqWidth,
			"isActive": updated.IsActive,
		}),
	})
	return updated, nil
}

// assertInvoiceShapeCompatible compares the literal skeleton of the candidate template
// against numbers already issued to this store. A change that would re-render existing
// numbers differently is rejected as INVOICE_FORMAT_CONFLICT (§6.6 guard 2).
func assertInvoiceShapeCompatible(ctx context.Context, stores repository.StoreRepo, storeID uuid.UUID, format string) error {
	samples, err := stores.SampleInvoiceNos(ctx, storeID, 20)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil // nothing issued yet: any valid template is safe
		}
		return err
	}
	skeleton := invoice.Skeleton(format)
	if skeleton == "" {
		return nil
	}
	for _, no := range samples {
		prefix, _ := invoice.SplitTrailingDigits(no)
		if invoice.CollapseShape(prefix) != skeleton {
			return &domain.InvoiceFormatError{
				Format:      format,
				Sample:      no,
				CurrentForm: skeleton,
			}
		}
	}
	return nil
}

func (s *storeService) PreviewInvoiceFormat(ctx context.Context, actor domain.Actor, format string) (string, error) {
	if _, err := s.repos.Store.Get(ctx, actor.StoreID); err != nil {
		return "", err
	}
	if err := invoice.Validate(format); err != nil {
		return "", domain.NewValidation("invalid invoice format",
			domain.FieldError{Field: "invoiceFormat", Message: err.Error()})
	}
	store, err := s.repos.Store.Get(ctx, actor.StoreID)
	if err != nil {
		return "", err
	}
	// Sample with sequence 42, matching the examples printed in §6.6.
	out, err := invoice.Render(format, s.clock(), 42, store.InvoiceSeqWidth)
	if err != nil {
		return "", err
	}
	return out, nil
}

// requireStoreAccess is the tenant-isolation check used by handlers that address a store
// explicitly rather than through X-Store-Id.
func requireStoreAccess(ctx context.Context, repos repository.Repository, actor domain.Actor, storeID uuid.UUID) error {
	if actor.IsSuperAdmin {
		if _, err := repos.Store.Get(ctx, storeID); err != nil {
			return err
		}
		return nil
	}
	if _, err := repos.Member.GetActive(ctx, storeID, actor.UserID); err != nil {
		// A non-member gets the same answer as a missing store, so the API cannot be
		// used to enumerate tenants.
		return domain.ErrNotFound
	}
	return nil
}

func int64OrNil(v *int) *int64 {
	if v == nil {
		return nil
	}
	return new(int64(*v))
}

// validateTaxRate accepts the exact decimal string a client sends and returns basis points.
// Anything outside 0..1 is REFUSED rather than clamped: a silent clamp turns a typo into a
// wrong tax rate on every subsequent sale, and the owner would not find out until a return.
//
// It lives here because both PATCH /stores/:id and PATCH /settings write tax_rate.
func validateTaxRate(s string) (int64, error) {
	bp, err := money.ParseRateBP(s)
	if err != nil {
		return 0, domain.NewValidation("invalid tax rate",
			domain.FieldError{Field: "taxRate", Message: fmt.Sprintf("%q is not a decimal fraction", s)})
	}
	if bp < 0 || bp > 10000 {
		return 0, domain.NewValidation("tax rate out of range",
			domain.FieldError{Field: "taxRate", Message: "must be between 0 and 1"})
	}
	return bp, nil
}

// VerifySupervisorPIN checks a supervisor's PIN against active store members (RBAC §7.1).
func (s *storeService) VerifySupervisorPIN(
	ctx context.Context, actor domain.Actor, storeID uuid.UUID, pin string,
) (domain.SupervisorAuthResult, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, storeID); err != nil {
		return domain.SupervisorAuthResult{}, err
	}
	trimmed := strings.TrimSpace(pin)
	if trimmed == "" {
		return domain.SupervisorAuthResult{}, domain.NewValidation("pin is required",
			domain.FieldError{Field: "pin", Message: "is required"})
	}
	supervisors, err := s.repos.Member.ListSupervisorsWithPIN(ctx, storeID)
	if err != nil {
		return domain.SupervisorAuthResult{}, err
	}
	for _, sup := range supervisors {
		if bcrypt.CompareHashAndPassword([]byte(sup.PINHash), []byte(trimmed)) == nil {
			var tok [32]byte
			_, _ = rand.Read(tok[:])
			return domain.SupervisorAuthResult{
				Authorized:         true,
				SupervisorID:       sup.UserID,
				SupervisorName:     sup.FullName,
				AuthorizationToken: hex.EncodeToString(tok[:]),
			}, nil
		}
	}
	return domain.SupervisorAuthResult{}, domain.ErrForbidden
}
