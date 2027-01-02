package postgres

import (
	"context"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

type productRepo struct {
	q *dbgen.Queries
}

var _ repository.ProductRepo = (*productRepo)(nil)

func (r *productRepo) Create(ctx context.Context, p domain.Product) (domain.Product, error) {
	row, err := r.q.CreateProduct(ctx, dbgen.CreateProductParams{
		ID:          toUUID(p.ID),
		StoreID:     toUUID(p.StoreID),
		Code:        p.Code,
		Barcode:     p.Barcode,
		Name:        p.Name,
		CategoryID:  int4OrNil(p.CategoryID),
		UnitID:      int4OrNil(p.UnitID),
		BuyPrice:    p.BuyPrice,
		SellPrice:   p.SellPrice,
		Stock:       int32(p.Stock),
		MinStock:    int32(p.MinStock),
		IsActive:    p.IsActive,
		ImageUrl:    p.ImageURL,
		Description: p.Description,
	})
	if err != nil {
		return domain.Product{}, toDBErr(err)
	}
	return productFrom(row), nil
}

func (r *productRepo) Get(ctx context.Context, storeID, id uuid.UUID) (domain.Product, error) {
	row, err := r.q.GetProduct(ctx, dbgen.GetProductParams{
		StoreID: toUUID(storeID),
		ID:      toUUID(id),
	})
	if err != nil {
		return domain.Product{}, toDBErr(err)
	}
	return productFrom(row), nil
}

func (r *productRepo) GetByIDs(ctx context.Context, storeID uuid.UUID, ids []uuid.UUID) ([]domain.Product, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := r.q.GetProductsByIDs(ctx, dbgen.GetProductsByIDsParams{
		StoreID: toUUID(storeID),
		Column2: uuidArray(ids),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.Product, 0, len(rows))
	for _, row := range rows {
		out = append(out, productFrom(row))
	}
	return out, nil
}

func (r *productRepo) GetByCode(ctx context.Context, storeID uuid.UUID, code string) (domain.Product, error) {
	row, err := r.q.GetProductByCode(ctx, dbgen.GetProductByCodeParams{
		StoreID: toUUID(storeID),
		Lower:   code,
	})
	if err != nil {
		return domain.Product{}, toDBErr(err)
	}
	return productFrom(row), nil
}

func (r *productRepo) GetByBarcode(ctx context.Context, storeID uuid.UUID, barcode string) (domain.Product, error) {
	row, err := r.q.GetProductByBarcode(ctx, dbgen.GetProductByBarcodeParams{
		StoreID: toUUID(storeID),
		Barcode: barcode,
	})
	if err != nil {
		return domain.Product{}, toDBErr(err)
	}
	return productFrom(row), nil
}

func (r *productRepo) Count(ctx context.Context, storeID uuid.UUID) (int64, error) {
	n, err := r.q.CountProducts(ctx, toUUID(storeID))
	return n, toDBErr(err)
}

func (r *productRepo) List(ctx context.Context, storeID uuid.UUID, f domain.ProductFilter) (domain.Page[domain.Product], error) {
	limit, offset := offsetBounds(f.Page, f.PerPage)
	sort := allowlistedSort(f.Sort, domain.ProductSortAllowList)

	rows, err := r.q.ListProducts(ctx, dbgen.ListProductsParams{
		StoreID:    toUUID(storeID),
		CategoryID: int4OrNil(f.CategoryID),
		IsActive:   boolOrNil(f.IsActive),
		LowStock:   boolOrNil(f.LowStock),
		Search:     textOrNil(f.Search),
		Sort:       sort,
		Limit:      int32(limit),
		Offset:     int32(offset),
	})
	if err != nil {
		return domain.Page[domain.Product]{}, toDBErr(err)
	}
	total, err := r.q.CountProductsFiltered(ctx, dbgen.CountProductsFilteredParams{
		StoreID:    toUUID(storeID),
		CategoryID: int4OrNil(f.CategoryID),
		IsActive:   boolOrNil(f.IsActive),
		LowStock:   boolOrNil(f.LowStock),
		Search:     textOrNil(f.Search),
	})
	if err != nil {
		return domain.Page[domain.Product]{}, toDBErr(err)
	}
	items := make([]domain.Product, 0, len(rows))
	for _, row := range rows {
		items = append(items, productListRow(row.ID, row.StoreID, row.Code, row.Barcode,
			row.Name, row.CategoryID, row.UnitID, row.BuyPrice, row.SellPrice, row.Stock,
			row.MinStock, row.IsActive, row.ImageUrl, row.Description, row.CreatedAt,
			row.UpdatedAt, row.ServerSeq, row.IsLowStock, row.CategoryName, row.UnitName))
	}
	return domain.NewOffsetPage(items, total, f.Page, f.PerPage), nil
}

// Export returns the whole filtered set with no pagination, honouring the active filters.
func (r *productRepo) Export(ctx context.Context, storeID uuid.UUID, f domain.ProductFilter) ([]domain.Product, error) {
	rows, err := r.q.ListProducts(ctx, dbgen.ListProductsParams{
		StoreID:    toUUID(storeID),
		CategoryID: int4OrNil(f.CategoryID),
		IsActive:   boolOrNil(f.IsActive),
		LowStock:   boolOrNil(f.LowStock),
		Search:     textOrNil(f.Search),
		Sort:       allowlistedSort(f.Sort, domain.ProductSortAllowList),
		Limit:      int32(exportRowCap),
		Offset:     0,
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.Product, 0, len(rows))
	for _, row := range rows {
		out = append(out, productListRow(row.ID, row.StoreID, row.Code, row.Barcode,
			row.Name, row.CategoryID, row.UnitID, row.BuyPrice, row.SellPrice, row.Stock,
			row.MinStock, row.IsActive, row.ImageUrl, row.Description, row.CreatedAt,
			row.UpdatedAt, row.ServerSeq, row.IsLowStock, row.CategoryName, row.UnitName))
	}
	return out, nil
}

// exportRowCap bounds an export so a pathological filter cannot stream a million rows into
// memory. 50k is far above any real catalogue.
const exportRowCap = 50_000

func (r *productRepo) LowStock(ctx context.Context, storeID uuid.UUID, limit int) ([]domain.Product, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.q.ListLowStockProducts(ctx, dbgen.ListLowStockProductsParams{
		StoreID: toUUID(storeID),
		Limit:   int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.Product, 0, len(rows))
	for _, row := range rows {
		out = append(out, productListRow(row.ID, row.StoreID, row.Code, row.Barcode,
			row.Name, row.CategoryID, row.UnitID, row.BuyPrice, row.SellPrice, row.Stock,
			row.MinStock, row.IsActive, row.ImageUrl, row.Description, row.CreatedAt,
			row.UpdatedAt, row.ServerSeq, row.IsLowStock, row.CategoryName, row.UnitName))
	}
	return out, nil
}

func (r *productRepo) Oversold(ctx context.Context, storeID uuid.UUID, limit int) ([]domain.Product, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.q.ListOversoldProducts(ctx, dbgen.ListOversoldProductsParams{
		StoreID: toUUID(storeID),
		Limit:   int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.Product, 0, len(rows))
	for _, row := range rows {
		out = append(out, productListRow(row.ID, row.StoreID, row.Code, row.Barcode,
			row.Name, row.CategoryID, row.UnitID, row.BuyPrice, row.SellPrice, row.Stock,
			row.MinStock, row.IsActive, row.ImageUrl, row.Description, row.CreatedAt,
			row.UpdatedAt, row.ServerSeq, row.IsLowStock, row.CategoryName, row.UnitName))
	}
	return out, nil
}

func (r *productRepo) Update(ctx context.Context, storeID, id uuid.UUID, p domain.ProductPatch) (domain.Product, error) {
	params := dbgen.UpdateProductParams{
		Code:        textOrNil(p.Code),
		Barcode:     textOrNil(p.Barcode),
		Name:        textOrNil(p.Name),
		CategoryID:  int4OrNil(p.CategoryID),
		UnitID:      int4OrNil(p.UnitID),
		SetCategory: pgtype.Bool{Bool: p.ClearFields.Category, Valid: true},
		SetUnit:     pgtype.Bool{Bool: p.ClearFields.Unit, Valid: true},
		BuyPrice:    int64OrNil(p.BuyPrice),
		SellPrice:   int64OrNil(p.SellPrice),
		MinStock:    intOrNil(p.MinStock),
		IsActive:    boolOrNil(p.IsActive),
		ImageUrl:    textOrNil(p.ImageURL),
		Description: textOrNil(p.Description),
		StoreID:     toUUID(storeID),
		ProductID:   toUUID(id),
	}
	row, err := r.q.UpdateProduct(ctx, params)
	if err != nil {
		return domain.Product{}, toDBErr(err)
	}
	return productFrom(row), nil
}

func (r *productRepo) SoftDelete(ctx context.Context, storeID, id uuid.UUID) (domain.Product, error) {
	row, err := r.q.SoftDeleteProduct(ctx, dbgen.SoftDeleteProductParams{
		StoreID: toUUID(storeID),
		ID:      toUUID(id),
	})
	if err != nil {
		return domain.Product{}, toDBErr(err)
	}
	return productFrom(row), nil
}

func (r *productRepo) CountTransactions(ctx context.Context, storeID, productID uuid.UUID) (int64, error) {
	n, err := r.q.CountProductTransactions(ctx, dbgen.CountProductTransactionsParams{
		StoreID:   toUUID(storeID),
		ProductID: toUUID(productID),
	})
	return n, toDBErr(err)
}

func (r *productRepo) InventorySummary(ctx context.Context, storeID uuid.UUID) (domain.InventorySummary, error) {
	row, err := r.q.CountProductFavourites(ctx, toUUID(storeID))
	if err != nil {
		return domain.InventorySummary{}, toDBErr(err)
	}
	return domain.InventorySummary{
		TotalItems:         int(row.Items),
		TotalUnits:         row.Units,
		TotalValueAtCost:   row.AtCost,
		TotalValueAtRetail: row.AtRetail,
	}, nil
}

func productFrom(row dbgen.Product) domain.Product {
	return domain.Product{
		ID:          mustUUID(row.ID),
		StoreID:     mustUUID(row.StoreID),
		Code:        row.Code,
		Barcode:     row.Barcode,
		Name:        row.Name,
		CategoryID:  fromInt4(row.CategoryID),
		UnitID:      fromInt4(row.UnitID),
		BuyPrice:    row.BuyPrice,
		SellPrice:   row.SellPrice,
		MinPrice:    row.MinPrice,
		NeedsReview: row.NeedsReview,
		CreatedBy:   uuidPtr(row.CreatedBy),
		Stock:       int(row.Stock),
		MinStock:    int(row.MinStock),
		IsActive:    row.IsActive,
		ImageURL:    row.ImageUrl,
		Description: row.Description,
		ServerSeq:   row.ServerSeq,
		CreatedAt:   row.CreatedAt.Time.UTC(),
		UpdatedAt:   row.UpdatedAt.Time.UTC(),
		DeletedAt:   tsPtr(row.DeletedAt),
		// The definition from §6.3, evaluated here so a single-product read is consistent
		// with the list query's SQL.
		IsLowStock: row.IsActive && row.Stock < row.MinStock,
	}
}

// productListRow maps a joined list row. sqlc emits one struct per query, so the field
// copy lives here rather than being repeated at each call site.
func productListRow(
	id, storeID pgtype.UUID, code, barcode, name string,
	categoryID, unitID pgtype.Int4,
	buyPrice, sellPrice int64, stock, minStock int32,
	isActive bool, imageURL, description string,
	createdAt, updatedAt pgtype.Timestamptz, serverSeq int64,
	isLowStock bool, categoryName, unitName pgtype.Text,
) domain.Product {
	return domain.Product{
		ID:           mustUUID(id),
		StoreID:      mustUUID(storeID),
		Code:         code,
		Barcode:      barcode,
		Name:         name,
		CategoryID:   fromInt4(categoryID),
		UnitID:       fromInt4(unitID),
		BuyPrice:     buyPrice,
		SellPrice:    sellPrice,
		Stock:        int(stock),
		MinStock:     int(minStock),
		IsActive:     isActive,
		ImageURL:     imageURL,
		Description:  description,
		ServerSeq:    serverSeq,
		CreatedAt:    createdAt.Time.UTC(),
		UpdatedAt:    updatedAt.Time.UTC(),
		IsLowStock:   isLowStock,
		CategoryName: categoryName.String,
		UnitName:     unitName.String,
	}
}

// allowlistedSort keeps user input away from the ORDER BY clause: an unknown value falls
// back to name rather than reaching SQL (§8.4).
func allowlistedSort(requested string, allowed map[string]bool) string {
	if allowed[requested] {
		return requested
	}
	return "name"
}

func (r *productRepo) UpsertGlobal(ctx context.Context, p domain.GlobalProduct) error {
	err := r.q.UpsertGlobalProduct(ctx, dbgen.UpsertGlobalProductParams{
		Barcode:  p.Barcode,
		Name:     p.Name,
		Code:     p.Code,
		ImageUrl: p.ImageURL,
	})
	if err != nil {
		return toDBErr(err)
	}
	return nil
}

func (r *productRepo) GetGlobalByBarcode(ctx context.Context, barcode string) (domain.GlobalProduct, error) {
	row, err := r.q.GetGlobalProductByBarcode(ctx, barcode)
	if err != nil {
		return domain.GlobalProduct{}, toDBErr(err)
	}
	return domain.GlobalProduct{
		Barcode:   row.Barcode,
		Name:      row.Name,
		Code:      row.Code,
		ImageURL:  row.ImageUrl,
		CreatedAt: row.CreatedAt.Time.UTC(),
		UpdatedAt: row.UpdatedAt.Time.UTC(),
	}, nil
}

func (r *productRepo) UpdatePricing(
	ctx context.Context, storeID, id uuid.UUID, p domain.ProductPricingPatch, changedBy uuid.UUID,
) (domain.Product, domain.ProductPriceAudit, error) {
	current, err := r.q.GetProduct(ctx, dbgen.GetProductParams{
		StoreID: toUUID(storeID),
		ID:      toUUID(id),
	})
	if err != nil {
		return domain.Product{}, domain.ProductPriceAudit{}, toDBErr(err)
	}

	updated, err := r.q.UpdateProductPricing(ctx, dbgen.UpdateProductPricingParams{
		StoreID:   toUUID(storeID),
		ProductID: toUUID(id),
		SellPrice: int64OrNil(p.SellPrice),
		BuyPrice:  int64OrNil(p.BuyPrice),
		MinPrice:  int64OrNil(p.MinPrice),
	})
	if err != nil {
		return domain.Product{}, domain.ProductPriceAudit{}, toDBErr(err)
	}

	auditRow, err := r.q.CreateProductPriceAudit(ctx, dbgen.CreateProductPriceAuditParams{
		StoreID:     toUUID(storeID),
		ProductID:   toUUID(id),
		OldPrice:    current.SellPrice,
		NewPrice:    updated.SellPrice,
		OldBuyPrice: current.BuyPrice,
		NewBuyPrice: updated.BuyPrice,
		Reason:      p.Reason,
		ChangedBy:   toUUID(changedBy),
	})
	if err != nil {
		return domain.Product{}, domain.ProductPriceAudit{}, toDBErr(err)
	}

	return productFrom(updated), domain.ProductPriceAudit{
		ID:          auditRow.ID.Int64,
		StoreID:     mustUUID(auditRow.StoreID),
		ProductID:   mustUUID(auditRow.ProductID),
		OldPrice:    auditRow.OldPrice,
		NewPrice:    auditRow.NewPrice,
		OldBuyPrice: auditRow.OldBuyPrice,
		NewBuyPrice: auditRow.NewBuyPrice,
		Reason:      auditRow.Reason,
		ChangedBy:   mustUUID(auditRow.ChangedBy),
		CreatedAt:   auditRow.CreatedAt.Time.UTC(),
	}, nil
}
