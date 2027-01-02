// Package repository declares persistence interfaces for usecases (§4.1.2).
// Store-scoped methods require storeID; global lookups are listed in tenantExceptions.
package repository

import (
	"context"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
)

type Repository struct {
	Store           StoreRepo
	User            UserRepo
	Member          MemberRepo
	Device          DeviceRepo
	Token           TokenRepo
	Audit           AuditRepo
	Setting         SettingRepo
	License         LicenseRepo
	Catalog         CatalogueRepo // seed-time inserts on store creation (§9.2)
	Category        CategoryRepo
	Unit            UnitRepo
	ExpenseCategory ExpenseCategoryRepo
	Expense         ExpenseRepo
	Sync            SyncRepo
	Product         ProductRepo
	Stock           StockRepo
	Idempotency     IdempotencyRepo
	Txn             TxnRepo
	Report          ReportRepo // §9.10, BR-007
	Admin           AdminRepo  // cross-tenant super-admin projection (BR-002)
	NumberBlock     NumberBlockRepo
	DiningTable     DiningTableRepo
	TableOrder      TableOrderRepo
	Billing         BillingRepo
}

// TxManager runs fn in a single DB transaction (§9.2).
type TxManager interface {
	InTx(ctx context.Context, fn func(ctx context.Context, repos Repository) error) error
}

type StoreRepo interface {
	Count(ctx context.Context) (int64, error)
	// LockBootstrap serialises first-run registration inside the caller's transaction.
	LockBootstrap(ctx context.Context) error
	Create(ctx context.Context, s domain.Store) (domain.Store, error)
	Get(ctx context.Context, storeID uuid.UUID) (domain.Store, error)
	// GetBySlug is intentionally global: public subdomain routing resolves a store by slug.
	GetBySlug(ctx context.Context, slug string) (domain.Store, error)
	ListForUser(ctx context.Context, userID uuid.UUID) ([]domain.StoreWithRole, error)
	ListAll(ctx context.Context) ([]domain.Store, error)
	Update(ctx context.Context, storeID uuid.UUID, p StorePatch) (domain.Store, error)
	// SampleInvoiceNos returns recent invoice numbers for §6.6, or domain.ErrNotFound if none exist.
	SampleInvoiceNos(ctx context.Context, storeID uuid.UUID, limit int) ([]string, error)
}

type StorePatch struct {
	Name            *string
	Address         *string
	City            *string
	Province        *string
	Phone           *string
	Whatsapp        *string
	NPWP            *string
	LogoURL         *string
	Timezone        *string
	Slug            *string
	ClearSlug       bool
	TaxRateBP       *int64
	PriceRounding   *int64
	InvoiceFormat   *string
	InvoiceSeqWidth *int64
	IsActive        *bool
}

// UserRepo manages global user identities (tenant-independent, §1.2).
type UserRepo interface {
	Create(ctx context.Context, u domain.User) (domain.User, error)
	Get(ctx context.Context, id uuid.UUID) (domain.User, error)
	// GetByLogin accepts username or email (§5.4) and always returns the hash for dummy compares.
	GetByLogin(ctx context.Context, handle string) (domain.User, error)
	GetByGoogleSub(ctx context.Context, sub string) (domain.User, error)
	LinkGoogleSub(ctx context.Context, id uuid.UUID, sub string) error
	Update(ctx context.Context, id uuid.UUID, p UserPatch) (domain.User, error)
	// SetSuperAdmin is separate from UserPatch so tenant updates cannot grant vendor-wide access.
	SetSuperAdmin(ctx context.Context, id uuid.UUID, isSuperAdmin bool) error
	MarkEmailVerified(ctx context.Context, id uuid.UUID) error
	TouchLastLogin(ctx context.Context, id uuid.UUID) error
	SoftDelete(ctx context.Context, id uuid.UUID) error
}

type UserPatch struct {
	Username     *string
	Email        *string
	FullName     *string
	Phone        *string
	AvatarURL    *string
	Status       *string
	PasswordHash *string
}

type MemberRepo interface {
	Create(ctx context.Context, m domain.StoreMember) (domain.StoreMember, error)
	Get(ctx context.Context, storeID, userID uuid.UUID) (domain.StoreMember, error)
	// GetActive backs RequireStore middleware (403 STORE_ACCESS_DENIED when absent).
	GetActive(ctx context.Context, storeID, userID uuid.UUID) (domain.StoreMember, error)
	ListByUser(ctx context.Context, userID uuid.UUID) ([]domain.Membership, error)
	// ListStoreIDsByUser returns every non-deleted store membership for userID regardless of user or store active status.
	ListStoreIDsByUser(ctx context.Context, userID uuid.UUID) ([]uuid.UUID, error)
	ListByStore(ctx context.Context, storeID uuid.UUID, f MemberFilter) (domain.Page[domain.MemberUser], error)
	Update(ctx context.Context, storeID, userID uuid.UUID, p MemberPatch) (domain.StoreMember, error)
	SoftDelete(ctx context.Context, storeID, userID uuid.UUID) error
	// CountActiveOwners backs the last-owner guard on DELETE /users/:id (§9.3).
	CountActiveOwners(ctx context.Context, storeID uuid.UUID) (int64, error)
	// ListSupervisorsWithPIN returns active store members allowed to approve price overrides.
	ListSupervisorsWithPIN(ctx context.Context, storeID uuid.UUID) ([]SupervisorPIN, error)
}

type SupervisorPIN struct {
	UserID   uuid.UUID
	FullName string
	PINHash  string
}

type MemberFilter struct {
	Role    *domain.Role
	Status  *string
	Search  *string
	Page    int
	PerPage int
}

type MemberPatch struct {
	Role   *domain.Role
	Status *string
}

type DeviceRepo interface {
	GetByName(ctx context.Context, storeID uuid.UUID, name string) (domain.Device, error)
	Get(ctx context.Context, storeID, id uuid.UUID) (domain.Device, error)
	Create(ctx context.Context, d domain.Device) (domain.Device, error)
	Upsert(ctx context.Context, d domain.Device) (domain.Device, error)
	Update(ctx context.Context, storeID uuid.UUID, id uuid.UUID, p DevicePatch) (domain.Device, error)
	List(ctx context.Context, storeID uuid.UUID) ([]domain.Device, error)
}

type DevicePatch struct {
	Name          *string
	Platform      *string
	AppVersion    *string
	SyncBlocked   *bool
	BlockedReason *string
}

// LicenseRepo manages per-store licences and seat allocations (§11.2).
// Methods take storeID explicitly so opaque licence IDs never stand in for tenant scoping.
type LicenseRepo interface {
	GetLive(ctx context.Context, storeID uuid.UUID) (domain.License, error)
	GetLiveForUpdate(ctx context.Context, storeID uuid.UUID) (domain.License, error)
	Create(ctx context.Context, l domain.License) (domain.License, error)
	Renew(ctx context.Context, storeID uuid.UUID, plan domain.Plan, mode domain.LicenseMode, seats int, expiresAt *time.Time) (domain.License, error)
	Revoke(ctx context.Context, storeID uuid.UUID) error
	CountSeats(ctx context.Context, licenseID uuid.UUID) (int, error)
	GetSeat(ctx context.Context, licenseID, deviceID uuid.UUID) (domain.LicenseSeat, error)
	IsSeatRevoked(ctx context.Context, licenseID, deviceID uuid.UUID) (bool, error)
	// UpsertSeat is idempotent on (license_id, device_id).
	UpsertSeat(ctx context.Context, licenseID, storeID, deviceID uuid.UUID) (domain.LicenseSeat, error)
	// Set upserts the store's live licence (BR-005).
	Set(ctx context.Context, l domain.License) (domain.License, error)
	// ReleaseSeat frees a terminal seat without deleting the device or sales (BR-006.3).
	ReleaseSeat(ctx context.Context, storeID, deviceID uuid.UUID) error

	// Activation keys are global; RedeemKey takes storeID explicitly.
	CreateKey(ctx context.Context, k domain.LicenseKey) (domain.LicenseKey, error)
	GetKeyByHash(ctx context.Context, hash string) (domain.LicenseKey, error)
	RedeemKey(ctx context.Context, hash string, storeID uuid.UUID) (domain.LicenseKey, error)
}

// TokenRepo covers long-lived credentials (§7.8).
type TokenRepo interface {
	CreateRefreshToken(ctx context.Context, t RefreshToken) error
	GetRefreshTokenByHash(ctx context.Context, hash string) (RefreshToken, error)
	RevokeRefreshToken(ctx context.Context, id uuid.UUID) error
	RevokeRefreshTokensForDevice(ctx context.Context, deviceID uuid.UUID) error
	RevokeOtherRefreshTokens(ctx context.Context, userID uuid.UUID, keep *uuid.UUID) error
	DeleteExpiredRefreshTokens(ctx context.Context) (int64, error)

	CreateOfflineCredential(ctx context.Context, c OfflineCredential) error
	GetOfflineCredentialByHash(ctx context.Context, hash string) (OfflineCredential, error)
	RevokeOfflineCredentialsForDevice(ctx context.Context, deviceID uuid.UUID) error
	TouchOfflineCredential(ctx context.Context, id uuid.UUID) error
}

type RefreshToken struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	StoreID   *uuid.UUID
	DeviceID  *uuid.UUID
	TokenHash string
	ExpiresAt time.Time
	RevokedAt *time.Time
}

// OfflineCredential is a device-bound 365-day credential for /sync/*.
type OfflineCredential struct {
	ID        uuid.UUID
	StoreID   uuid.UUID
	DeviceID  uuid.UUID
	TokenHash string
	ExpiresAt time.Time
	RevokedAt *time.Time
}

// AuditRepo writes audit entries; GET requests are never audited (§5.4).
type AuditRepo interface {
	Create(ctx context.Context, e AuditEntry) error
	// List returns entries newest-first keyed on (created_at, id).
	List(ctx context.Context, storeID uuid.UUID, f AuditFilter) ([]AuditEntry, error)
}

type AuditFilter struct {
	EntityType     *string
	EntityID       *uuid.UUID
	ActorID        *uuid.UUID
	Action         *string
	From           *time.Time
	To             *time.Time
	AfterCreatedAt *time.Time // keyset cursor
	AfterID        *int64
	Limit          int
}

// AdminRepo is the cross-tenant Super Admin read surface (BR-002).
type AdminRepo interface {
	ListTenants(ctx context.Context, f TenantFilter) ([]TenantSummary, int64, error)
	ListLicenseKeys(ctx context.Context, used *bool, limit, offset int) ([]LicenseKeySummary, error)
}

type TenantFilter struct {
	StoreID      *uuid.UUID // exact lookup; Search uses LIKE and can match multiple stores
	Search       *string
	LicenseState *string
	Mode         *string
	IsActive     *bool
	SyncStatus   *string
	City         *string
	Province     *string
	CreatedFrom  *time.Time
	CreatedTo    *time.Time
	Limit        int
	Offset       int
}

// TenantSummary excludes transaction lines, customer data, and credentials (BR-002).
type TenantSummary struct {
	ID                 uuid.UUID
	Name               string
	City               string
	Province           string
	Phone              string
	Whatsapp           string
	IsActive           bool
	CreatedAt          time.Time
	RegistrationSource string
	Owner              TenantOwner
	License            TenantLicense
	Devices            TenantDevices
}

type TenantOwner struct {
	UserID   uuid.UUID
	Username string
	Email    string
	FullName string
	Phone    string
	Status   string // membership status, or "none" if no owner membership exists
}

type TenantLicense struct {
	Present     bool
	Plan        string
	Mode        string
	StartsAt    *time.Time
	ExpiresAt   *time.Time
	GraceUntil  *time.Time
	AdminNote   string
	DeviceSeats int
	ActiveSeats int64
}

type TenantDevices struct {
	Count        int64
	BlockedCount int64
	StaleCount   int64
	LastSyncAt   *time.Time
}

type LicenseKeySummary struct {
	ID            uuid.UUID
	Plan          string
	Mode          string
	Months        int
	DeviceSeats   int
	UsedAt        *time.Time
	UsedStoreID   *uuid.UUID
	UsedStoreName string
	CreatedAt     time.Time
}

type AuditEntry struct {
	ID         int64
	StoreID    *uuid.UUID
	ActorID    *uuid.UUID
	Action     string
	EntityType string
	EntityID   *uuid.UUID
	Before     []byte // JSON diff
	After      []byte // JSON diff
	IPAddress  *string
	UserAgent  string
	CreatedAt  time.Time
}

// SettingRepo stores non-hot-path settings; tax/rounding/invoice live on stores (§5.4).
type SettingRepo interface {
	Upsert(ctx context.Context, storeID uuid.UUID, group, key string, value []byte) error
	UpsertMany(ctx context.Context, storeID uuid.UUID, rows []SettingRow) error
	Get(ctx context.Context, storeID uuid.UUID, group, key string) ([]byte, error)
	ListGroup(ctx context.Context, storeID uuid.UUID, group string) ([]SettingRow, error)
}

type SettingRow struct {
	ID        int64
	StoreID   uuid.UUID
	GroupName string
	Key       string
	Value     []byte
}

// CatalogueRepo seeds reference data on store creation.
type CatalogueRepo interface {
	CreateCategory(ctx context.Context, storeID uuid.UUID, name, slug string) error
	GetCategoryBySlug(ctx context.Context, storeID uuid.UUID, slug string) (domain.Category, error)
	CreateUnit(ctx context.Context, storeID uuid.UUID, name string) error
	CreateExpenseCategory(ctx context.Context, storeID uuid.UUID, name, slug string) error
}

// NumberBlockRepo manages offline invoice number blocks (§7.3).
type NumberBlockRepo interface {
	Create(ctx context.Context, b domain.NumberBlock) (domain.NumberBlock, error)
	Get(ctx context.Context, storeID, id uuid.UUID) (domain.NumberBlock, error)
	GetForUpdate(ctx context.Context, storeID, id uuid.UUID) (domain.NumberBlock, error)
	Commit(ctx context.Context, storeID, id uuid.UUID, usedCount int64) (domain.NumberBlock, error)
	ReclaimTail(ctx context.Context, storeID uuid.UUID, periodKey, prefix string, newLast, expectedLast int64) error
}

// BillingRepo manages subscription checkout orders.
type BillingRepo interface {
	Create(ctx context.Context, o domain.BillingOrder) (domain.BillingOrder, error)
	// GetByCodeForUpdate is intentionally global: payment gateway webhooks
	// authenticate by cryptographic signature and look up the order by its unique orderCode.
	GetByCodeForUpdate(ctx context.Context, orderCode string) (domain.BillingOrder, error)
	SetSnap(ctx context.Context, storeID, orderID uuid.UUID, snapToken, paymentURL string) (domain.BillingOrder, error)
	MarkPaid(ctx context.Context, orderCode, providerRef, paymentType string, paidAt time.Time) (domain.BillingOrder, error)
	UpdateStatus(ctx context.Context, orderCode string, status domain.BillingOrderStatus, providerRef, paymentType string) (domain.BillingOrder, error)
	SetCreatedStore(ctx context.Context, orderCode string, createdStoreID uuid.UUID) (domain.BillingOrder, error)
	ListByStore(ctx context.Context, storeID uuid.UUID, limit int) ([]domain.BillingOrder, error)
	CreateItem(ctx context.Context, item domain.BillingOrderItem) (domain.BillingOrderItem, error)
	ListItems(ctx context.Context, orderID uuid.UUID) ([]domain.BillingOrderItem, error)
}
