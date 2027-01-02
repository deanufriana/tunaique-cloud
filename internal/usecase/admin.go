package usecase

import (
	"context"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/repository"
)

// Super Admin surface (BR-002, BR-003, BR-005, BR-006); every write is audited.
// Split across admin_tenants.go, admin_license.go, and admin_provision.go.

// AdminUsecase is the vendor-side tenant and licence management surface.
type AdminUsecase interface {
	ListTenants(ctx context.Context, auth AuthInput, in TenantFilterInput) (TenantPage, error)
	GetTenant(ctx context.Context, auth AuthInput, storeID uuid.UUID) (TenantDetail, error)
	ProvisionTenant(ctx context.Context, auth AuthInput, in ProvisionTenantInput) (TenantDetail, error)
	UpdateTenant(ctx context.Context, auth AuthInput, storeID uuid.UUID, in UpdateTenantInput) (domain.Store, error)
	TenantLicense(ctx context.Context, auth AuthInput, storeID uuid.UUID) (LicenseAdminView, error)
	SetTenantLicense(ctx context.Context, auth AuthInput, storeID uuid.UUID, in SetLicenseInput) (LicenseAdminView, error)
	RevokeTenantLicense(ctx context.Context, auth AuthInput, storeID uuid.UUID, reason string) error
	TenantDevices(ctx context.Context, auth AuthInput, storeID uuid.UUID) ([]DeviceView, error)
	ReleaseSeat(ctx context.Context, auth AuthInput, storeID, deviceID uuid.UUID, in ReleaseSeatInput) error
	ListLicenseKeys(ctx context.Context, auth AuthInput, in LicenseKeyFilter) (LicenseKeyPage, error)
	ListAudit(ctx context.Context, auth AuthInput, storeID uuid.UUID, in AuditQuery) (AuditPage, error)
}

const MaxAdminPerPage = 100 // BR-002

const adminStaleAfter = 7 * 24 * time.Hour

type adminService struct {
	repos  repository.Repository
	txm    repository.TxManager
	tokens *TokenIssuer
	now    func() time.Time
}

func NewAdminService(repos repository.Repository, txm repository.TxManager, tokens *TokenIssuer) *adminService {
	return &adminService{repos: repos, txm: txm, tokens: tokens, now: func() time.Time { return time.Now().UTC() }}
}

var _ AdminUsecase = (*adminService)(nil)

func requireSuperAdmin(actor domain.Actor) error {
	if !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	return nil
}

type TenantFilterInput struct {
	Search       string
	LicenseState string
	Mode         string
	IsActive     *bool
	SyncStatus   string
	City         string
	Province     string
	CreatedFrom  *time.Time
	CreatedTo    *time.Time
	Page         int
	PerPage      int
}

type TenantPage struct {
	Data    []TenantSummary `json:"data"`
	Total   int64           `json:"total"`
	Page    int             `json:"page"`
	PerPage int             `json:"perPage"`
	HasMore bool            `json:"hasMore"`
}

type TenantSummary struct {
	ID                 uuid.UUID      `json:"id"`
	Name               string         `json:"name"`
	City               string         `json:"city"`
	Province           string         `json:"province"`
	Phone              string         `json:"phone"`
	Whatsapp           string         `json:"whatsapp"`
	IsActive           bool           `json:"isActive"`
	RegistrationSource string         `json:"registrationSource"`
	CreatedAt          time.Time      `json:"createdAt"`
	Owner              TenantOwnerDTO `json:"owner"`
	License            TenantLicDTO   `json:"license"`
	Devices            TenantDevDTO   `json:"devices"`
}

type TenantOwnerDTO struct {
	UserID   uuid.UUID `json:"userId,omitzero"`
	Username string    `json:"username"`
	Email    string    `json:"email"`
	FullName string    `json:"fullName"`
	Phone    string    `json:"phone"`
	Status   string    `json:"status"` // "none" when tenant has no owner membership
	Role     string    `json:"role"`
}

// TenantLicDTO exposes computed licence state so clients never recompute expiry (BR-005).
type TenantLicDTO struct {
	Present       bool       `json:"present"`
	State         string     `json:"state"`        // scheduled | active | grace | expired | revoked
	AccessStatus  string     `json:"accessStatus"` // expired closes management, not checkout
	Plan          string     `json:"plan"`
	Mode          string     `json:"mode"`
	StartsAt      *time.Time `json:"startsAt"`
	ExpiresAt     *time.Time `json:"expiresAt"`
	Perpetual     bool       `json:"perpetual"`
	GraceUntil    *time.Time `json:"graceUntil"`
	DeviceSeats   int        `json:"deviceSeats"`
	ActiveSeats   int64      `json:"activeSeats"`
	RemainingSeat int64      `json:"remainingSeats"`
	AdminNote     string     `json:"adminNote"`
}

type TenantDevDTO struct {
	Count        int64      `json:"count"`
	BlockedCount int64      `json:"blockedCount"`
	StaleCount   int64      `json:"staleCount"`
	LastSyncAt   *time.Time `json:"lastSyncAt"`
	SyncStatus   string     `json:"syncStatus"`
}

// TenantDetail is one tenant in full: the store profile, the directory summary, the licence, the
// terminals and the audit tail.
type TenantDetail struct {
	TenantSummary
	Store    StoreDetail  `json:"store"`
	Devices  []DeviceView `json:"deviceList"`
	Audit    []AuditEntry `json:"audit"`
	AuditHas bool         `json:"-"`
}

// StoreDetail is the store row as the admin surface returns it. It is the same projection the
// owner sees plus the registration source, so the console can render it without a second call.
type StoreDetail struct {
	ID              uuid.UUID `json:"id"`
	Name            string    `json:"name"`
	Address         string    `json:"address"`
	City            string    `json:"city"`
	Province        string    `json:"province"`
	Phone           string    `json:"phone"`
	Whatsapp        string    `json:"whatsapp"`
	NPWP            string    `json:"npwp"`
	Timezone        string    `json:"timezone"`
	Currency        string    `json:"currency"`
	TaxRate         string    `json:"taxRate"`
	PriceRounding   int64     `json:"priceRounding"`
	InvoiceFormat   string    `json:"invoiceFormat"`
	InvoiceSeqWidth int       `json:"invoiceSeqWidth"`
	IsActive        bool      `json:"isActive"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// LicenseAdminView is the admin licence projection, including the fields only the vendor sees.
type LicenseAdminView struct {
	TenantLicDTO
	StoreID   uuid.UUID `json:"storeId"`
	LicenseID uuid.UUID `json:"licenseId,omitzero"`
}

// ProvisionTenantInput creates a tenant on an owner's behalf (BR-003).
type ProvisionTenantInput struct {
	Store StoreInput
	// OwnerID attaches an existing global identity. Username and Email are then ignored,
	// because two sources of truth for who the owner is would be one too many.
	OwnerID  uuid.UUID
	Username string
	Email    string
	FullName string
	Phone    string
	Password string
	// License is optional: an assisted sale may provision a tenant and sort the licence after.
	License *SetLicenseInput
}

// StoreInput is the store half of a provisioning request.
type StoreInput struct {
	Name            string
	Address         string
	City            string
	Province        string
	Phone           string
	Whatsapp        string
	NPWP            string
	Timezone        string
	TaxRate         string
	PriceRounding   int64
	InvoiceFormat   string
	InvoiceSeqWidth int
	IsActive        bool
}

// UpdateTenantInput is the administrative patch (BR-002's PATCH /admin/stores/{id}).
type UpdateTenantInput struct {
	IsActive *bool
	Name     *string
	// City and Province accept an empty string to clear the value, which is why they are
	// pointers of string rather than strings.
	City     *string
	Province *string
}

// SetLicenseInput assigns or changes a licence (BR-005).
type SetLicenseInput struct {
	Plan     domain.Plan
	Mode     domain.LicenseMode
	StartsAt *time.Time
	// ExpiresAt nil means the perpetual tier, which only offline mode may have.
	ExpiresAt   *time.Time
	Months      int
	DeviceSeats int
	AdminNote   string
}

// ReleaseSeatInput frees a terminal's seat (BR-006.4).
type ReleaseSeatInput struct {
	Reason string
	// Confirm is the caller's acknowledgement that the terminal's pending offline data is
	// stranded. The API refuses the release without it, because the operator is the only one
	// who can see that on the till.
	ConfirmPendingDataLoss bool
}

// DeviceView is one terminal in the admin surface. No credential material is in it (BR-006.6).
type DeviceView struct {
	ID            uuid.UUID  `json:"id"`
	Name          string     `json:"name"`
	Platform      string     `json:"platform"`
	AppVersion    string     `json:"appVersion"`
	LastSyncAt    *time.Time `json:"lastSyncAt"`
	Stale         bool       `json:"stale"`
	SyncBlocked   bool       `json:"syncBlocked"`
	BlockedReason string     `json:"blockedReason"`
	HoldsSeat     bool       `json:"holdsSeat"`
	CreatedAt     time.Time  `json:"createdAt"`
}

// LicenseKeyFilter lists activation-key history (BR-005).
type LicenseKeyFilter struct {
	Used    *bool
	Page    int
	PerPage int
}

// LicenseKeyPage is one page of key history. No key material is in it, ever.
type LicenseKeyPage struct {
	Data  []LicenseKeyDTO `json:"data"`
	Page  int             `json:"page"`
	Limit int             `json:"limit"`
}

// LicenseKeyDTO is activation-key history, redacted by construction.
type LicenseKeyDTO struct {
	ID            uuid.UUID  `json:"id"`
	Plan          string     `json:"plan"`
	Mode          string     `json:"mode"`
	Months        int        `json:"months"`
	DeviceSeats   int        `json:"deviceSeats"`
	UsedAt        *time.Time `json:"usedAt"`
	UsedStoreID   *uuid.UUID `json:"usedStoreId,omitempty"`
	UsedStoreName string     `json:"usedStoreName"`
	CreatedAt     time.Time  `json:"createdAt"`
}

// AuditQuery reads a tenant's trail.
type AuditQuery struct {
	Action     string
	EntityType string
	ActorID    *uuid.UUID
	From       *time.Time
	To         *time.Time
	AfterTime  *time.Time
	AfterID    *int64
	Limit      int
}

// AuditPage is one page of audit entries plus the cursor for the next.
type AuditPage struct {
	Data       []AuditEntry `json:"data"`
	NextCursor *Cursor      `json:"nextCursor,omitempty"`
}

// Cursor is the opaque keyset cursor.
type Cursor struct {
	CreatedAt time.Time `json:"createdAt"`
	ID        int64     `json:"id,string"`
}

// AuditEntry is one audit row as the API returns it: the diff, never a row snapshot.
type AuditEntry struct {
	ID         int64          `json:"id,string"`
	ActorID    *uuid.UUID     `json:"actorId,omitempty"`
	Action     string         `json:"action"`
	EntityType string         `json:"entityType"`
	EntityID   *uuid.UUID     `json:"entityId,omitempty"`
	Before     map[string]any `json:"before,omitempty"`
	After      map[string]any `json:"after,omitempty"`
	CreatedAt  time.Time      `json:"createdAt"`
}

var licenseStates = []string{"none", "scheduled", "active", "grace", "expired"}

// syncStates is the vocabulary shared by the syncStatus filter and the badge, so a row can never
// be filtered under one label and badged under another.
var syncStates = []string{"none", "blocked", "never", "stale", "healthy"}

// offsetPage normalises directory pagination: BR-002 fixes the default at 20 and the ceiling at
// 100, and an out-of-range request is clamped rather than refused so a stale bookmark still loads.
func offsetPage(page, perPage int) (int, int) {
	page = max(page, 1)
	if perPage < 1 {
		perPage = 20
	}
	perPage = min(perPage, MaxAdminPerPage)
	return page, perPage
}

func firstNonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func widthOrDefault(w int) int {
	if w <= 0 {
		return invoice.DefaultSeqWidth
	}
	return w
}

func strPtrIfSet(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return new(s)
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func decodeJSON(b []byte) map[string]any {
	if len(b) == 0 {
		return nil
	}
	out := map[string]any{}
	if err := jsonUnmarshal(b, &out); err != nil {
		return nil
	}
	return out
}
