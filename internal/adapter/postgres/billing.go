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

type billingRepo struct {
	q *dbgen.Queries
}

var _ repository.BillingRepo = (*billingRepo)(nil)

func (r *billingRepo) Create(ctx context.Context, o domain.BillingOrder) (domain.BillingOrder, error) {
	row, err := r.q.CreateBillingOrder(ctx, dbgen.CreateBillingOrderParams{
		ID:               toUUID(o.ID),
		OrderCode:        o.OrderCode,
		StoreID:          toUUID(o.StoreID),
		CreatedByUserID:  toUUID(o.CreatedByUserID),
		PlanCode:         string(o.PlanCode),
		Cycle:            string(o.Cycle),
		Months:           int32(o.Months),
		DeviceSeats:      int32(o.DeviceSeats),
		AmountIdr:        o.AmountIDR,
		Status:           string(o.Status),
		Provider:         o.Provider,
		SnapToken:        o.SnapToken,
		PaymentUrl:       o.PaymentURL,
		NewStoreName:     pgtype.Text{String: o.NewStoreName, Valid: o.NewStoreName != ""},
		NewStoreTimezone: pgtype.Text{String: o.NewStoreTimezone, Valid: o.NewStoreTimezone != ""},
		IsSeatAddon:      o.IsSeatAddon,
	})
	if err != nil {
		return domain.BillingOrder{}, toDBErr(err)
	}
	return billingOrderFrom(row), nil
}

func (r *billingRepo) GetByCodeForUpdate(ctx context.Context, orderCode string) (domain.BillingOrder, error) {
	row, err := r.q.GetBillingOrderByCodeForUpdate(ctx, orderCode)
	if err != nil {
		return domain.BillingOrder{}, toDBErr(err)
	}
	return billingOrderFrom(row), nil
}

func (r *billingRepo) SetSnap(ctx context.Context, storeID, orderID uuid.UUID, snapToken, paymentURL string) (domain.BillingOrder, error) {
	row, err := r.q.SetBillingOrderSnap(ctx, dbgen.SetBillingOrderSnapParams{
		SnapToken:  snapToken,
		PaymentUrl: paymentURL,
		StoreID:    toUUID(storeID),
		ID:         toUUID(orderID),
	})
	if err != nil {
		return domain.BillingOrder{}, toDBErr(err)
	}
	return billingOrderFrom(row), nil
}

func (r *billingRepo) MarkPaid(ctx context.Context, orderCode, providerRef, paymentType string, paidAt time.Time) (domain.BillingOrder, error) {
	row, err := r.q.MarkBillingOrderPaid(ctx, dbgen.MarkBillingOrderPaidParams{
		ProviderRef: providerRef,
		PaymentType: paymentType,
		PaidAt:      toTimestamptz(paidAt),
		OrderCode:   orderCode,
	})
	if err != nil {
		return domain.BillingOrder{}, toDBErr(err)
	}
	return billingOrderFrom(row), nil
}

func (r *billingRepo) UpdateStatus(ctx context.Context, orderCode string, status domain.BillingOrderStatus, providerRef, paymentType string) (domain.BillingOrder, error) {
	row, err := r.q.UpdateBillingOrderStatus(ctx, dbgen.UpdateBillingOrderStatusParams{
		Status:      string(status),
		ProviderRef: providerRef,
		PaymentType: paymentType,
		OrderCode:   orderCode,
	})
	if err != nil {
		return domain.BillingOrder{}, toDBErr(err)
	}
	return billingOrderFrom(row), nil
}

func (r *billingRepo) SetCreatedStore(ctx context.Context, orderCode string, createdStoreID uuid.UUID) (domain.BillingOrder, error) {
	row, err := r.q.SetBillingOrderCreatedStore(ctx, dbgen.SetBillingOrderCreatedStoreParams{
		CreatedStoreID: toUUID(createdStoreID),
		OrderCode:      orderCode,
	})
	if err != nil {
		return domain.BillingOrder{}, toDBErr(err)
	}
	return billingOrderFrom(row), nil
}

func (r *billingRepo) ListByStore(ctx context.Context, storeID uuid.UUID, limit int) ([]domain.BillingOrder, error) {
	rows, err := r.q.ListBillingOrdersByStore(ctx, dbgen.ListBillingOrdersByStoreParams{
		StoreID: toUUID(storeID),
		Limit:   int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.BillingOrder, 0, len(rows))
	for _, row := range rows {
		out = append(out, billingOrderFrom(row))
	}
	return out, nil
}

func (r *billingRepo) CreateItem(ctx context.Context, item domain.BillingOrderItem) (domain.BillingOrderItem, error) {
	row, err := r.q.CreateBillingOrderItem(ctx, dbgen.CreateBillingOrderItemParams{
		OrderID:     toUUID(item.OrderID),
		StoreID:     toUUID(item.StoreID),
		DeviceSeats: int32(item.DeviceSeats),
		AmountIdr:   item.AmountIDR,
	})
	if err != nil {
		return domain.BillingOrderItem{}, toDBErr(err)
	}
	return domain.BillingOrderItem{
		ID:          row.ID.Int64,
		OrderID:     mustUUID(row.OrderID),
		StoreID:     mustUUID(row.StoreID),
		DeviceSeats: int(row.DeviceSeats),
		AmountIDR:   row.AmountIdr,
		CreatedAt:   row.CreatedAt.Time.UTC(),
	}, nil
}

func (r *billingRepo) ListItems(ctx context.Context, orderID uuid.UUID) ([]domain.BillingOrderItem, error) {
	rows, err := r.q.ListBillingOrderItemsByOrder(ctx, toUUID(orderID))
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.BillingOrderItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.BillingOrderItem{
			ID:          row.ID.Int64,
			OrderID:     mustUUID(row.OrderID),
			StoreID:     mustUUID(row.StoreID),
			DeviceSeats: int(row.DeviceSeats),
			AmountIDR:   row.AmountIdr,
			CreatedAt:   row.CreatedAt.Time.UTC(),
		})
	}
	return out, nil
}

func billingOrderFrom(row dbgen.BillingOrder) domain.BillingOrder {
	return domain.BillingOrder{
		ID:               mustUUID(row.ID),
		OrderCode:        row.OrderCode,
		StoreID:          mustUUID(row.StoreID),
		CreatedByUserID:  mustUUID(row.CreatedByUserID),
		PlanCode:         domain.BillingPlanCode(row.PlanCode),
		Cycle:            domain.BillingCycle(row.Cycle),
		Months:           int(row.Months),
		DeviceSeats:      int(row.DeviceSeats),
		AmountIDR:        row.AmountIdr,
		Status:           domain.BillingOrderStatus(row.Status),
		Provider:         row.Provider,
		ProviderRef:      row.ProviderRef,
		PaymentType:      row.PaymentType,
		SnapToken:        row.SnapToken,
		PaymentURL:       row.PaymentUrl,
		NewStoreName:     row.NewStoreName.String,
		NewStoreTimezone: row.NewStoreTimezone.String,
		CreatedStoreID:   uuidPtr(row.CreatedStoreID),
		IsSeatAddon:      row.IsSeatAddon,
		PaidAt:           tsPtr(row.PaidAt),
		CreatedAt:        row.CreatedAt.Time.UTC(),
		UpdatedAt:        row.UpdatedAt.Time.UTC(),
	}
}
