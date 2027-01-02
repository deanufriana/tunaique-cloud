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

type expenseRepo struct {
	q *dbgen.Queries
}

var _ repository.ExpenseRepo = (*expenseRepo)(nil)

func (r *expenseRepo) Create(ctx context.Context, e domain.Expense) (domain.Expense, error) {
	row, err := r.q.CreateExpense(ctx, dbgen.CreateExpenseParams{
		ID:              toUUID(e.ID),
		StoreID:         toUUID(e.StoreID),
		CategoryID:      int4OrNil(e.CategoryID),
		CategoryName:    e.CategoryName,
		Description:     e.Description,
		Amount:          e.Amount,
		SpentOn:         toDate(e.SpentOn),
		PaidFrom:        string(e.PaidFrom),
		ReceiptImageUrl: e.ReceiptImageURL,
		CreatedBy:       uuidOrNil(deref(e.CreatedBy)),
		CreatedByName:   e.CreatedByName,
		ClientCreatedAt: tsOrNil(e.ClientCreatedAt),
	})
	if err != nil {
		return domain.Expense{}, toDBErr(err)
	}
	return expenseFrom(row), nil
}

func (r *expenseRepo) Get(ctx context.Context, storeID, id uuid.UUID) (domain.Expense, error) {
	row, err := r.q.GetExpense(ctx, dbgen.GetExpenseParams{
		StoreID: toUUID(storeID),
		ID:      toUUID(id),
	})
	if err != nil {
		return domain.Expense{}, toDBErr(err)
	}
	return expenseFrom(row), nil
}

func (r *expenseRepo) List(ctx context.Context, storeID uuid.UUID, f domain.ExpenseFilter) (domain.Page[domain.Expense], error) {
	limit, offset := offsetBounds(f.Page, f.PerPage)
	rows, err := r.q.ListExpenses(ctx, dbgen.ListExpensesParams{
		StoreID:    toUUID(storeID),
		FromDate:   datePtrOrNil(f.From),
		ToDate:     datePtrOrNil(f.To),
		CategoryID: int4OrNil(f.CategoryID),
		Search:     textOrNil(f.Search),
		Limit:      int32(limit),
		Offset:     int32(offset),
	})
	if err != nil {
		return domain.Page[domain.Expense]{}, toDBErr(err)
	}
	total, err := r.q.CountExpenses(ctx, dbgen.CountExpensesParams{
		StoreID:    toUUID(storeID),
		FromDate:   datePtrOrNil(f.From),
		ToDate:     datePtrOrNil(f.To),
		CategoryID: int4OrNil(f.CategoryID),
		Search:     textOrNil(f.Search),
	})
	if err != nil {
		return domain.Page[domain.Expense]{}, toDBErr(err)
	}
	items := make([]domain.Expense, 0, len(rows))
	for _, row := range rows {
		items = append(items, expenseFrom(row))
	}
	return domain.NewOffsetPage(items, total, f.Page, f.PerPage), nil
}

func (r *expenseRepo) Update(ctx context.Context, storeID, id uuid.UUID, e domain.Expense) (domain.Expense, error) {
	row, err := r.q.UpdateExpense(ctx, dbgen.UpdateExpenseParams{
		StoreID:      toUUID(storeID),
		ID:           toUUID(id),
		CategoryID:   int4OrNil(e.CategoryID),
		CategoryName: e.CategoryName,
		Description:  e.Description,
		Amount:       e.Amount,
		SpentOn:      toDate(e.SpentOn),
		PaidFrom:     string(e.PaidFrom),
	})
	if err != nil {
		return domain.Expense{}, toDBErr(err)
	}
	return expenseFrom(row), nil
}

func (r *expenseRepo) SoftDelete(ctx context.Context, storeID, id uuid.UUID) (domain.Expense, error) {
	row, err := r.q.SoftDeleteExpense(ctx, dbgen.SoftDeleteExpenseParams{
		StoreID: toUUID(storeID),
		ID:      toUUID(id),
	})
	if err != nil {
		return domain.Expense{}, toDBErr(err)
	}
	return expenseFrom(row), nil
}

func expenseFrom(row dbgen.Expense) domain.Expense {
	e := domain.Expense{
		ID:              mustUUID(row.ID),
		StoreID:         mustUUID(row.StoreID),
		CategoryName:    row.CategoryName,
		Description:     row.Description,
		Amount:          row.Amount,
		SpentOn:         row.SpentOn.Time.UTC(),
		PaidFrom:        domain.ExpensePaidFrom(row.PaidFrom),
		ReceiptImageURL: row.ReceiptImageUrl,
		CreatedByName:   row.CreatedByName,
		ServerSeq:       row.ServerSeq,
		CreatedAt:       row.CreatedAt.Time.UTC(),
		UpdatedAt:       row.UpdatedAt.Time.UTC(),
	}
	e.CategoryID = fromInt4(row.CategoryID)
	if row.CreatedBy.Valid {
		id := mustUUID(row.CreatedBy)
		e.CreatedBy = &id
	}
	if row.ClientCreatedAt.Valid {
		t := row.ClientCreatedAt.Time.UTC()
		e.ClientCreatedAt = &t
	}
	if row.DeletedAt.Valid {
		t := row.DeletedAt.Time.UTC()
		e.DeletedAt = &t
	}
	return e
}

func datePtrOrNil(t *time.Time) pgtype.Date {
	if t == nil {
		return pgtype.Date{}
	}
	return toDate(*t)
}
