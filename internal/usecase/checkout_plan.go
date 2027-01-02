package usecase

import (
	"bytes"
	"fmt"
	"slices"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/money"
	"tunaique-cloud/internal/repository"
)

// planInput holds pre-lock values for buildCheckoutPlan (§6.1) so pricing stays pure.
type planInput struct {
	Items []domain.CheckoutItem

	StoreID      uuid.UUID
	CashierID    uuid.UUID
	CashierName  string
	CustomerID   *uuid.UUID
	CustomerName string
	DeviceID     *uuid.UUID

	TxnID           uuid.UUID // optional client UUIDv7 (§7.2)
	BusinessDate    time.Time // store-local day (§6.5)
	ClientCreatedAt *time.Time

	DiscountType  string
	DiscountValue int64
	PaymentMethod string
	PaidAmount    int64
	Note          string

	TaxRateBP    int64
	RoundingStep int64
	MaxDiscount  int64

	OfflineSync bool // §7.7: allow and flag oversells without altering pricing math
}

// buildCheckoutPlan validates the basket against locked products and computes money (§6.1).
// Pure function: must not perform I/O while row locks are held.
func buildCheckoutPlan(in planInput, locked []repository.LockedProduct) (repository.CheckoutPlan, error) {
	byID := make(map[uuid.UUID]repository.LockedProduct, len(locked))
	for _, p := range locked {
		byID[p.ID] = p
	}

	lines := make([]money.Line, 0, len(in.Items))
	checkoutItems := make([]repository.CheckoutItem, 0, len(in.Items))
	var shortfalls []domain.StockShortfall
	var oversold bool
	var priceChangedOffline bool

	for _, item := range in.Items {
		product, ok := byID[item.ProductID]
		if !ok || product.Deleted {
			return repository.CheckoutPlan{}, &domain.StateConflictError{
				Message: fmt.Sprintf("produk tidak ditemukan: %s", item.ProductID),
				Current: "missing",
			}
		}
		if !product.IsActive {
			return repository.CheckoutPlan{}, &domain.InactiveProductError{
				ProductID:   product.ID.String(),
				ProductName: product.Name,
			}
		}

		// §6.1: online checkouts must match locked sell_price.
		// Offline outage replays accept the client's price snapshot (what the customer paid)
		// and flag the transaction for owner review instead of dropping the sale.
		sellPrice := product.SellPrice
		if item.Price != nil && *item.Price != product.SellPrice {
			if !in.OfflineSync || *item.Price < 0 {
				return repository.CheckoutPlan{}, &domain.PriceChangedError{
					ProductID:    product.ID.String(),
					ProductName:  product.Name,
					SentPrice:    *item.Price,
					CurrentPrice: product.SellPrice,
				}
			}
			sellPrice = *item.Price
			priceChangedOffline = true
		}

		if product.Stock < item.Qty {
			oversold = true
			if !in.OfflineSync {
				shortfalls = append(shortfalls, domain.StockShortfall{
					ProductID: product.ID.String(),
					Name:      product.Name,
					Requested: item.Qty,
					Available: product.Stock,
				})
			}
		}

		lineTotal, err := money.CheckedLineTotal(sellPrice, item.Qty)
		if err != nil {
			return repository.CheckoutPlan{}, translateMoneyError(err)
		}
		lines = append(lines, money.Line{Price: sellPrice, Qty: item.Qty})
		checkoutItems = append(checkoutItems, repository.CheckoutItem{
			ID:          uuid.NewV7(),
			ProductID:   &product.ID,
			ProductCode: product.Code,
			ProductName: product.Name,
			Price:       sellPrice,
			BuyPrice:    product.BuyPrice, // snapshotted under lock (§12.3)
			Qty:         item.Qty,
			LineTotal:   lineTotal,
		})
	}

	// Report all shortfalls at once.
	if len(shortfalls) > 0 {
		return repository.CheckoutPlan{}, &domain.StockError{Items: shortfalls}
	}

	subtotal, err := money.CheckedSumSubtotal(lines)
	if err != nil {
		return repository.CheckoutPlan{}, translateMoneyError(err)
	}
	pricing, err := money.Price(money.PriceInput{
		Subtotal:      subtotal,
		DiscountType:  money.DiscountKind(in.DiscountType),
		DiscountValue: in.DiscountValue,
		MaxDiscount:   in.MaxDiscount,
		TaxRateBP:     in.TaxRateBP,
		RoundingStep:  in.RoundingStep,
		PaymentMethod: money.PaymentMethod(in.PaymentMethod),
		PaidAmount:    in.PaidAmount,
	})
	if err != nil {
		return repository.CheckoutPlan{}, translateMoneyError(err)
	}

	mode := domain.MovementOnline
	if in.OfflineSync {
		mode = domain.MovementOfflineSync // §7.7
	}

	movements := make([]domain.Movement, 0, len(checkoutItems))
	for _, item := range checkoutItems {
		if item.ProductID == nil {
			continue
		}
		movements = append(movements, domain.Movement{
			StoreID:   in.StoreID,
			ProductID: *item.ProductID,
			Type:      domain.MovementSale,
			QtyDelta:  -item.Qty,
			RefType:   "transaction",
			Note:      "sale",
			CreatedBy: &in.CashierID,
			DeviceID:  in.DeviceID,
			Mode:      mode,
		})
	}
	// Sort ascending by product ID to match the SQL lock order (§5.5.3).
	slices.SortFunc(movements, func(a, b domain.Movement) int {
		return bytes.Compare(a.ProductID[:], b.ProductID[:])
	})

	syncWarning := ""
	if in.OfflineSync {
		switch {
		case oversold && priceChangedOffline:
			syncWarning = domain.SyncWarningOversell + "," + domain.SyncWarningPriceChangedOffline
		case oversold:
			syncWarning = domain.SyncWarningOversell
		case priceChangedOffline:
			syncWarning = domain.SyncWarningPriceChangedOffline
		}
	}

	return repository.CheckoutPlan{
		Txn: domain.Transaction{
			ID:               in.TxnID,
			StoreID:          in.StoreID,
			CustomerID:       in.CustomerID,
			CustomerName:     in.CustomerName,
			CashierID:        in.CashierID,
			CashierName:      in.CashierName,
			DeviceID:         in.DeviceID,
			Subtotal:         pricing.Subtotal,
			DiscountType:     normaliseDiscountType(in.DiscountType),
			DiscountValue:    in.DiscountValue,
			DiscountAmount:   pricing.DiscountAmount,
			TaxRateBP:        in.TaxRateBP,
			TaxAmount:        pricing.TaxAmount,
			RoundingDiscount: pricing.RoundingDiscount,
			Total:            pricing.Total,
			PaidAmount:       pricing.PaidAmount,
			ChangeAmount:     pricing.ChangeAmount,
			PaymentMethod:    in.PaymentMethod,
			Status:           domain.TxnPaid,
			Note:             in.Note,
			BusinessDate:     in.BusinessDate,
			ClientCreatedAt:  in.ClientCreatedAt,
			IsSyncedOffline:  in.OfflineSync,
			SyncWarning:      syncWarning,
		},
		Items:     checkoutItems,
		Movements: movements,
	}, nil
}
