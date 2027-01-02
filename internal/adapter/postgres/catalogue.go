package postgres

import (
	"context"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

type categoryRepo struct {
	q *dbgen.Queries
}

var _ repository.CategoryRepo = (*categoryRepo)(nil)

func (r *categoryRepo) Create(ctx context.Context, c domain.Category) (domain.Category, error) {
	global, err := r.q.UpsertGlobalCategory(ctx, dbgen.UpsertGlobalCategoryParams{
		Name: c.Name,
		Slug: c.Slug,
	})
	if err != nil {
		return domain.Category{}, toDBErr(err)
	}
	link, err := r.q.AttachStoreCategory(ctx, dbgen.AttachStoreCategoryParams{
		StoreID:    toUUID(c.StoreID),
		CategoryID: global.ID,
	})
	if err != nil {
		return domain.Category{}, toDBErr(err)
	}
	return categoryFromRow(global.ID, link.StoreID, global.Name, global.Slug, link.IsActive, link.CreatedAt, link.UpdatedAt, link.DeletedAt, link.ServerSeq), nil
}

func (r *categoryRepo) Get(ctx context.Context, storeID uuid.UUID, id int32) (domain.Category, error) {
	row, err := r.q.GetCategory(ctx, dbgen.GetCategoryParams{
		StoreID: toUUID(storeID),
		ID:      id,
	})
	if err != nil {
		return domain.Category{}, toDBErr(err)
	}
	return categoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *categoryRepo) GetBySlug(ctx context.Context, storeID uuid.UUID, slug string) (domain.Category, error) {
	row, err := r.q.GetCategoryBySlug(ctx, dbgen.GetCategoryBySlugParams{
		StoreID: toUUID(storeID),
		Slug:    slug,
	})
	if err != nil {
		return domain.Category{}, toDBErr(err)
	}
	return categoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *categoryRepo) GetByName(ctx context.Context, storeID uuid.UUID, name string) (domain.Category, error) {
	row, err := r.q.GetCategoryByName(ctx, dbgen.GetCategoryByNameParams{
		StoreID: toUUID(storeID),
		Lower:   name,
	})
	if err != nil {
		return domain.Category{}, toDBErr(err)
	}
	return categoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *categoryRepo) List(ctx context.Context, storeID uuid.UUID, f domain.CategoryFilter) (domain.Page[domain.Category], error) {
	limit, offset := offsetBounds(f.Page, f.PerPage)
	rows, err := r.q.ListCategories(ctx, dbgen.ListCategoriesParams{
		StoreID: toUUID(storeID),
		Search:  textOrNil(f.Search),
		Limit:   int32(limit),
		Offset:  int32(offset),
	})
	if err != nil {
		return domain.Page[domain.Category]{}, toDBErr(err)
	}
	total, err := r.q.CountCategories(ctx, dbgen.CountCategoriesParams{
		StoreID: toUUID(storeID),
		Search:  textOrNil(f.Search),
	})
	if err != nil {
		return domain.Page[domain.Category]{}, toDBErr(err)
	}
	items := make([]domain.Category, 0, len(rows))
	for _, row := range rows {
		items = append(items, categoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq))
	}
	return domain.NewOffsetPage(items, total, f.Page, f.PerPage), nil
}

func (r *categoryRepo) ReassignProducts(ctx context.Context, storeID uuid.UUID, fromID, toID int32) error {
	return toDBErr(r.q.ReassignProductsCategory(ctx, dbgen.ReassignProductsCategoryParams{
		StoreID:      toUUID(storeID),
		CategoryID:   pgtype.Int4{Int32: fromID, Valid: true},
		CategoryID_2: pgtype.Int4{Int32: toID, Valid: true},
	}))
}

func (r *categoryRepo) SoftDelete(ctx context.Context, storeID uuid.UUID, id int32) (domain.Category, error) {
	row, err := r.q.SoftDeleteCategory(ctx, dbgen.SoftDeleteCategoryParams{
		StoreID:    toUUID(storeID),
		CategoryID: id,
	})
	if err != nil {
		return domain.Category{}, toDBErr(err)
	}
	return categoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *categoryRepo) CountProductsIn(ctx context.Context, storeID uuid.UUID, categoryID int32) (int64, error) {
	n, err := r.q.CountProductsInCategory(ctx, dbgen.CountProductsInCategoryParams{
		StoreID:    toUUID(storeID),
		CategoryID: categoryID,
	})
	return n, toDBErr(err)
}

func (r *categoryRepo) SuggestNames(ctx context.Context, search string, limit int) ([]string, error) {
	var s *string
	if search != "" {
		s = &search
	}
	names, err := r.q.SuggestCategoryNames(ctx, dbgen.SuggestCategoryNamesParams{
		Search: textOrNil(s),
		Limit:  int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	return names, nil
}

type unitRepo struct {
	q *dbgen.Queries
}

var _ repository.UnitRepo = (*unitRepo)(nil)

func (r *unitRepo) Create(ctx context.Context, u domain.Unit) (domain.Unit, error) {
	global, err := r.q.UpsertGlobalUnit(ctx, u.Name)
	if err != nil {
		return domain.Unit{}, toDBErr(err)
	}
	link, err := r.q.AttachStoreUnit(ctx, dbgen.AttachStoreUnitParams{
		StoreID: toUUID(u.StoreID),
		UnitID:  global.ID,
	})
	if err != nil {
		return domain.Unit{}, toDBErr(err)
	}
	return unitFromRow(global.ID, link.StoreID, global.Name, link.CreatedAt, link.UpdatedAt, link.DeletedAt, link.ServerSeq), nil
}

func (r *unitRepo) Get(ctx context.Context, storeID uuid.UUID, id int32) (domain.Unit, error) {
	row, err := r.q.GetUnit(ctx, dbgen.GetUnitParams{
		StoreID: toUUID(storeID),
		ID:      id,
	})
	if err != nil {
		return domain.Unit{}, toDBErr(err)
	}
	return unitFromRow(row.ID, row.StoreID, row.Name, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *unitRepo) GetByName(ctx context.Context, storeID uuid.UUID, name string) (domain.Unit, error) {
	row, err := r.q.GetUnitByName(ctx, dbgen.GetUnitByNameParams{
		StoreID: toUUID(storeID),
		Lower:   name,
	})
	if err != nil {
		return domain.Unit{}, toDBErr(err)
	}
	return unitFromRow(row.ID, row.StoreID, row.Name, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *unitRepo) List(ctx context.Context, storeID uuid.UUID, f domain.UnitFilter) (domain.Page[domain.Unit], error) {
	limit, offset := offsetBounds(f.Page, f.PerPage)
	rows, err := r.q.ListUnits(ctx, dbgen.ListUnitsParams{
		StoreID: toUUID(storeID),
		Search:  textOrNil(f.Search),
		Limit:   int32(limit),
		Offset:  int32(offset),
	})
	if err != nil {
		return domain.Page[domain.Unit]{}, toDBErr(err)
	}
	total, err := r.q.CountUnits(ctx, dbgen.CountUnitsParams{
		StoreID: toUUID(storeID),
		Search:  textOrNil(f.Search),
	})
	if err != nil {
		return domain.Page[domain.Unit]{}, toDBErr(err)
	}
	items := make([]domain.Unit, 0, len(rows))
	for _, row := range rows {
		items = append(items, unitFromRow(row.ID, row.StoreID, row.Name, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq))
	}
	return domain.NewOffsetPage(items, total, f.Page, f.PerPage), nil
}

func (r *unitRepo) ReassignProducts(ctx context.Context, storeID uuid.UUID, fromID, toID int32) error {
	return toDBErr(r.q.ReassignProductsUnit(ctx, dbgen.ReassignProductsUnitParams{
		StoreID:  toUUID(storeID),
		UnitID:   pgtype.Int4{Int32: fromID, Valid: true},
		UnitID_2: pgtype.Int4{Int32: toID, Valid: true},
	}))
}

func (r *unitRepo) SoftDelete(ctx context.Context, storeID uuid.UUID, id int32) (domain.Unit, error) {
	row, err := r.q.SoftDeleteUnit(ctx, dbgen.SoftDeleteUnitParams{
		StoreID: toUUID(storeID),
		UnitID:  id,
	})
	if err != nil {
		return domain.Unit{}, toDBErr(err)
	}
	return unitFromRow(row.ID, row.StoreID, row.Name, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *unitRepo) CountProductsIn(ctx context.Context, storeID uuid.UUID, unitID int32) (int64, error) {
	n, err := r.q.CountProductsInUnit(ctx, dbgen.CountProductsInUnitParams{
		StoreID: toUUID(storeID),
		UnitID:  unitID,
	})
	return n, toDBErr(err)
}

func (r *unitRepo) SuggestNames(ctx context.Context, search string, limit int) ([]string, error) {
	var s *string
	if search != "" {
		s = &search
	}
	names, err := r.q.SuggestUnitNames(ctx, dbgen.SuggestUnitNamesParams{
		Search: textOrNil(s),
		Limit:  int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	return names, nil
}

type expenseCategoryRepo struct {
	q *dbgen.Queries
}

var _ repository.ExpenseCategoryRepo = (*expenseCategoryRepo)(nil)

func (r *expenseCategoryRepo) Create(ctx context.Context, c domain.ExpenseCategory) (domain.ExpenseCategory, error) {
	global, err := r.q.UpsertGlobalExpenseCategory(ctx, dbgen.UpsertGlobalExpenseCategoryParams{
		Name: c.Name,
		Slug: c.Slug,
	})
	if err != nil {
		return domain.ExpenseCategory{}, toDBErr(err)
	}
	link, err := r.q.AttachStoreExpenseCategory(ctx, dbgen.AttachStoreExpenseCategoryParams{
		StoreID:    toUUID(c.StoreID),
		CategoryID: global.ID,
	})
	if err != nil {
		return domain.ExpenseCategory{}, toDBErr(err)
	}
	return expenseCategoryFromRow(global.ID, link.StoreID, global.Name, global.Slug, link.IsActive, link.CreatedAt, link.UpdatedAt, link.DeletedAt, link.ServerSeq), nil
}

func (r *expenseCategoryRepo) Get(ctx context.Context, storeID uuid.UUID, id int32) (domain.ExpenseCategory, error) {
	row, err := r.q.GetExpenseCategory(ctx, dbgen.GetExpenseCategoryParams{
		StoreID: toUUID(storeID),
		ID:      id,
	})
	if err != nil {
		return domain.ExpenseCategory{}, toDBErr(err)
	}
	return expenseCategoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *expenseCategoryRepo) GetBySlug(ctx context.Context, storeID uuid.UUID, slug string) (domain.ExpenseCategory, error) {
	row, err := r.q.GetExpenseCategoryBySlug(ctx, dbgen.GetExpenseCategoryBySlugParams{
		StoreID: toUUID(storeID),
		Slug:    slug,
	})
	if err != nil {
		return domain.ExpenseCategory{}, toDBErr(err)
	}
	return expenseCategoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *expenseCategoryRepo) List(ctx context.Context, storeID uuid.UUID) ([]domain.ExpenseCategory, error) {
	rows, err := r.q.ListExpenseCategories(ctx, toUUID(storeID))
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.ExpenseCategory, 0, len(rows))
	for _, row := range rows {
		out = append(out, expenseCategoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq))
	}
	return out, nil
}

func (r *expenseCategoryRepo) ReassignExpenses(ctx context.Context, storeID uuid.UUID, fromID, toID int32, newName string) error {
	return toDBErr(r.q.ReassignExpensesCategory(ctx, dbgen.ReassignExpensesCategoryParams{
		StoreID:      toUUID(storeID),
		CategoryID:   pgtype.Int4{Int32: fromID, Valid: true},
		CategoryID_2: pgtype.Int4{Int32: toID, Valid: true},
		CategoryName: newName,
	}))
}

func (r *expenseCategoryRepo) SoftDelete(ctx context.Context, storeID uuid.UUID, id int32) (domain.ExpenseCategory, error) {
	row, err := r.q.SoftDeleteExpenseCategory(ctx, dbgen.SoftDeleteExpenseCategoryParams{
		StoreID:    toUUID(storeID),
		CategoryID: id,
	})
	if err != nil {
		return domain.ExpenseCategory{}, toDBErr(err)
	}
	return expenseCategoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *expenseCategoryRepo) CountExpensesIn(ctx context.Context, storeID uuid.UUID, categoryID int32) (int64, error) {
	n, err := r.q.CountExpensesInCategory(ctx, dbgen.CountExpensesInCategoryParams{
		StoreID:    toUUID(storeID),
		CategoryID: categoryID,
	})
	return n, toDBErr(err)
}

type idempotencyRepo struct {
	q *dbgen.Queries
}

var _ repository.IdempotencyRepo = (*idempotencyRepo)(nil)

func (r *idempotencyRepo) Get(ctx context.Context, storeID uuid.UUID, key, endpoint string) (repository.IdempotencyRecord, error) {
	scope := pgtype.UUID{}
	if storeID != uuid.Nil() {
		scope = toUUID(storeID)
	}
	row, err := r.q.GetIdempotencyKey(ctx, dbgen.GetIdempotencyKeyParams{
		Key:      key,
		Endpoint: endpoint,
		StoreID:  scope,
	})
	if err != nil {
		return repository.IdempotencyRecord{}, toDBErr(err)
	}
	stored := uuid.Nil()
	if row.StoreID.Valid {
		stored = mustUUID(row.StoreID)
	}
	return repository.IdempotencyRecord{
		Key:          row.Key,
		StoreID:      stored,
		Endpoint:     row.Endpoint,
		RequestHash:  row.RequestHash,
		StatusCode:   int(row.StatusCode),
		ResponseBody: row.ResponseBody,
		CreatedAt:    row.CreatedAt.Time.UTC(),
	}, nil
}

// Create returns ErrDuplicate when the key already exists. That is not a failure: the
// caller is the loser of a race and must re-read the winner's response rather than run
// the work a second time.
// Pre-tenant rows (public signup) store NULL rather than the zero uuid: the column has a
// foreign key to stores, and a signup has no store yet.
func (r *idempotencyRepo) Create(ctx context.Context, rec repository.IdempotencyRecord) (repository.IdempotencyRecord, error) {
	store := pgtype.UUID{}
	if rec.StoreID != uuid.Nil() {
		store = toUUID(rec.StoreID)
	}
	row, err := r.q.CreateIdempotencyKey(ctx, dbgen.CreateIdempotencyKeyParams{
		Key:          rec.Key,
		StoreID:      store,
		Endpoint:     rec.Endpoint,
		RequestHash:  rec.RequestHash,
		StatusCode:   int32(rec.StatusCode),
		ResponseBody: rec.ResponseBody,
	})
	if err != nil {
		return repository.IdempotencyRecord{}, toDBErr(err)
	}
	return repository.IdempotencyRecord{
		Key:          row.Key,
		StoreID:      mustUUID(row.StoreID),
		Endpoint:     row.Endpoint,
		RequestHash:  row.RequestHash,
		StatusCode:   int(row.StatusCode),
		ResponseBody: row.ResponseBody,
		CreatedAt:    row.CreatedAt.Time.UTC(),
	}, nil
}

func (r *idempotencyRepo) Replace(ctx context.Context, rec repository.IdempotencyRecord) error {
	store := pgtype.UUID{}
	if rec.StoreID != uuid.Nil() {
		store = toUUID(rec.StoreID)
	}
	return toDBErr(r.q.ReplaceIdempotencyKey(ctx, dbgen.ReplaceIdempotencyKeyParams{
		Key:          rec.Key,
		StoreID:      store,
		Endpoint:     rec.Endpoint,
		RequestHash:  rec.RequestHash,
		StatusCode:   int32(rec.StatusCode),
		ResponseBody: rec.ResponseBody,
	}))
}

func (r *idempotencyRepo) DeleteBefore(ctx context.Context, before time.Time) (int64, error) {
	n, err := r.q.DeleteIdempotencyKeysBefore(ctx, toTimestamptz(before))
	return n, toDBErr(err)
}

func (r *idempotencyRepo) Count(ctx context.Context, storeID uuid.UUID, endpoint string) (int64, error) {
	n, err := r.q.CountIdempotencyKeys(ctx, dbgen.CountIdempotencyKeysParams{
		StoreID:  toUUID(storeID),
		Endpoint: endpoint,
	})
	return n, toDBErr(err)
}
