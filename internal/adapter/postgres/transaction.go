package postgres

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"uuid"

	"github.com/jackc/pgx/v5"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/platform/db"
	"tunaique-cloud/internal/repository"
)

type txnRepo struct {
	q      *dbgen.Queries
	pool   *db.Pool
	stocks *stockRepo
}

var _ repository.TxnRepo = (*txnRepo)(nil)

// newTxnRepo requires pool so Checkout can own its transaction.
func newTxnRepo(pool *db.Pool, queries *dbgen.Queries) *txnRepo {
	return &txnRepo{q: queries, pool: pool, stocks: &stockRepo{q: queries}}
}

// Checkout executes atomically: lock products (ORDER BY id ASC, §5.5.3) → Price callback →
// allocate invoice no → insert txn & items → ApplyStockChange → insert audit.
func (r *txnRepo) Checkout(ctx context.Context, in repository.CheckoutInput) (domain.Transaction, error) {
	var created domain.Transaction

	if r.pool == nil {
		return domain.Transaction{}, fmt.Errorf(
			"%w: checkout must not run inside an existing transaction", domain.ErrStateConflict)
	}
	if in.Price == nil {
		return domain.Transaction{}, fmt.Errorf("%w: checkout requires a pricing function",
			domain.ErrStateConflict)
	}

	err := db.RetryTx(ctx, r.pool, func(tx pgx.Tx) error {
		txRepos := NewRepos(tx)
		queries := dbgen.New(tx)

		ids := make([]uuid.UUID, 0, len(in.Items))
		for _, item := range in.Items {
			ids = append(ids, item.ProductID)
		}
		locked, err := txRepos.Stock.Lock(ctx, in.StoreID, ids)
		if err != nil {
			return err
		}

		plan, err := in.Price(locked)
		if err != nil {
			return err
		}

		invoiceNo := strings.TrimSpace(in.InvoiceNo)
		if invoiceNo == "" {
			seq, err := txRepos.Txn.NextInvoiceNo(ctx, in.StoreID, in.PeriodKey, in.Prefix)
			if err != nil {
				return err
			}
			invoiceNo, err = invoice.Render(in.Format, in.BusinessDate, seq, in.SeqWidth)
			if err != nil {
				return err
			}
		}

		txn := plan.Txn
		txn.StoreID = in.StoreID
		txn.InvoiceNo = invoiceNo
		txn.BusinessDate = in.BusinessDate

		var itemsSold int32
		var totalCOGS int64
		for _, item := range plan.Items {
			itemsSold += int32(item.Qty)
			totalCOGS += item.BuyPrice * int64(item.Qty)
		}

		row, err := queries.CreateTransaction(ctx, transactionInsertParams(txn, itemsSold, totalCOGS))
		if err != nil {
			return toDBErr(err)
		}
		created = transactionFrom(row)

		itemRows, err := queries.CreateTransactionItemsBatch(ctx, transactionItemsBatchParams(
			plan.Items, in.StoreID, txn.ID,
		))
		if err != nil {
			return toDBErr(err)
		}
		items := make([]domain.TransactionItem, 0, len(itemRows))
		for _, itemRow := range itemRows {
			items = append(items, transactionItemFrom(itemRow))
		}
		created.Items = items

		_, err = (&stockRepo{q: queries}).applyLockedBatch(ctx, in.StoreID, locked, plan.Movements)
		if err != nil {
			return err
		}

		userID := txn.CashierID
		storeID := in.StoreID
		if err := txRepos.Audit.Create(ctx, repository.AuditEntry{
			StoreID:    &storeID,
			ActorID:    &userID,
			Action:     "transaction.create",
			EntityType: "transaction",
			EntityID:   &txn.ID,
			After:      auditJSON(txn, invoiceNo),
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return domain.Transaction{}, err
	}
	return created, nil
}

func (r *txnRepo) Get(ctx context.Context, storeID, id uuid.UUID) (domain.Transaction, error) {
	row, err := r.q.GetTransaction(ctx, dbgen.GetTransactionParams{
		StoreID: toUUID(storeID),
		TxnID:   toUUID(id),
	})
	if err != nil {
		return domain.Transaction{}, toDBErr(err)
	}
	txn := transactionFrom(row)
	items, err := r.items(ctx, storeID, id)
	if err != nil {
		return domain.Transaction{}, err
	}
	txn.Items = items
	return txn, nil
}

func (r *txnRepo) ListItemsByTransactionIDs(
	ctx context.Context, storeID uuid.UUID, transactionIDs []uuid.UUID,
) ([]domain.TransactionItem, error) {
	if len(transactionIDs) == 0 {
		return nil, nil
	}
	rows, err := r.q.ListTransactionItemsByIDs(ctx, dbgen.ListTransactionItemsByIDsParams{
		StoreID:        toUUID(storeID),
		TransactionIds: uuidArray(transactionIDs),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.TransactionItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, transactionItemFrom(row))
	}
	return out, nil
}

func (r *txnRepo) GetByInvoice(ctx context.Context, storeID uuid.UUID, invoice string) (domain.Transaction, error) {
	row, err := r.q.GetTransactionByInvoice(ctx, dbgen.GetTransactionByInvoiceParams{
		StoreID:   toUUID(storeID),
		InvoiceNo: invoice,
	})
	if err != nil {
		return domain.Transaction{}, toDBErr(err)
	}
	return transactionFrom(row), nil
}

func (r *txnRepo) items(ctx context.Context, storeID, txnID uuid.UUID) ([]domain.TransactionItem, error) {
	rows, err := r.q.ListTransactionItems(ctx, dbgen.ListTransactionItemsParams{
		StoreID:       toUUID(storeID),
		TransactionID: toUUID(txnID),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.TransactionItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, transactionItemFrom(row))
	}
	return out, nil
}

// List uses keyset pagination (§8.4), fetching limit+1 rows to compute hasMore.
func (r *txnRepo) List(ctx context.Context, storeID uuid.UUID, f domain.TxnFilter) (domain.Page[domain.Transaction], error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 500)

	rows, err := r.q.ListTransactions(ctx, dbgen.ListTransactionsParams{
		StoreID:       toUUID(storeID),
		From:          dateOrNil(f.From),
		To:            dateOrNil(f.To),
		Status:        textOrNil(f.Status),
		PaymentMethod: textOrNil(f.PaymentMethod),
		Invoice:       textOrNil(f.Invoice),
		CustomerID:    uuidOrNil(deref(f.CustomerID)),
		CashierID:     uuidOrNil(deref(f.CashierID)),
		AfterDate:     dateOrNil(f.CursorDate),
		AfterID:       uuidOrNil(deref(f.CursorID)),
		Limit:         int32(limit + 1), // one extra row tells us whether more exist
	})
	if err != nil {
		return domain.Page[domain.Transaction]{}, toDBErr(err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]domain.Transaction, 0, len(rows))
	for _, row := range rows {
		items = append(items, transactionFrom(row))
	}

	next := ""
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		next = domain.EncodeCursor(last.BusinessDate.Time.UTC(), mustUUID(last.ID))
	}
	return domain.NewCursorPage(items, hasMore, next), nil
}

func (r *txnRepo) ListRecent(ctx context.Context, storeID uuid.UUID, limit int) ([]domain.Transaction, error) {
	if limit <= 0 {
		limit = 5
	}
	rows, err := r.q.ListRecentTransactions(ctx, dbgen.ListRecentTransactionsParams{
		StoreID: toUUID(storeID),
		Limit:   int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.Transaction, 0, len(rows))
	for _, row := range rows {
		out = append(out, transactionFrom(row))
	}
	return out, nil
}

// Void keeps the original business_date; stock restoration posts to today (§6.2).
func (r *txnRepo) Void(ctx context.Context, in domain.VoidInput) (domain.Transaction, error) {
	var out domain.Transaction
	err := db.RetryTx(ctx, r.pool, func(tx pgx.Tx) error {
		txRepos := NewRepos(tx)
		queries := dbgen.New(tx)

		row, err := queries.VoidTransaction(ctx, dbgen.VoidTransactionParams{
			StoreID: toUUID(in.StoreID),
			TxnID:   toUUID(in.TxnID),
		})
		if err != nil {
			// VoidTransaction filters status = 'paid'; ErrNotFound means illegal transition (409).
			if errors.Is(toDBErr(err), domain.ErrNotFound) {
				return &domain.StateConflictError{
					Message: "transaksi sudah dibatalkan atau tidak berstatus paid",
					Current: "not_paid",
				}
			}
			return toDBErr(err)
		}
		txn := transactionFrom(row)

		items, err := queries.ListTransactionItems(ctx, dbgen.ListTransactionItemsParams{
			StoreID:       toUUID(in.StoreID),
			TransactionID: toUUID(in.TxnID),
		})
		if err != nil {
			return toDBErr(err)
		}

		for _, item := range items {
			if !item.ProductID.Valid {
				continue
			}
			if _, err := txRepos.Stock.ApplyStockChange(ctx, domain.Movement{
				StoreID:   in.StoreID,
				ProductID: uuid.UUID(item.ProductID.Bytes),
				Type:      domain.MovementVoidRestore,
				QtyDelta:  int(item.Qty),
				RefType:   "transaction",
				Note:      "void " + txn.InvoiceNo,
				CreatedBy: &in.Actor.UserID,
				Mode:      domain.MovementOnline,
			}); err != nil {
				return err
			}
		}

		userID := in.Actor.UserID
		storeID := in.StoreID
		beforeJSON, _ := json.Marshal(map[string]any{"status": domain.TxnPaid, "invoiceNo": txn.InvoiceNo})
		afterJSON, _ := json.Marshal(map[string]any{"status": txn.Status, "invoiceNo": txn.InvoiceNo, "reason": in.Reason})
		if err := txRepos.Audit.Create(ctx, repository.AuditEntry{
			StoreID: &storeID, ActorID: &userID,
			Action: "transaction.void", EntityType: "transaction", EntityID: &in.TxnID,
			Before: beforeJSON,
			After:  afterJSON,
		}); err != nil {
			return err
		}

		txn.Items = make([]domain.TransactionItem, 0, len(items))
		for _, item := range items {
			txn.Items = append(txn.Items, transactionItemFrom(item))
		}
		out = txn
		return nil
	})
	if err != nil {
		return domain.Transaction{}, err
	}
	return out, nil
}

// Refund stores amount, tax, and COGS explicitly for §6.4 period profit netting.
func (r *txnRepo) Refund(ctx context.Context, in domain.RefundInput) (domain.Transaction, error) {
	var out domain.Transaction
	err := db.RetryTx(ctx, r.pool, func(tx pgx.Tx) error {
		txRepos := NewRepos(tx)
		queries := dbgen.New(tx)

		txnRow, err := queries.GetTransactionForUpdate(ctx, dbgen.GetTransactionForUpdateParams{
			StoreID: toUUID(in.StoreID),
			TxnID:   toUUID(in.TxnID),
		})
		if err != nil {
			return toDBErr(err)
		}
		txn := transactionFrom(txnRow)
		if !txn.Refundable() {
			return &domain.StateConflictError{
				Message: "transaksi tidak dapat direfund karena statusnya " + txn.Status,
				Current: txn.Status,
			}
		}

		items, err := queries.ListTransactionItems(ctx, dbgen.ListTransactionItemsParams{
			StoreID:       toUUID(in.StoreID),
			TransactionID: toUUID(in.TxnID),
		})
		if err != nil {
			return toDBErr(err)
		}

		itemByID := make(map[uuid.UUID]struct{}, len(items))
		for _, item := range items {
			itemByID[mustUUID(item.ID)] = struct{}{}
		}

		wanted := map[uuid.UUID]int{}
		full := len(in.Items) == 0
		for _, l := range in.Items {
			if _, ok := itemByID[l.ItemID]; !ok {
				return domain.NewValidation("item tidak ditemukan pada transaksi ini",
					domain.FieldError{Field: "items", Message: fmt.Sprintf("unknown itemId %s", l.ItemID)})
			}
			if _, dup := wanted[l.ItemID]; dup {
				return domain.NewValidation("item duplikat pada permintaan refund",
					domain.FieldError{Field: "items", Message: fmt.Sprintf("duplicate itemId %s", l.ItemID)})
			}
			if l.Qty <= 0 {
				return domain.NewValidation("refund quantity must be positive",
					domain.FieldError{Field: "qty", Message: "must be >= 1"})
			}
			wanted[l.ItemID] = l.Qty
		}

		refundDate := in.BusinessDate

		// Track already-refunded amounts so the final refunded unit absorbs any integer
		// division remainder and SUM(transaction_refunds) reconciles to txn.Total/TaxAmount.
		priorRefunds, err := queries.ListTransactionRefunds(ctx, dbgen.ListTransactionRefundsParams{
			StoreID:       toUUID(in.StoreID),
			TransactionID: toUUID(in.TxnID),
		})
		if err != nil {
			return toDBErr(err)
		}
		var refundedSoFar, refundedTaxSoFar int64
		for _, pr := range priorRefunds {
			refundedSoFar += pr.Amount
			refundedTaxSoFar += pr.TaxAmount
		}
		var remainingUnits int64
		for _, it := range items {
			remainingUnits += int64(it.Qty - it.RefundedQty)
		}

		refundedItems := 0
		for _, item := range items {
			itemTxn := transactionItemFrom(item)
			qty := int(item.Qty - item.RefundedQty)
			if full {
				if qty <= 0 {
					continue
				}
			} else {
				want, ok := wanted[itemTxn.ID]
				if !ok {
					continue
				}
				qty = want
			}
			refundedItems++

			if _, err := queries.IncrementRefundedQty(ctx, dbgen.IncrementRefundedQtyParams{
				StoreID: toUUID(in.StoreID),
				ItemID:  toUUID(itemTxn.ID),
				Qty:     int32(qty),
			}); err != nil {
				// WHERE clause guards refunded_qty + qty <= qty; ErrNotFound means already refunded.
				if errors.Is(toDBErr(err), domain.ErrNotFound) {
					return &domain.StateConflictError{
						Message: fmt.Sprintf("refund melebihi jumlah yang terjual untuk %s", itemTxn.ProductName),
						Current: "already_refunded",
					}
				}
				return toDBErr(err)
			}

			if itemTxn.ProductID != nil {
				if _, err := txRepos.Stock.ApplyStockChange(ctx, domain.Movement{
					StoreID:   in.StoreID,
					ProductID: *itemTxn.ProductID,
					Type:      domain.MovementSaleReturn,
					QtyDelta:  qty,
					RefType:   "transaction",
					Note:      "refund " + txn.InvoiceNo,
					CreatedBy: &in.Actor.UserID,
					Mode:      domain.MovementOnline,
				}); err != nil {
					return err
				}
			}

			// Split the transaction's actual total and tax proportionally against subtotal so
			// discounts and rounding are respected, and buy_price × qty for COGS. The final
			// remaining unit receives the leftover rupiah from integer truncation.
			rawLine := itemTxn.Price * int64(qty)
			var lineAmount, lineTax int64
			if remainingUnits == int64(qty) {
				lineAmount = txn.Total - refundedSoFar
				lineTax = txn.TaxAmount - refundedTaxSoFar
			} else if txn.Subtotal > 0 {
				lineAmount = txn.Total * rawLine / txn.Subtotal
				lineTax = txn.TaxAmount * rawLine / txn.Subtotal
			}
			lineCOGS := itemTxn.BuyPrice * int64(qty)
			refundedSoFar += lineAmount
			refundedTaxSoFar += lineTax
			remainingUnits -= int64(qty)

			itemID := itemTxn.ID
			productCode := itemTxn.ProductCode
			if _, err := queries.CreateTransactionRefund(ctx, dbgen.CreateTransactionRefundParams{
				ID:             toUUID(uuid.NewV7()),
				StoreID:        toUUID(in.StoreID),
				TransactionID:  toUUID(in.TxnID),
				ItemID:         toUUID(itemID),
				ProductCode:    productCode,
				Qty:            int32(qty),
				Amount:         lineAmount,
				TaxAmount:      lineTax,
				CogsAmount:     lineCOGS,
				IsFull:         full,
				Reason:         in.Reason,
				RefundedBy:     toUUID(in.Actor.UserID),
				RefundedByName: cmp.Or(in.ActorName, in.Actor.FullName()),
				BusinessDate:   toDate(refundDate),
			}); err != nil {
				return toDBErr(err)
			}
		}

		if refundedItems == 0 {
			return &domain.StateConflictError{
				Message: "tidak ada item tersisa untuk direfund",
				Current: "already_refunded",
			}
		}

		// Derive status from DB refunded_qty across all lines to handle sequential partial refunds.
		status, err := queries.RefundCompletionStatus(ctx, dbgen.RefundCompletionStatusParams{
			StoreID: toUUID(in.StoreID),
			TxnID:   toUUID(in.TxnID),
		})
		if err != nil {
			return toDBErr(err)
		}
		updated, err := queries.MarkTransactionRefunded(ctx, dbgen.MarkTransactionRefundedParams{
			StoreID: toUUID(in.StoreID),
			TxnID:   toUUID(in.TxnID),
			Status:  status,
		})
		if err != nil {
			return toDBErr(err)
		}
		out = transactionFrom(updated)

		userID := in.Actor.UserID
		storeID := in.StoreID
		if err := txRepos.Audit.Create(ctx, repository.AuditEntry{
			StoreID: &storeID, ActorID: &userID,
			Action: "transaction.refund", EntityType: "transaction", EntityID: &in.TxnID,
			Before: auditJSON(txn, ""),
			After:  auditJSON(out, ""),
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return domain.Transaction{}, err
	}
	return out, nil
}

// Adjustments returns the void/refund history for the receipt view (§6.2).
func (r *txnRepo) Adjustments(ctx context.Context, storeID, txnID uuid.UUID) ([]domain.TransactionAdjustment, error) {
	rows, err := r.q.ListTransactionRefunds(ctx, dbgen.ListTransactionRefundsParams{
		StoreID:       toUUID(storeID),
		TransactionID: toUUID(txnID),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.TransactionAdjustment, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.TransactionAdjustment{
			ID:             mustUUID(row.ID),
			Type:           "refund",
			AtBusinessDate: row.BusinessDate.Time.UTC(),
			Amount:         row.Amount,
			Reason:         row.Reason,
			Actor:          row.RefundedByName,
		})
	}
	return out, nil
}

func (r *txnRepo) NextInvoiceNo(ctx context.Context, storeID uuid.UUID, periodKey, prefix string) (int64, error) {
	n, err := r.q.NextInvoiceNumber(ctx, dbgen.NextInvoiceNumberParams{
		StoreID:   toUUID(storeID),
		PeriodKey: periodKey,
		Prefix:    prefix,
	})
	return n, toDBErr(err)
}

func (r *txnRepo) AllocateInvoiceBlock(ctx context.Context, storeID uuid.UUID, periodKey, prefix string, count int) (int64, error) {
	n, err := r.q.AllocateInvoiceBlock(ctx, dbgen.AllocateInvoiceBlockParams{
		StoreID:    toUUID(storeID),
		PeriodKey:  periodKey,
		Prefix:     prefix,
		LastNumber: int64(count),
	})
	return n, toDBErr(err)
}

func (r *txnRepo) DayTotals(ctx context.Context, storeID uuid.UUID, day string) (int64, int64, error) {
	row, err := r.q.CountTransactionsInDay(ctx, dbgen.CountTransactionsInDayParams{
		StoreID: toUUID(storeID),
		Day:     pgDate(day),
	})
	if err != nil {
		return 0, 0, toDBErr(err)
	}
	return row.Total, row.Revenue, nil
}
