package usecase

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/platform/midtrans"
	"tunaique-cloud/internal/repository"
)

type SnapProvider interface {
	Enabled() bool
	CreateSnapTransaction(ctx context.Context, req midtrans.SnapRequest) (midtrans.SnapResponse, error)
	GetTransactionStatus(ctx context.Context, orderCode string) (midtrans.StatusResponse, error)
}

type CheckoutBillingInput struct {
	PlanCode         domain.BillingPlanCode
	Cycle            domain.BillingCycle
	ExtraSeats       int
	NewStoreName     string
	NewStoreTimezone string
	IsSeatAddon      bool
}

type MidtransWebhookInput struct {
	OrderID           string `json:"order_id"`
	StatusCode        string `json:"status_code"`
	GrossAmount       string `json:"gross_amount"`
	SignatureKey      string `json:"signature_key"`
	TransactionID     string `json:"transaction_id"`
	TransactionStatus string `json:"transaction_status"`
	FraudStatus       string `json:"fraud_status"`
	PaymentType       string `json:"payment_type"`
}

type BillingConfigView struct {
	Enabled        bool   `json:"enabled"`
	ClientKey      string `json:"clientKey,omitempty"`
	IsProduction   bool   `json:"isProduction"`
	BaseMonthlyIDR int64  `json:"baseMonthlyIdr"`
	Tier2SeatIDR   int64  `json:"tier2SeatIdr"`
	Tier3SeatIDR   int64  `json:"tier3SeatIdr"`
	AnnualMonths   int    `json:"annualMonths"`
}

// DefaultSnapExpiry matches the expiry sent to Midtrans Snap in client.go.
const DefaultSnapExpiry = midtrans.SnapExpiry

type BillingOrderView struct {
	ID             uuid.UUID                 `json:"id"`
	OrderCode      string                    `json:"orderCode"`
	StoreID        uuid.UUID                 `json:"storeId"`
	PlanCode       domain.BillingPlanCode    `json:"planCode"`
	Cycle          domain.BillingCycle       `json:"cycle"`
	Months         int                       `json:"months"`
	DeviceSeats    int                       `json:"deviceSeats"`
	AmountIDR      int64                     `json:"amountIdr"`
	Status         domain.BillingOrderStatus `json:"status"`
	Provider       string                    `json:"provider"`
	PaymentType    string                    `json:"paymentType,omitempty"`
	SnapToken      string                    `json:"snapToken,omitempty"`
	PaymentURL     string                    `json:"paymentUrl,omitempty"`
	NewStoreName   string                    `json:"newStoreName,omitempty"`
	CreatedStoreID *uuid.UUID                `json:"createdStoreId,omitempty"`
	IsSeatAddon    bool                      `json:"isSeatAddon,omitempty"`
	PaidAt         *time.Time                `json:"paidAt,omitempty"`
	ExpiresAt      time.Time                 `json:"expiresAt"`
	CreatedAt      time.Time                 `json:"createdAt"`
}

type BillingUsecase interface {
	Config() BillingConfigView
	Checkout(ctx context.Context, actor domain.Actor, in CheckoutBillingInput) (BillingOrderView, error)
	CheckoutAllBranches(ctx context.Context, actor domain.Actor, cycle domain.BillingCycle) (BillingOrderView, error)
	ListOrders(ctx context.Context, actor domain.Actor, limit int) ([]BillingOrderView, error)
	SyncOrderStatus(ctx context.Context, actor domain.Actor, orderCode string) (BillingOrderView, error)
	HandleMidtransWebhook(ctx context.Context, in MidtransWebhookInput) error
}

type billingService struct {
	repos        repository.Repository
	tx           repository.TxManager
	snap         SnapProvider
	signatureKey string
	clientKey    string
	isProduction bool
	pricing      domain.BillingPricing
	now          func() time.Time
}

func NewBillingService(
	repos repository.Repository,
	tx repository.TxManager,
	snap SnapProvider,
	signatureKey, clientKey string,
	isProduction bool,
	pricing domain.BillingPricing,
	now func() time.Time,
) BillingUsecase {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &billingService{
		repos:        repos,
		tx:           tx,
		snap:         snap,
		signatureKey: strings.TrimSpace(signatureKey),
		clientKey:    strings.TrimSpace(clientKey),
		isProduction: isProduction,
		pricing:      pricing.WithDefaults(),
		now:          now,
	}
}

func (s *billingService) Config() BillingConfigView {
	return BillingConfigView{
		Enabled:        s.snap != nil && s.snap.Enabled(),
		ClientKey:      s.clientKey,
		IsProduction:   s.isProduction,
		BaseMonthlyIDR: s.pricing.BaseMonthlyIDR,
		Tier2SeatIDR:   s.pricing.Tier2SeatIDR,
		Tier3SeatIDR:   s.pricing.Tier3SeatIDR,
		AnnualMonths:   s.pricing.AnnualMonths,
	}
}

func (s *billingService) Checkout(ctx context.Context, actor domain.Actor, in CheckoutBillingInput) (BillingOrderView, error) {
	if actor.Role != domain.RoleOwner && !actor.IsSuperAdmin {
		return BillingOrderView{}, domain.ErrForbidden
	}
	if s.snap == nil || !s.snap.Enabled() {
		return BillingOrderView{}, domain.NewValidation("payment gateway is not configured",
			domain.FieldError{Field: "provider", Message: "midtrans server key is not configured"})
	}

	now := s.now()
	newStoreName := strings.TrimSpace(in.NewStoreName)
	isSeatAddon := in.IsSeatAddon && newStoreName == ""
	var quote domain.BillingQuote
	var err error
	if isSeatAddon {
		existing, licErr := s.repos.License.GetLive(ctx, actor.StoreID)
		if licErr != nil || existing.Mode != domain.ModeOnline || existing.ExpiresAt == nil || !existing.ExpiresAt.After(now) {
			return BillingOrderView{}, &domain.StateConflictError{
				Message: "active unexpired online license is required to add terminals without renewing",
			}
		}
		remainingDays := max(1, int(math.Ceil(existing.ExpiresAt.Sub(now).Hours()/24)))
		quote, err = domain.QuoteSeatAddonWithPricing(s.pricing, existing.DeviceSeats, in.ExtraSeats, remainingDays)
	} else {
		quote, err = domain.QuoteBillingWithPricing(s.pricing, in.PlanCode, in.Cycle, in.ExtraSeats)
	}
	if err != nil {
		return BillingOrderView{}, err
	}

	store, err := s.repos.Store.Get(ctx, actor.StoreID)
	if err != nil {
		return BillingOrderView{}, err
	}
	user, err := s.repos.User.Get(ctx, actor.UserID)
	if err != nil {
		return BillingOrderView{}, err
	}

	newStoreTZ := ""
	if newStoreName != "" {
		newStoreTZ = cmp.Or(strings.TrimSpace(in.NewStoreTimezone), "Asia/Jakarta")
		if _, err := time.LoadLocation(newStoreTZ); err != nil {
			return BillingOrderView{}, domain.NewValidation("unknown timezone",
				domain.FieldError{Field: "newStoreTimezone", Message: newStoreTZ})
		}
	}

	orderCode := generateOrderCode(now)
	order := domain.BillingOrder{
		ID:               uuid.New(),
		OrderCode:        orderCode,
		StoreID:          actor.StoreID,
		CreatedByUserID:  actor.UserID,
		PlanCode:         quote.PlanCode,
		Cycle:            quote.Cycle,
		Months:           quote.Months,
		DeviceSeats:      quote.DeviceSeats,
		AmountIDR:        quote.AmountIDR,
		Status:           domain.BillingStatusPending,
		Provider:         "midtrans",
		NewStoreName:     newStoreName,
		NewStoreTimezone: newStoreTZ,
		IsSeatAddon:      isSeatAddon,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	order, err = s.repos.Billing.Create(ctx, order)
	if err != nil {
		return BillingOrderView{}, err
	}

	itemName := fmt.Sprintf("Tunaique %s (%d bln, %d terminal)", quote.PlanCode, quote.Months, quote.DeviceSeats)
	if newStoreName != "" {
		itemName = fmt.Sprintf("Tunaique Cabang Baru: %s (%d bln, %d terminal)", newStoreName, quote.Months, quote.DeviceSeats)
	} else if isSeatAddon {
		itemName = fmt.Sprintf("Tunaique Tambah +%d terminal (%d bln)", in.ExtraSeats, quote.Months)
	}
	snapResp, err := s.snap.CreateSnapTransaction(ctx, midtrans.SnapRequest{
		OrderCode:     order.OrderCode,
		GrossAmount:   order.AmountIDR,
		ItemID:        string(quote.PlanCode) + "-" + string(quote.Cycle),
		ItemName:      itemName,
		CustomerName:  firstNonEmpty(user.FullName, store.Name),
		CustomerEmail: user.Email,
		CustomerPhone: firstNonEmpty(user.Phone, store.Phone),
	})
	if err != nil {
		_, _ = s.repos.Billing.UpdateStatus(ctx, order.OrderCode, domain.BillingStatusFailed, "", "")
		return BillingOrderView{}, fmt.Errorf("create payment transaction: %w", err)
	}

	order, err = s.repos.Billing.SetSnap(ctx, order.StoreID, order.ID, snapResp.Token, snapResp.RedirectURL)
	if err != nil {
		return BillingOrderView{}, err
	}
	return toBillingOrderView(order), nil
}

func (s *billingService) CheckoutAllBranches(ctx context.Context, actor domain.Actor, cycle domain.BillingCycle) (BillingOrderView, error) {
	if actor.Role != domain.RoleOwner && !actor.IsSuperAdmin {
		return BillingOrderView{}, domain.ErrForbidden
	}
	if s.snap == nil || !s.snap.Enabled() {
		return BillingOrderView{}, domain.NewValidation("payment gateway is not configured",
			domain.FieldError{Field: "provider", Message: "midtrans server key is not configured"})
	}
	var months int
	switch cycle {
	case domain.BillingCycleMonthly:
		months = 1
	case domain.BillingCycleAnnual:
		months = 12
	default:
		return BillingOrderView{}, domain.NewValidation("invalid billing cycle",
			domain.FieldError{Field: "cycle", Message: "must be monthly or annual"})
	}
	allStores, err := s.repos.Store.ListForUser(ctx, actor.UserID)
	if err != nil {
		return BillingOrderView{}, err
	}
	var owned []domain.StoreWithRole
	for _, st := range allStores {
		if st.Role == domain.RoleOwner || actor.IsSuperAdmin {
			owned = append(owned, st)
		}
	}
	if len(owned) == 0 {
		return BillingOrderView{}, domain.ErrForbidden
	}

	user, err := s.repos.User.Get(ctx, actor.UserID)
	if err != nil {
		return BillingOrderView{}, err
	}

	mult := int64(1)
	if cycle == domain.BillingCycleAnnual {
		mult = int64(s.pricing.AnnualMonths)
	}

	var totalAmount int64
	var totalSeats int
	items := make([]domain.BillingOrderItem, 0, len(owned))
	now := s.now()
	orderID := uuid.New()
	for _, st := range owned {
		seats := domain.StarterBaseSeats
		if lic, licErr := s.repos.License.GetLive(ctx, st.ID); licErr == nil {
			if lic.Mode == domain.ModeOnline && lic.ExpiresAt == nil {
				continue
			}
			if lic.DeviceSeats > seats {
				seats = lic.DeviceSeats
			}
		}
		extra := max(0, seats-domain.StarterBaseSeats)
		itemAmount := s.pricing.MonthlyTotal(extra) * mult
		totalAmount += itemAmount
		totalSeats += seats
		items = append(items, domain.BillingOrderItem{
			OrderID:     orderID,
			StoreID:     st.ID,
			DeviceSeats: seats,
			AmountIDR:   itemAmount,
			CreatedAt:   now,
		})
	}
	if len(items) == 0 {
		return BillingOrderView{}, &domain.StateConflictError{
			Message: "all owned branches already have perpetual licenses",
		}
	}

	order := domain.BillingOrder{
		ID:              orderID,
		OrderCode:       generateOrderCode(now),
		StoreID:         actor.StoreID,
		CreatedByUserID: actor.UserID,
		PlanCode:        domain.BillingPlanStarter,
		Cycle:           cycle,
		Months:          months,
		DeviceSeats:     totalSeats,
		AmountIDR:       totalAmount,
		Status:          domain.BillingStatusPending,
		Provider:        "midtrans",
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	if err := s.tx.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		created, err := repos.Billing.Create(ctx, order)
		if err != nil {
			return err
		}
		order = created
		for _, item := range items {
			if _, err := repos.Billing.CreateItem(ctx, item); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return BillingOrderView{}, err
	}

	itemName := fmt.Sprintf("Tunaique %d cabang (%d bln, %d terminal)", len(items), months, totalSeats)
	snapResp, err := s.snap.CreateSnapTransaction(ctx, midtrans.SnapRequest{
		OrderCode:     order.OrderCode,
		GrossAmount:   order.AmountIDR,
		ItemID:        "all-branches-" + string(cycle),
		ItemName:      itemName,
		CustomerName:  firstNonEmpty(user.FullName, owned[0].Name),
		CustomerEmail: user.Email,
		CustomerPhone: firstNonEmpty(user.Phone, owned[0].Phone),
	})
	if err != nil {
		_, _ = s.repos.Billing.UpdateStatus(ctx, order.OrderCode, domain.BillingStatusFailed, "", "")
		return BillingOrderView{}, fmt.Errorf("create payment transaction: %w", err)
	}

	order, err = s.repos.Billing.SetSnap(ctx, order.StoreID, order.ID, snapResp.Token, snapResp.RedirectURL)
	if err != nil {
		return BillingOrderView{}, err
	}
	return toBillingOrderView(order), nil
}

func (s *billingService) ListOrders(ctx context.Context, actor domain.Actor, limit int) ([]BillingOrderView, error) {
	if actor.Role != domain.RoleOwner && actor.Role != domain.RoleAdmin && !actor.IsSuperAdmin {
		return nil, domain.ErrForbidden
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	orders, err := s.repos.Billing.ListByStore(ctx, actor.StoreID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]BillingOrderView, 0, len(orders))
	for _, o := range orders {
		out = append(out, toBillingOrderView(o))
	}
	return out, nil
}

func (s *billingService) SyncOrderStatus(ctx context.Context, actor domain.Actor, orderCode string) (BillingOrderView, error) {
	if actor.Role != domain.RoleOwner && actor.Role != domain.RoleAdmin && !actor.IsSuperAdmin {
		return BillingOrderView{}, domain.ErrForbidden
	}
	orderCode = strings.TrimSpace(orderCode)
	if orderCode == "" {
		return BillingOrderView{}, domain.NewValidation("orderCode is required",
			domain.FieldError{Field: "orderCode", Message: "required"})
	}

	var current domain.BillingOrder
	if err := s.tx.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		o, err := repos.Billing.GetByCodeForUpdate(ctx, orderCode)
		if err != nil {
			return err
		}
		if o.StoreID != actor.StoreID && !actor.IsSuperAdmin {
			return domain.ErrNotFound
		}
		current = o
		return nil
	}); err != nil {
		return BillingOrderView{}, err
	}

	if current.Status == domain.BillingStatusPaid || current.Status == domain.BillingStatusExpired || s.snap == nil || !s.snap.Enabled() {
		return toBillingOrderView(current), nil
	}

	st, err := s.snap.GetTransactionStatus(ctx, current.OrderCode)
	notFound := false
	if err != nil {
		// Midtrans returns 404 before the buyer picks a payment method on the Snap page.
		if !strings.Contains(err.Error(), "returned 404") {
			return BillingOrderView{}, err
		}
		notFound = true
	} else if st.StatusCode == "404" || st.TransactionStatus == "" {
		notFound = true
	}
	if notFound {
		// Once past the Snap expiry window, transition abandoned pending orders to expired.
		if current.Status == domain.BillingStatusPending && !s.now().Before(current.CreatedAt.Add(DefaultSnapExpiry)) {
			updated, updErr := s.repos.Billing.UpdateStatus(ctx, current.OrderCode, domain.BillingStatusExpired, "", "")
			if updErr != nil {
				if errors.Is(updErr, domain.ErrNotFound) {
					// Order was concurrently marked paid/modified (guard in UpdateBillingOrderStatus).
					return toBillingOrderView(current), nil
				}
				return BillingOrderView{}, updErr
			}
			return toBillingOrderView(updated), nil
		}
		return toBillingOrderView(current), nil
	}

	updated, err := s.applyMidtransStatus(ctx, MidtransWebhookInput{
		OrderID:           firstNonEmpty(st.OrderID, current.OrderCode),
		StatusCode:        st.StatusCode,
		GrossAmount:       st.GrossAmount,
		TransactionID:     st.TransactionID,
		TransactionStatus: st.TransactionStatus,
		FraudStatus:       st.FraudStatus,
		PaymentType:       st.PaymentType,
	})
	if err != nil {
		return BillingOrderView{}, err
	}
	return toBillingOrderView(updated), nil
}

func (s *billingService) HandleMidtransWebhook(ctx context.Context, in MidtransWebhookInput) error {
	if in.OrderID == "" || in.StatusCode == "" || in.GrossAmount == "" {
		return domain.NewValidation("incomplete webhook payload",
			domain.FieldError{Field: "order_id", Message: "order_id, status_code, and gross_amount are required"})
	}
	if !midtrans.VerifySignature(in.OrderID, in.StatusCode, in.GrossAmount, s.signatureKey, in.SignatureKey) {
		return domain.ErrUnauthenticated
	}
	_, err := s.applyMidtransStatus(ctx, in)
	return err
}

func (s *billingService) applyMidtransStatus(ctx context.Context, in MidtransWebhookInput) (domain.BillingOrder, error) {
	paidAmount, err := parseMidtransGrossAmount(in.GrossAmount)
	if err != nil {
		return domain.BillingOrder{}, domain.NewValidation("invalid gross_amount",
			domain.FieldError{Field: "gross_amount", Message: err.Error()})
	}

	targetStatus := mapMidtransStatus(in.TransactionStatus, in.FraudStatus)
	now := s.now()

	var result domain.BillingOrder
	err = s.tx.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		order, err := repos.Billing.GetByCodeForUpdate(ctx, in.OrderID)
		if err != nil {
			return err
		}
		if order.AmountIDR != paidAmount {
			return domain.NewValidation("gross_amount mismatch",
				domain.FieldError{Field: "gross_amount", Message: "does not match order total"})
		}

		// Refunded is terminal so a replayed settlement webhook cannot re-grant a license.
		if order.Status == domain.BillingStatusRefunded {
			result = order
			return nil
		}
		// Allow paid -> refunded transitions; keep paid -> paid and other retries idempotent.
		if order.Status == domain.BillingStatusPaid && targetStatus != domain.BillingStatusRefunded {
			result = order
			return nil
		}

		if targetStatus != domain.BillingStatusPaid {
			if targetStatus == domain.BillingStatusPending {
				result = order
				return nil
			}
			updated, err := repos.Billing.UpdateStatus(ctx, order.OrderCode, targetStatus, in.TransactionID, in.PaymentType)
			if errors.Is(err, domain.ErrNotFound) {
				result = order
				return nil
			}
			if err != nil {
				return err
			}
			result = updated
			if targetStatus == domain.BillingStatusRefunded {
				// shortcut: license expiry/seats are adjusted manually by ops after verifying partial vs full refund.
				afterJSON, _ := json.Marshal(map[string]any{
					"orderCode":     updated.OrderCode,
					"amountIdr":     updated.AmountIDR,
					"paymentType":   updated.PaymentType,
					"transactionId": in.TransactionID,
					"txnStatus":     in.TransactionStatus,
				})
				return auditWith(ctx, repos, domain.Actor{
					StoreID: updated.StoreID,
					UserID:  updated.CreatedByUserID,
					Role:    domain.RoleOwner,
				}, "billing.refunded", updated.StoreID, "{}", string(afterJSON))
			}
			return nil
		}

		paidOrder, err := repos.Billing.MarkPaid(ctx, order.OrderCode, in.TransactionID, in.PaymentType, now)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				result = order
				return nil
			}
			return err
		}
		result = paidOrder

		if paidOrder.NewStoreName != "" {
			if paidOrder.CreatedStoreID != nil {
				return nil
			}
			newStoreID, err := provisionPaidBranch(ctx, repos, paidOrder, now)
			if err != nil {
				return err
			}
			withBranch, err := repos.Billing.SetCreatedStore(ctx, paidOrder.OrderCode, newStoreID)
			if err != nil {
				return err
			}
			result = withBranch
			afterJSON, _ := json.Marshal(map[string]any{
				"orderCode":      withBranch.OrderCode,
				"createdStoreId": newStoreID,
				"newStoreName":   withBranch.NewStoreName,
				"amountIdr":      withBranch.AmountIDR,
				"months":         withBranch.Months,
				"deviceSeats":    withBranch.DeviceSeats,
				"paymentType":    withBranch.PaymentType,
			})
			return auditWith(ctx, repos, domain.Actor{
				StoreID: newStoreID,
				UserID:  withBranch.CreatedByUserID,
				Role:    domain.RoleOwner,
			}, "billing.branch_created", newStoreID, "{}", string(afterJSON))
		}

		if paidOrder.IsSeatAddon {
			if err := addStoreLicenseSeats(ctx, repos, paidOrder); err != nil {
				return err
			}
			afterJSON, _ := json.Marshal(map[string]any{
				"orderCode":   paidOrder.OrderCode,
				"amountIdr":   paidOrder.AmountIDR,
				"deviceSeats": paidOrder.DeviceSeats,
				"paymentType": paidOrder.PaymentType,
			})
			return auditWith(ctx, repos, domain.Actor{
				StoreID: paidOrder.StoreID,
				UserID:  paidOrder.CreatedByUserID,
				Role:    domain.RoleOwner,
			}, "billing.seats_added", paidOrder.StoreID, "{}", string(afterJSON))
		}

		items, err := repos.Billing.ListItems(ctx, paidOrder.ID)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			for _, item := range items {
				if err := extendStoreLicenseFor(ctx, repos, item.StoreID, item.DeviceSeats, paidOrder.Months, now); err != nil {
					return err
				}
			}
			afterJSON, _ := json.Marshal(map[string]any{
				"orderCode":   paidOrder.OrderCode,
				"amountIdr":   paidOrder.AmountIDR,
				"months":      paidOrder.Months,
				"branchCount": len(items),
				"deviceSeats": paidOrder.DeviceSeats,
				"paymentType": paidOrder.PaymentType,
			})
			return auditWith(ctx, repos, domain.Actor{
				StoreID: paidOrder.StoreID,
				UserID:  paidOrder.CreatedByUserID,
				Role:    domain.RoleOwner,
			}, "billing.all_branches_paid", paidOrder.StoreID, "{}", string(afterJSON))
		}

		if err := extendStoreLicense(ctx, repos, paidOrder, now); err != nil {
			return err
		}
		afterJSON, _ := json.Marshal(map[string]any{
			"orderCode":   paidOrder.OrderCode,
			"amountIdr":   paidOrder.AmountIDR,
			"months":      paidOrder.Months,
			"deviceSeats": paidOrder.DeviceSeats,
			"paymentType": paidOrder.PaymentType,
		})
		return auditWith(ctx, repos, domain.Actor{
			StoreID: paidOrder.StoreID,
			UserID:  paidOrder.CreatedByUserID,
			Role:    domain.RoleOwner,
		}, "billing.paid", paidOrder.StoreID, "{}", string(afterJSON))
	})
	return result, err
}

func provisionPaidBranch(ctx context.Context, repos repository.Repository, order domain.BillingOrder, now time.Time) (uuid.UUID, error) {
	tz := cmp.Or(strings.TrimSpace(order.NewStoreTimezone), "Asia/Jakarta")
	store := domain.Store{
		ID:              uuid.NewV7(),
		Name:            strings.TrimSpace(order.NewStoreName),
		Timezone:        tz,
		Currency:        "IDR",
		TaxRateBP:       1100,
		PriceRounding:   0,
		InvoiceFormat:   invoice.DefaultFormat,
		InvoiceSeqWidth: invoice.DefaultSeqWidth,
		IsActive:        true,
	}
	if _, err := repos.Store.Create(ctx, store); err != nil {
		return uuid.UUID{}, err
	}
	if _, err := repos.Member.Create(ctx, domain.StoreMember{
		ID:      uuid.NewV7(),
		StoreID: store.ID,
		UserID:  order.CreatedByUserID,
		Role:    domain.RoleOwner,
		Status:  "active",
	}); err != nil {
		return uuid.UUID{}, err
	}
	if err := seedStore(ctx, repos, store.ID); err != nil {
		return uuid.UUID{}, err
	}
	if _, err := repos.License.Create(ctx, domain.License{
		ID:          uuid.New(),
		StoreID:     store.ID,
		Plan:        domain.PlanStandard,
		Mode:        domain.ModeOnline,
		DeviceSeats: order.DeviceSeats,
		StartsAt:    now,
		ExpiresAt:   new(now.AddDate(0, order.Months, 0)),
	}); err != nil {
		return uuid.UUID{}, err
	}
	return store.ID, nil
}

func addStoreLicenseSeats(ctx context.Context, repos repository.Repository, order domain.BillingOrder) error {
	existing, err := repos.License.GetLiveForUpdate(ctx, order.StoreID)
	if err != nil {
		return err
	}
	seats := existing.DeviceSeats + order.DeviceSeats
	_, err = repos.License.Renew(ctx, order.StoreID, existing.Plan, domain.ModeOnline, seats, existing.ExpiresAt)
	return err
}

func extendStoreLicense(ctx context.Context, repos repository.Repository, order domain.BillingOrder, now time.Time) error {
	return extendStoreLicenseFor(ctx, repos, order.StoreID, order.DeviceSeats, order.Months, now)
}

func extendStoreLicenseFor(ctx context.Context, repos repository.Repository, storeID uuid.UUID, seats, months int, now time.Time) error {
	base := now

	existing, err := repos.License.GetLiveForUpdate(ctx, storeID)
	switch {
	case err == nil:
		if existing.DeviceSeats > seats {
			seats = existing.DeviceSeats
		}
		// Never downgrade a perpetual online licence to a timed expiry.
		if existing.Mode == domain.ModeOnline && existing.ExpiresAt == nil {
			_, err = repos.License.Renew(ctx, storeID, existing.Plan, domain.ModeOnline, seats, nil)
			return err
		}
		// Preserve remaining paid days on early renewal of an online licence.
		if existing.Mode == domain.ModeOnline && existing.ExpiresAt != nil && existing.ExpiresAt.After(now) {
			base = *existing.ExpiresAt
		}
		_, err = repos.License.Renew(ctx, storeID, domain.PlanStandard, domain.ModeOnline, seats, new(base.AddDate(0, months, 0)))
		return err
	case errors.Is(err, domain.ErrNotFound):
		_, err = repos.License.Create(ctx, domain.License{
			ID:          uuid.New(),
			StoreID:     storeID,
			Plan:        domain.PlanStandard,
			Mode:        domain.ModeOnline,
			DeviceSeats: seats,
			StartsAt:    now,
			ExpiresAt:   new(base.AddDate(0, months, 0)),
		})
		return err
	default:
		return err
	}
}

func mapMidtransStatus(txnStatus, fraudStatus string) domain.BillingOrderStatus {
	switch strings.ToLower(strings.TrimSpace(txnStatus)) {
	case "capture":
		if strings.ToLower(strings.TrimSpace(fraudStatus)) == "challenge" {
			return domain.BillingStatusPending
		}
		return domain.BillingStatusPaid
	case "settlement":
		return domain.BillingStatusPaid
	case "expire":
		return domain.BillingStatusExpired
	case "cancel", "deny", "failure":
		return domain.BillingStatusFailed
	case "refund", "partial_refund":
		return domain.BillingStatusRefunded
	default:
		return domain.BillingStatusPending
	}
}

func parseMidtransGrossAmount(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("must be a positive integer")
	}
	whole, frac, hasDot := strings.Cut(s, ".")
	if whole == "" {
		return 0, fmt.Errorf("must be a positive integer")
	}
	if hasDot {
		if frac == "" {
			return 0, fmt.Errorf("invalid decimal format")
		}
		for i := 0; i < len(frac); i++ {
			if frac[i] != '0' {
				return 0, fmt.Errorf("fractional rupiah is not allowed")
			}
		}
	}
	v, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("must be a positive integer")
	}
	return v, nil
}

func generateOrderCode(now time.Time) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("TNQ-%s-%s", now.UTC().Format("20060102"), strings.ToUpper(hex.EncodeToString(b[:])))
}

func toBillingOrderView(o domain.BillingOrder) BillingOrderView {
	return BillingOrderView{
		ID:             o.ID,
		OrderCode:      o.OrderCode,
		StoreID:        o.StoreID,
		PlanCode:       o.PlanCode,
		Cycle:          o.Cycle,
		Months:         o.Months,
		DeviceSeats:    o.DeviceSeats,
		AmountIDR:      o.AmountIDR,
		Status:         o.Status,
		Provider:       o.Provider,
		PaymentType:    o.PaymentType,
		SnapToken:      o.SnapToken,
		PaymentURL:     o.PaymentURL,
		NewStoreName:   o.NewStoreName,
		CreatedStoreID: o.CreatedStoreID,
		IsSeatAddon:    o.IsSeatAddon,
		PaidAt:         o.PaidAt,
		ExpiresAt:      o.CreatedAt.Add(DefaultSnapExpiry),
		CreatedAt:      o.CreatedAt,
	}
}
