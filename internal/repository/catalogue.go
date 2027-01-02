package repository

import (
	"context"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
)

// CategoryRepo is the full CRUD for categories (§9.4).
type CategoryRepo interface {
	Create(ctx context.Context, c domain.Category) (domain.Category, error)
	Get(ctx context.Context, storeID uuid.UUID, id int32) (domain.Category, error)
	GetBySlug(ctx context.Context, storeID uuid.UUID, slug string) (domain.Category, error)
	GetByName(ctx context.Context, storeID uuid.UUID, name string) (domain.Category, error)
	List(ctx context.Context, storeID uuid.UUID, f domain.CategoryFilter) (domain.Page[domain.Category], error)
	ReassignProducts(ctx context.Context, storeID uuid.UUID, fromID, toID int32) error
	// SoftDelete publishes a tombstone so offline devices learn about the deletion.
	SoftDelete(ctx context.Context, storeID uuid.UUID, id int32) (domain.Category, error)
	CountProductsIn(ctx context.Context, storeID uuid.UUID, categoryID int32) (int64, error)
	SuggestNames(ctx context.Context, search string, limit int) ([]string, error)
}

// UnitRepo is the full CRUD for units (§9.4).
type UnitRepo interface {
	Create(ctx context.Context, u domain.Unit) (domain.Unit, error)
	Get(ctx context.Context, storeID uuid.UUID, id int32) (domain.Unit, error)
	GetByName(ctx context.Context, storeID uuid.UUID, name string) (domain.Unit, error)
	List(ctx context.Context, storeID uuid.UUID, f domain.UnitFilter) (domain.Page[domain.Unit], error)
	ReassignProducts(ctx context.Context, storeID uuid.UUID, fromID, toID int32) error
	SoftDelete(ctx context.Context, storeID uuid.UUID, id int32) (domain.Unit, error)
	CountProductsIn(ctx context.Context, storeID uuid.UUID, unitID int32) (int64, error)
	SuggestNames(ctx context.Context, search string, limit int) ([]string, error)
}

// ExpenseCategoryRepo covers expense categories (§9.8).
type ExpenseCategoryRepo interface {
	Create(ctx context.Context, c domain.ExpenseCategory) (domain.ExpenseCategory, error)
	Get(ctx context.Context, storeID uuid.UUID, id int32) (domain.ExpenseCategory, error)
	GetBySlug(ctx context.Context, storeID uuid.UUID, slug string) (domain.ExpenseCategory, error)
	List(ctx context.Context, storeID uuid.UUID) ([]domain.ExpenseCategory, error)
	ReassignExpenses(ctx context.Context, storeID uuid.UUID, fromID, toID int32, newName string) error
	SoftDelete(ctx context.Context, storeID uuid.UUID, id int32) (domain.ExpenseCategory, error)
	CountExpensesIn(ctx context.Context, storeID uuid.UUID, categoryID int32) (int64, error)
}

// ProductRepo has no stock setter by design: StockRepo.ApplyStockChange is the only writer (§5.5).
type ProductRepo interface {
	Create(ctx context.Context, p domain.Product) (domain.Product, error)
	Get(ctx context.Context, storeID, id uuid.UUID) (domain.Product, error)
	GetByIDs(ctx context.Context, storeID uuid.UUID, ids []uuid.UUID) ([]domain.Product, error)
	GetByCode(ctx context.Context, storeID uuid.UUID, code string) (domain.Product, error)
	GetByBarcode(ctx context.Context, storeID uuid.UUID, barcode string) (domain.Product, error)
	Count(ctx context.Context, storeID uuid.UUID) (int64, error)
	List(ctx context.Context, storeID uuid.UUID, f domain.ProductFilter) (domain.Page[domain.Product], error)
	LowStock(ctx context.Context, storeID uuid.UUID, limit int) ([]domain.Product, error)
	Oversold(ctx context.Context, storeID uuid.UUID, limit int) ([]domain.Product, error)
	Update(ctx context.Context, storeID, id uuid.UUID, p domain.ProductPatch) (domain.Product, error)
	UpdatePricing(ctx context.Context, storeID, id uuid.UUID, p domain.ProductPricingPatch, changedBy uuid.UUID) (domain.Product, domain.ProductPriceAudit, error)
	SoftDelete(ctx context.Context, storeID, id uuid.UUID) (domain.Product, error)
	CountTransactions(ctx context.Context, storeID, productID uuid.UUID) (int64, error)
	InventorySummary(ctx context.Context, storeID uuid.UUID) (domain.InventorySummary, error)
	Export(ctx context.Context, storeID uuid.UUID, f domain.ProductFilter) ([]domain.Product, error)
	UpsertGlobal(ctx context.Context, p domain.GlobalProduct) error
	GetGlobalByBarcode(ctx context.Context, barcode string) (domain.GlobalProduct, error)
}

// StockRepo owns the append-only movement ledger and is the ONLY writer of products.stock (§5.5).
type StockRepo interface {
	// Lock takes FOR UPDATE row locks ordered by id ASC in SQL (§5.5.3).
	Lock(ctx context.Context, storeID uuid.UUID, ids []uuid.UUID) ([]LockedProduct, error)

	// ApplyStockChange is the single writer of products.stock; callers must hold Lock first.
	// MovementOnline rejects negative stock; MovementOfflineSync allows and flags it (§5.5.1, §7.7).
	ApplyStockChange(ctx context.Context, m domain.Movement) (int, error)

	Insert(ctx context.Context, m domain.StockMovement) (domain.StockMovement, error)
	List(ctx context.Context, storeID, productID uuid.UUID, limit int) ([]domain.StockMovement, error)
	SumDelta(ctx context.Context, storeID, productID uuid.UUID) (int64, error)
	FindBreaches(ctx context.Context, storeID uuid.UUID) ([]StockBreach, error)
}

// StockBreach is one product where products.stock != SUM(stock_movements.qty_delta).
type StockBreach struct {
	ProductID uuid.UUID
	Code      string
	Name      string
	Counter   int
	Ledger    int64
}

// LockedProduct is a product row under FOR UPDATE.
type LockedProduct struct {
	ID        uuid.UUID
	Name      string
	Code      string
	Stock     int
	BuyPrice  int64
	SellPrice int64
	IsActive  bool
	Deleted   bool
}

// IdempotencyRepo implements request-level idempotency (§8.5.1), separate from sync op_id (§8.5.2).
type IdempotencyRepo interface {
	Get(ctx context.Context, storeID uuid.UUID, key, endpoint string) (IdempotencyRecord, error)
	Create(ctx context.Context, r IdempotencyRecord) (IdempotencyRecord, error) // ErrDuplicate on race
	Replace(ctx context.Context, r IdempotencyRecord) error
	DeleteBefore(ctx context.Context, before time.Time) (int64, error)
	Count(ctx context.Context, storeID uuid.UUID, endpoint string) (int64, error)
}

// IdempotencyRecord is one stored response.
type IdempotencyRecord struct {
	Key          string
	StoreID      uuid.UUID
	Endpoint     string
	RequestHash  string
	StatusCode   int
	ResponseBody []byte
	CreatedAt    time.Time
}
