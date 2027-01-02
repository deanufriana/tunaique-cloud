package postgres

import (
	"context"
	"time"
	"uuid"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

type syncRepo struct {
	q *dbgen.Queries
}

var _ repository.SyncRepo = (*syncRepo)(nil)

func (r *syncRepo) LatestSeq(ctx context.Context, storeID uuid.UUID, cutoff *time.Time) (int64, error) {
	seq, err := r.q.GetLatestStoreSeq(ctx, dbgen.GetLatestStoreSeqParams{
		StoreID: toUUID(storeID),
		Cutoff:  tsOrNil(cutoff),
	})
	if err != nil {
		return 0, toDBErr(err)
	}
	return seq, nil
}

func (r *syncRepo) PullChanges(ctx context.Context, storeID uuid.UUID, f domain.SyncFilter) (domain.SyncChanges, error) {
	sid := toUUID(storeID)
	cutoff := tsOrNil(f.Cutoff)
	lim := int32(f.Limit)

	out := domain.SyncChanges{
		Products:          []domain.Product{},
		Categories:        []domain.Category{},
		Units:             []domain.Unit{},
		ExpenseCategories: []domain.ExpenseCategory{},
		Expenses:          []domain.Expense{},
		Transactions:      []domain.Transaction{},
		Cursor:            f.Since,
	}

	prods, err := r.q.SyncProducts(ctx, dbgen.SyncProductsParams{
		StoreID: sid, Since: f.Since, Cutoff: cutoff, Limit: lim,
	})
	if err != nil {
		return domain.SyncChanges{}, toDBErr(err)
	}
	for _, row := range prods {
		out.Products = append(out.Products, productFrom(row))
	}

	cats, err := r.q.SyncCategories(ctx, dbgen.SyncCategoriesParams{
		StoreID: sid, Since: f.Since, Cutoff: cutoff, Limit: lim,
	})
	if err != nil {
		return domain.SyncChanges{}, toDBErr(err)
	}
	for _, row := range cats {
		out.Categories = append(out.Categories, categoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq))
	}

	units, err := r.q.SyncUnits(ctx, dbgen.SyncUnitsParams{
		StoreID: sid, Since: f.Since, Cutoff: cutoff, Limit: lim,
	})
	if err != nil {
		return domain.SyncChanges{}, toDBErr(err)
	}
	for _, row := range units {
		out.Units = append(out.Units, unitFromRow(row.ID, row.StoreID, row.Name, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq))
	}

	expCats, err := r.q.SyncExpenseCategories(ctx, dbgen.SyncExpenseCategoriesParams{
		StoreID: sid, Since: f.Since, Cutoff: cutoff, Limit: lim,
	})
	if err != nil {
		return domain.SyncChanges{}, toDBErr(err)
	}
	for _, row := range expCats {
		out.ExpenseCategories = append(out.ExpenseCategories, expenseCategoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq))
	}

	exps, err := r.q.SyncExpenses(ctx, dbgen.SyncExpensesParams{
		StoreID: sid, Since: f.Since, Cutoff: cutoff, Limit: lim,
	})
	if err != nil {
		return domain.SyncChanges{}, toDBErr(err)
	}
	for _, row := range exps {
		out.Expenses = append(out.Expenses, expenseFrom(row))
	}

	txns, err := r.q.SyncTransactions(ctx, dbgen.SyncTransactionsParams{
		StoreID: sid, Since: f.Since, Cutoff: cutoff, Limit: lim,
	})
	if err != nil {
		return domain.SyncChanges{}, toDBErr(err)
	}
	for _, row := range txns {
		out.Transactions = append(out.Transactions, transactionFrom(row))
	}

	res := finalizeSyncChanges(f.Since, f.Limit, out)
	if len(res.Transactions) > 0 {
		txnIDs := make([]uuid.UUID, len(res.Transactions))
		for i, txn := range res.Transactions {
			txnIDs[i] = txn.ID
		}
		itemRows, err := r.q.ListTransactionItemsByIDs(ctx, dbgen.ListTransactionItemsByIDsParams{
			StoreID:        sid,
			TransactionIds: uuidArray(txnIDs),
		})
		if err != nil {
			return domain.SyncChanges{}, toDBErr(err)
		}
		itemsByTxn := make(map[uuid.UUID][]domain.TransactionItem, len(res.Transactions))
		for _, row := range itemRows {
			item := transactionItemFrom(row)
			itemsByTxn[item.TransactionID] = append(itemsByTxn[item.TransactionID], item)
		}
		for i := range res.Transactions {
			res.Transactions[i].Items = itemsByTxn[res.Transactions[i].ID]
		}
	}
	return res, nil
}

// finalizeSyncChanges computes a safe monotonic cursor across all 6 tables (§7.4).
// When any table hits the page limit, the cursor must not advance past the lowest
// last server_seq of the truncated tables, and rows above that cap are deferred to
// the next page so no rows are ever skipped.
func finalizeSyncChanges(since int64, limit int, out domain.SyncChanges) domain.SyncChanges {
	var capSeq int64
	maxSeq := since

	inspect := func(n int, lastSeq int64) {
		if n == 0 {
			return
		}
		if lastSeq > maxSeq {
			maxSeq = lastSeq
		}
		if limit > 0 && n >= limit {
			out.HasMore = true
			if capSeq == 0 || lastSeq < capSeq {
				capSeq = lastSeq
			}
		}
	}

	if n := len(out.Products); n > 0 {
		inspect(n, out.Products[n-1].ServerSeq)
	}
	if n := len(out.Categories); n > 0 {
		inspect(n, out.Categories[n-1].ServerSeq)
	}
	if n := len(out.Units); n > 0 {
		inspect(n, out.Units[n-1].ServerSeq)
	}
	if n := len(out.ExpenseCategories); n > 0 {
		inspect(n, out.ExpenseCategories[n-1].ServerSeq)
	}
	if n := len(out.Expenses); n > 0 {
		inspect(n, out.Expenses[n-1].ServerSeq)
	}
	if n := len(out.Transactions); n > 0 {
		inspect(n, out.Transactions[n-1].ServerSeq)
	}

	if !out.HasMore {
		out.Cursor = maxSeq
		return out
	}

	out.Cursor = capSeq
	out.Products = trimBySeq(out.Products, capSeq, func(v domain.Product) int64 { return v.ServerSeq })
	out.Categories = trimBySeq(out.Categories, capSeq, func(v domain.Category) int64 { return v.ServerSeq })
	out.Units = trimBySeq(out.Units, capSeq, func(v domain.Unit) int64 { return v.ServerSeq })
	out.ExpenseCategories = trimBySeq(out.ExpenseCategories, capSeq, func(v domain.ExpenseCategory) int64 { return v.ServerSeq })
	out.Expenses = trimBySeq(out.Expenses, capSeq, func(v domain.Expense) int64 { return v.ServerSeq })
	out.Transactions = trimBySeq(out.Transactions, capSeq, func(v domain.Transaction) int64 { return v.ServerSeq })
	return out
}

func trimBySeq[T any](items []T, capSeq int64, seqOf func(T) int64) []T {
	kept := make([]T, 0, len(items))
	for _, item := range items {
		if seqOf(item) <= capSeq {
			kept = append(kept, item)
		}
	}
	return kept
}
