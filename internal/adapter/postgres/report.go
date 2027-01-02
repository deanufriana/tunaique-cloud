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

type reportRepo struct {
	q *dbgen.Queries
}

var _ repository.ReportRepo = (*reportRepo)(nil)

func rangeParams(storeID uuid.UUID, from, to time.Time) dbgen.ReportSalesTotalsParams {
	return dbgen.ReportSalesTotalsParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	}
}

// dateArg carries a business date as a string. The column is a DATE, so sending it as text lets
// the database do the comparison without a timezone conversion in the middle: a report window is
// a window of days, not of instants.
func dateArg(t time.Time) pgtype.Date {
	d := pgtype.Date{}
	_ = d.Scan(t.Format("2006-01-02"))
	return d
}

func (r *reportRepo) SalesTotals(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) (domain.ProfitInput, error) {
	row, err := r.q.ReportSalesTotals(ctx, rangeParams(storeID, from, to))
	if err != nil {
		return domain.ProfitInput{}, toDBErr(err)
	}
	return domain.ProfitInput{
		Revenue: row.Revenue, DiscountTotal: row.DiscountTotal, TaxTotal: row.TaxTotal,
		TransactionCount: row.TransactionCount, ItemsSold: row.ItemsSold, COGS: row.Cogs,
	}, nil
}

func (r *reportRepo) RefundTotals(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) (repository.RefundTotals, error) {
	row, err := r.q.ReportRefundTotals(ctx, dbgen.ReportRefundTotalsParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return repository.RefundTotals{}, toDBErr(err)
	}
	return repository.RefundTotals{
		Amount: row.RefundAmount, Tax: row.RefundTax, COGS: row.RefundCogs,
		Qty: row.RefundQty, Count: row.RefundCount,
	}, nil
}

func (r *reportRepo) ExpenseTotals(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) (repository.OpexTotals, error) {
	row, err := r.q.ReportExpenseTotals(ctx, dbgen.ReportExpenseTotalsParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return repository.OpexTotals{}, toDBErr(err)
	}
	return repository.OpexTotals{Amount: row.Opex, Count: row.ExpenseCount}, nil
}

func (r *reportRepo) Trend(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) ([]domain.TrendPoint, error) {
	rows, err := r.q.ReportSalesTrend(ctx, dbgen.ReportSalesTrendParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.TrendPoint, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.TrendPoint{
			Date:             row.BusinessDate.Time.Format("2006-01-02"),
			Revenue:          row.Revenue,
			TransactionCount: row.TransactionCount,
			ItemsSold:        row.ItemsSold,
		})
	}
	return out, nil
}

func (r *reportRepo) ExpenseTrend(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) (map[string]int64, error) {
	rows, err := r.q.ReportExpenseTrend(ctx, dbgen.ReportExpenseTrendParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[row.BusinessDate.Time.Format("2006-01-02")] = row.Expense
	}
	return out, nil
}

func (r *reportRepo) PaymentBreakdown(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) ([]repository.PaymentSlice, error) {
	rows, err := r.q.ReportPaymentBreakdown(ctx, dbgen.ReportPaymentBreakdownParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.PaymentSlice, 0, len(rows))
	for _, row := range rows {
		out = append(out, repository.PaymentSlice{
			Method: row.PaymentMethod, Amount: row.Amount,
			TransactionCount: row.TransactionCount,
			DiscountTotal:    row.DiscountTotal, TaxTotal: row.TaxTotal,
		})
	}
	return out, nil
}

func (r *reportRepo) ExpenseBreakdown(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) ([]repository.ExpenseSlice, error) {
	rows, err := r.q.ReportExpenseBreakdown(ctx, dbgen.ReportExpenseBreakdownParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.ExpenseSlice, 0, len(rows))
	for _, row := range rows {
		out = append(out, repository.ExpenseSlice{
			CategoryName: row.CategoryName, Amount: row.Amount, Count: row.ExpenseCount,
		})
	}
	return out, nil
}

func (r *reportRepo) TopProducts(
	ctx context.Context, storeID uuid.UUID, from, to time.Time, limit int,
) ([]repository.ProductSlice, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := r.q.ReportTopProducts(ctx, dbgen.ReportTopProductsParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to), Limit: int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.ProductSlice, 0, len(rows))
	for _, row := range rows {
		out = append(out, repository.ProductSlice{
			Code: row.ProductCode, Name: row.ProductName, QtySold: row.QtySold,
			Revenue: row.Revenue, COGS: row.Cogs, QtyRefunded: row.QtyRefunded,
		})
	}
	return out, nil
}

func (r *reportRepo) CashierPerformance(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) ([]repository.CashierSlice, error) {
	rows, err := r.q.ReportCashierPerformance(ctx, dbgen.ReportCashierPerformanceParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.CashierSlice, 0, len(rows))
	for _, row := range rows {
		s := repository.CashierSlice{
			Name:             row.CashierName,
			TransactionCount: row.TransactionCount, Revenue: row.Revenue,
			DiscountTotal: row.DiscountTotal, TaxTotal: row.TaxTotal, ItemsSold: row.ItemsSold,
		}
		if row.CashierID.Valid {
			s.UserID = mustUUID(row.CashierID)
		}
		out = append(out, s)
	}
	return out, nil
}

func (r *reportRepo) InventoryValueByCategory(
	ctx context.Context, storeID uuid.UUID,
) ([]repository.InventoryValueSlice, error) {
	rows, err := r.q.ReportInventoryValueByCategory(ctx, toUUID(storeID))
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.InventoryValueSlice, 0, len(rows))
	for _, row := range rows {
		out = append(out, repository.InventoryValueSlice{
			CategoryName: row.CategoryName, ItemCount: row.ItemCount, Units: row.Units,
			ValueAtCost: row.ValueAtCost, ValueAtRetail: row.ValueAtRetail,
			OversoldCount: row.OversoldCount,
		})
	}
	return out, nil
}

func (r *reportRepo) InventoryAlerts(
	ctx context.Context, storeID uuid.UUID,
) ([]repository.AlertProduct, error) {
	rows, err := r.q.ReportInventoryAlerts(ctx, toUUID(storeID))
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.AlertProduct, 0, len(rows))
	for _, row := range rows {
		product := domain.Product{
			ID: mustUUID(row.ID), StoreID: mustUUID(row.StoreID), Code: row.Code,
			Barcode: row.Barcode, Name: row.Name, BuyPrice: row.BuyPrice,
			SellPrice: row.SellPrice, Stock: int(row.Stock), MinStock: int(row.MinStock),
			IsActive: row.IsActive, ImageURL: row.ImageUrl, Description: row.Description,
			CategoryID: fromInt4(row.CategoryID), UnitID: fromInt4(row.UnitID),
			CreatedAt: row.CreatedAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC(),
		}
		out = append(out, repository.AlertProduct{
			Product: product, CategoryName: textOf(row.CategoryName),
			UnitName: textOf(row.UnitName), AlertKind: row.AlertKind,
		})
	}
	return out, nil
}

func (r *reportRepo) MultiStoreTotals(
	ctx context.Context, storeIDs []uuid.UUID, from, to time.Time,
) ([]repository.StoreSlice, error) {
	if len(storeIDs) == 0 {
		return []repository.StoreSlice{}, nil
	}
	rows, err := r.q.ReportMultiStoreTotals(ctx, dbgen.ReportMultiStoreTotalsParams{
		StoreIds: uuidArray(storeIDs), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.StoreSlice, 0, len(rows))
	for _, row := range rows {
		out = append(out, repository.StoreSlice{
			StoreID: mustUUID(row.StoreID), StoreName: row.StoreName, Revenue: row.Revenue,
			TaxTotal: row.TaxTotal, TransactionCount: row.TransactionCount,
			ItemsSold: row.ItemsSold, COGS: row.Cogs,
		})
	}
	return out, nil
}

func (r *reportRepo) MultiStoreTrend(
	ctx context.Context, storeIDs []uuid.UUID, from, to time.Time,
) ([]repository.StoreTrendPoint, error) {
	if len(storeIDs) == 0 {
		return []repository.StoreTrendPoint{}, nil
	}
	rows, err := r.q.ReportMultiStoreTrend(ctx, dbgen.ReportMultiStoreTrendParams{
		StoreIds: uuidArray(storeIDs), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.StoreTrendPoint, 0, len(rows))
	for _, row := range rows {
		point := repository.StoreTrendPoint{
			StoreID: mustUUID(row.StoreID), StoreName: row.StoreName,
			BusinessDate: row.BusinessDate.Time, Revenue: row.Revenue,
			TransactionCount: row.TransactionCount,
		}
		out = append(out, point)
	}
	return out, nil
}

func (r *reportRepo) DevicePerformance(
	ctx context.Context, storeID uuid.UUID, from, to time.Time,
) ([]repository.DeviceSlice, error) {
	rows, err := r.q.ReportDevicePerformance(ctx, dbgen.ReportDevicePerformanceParams{
		StoreID: toUUID(storeID), FromDate: dateArg(from), ToDate: dateArg(to),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.DeviceSlice, 0, len(rows))
	for _, row := range rows {
		slice := repository.DeviceSlice{
			DeviceName: row.DeviceName, Platform: row.Platform,
			TransactionCount: row.TransactionCount, Revenue: row.Revenue,
			LastBusinessDate: row.LastBusinessDate.Time,
		}
		if row.DeviceID.Valid {
			id := mustUUID(row.DeviceID)
			slice.DeviceID = &id
		}
		out = append(out, slice)
	}
	return out, nil
}

func (r *reportRepo) DailySalesTotal(
	ctx context.Context, storeID uuid.UUID, day time.Time,
) (repository.DayTotal, error) {
	row, err := r.q.ReportDailySalesTotal(ctx, dbgen.ReportDailySalesTotalParams{
		StoreID: toUUID(storeID), BusinessDate: dateArg(day),
	})
	if err != nil {
		return repository.DayTotal{}, toDBErr(err)
	}
	return repository.DayTotal{
		Revenue: row.Revenue, TransactionCount: row.TransactionCount, ItemsSold: row.ItemsSold,
	}, nil
}

func uuidArray(ids []uuid.UUID) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		out = append(out, toUUID(id))
	}
	return out
}
