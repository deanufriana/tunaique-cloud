package usecase

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/midtrans"
	"tunaique-cloud/internal/repository"
)

type fakeSnap struct {
	enabled bool
	status  midtrans.StatusResponse
	statErr error
}

func (f fakeSnap) Enabled() bool { return f.enabled }
func (f fakeSnap) CreateSnapTransaction(_ context.Context, _ midtrans.SnapRequest) (midtrans.SnapResponse, error) {
	return midtrans.SnapResponse{Token: "tok", RedirectURL: "https://pay.test/tok"}, nil
}
func (f fakeSnap) GetTransactionStatus(_ context.Context, _ string) (midtrans.StatusResponse, error) {
	return f.status, f.statErr
}

type fakeBillingRepo struct {
	repository.BillingRepo
	orders map[string]domain.BillingOrder
	items  map[uuid.UUID][]domain.BillingOrderItem
}

func (f *fakeBillingRepo) Create(_ context.Context, o domain.BillingOrder) (domain.BillingOrder, error) {
	if f.orders == nil {
		f.orders = map[string]domain.BillingOrder{}
	}
	f.orders[o.OrderCode] = o
	return o, nil
}

func (f *fakeBillingRepo) SetSnap(_ context.Context, _, _ uuid.UUID, snapToken, paymentURL string) (domain.BillingOrder, error) {
	for code, o := range f.orders {
		if o.SnapToken == "" {
			o.SnapToken = snapToken
			o.PaymentURL = paymentURL
			f.orders[code] = o
			return o, nil
		}
	}
	return domain.BillingOrder{}, domain.ErrNotFound
}

func (f *fakeBillingRepo) SetCreatedStore(_ context.Context, orderCode string, createdStoreID uuid.UUID) (domain.BillingOrder, error) {
	o, ok := f.orders[orderCode]
	if !ok {
		return domain.BillingOrder{}, domain.ErrNotFound
	}
	o.CreatedStoreID = &createdStoreID
	f.orders[orderCode] = o
	return o, nil
}

func (f *fakeBillingRepo) CreateItem(_ context.Context, item domain.BillingOrderItem) (domain.BillingOrderItem, error) {
	if f.items == nil {
		f.items = map[uuid.UUID][]domain.BillingOrderItem{}
	}
	f.items[item.OrderID] = append(f.items[item.OrderID], item)
	return item, nil
}

func (f *fakeBillingRepo) ListItems(_ context.Context, orderID uuid.UUID) ([]domain.BillingOrderItem, error) {
	if f.items == nil {
		return nil, nil
	}
	return f.items[orderID], nil
}

func (f *fakeBillingRepo) GetByCodeForUpdate(_ context.Context, orderCode string) (domain.BillingOrder, error) {
	o, ok := f.orders[orderCode]
	if !ok {
		return domain.BillingOrder{}, domain.ErrNotFound
	}
	return o, nil
}

func (f *fakeBillingRepo) MarkPaid(_ context.Context, orderCode, providerRef, paymentType string, paidAt time.Time) (domain.BillingOrder, error) {
	o, ok := f.orders[orderCode]
	if !ok || o.Status == domain.BillingStatusPaid || o.Status == domain.BillingStatusRefunded {
		return domain.BillingOrder{}, domain.ErrNotFound
	}
	o.Status = domain.BillingStatusPaid
	o.ProviderRef = providerRef
	o.PaymentType = paymentType
	o.PaidAt = &paidAt
	f.orders[orderCode] = o
	return o, nil
}

func (f *fakeBillingRepo) UpdateStatus(_ context.Context, orderCode string, status domain.BillingOrderStatus, providerRef, paymentType string) (domain.BillingOrder, error) {
	o, ok := f.orders[orderCode]
	if !ok || (o.Status == domain.BillingStatusPaid && status != domain.BillingStatusRefunded) {
		return domain.BillingOrder{}, domain.ErrNotFound
	}
	o.Status = status
	if providerRef != "" {
		o.ProviderRef = providerRef
	}
	if paymentType != "" {
		o.PaymentType = paymentType
	}
	f.orders[orderCode] = o
	return o, nil
}

type fakeLicenseRepo struct {
	repository.LicenseRepo
	lic      *domain.License
	byStore  map[uuid.UUID]domain.License
	renewCnt int
}

func (f *fakeLicenseRepo) GetLive(_ context.Context, storeID uuid.UUID) (domain.License, error) {
	if f.byStore != nil {
		l, ok := f.byStore[storeID]
		if !ok {
			return domain.License{}, domain.ErrNotFound
		}
		return l, nil
	}
	if f.lic == nil {
		return domain.License{}, domain.ErrNotFound
	}
	return *f.lic, nil
}

func (f *fakeLicenseRepo) GetLiveForUpdate(ctx context.Context, storeID uuid.UUID) (domain.License, error) {
	return f.GetLive(ctx, storeID)
}

func (f *fakeLicenseRepo) Renew(_ context.Context, storeID uuid.UUID, plan domain.Plan, mode domain.LicenseMode, seats int, expiresAt *time.Time) (domain.License, error) {
	f.renewCnt++
	l := domain.License{
		StoreID:     storeID,
		Plan:        plan,
		Mode:        mode,
		DeviceSeats: seats,
		ExpiresAt:   expiresAt,
	}
	if f.byStore != nil {
		f.byStore[storeID] = l
	} else {
		f.lic = &l
	}
	return l, nil
}

func (f *fakeLicenseRepo) Create(_ context.Context, l domain.License) (domain.License, error) {
	f.renewCnt++
	cp := l
	if f.byStore != nil {
		f.byStore[l.StoreID] = cp
	} else {
		f.lic = &cp
	}
	return l, nil
}

type fakeBillingAuditRepo struct {
	repository.AuditRepo
	actions []string
}

func (f *fakeBillingAuditRepo) Create(_ context.Context, e repository.AuditEntry) error {
	f.actions = append(f.actions, e.Action)
	return nil
}

type fakeBillingTxManager struct {
	repos repository.Repository
}

func (f fakeBillingTxManager) InTx(ctx context.Context, fn func(ctx context.Context, repos repository.Repository) error) error {
	return fn(ctx, f.repos)
}

func signMidtrans(orderID, statusCode, grossAmount, serverKey string) string {
	sum := sha512.Sum512([]byte(orderID + statusCode + grossAmount + serverKey))
	return hex.EncodeToString(sum[:])
}

func TestMapMidtransStatus(t *testing.T) {
	cases := []struct {
		txn   string
		fraud string
		want  domain.BillingOrderStatus
	}{
		{"settlement", "", domain.BillingStatusPaid},
		{"capture", "accept", domain.BillingStatusPaid},
		{"capture", "challenge", domain.BillingStatusPending},
		{"pending", "", domain.BillingStatusPending},
		{"expire", "", domain.BillingStatusExpired},
		{"cancel", "", domain.BillingStatusFailed},
		{"deny", "", domain.BillingStatusFailed},
		{"refund", "", domain.BillingStatusRefunded},
	}
	for _, tc := range cases {
		if got := mapMidtransStatus(tc.txn, tc.fraud); got != tc.want {
			t.Errorf("mapMidtransStatus(%q, %q) = %q, want %q", tc.txn, tc.fraud, got, tc.want)
		}
	}
}

func TestParseMidtransGrossAmount(t *testing.T) {
	if got, err := parseMidtransGrossAmount("99000.00"); err != nil || got != 99000 {
		t.Fatalf("got (%d, %v), want (99000, nil)", got, err)
	}
	if got, err := parseMidtransGrossAmount("2490000"); err != nil || got != 2490000 {
		t.Fatalf("got (%d, %v), want (2490000, nil)", got, err)
	}
	if _, err := parseMidtransGrossAmount("99000.50"); err == nil {
		t.Fatal("expected fractional rupiah to fail")
	}
	if _, err := parseMidtransGrossAmount("-100"); err == nil {
		t.Fatal("expected negative amount to fail")
	}
}

func TestQuoteBilling(t *testing.T) {
	cases := []struct {
		extraSeats int
		cycle      domain.BillingCycle
		wantSeats  int
		wantMonths int
		wantAmount int64
	}{
		{0, domain.BillingCycleMonthly, 2, 1, 99_000},
		{1, domain.BillingCycleMonthly, 3, 1, 158_000},
		{2, domain.BillingCycleMonthly, 4, 1, 197_000},
		{3, domain.BillingCycleMonthly, 5, 1, 236_000},
		{0, domain.BillingCycleAnnual, 2, 12, 990_000},
		{1, domain.BillingCycleAnnual, 3, 12, 1_580_000},
		{3, domain.BillingCycleAnnual, 5, 12, 2_360_000},
	}
	for _, tc := range cases {
		q, err := domain.QuoteBilling(domain.BillingPlanStarter, tc.cycle, tc.extraSeats)
		if err != nil {
			t.Fatalf("extra=%d cycle=%s unexpected error: %v", tc.extraSeats, tc.cycle, err)
		}
		if q.AmountIDR != tc.wantAmount || q.Months != tc.wantMonths || q.DeviceSeats != tc.wantSeats {
			t.Fatalf("extra=%d cycle=%s got %+v, want amount=%d months=%d seats=%d",
				tc.extraSeats, tc.cycle, q, tc.wantAmount, tc.wantMonths, tc.wantSeats)
		}
	}

	if _, err := domain.QuoteBilling("unknown", domain.BillingCycleMonthly, 0); err == nil {
		t.Fatal("expected invalid planCode error")
	}
	if _, err := domain.QuoteBilling(domain.BillingPlanBranch, domain.BillingCycleMonthly, 0); err == nil {
		t.Fatal("expected deprecated branch planCode error")
	}
	if _, err := domain.QuoteBilling(domain.BillingPlanStarter, "weekly", 0); err == nil {
		t.Fatal("expected invalid cycle error")
	}

	custom := domain.BillingPricing{
		BaseMonthlyIDR: 120_000,
		Tier2SeatIDR:   50_000,
		Tier3SeatIDR:   30_000,
		AnnualMonths:   11,
	}
	q, err := domain.QuoteBillingWithPricing(custom, domain.BillingPlanStarter, domain.BillingCycleMonthly, 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// 120k + 50k + 2*30k = 230k for 5 seats
	if q.AmountIDR != 230_000 || q.DeviceSeats != 5 {
		t.Fatalf("unexpected custom quote: %+v", q)
	}
	qa, err := domain.QuoteBillingWithPricing(custom, domain.BillingPlanStarter, domain.BillingCycleAnnual, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// (120k + 50k) * 11 = 1_870_000
	if qa.AmountIDR != 1_870_000 || qa.Months != 12 {
		t.Fatalf("unexpected custom annual quote: %+v", qa)
	}
}

func TestQuoteSeatAddon(t *testing.T) {
	p := domain.DefaultBillingPricing()
	cases := []struct {
		currentSeats  int
		addSeats      int
		remainingDays int
		wantDelta     int
		wantMonths    int
		wantAmount    int64
	}{
		{2, 1, 15, 1, 1, 59_000},    // 1 month left -> 3rd terminal only
		{2, 2, 30, 2, 1, 98_000},    // 1 month left -> 3rd (59k) + 4th (39k)
		{5, 1, 60, 1, 2, 78_000},    // 2 months left -> 6th terminal * 2
		{5, 2, 31, 2, 1, 78_000},    // 31 days = 1 month -> 6th + 7th
		{5, 1, 365, 1, 12, 390_000}, // 12 months left -> capped at AnnualMonths (10)
		{2, 1, 330, 1, 11, 590_000}, // 11 months left -> capped at AnnualMonths (10)
	}
	for _, tc := range cases {
		q, err := domain.QuoteSeatAddonWithPricing(p, tc.currentSeats, tc.addSeats, tc.remainingDays)
		if err != nil {
			t.Fatalf("current=%d add=%d days=%d unexpected error: %v", tc.currentSeats, tc.addSeats, tc.remainingDays, err)
		}
		if q.AmountIDR != tc.wantAmount || q.DeviceSeats != tc.wantDelta || q.Months != tc.wantMonths {
			t.Fatalf("current=%d add=%d days=%d got %+v, want amount=%d delta=%d months=%d",
				tc.currentSeats, tc.addSeats, tc.remainingDays, q, tc.wantAmount, tc.wantDelta, tc.wantMonths)
		}
	}
	if _, err := domain.QuoteSeatAddonWithPricing(p, 5, 0, 30); err == nil {
		t.Fatal("expected error for addSeats=0")
	}
	if _, err := domain.QuoteSeatAddonWithPricing(p, 5, 1, 0); err == nil {
		t.Fatal("expected error for remainingDays=0")
	}
}

func TestBillingCheckoutRejectsNonOwner(t *testing.T) {
	svc := NewBillingService(repository.Repository{}, fakeBillingTxManager{}, fakeSnap{enabled: true}, "secret", "client", false, domain.DefaultBillingPricing(), nil)
	_, err := svc.Checkout(t.Context(), domain.Actor{
		StoreID: uuid.New(),
		UserID:  uuid.New(),
		Role:    domain.RoleAdmin,
	}, CheckoutBillingInput{
		PlanCode: domain.BillingPlanStarter,
		Cycle:    domain.BillingCycleMonthly,
	})
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
}

func TestHandleMidtransWebhookFlows(t *testing.T) {
	const serverKey = "SB-Mid-server-secret"
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	existingExpiry := now.AddDate(0, 0, 10)
	storeID := uuid.New()
	orderCode := "TNQ-20261230-TEST0001"

	billingRepo := &fakeBillingRepo{orders: map[string]domain.BillingOrder{
		orderCode: {
			ID:              uuid.New(),
			OrderCode:       orderCode,
			StoreID:         storeID,
			CreatedByUserID: uuid.New(),
			PlanCode:        domain.BillingPlanStarter,
			Cycle:           domain.BillingCycleMonthly,
			Months:          1,
			DeviceSeats:     2,
			AmountIDR:       99_000,
			Status:          domain.BillingStatusPending,
		},
	}}
	licRepo := &fakeLicenseRepo{lic: &domain.License{
		StoreID:     storeID,
		Plan:        domain.PlanStandard,
		Mode:        domain.ModeOnline,
		DeviceSeats: 2,
		ExpiresAt:   &existingExpiry,
	}}
	auditRepo := &fakeBillingAuditRepo{}
	repos := repository.Repository{Billing: billingRepo, License: licRepo, Audit: auditRepo}
	svc := NewBillingService(repos, fakeBillingTxManager{repos: repos}, fakeSnap{enabled: true}, serverKey, "client", false, domain.DefaultBillingPricing(), func() time.Time { return now })

	// 1. Bad signature rejected.
	err := svc.HandleMidtransWebhook(t.Context(), MidtransWebhookInput{
		OrderID: orderCode, StatusCode: "200", GrossAmount: "99000.00",
		SignatureKey: "bad", TransactionStatus: "settlement",
	})
	if !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated for bad signature, got %v", err)
	}

	// 2. Amount mismatch rejected.
	err = svc.HandleMidtransWebhook(t.Context(), MidtransWebhookInput{
		OrderID: orderCode, StatusCode: "200", GrossAmount: "1000.00",
		SignatureKey: signMidtrans(orderCode, "200", "1000.00", serverKey), TransactionStatus: "settlement",
	})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for amount mismatch, got %v", err)
	}

	// 3. Valid settlement extends from existing online expiry (early renewal keeps remaining 10 days).
	paidInput := MidtransWebhookInput{
		OrderID: orderCode, StatusCode: "200", GrossAmount: "99000.00",
		SignatureKey:      signMidtrans(orderCode, "200", "99000.00", serverKey),
		TransactionID:     "tx-1",
		TransactionStatus: "settlement",
		PaymentType:       "qris",
	}
	if err := svc.HandleMidtransWebhook(t.Context(), paidInput); err != nil {
		t.Fatalf("expected settlement to succeed, got %v", err)
	}
	wantExpiry := existingExpiry.AddDate(0, 1, 0)
	if licRepo.lic == nil || licRepo.lic.ExpiresAt == nil || !licRepo.lic.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("expected expiry %v, got %+v", wantExpiry, licRepo.lic)
	}
	if licRepo.renewCnt != 1 || billingRepo.orders[orderCode].Status != domain.BillingStatusPaid {
		t.Fatalf("unexpected state after settlement: renewCnt=%d status=%s", licRepo.renewCnt, billingRepo.orders[orderCode].Status)
	}

	// 4. Duplicate settlement retry is idempotent (must NOT double-extend).
	if err := svc.HandleMidtransWebhook(t.Context(), paidInput); err != nil {
		t.Fatalf("expected duplicate settlement to return nil, got %v", err)
	}
	if licRepo.renewCnt != 1 || !licRepo.lic.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("duplicate settlement extended licence: renewCnt=%d expiry=%v", licRepo.renewCnt, licRepo.lic.ExpiresAt)
	}

	// 5. Refund webhook updates paid -> refunded.
	err = svc.HandleMidtransWebhook(t.Context(), MidtransWebhookInput{
		OrderID: orderCode, StatusCode: "200", GrossAmount: "99000.00",
		SignatureKey:      signMidtrans(orderCode, "200", "99000.00", serverKey),
		TransactionID:     "tx-1",
		TransactionStatus: "refund",
		PaymentType:       "qris",
	})
	if err != nil {
		t.Fatalf("expected refund webhook to succeed, got %v", err)
	}
	if billingRepo.orders[orderCode].Status != domain.BillingStatusRefunded {
		t.Fatalf("expected order status refunded, got %s", billingRepo.orders[orderCode].Status)
	}
	if !slices.Contains(auditRepo.actions, "billing.refunded") {
		t.Fatalf("expected billing.refunded audit action, got %v", auditRepo.actions)
	}
}

func TestSyncOrderStatusFlows(t *testing.T) {
	now := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	storeID := uuid.New()
	otherStoreID := uuid.New()
	orderCode := "TNQ-20261231-SYNC0001"
	owner := domain.Actor{StoreID: storeID, UserID: uuid.New(), Role: domain.RoleOwner}

	newFixture := func(snap SnapProvider) (BillingUsecase, *fakeBillingRepo, *fakeLicenseRepo) {
		bRepo := &fakeBillingRepo{orders: map[string]domain.BillingOrder{
			orderCode: {
				ID:              uuid.New(),
				OrderCode:       orderCode,
				StoreID:         storeID,
				CreatedByUserID: owner.UserID,
				PlanCode:        domain.BillingPlanStarter,
				Cycle:           domain.BillingCycleMonthly,
				Months:          1,
				DeviceSeats:     2,
				AmountIDR:       99_000,
				Status:          domain.BillingStatusPending,
				CreatedAt:       now,
			},
		}}
		lRepo := &fakeLicenseRepo{}
		aRepo := &fakeBillingAuditRepo{}
		repos := repository.Repository{Billing: bRepo, License: lRepo, Audit: aRepo}
		svc := NewBillingService(repos, fakeBillingTxManager{repos: repos}, snap, "secret", "client", false, domain.DefaultBillingPricing(), func() time.Time { return now })
		return svc, bRepo, lRepo
	}

	t.Run("cross-store returns ErrNotFound", func(t *testing.T) {
		svc, _, _ := newFixture(fakeSnap{enabled: true})
		_, err := svc.SyncOrderStatus(t.Context(), domain.Actor{StoreID: otherStoreID, UserID: uuid.New(), Role: domain.RoleOwner}, orderCode)
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("disabled gateway returns current order without failing", func(t *testing.T) {
		svc, _, lRepo := newFixture(nil)
		got, err := svc.SyncOrderStatus(t.Context(), owner, orderCode)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != domain.BillingStatusPending || lRepo.renewCnt != 0 {
			t.Fatalf("expected untouched pending order, got status=%s renewCnt=%d", got.Status, lRepo.renewCnt)
		}
	})

	t.Run("midtrans 404 keeps order pending", func(t *testing.T) {
		svc, _, lRepo := newFixture(fakeSnap{enabled: true, statErr: errors.New("midtrans status returned 404: Transaction doesn't exist")})
		got, err := svc.SyncOrderStatus(t.Context(), owner, orderCode)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != domain.BillingStatusPending || lRepo.renewCnt != 0 {
			t.Fatalf("expected pending order on 404, got status=%s renewCnt=%d", got.Status, lRepo.renewCnt)
		}
	})

	t.Run("midtrans 404 after expiry marks order expired", func(t *testing.T) {
		svc, bRepo, lRepo := newFixture(fakeSnap{enabled: true, statErr: errors.New("midtrans status returned 404: Transaction doesn't exist")})
		ord := bRepo.orders[orderCode]
		ord.CreatedAt = now.Add(-DefaultSnapExpiry - time.Minute)
		bRepo.orders[orderCode] = ord

		got, err := svc.SyncOrderStatus(t.Context(), owner, orderCode)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != domain.BillingStatusExpired || bRepo.orders[orderCode].Status != domain.BillingStatusExpired || lRepo.renewCnt != 0 {
			t.Fatalf("expected expired order on stale 404, got view=%s stored=%s renewCnt=%d", got.Status, bRepo.orders[orderCode].Status, lRepo.renewCnt)
		}
	})

	t.Run("midtrans 200 with status_code 404 after expiry marks order expired", func(t *testing.T) {
		svc, bRepo, lRepo := newFixture(fakeSnap{enabled: true, status: midtrans.StatusResponse{StatusCode: "404"}})
		ord := bRepo.orders[orderCode]
		ord.CreatedAt = now.Add(-DefaultSnapExpiry - time.Minute)
		bRepo.orders[orderCode] = ord

		got, err := svc.SyncOrderStatus(t.Context(), owner, orderCode)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != domain.BillingStatusExpired || bRepo.orders[orderCode].Status != domain.BillingStatusExpired || lRepo.renewCnt != 0 {
			t.Fatalf("expected expired order on stale JSON 404, got view=%s stored=%s renewCnt=%d", got.Status, bRepo.orders[orderCode].Status, lRepo.renewCnt)
		}
	})

	t.Run("failed order is not overwritten to expired on stale 404", func(t *testing.T) {
		svc, bRepo, _ := newFixture(fakeSnap{enabled: true, status: midtrans.StatusResponse{StatusCode: "404"}})
		ord := bRepo.orders[orderCode]
		ord.Status = domain.BillingStatusFailed
		ord.CreatedAt = now.Add(-DefaultSnapExpiry - time.Minute)
		bRepo.orders[orderCode] = ord

		got, err := svc.SyncOrderStatus(t.Context(), owner, orderCode)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != domain.BillingStatusFailed || bRepo.orders[orderCode].Status != domain.BillingStatusFailed {
			t.Fatalf("expected failed order to stay failed, got view=%s stored=%s", got.Status, bRepo.orders[orderCode].Status)
		}
	})

	t.Run("settled status marks paid and activates license", func(t *testing.T) {
		svc, bRepo, lRepo := newFixture(fakeSnap{
			enabled: true,
			status: midtrans.StatusResponse{
				OrderID:           orderCode,
				StatusCode:        "200",
				GrossAmount:       "99000.00",
				TransactionID:     "tx-sync-1",
				TransactionStatus: "settlement",
				PaymentType:       "qris",
			},
		})
		got, err := svc.SyncOrderStatus(t.Context(), owner, orderCode)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != domain.BillingStatusPaid || bRepo.orders[orderCode].Status != domain.BillingStatusPaid {
			t.Fatalf("expected paid status, got view=%s stored=%s", got.Status, bRepo.orders[orderCode].Status)
		}
		wantExpiry := now.AddDate(0, 1, 0)
		if lRepo.renewCnt != 1 || lRepo.lic == nil || lRepo.lic.ExpiresAt == nil || !lRepo.lic.ExpiresAt.Equal(wantExpiry) {
			t.Fatalf("expected licence activated until %v, got renewCnt=%d lic=%+v", wantExpiry, lRepo.renewCnt, lRepo.lic)
		}
	})
}

type fakeBillingStoreRepo struct {
	repository.StoreRepo
	stores  map[uuid.UUID]domain.Store
	forUser []domain.StoreWithRole
	created []domain.Store
}

func (f *fakeBillingStoreRepo) Get(_ context.Context, id uuid.UUID) (domain.Store, error) {
	st, ok := f.stores[id]
	if !ok {
		return domain.Store{}, domain.ErrNotFound
	}
	return st, nil
}

func (f *fakeBillingStoreRepo) ListForUser(_ context.Context, _ uuid.UUID) ([]domain.StoreWithRole, error) {
	return f.forUser, nil
}

func (f *fakeBillingStoreRepo) Create(_ context.Context, st domain.Store) (domain.Store, error) {
	if f.stores == nil {
		f.stores = map[uuid.UUID]domain.Store{}
	}
	f.stores[st.ID] = st
	f.created = append(f.created, st)
	return st, nil
}

type fakeBillingUserRepo struct {
	repository.UserRepo
	user domain.User
}

func (f *fakeBillingUserRepo) Get(_ context.Context, _ uuid.UUID) (domain.User, error) {
	return f.user, nil
}

type fakeBillingMemberRepo struct {
	repository.MemberRepo
	created []domain.StoreMember
}

func (f *fakeBillingMemberRepo) Create(_ context.Context, m domain.StoreMember) (domain.StoreMember, error) {
	f.created = append(f.created, m)
	return m, nil
}

type fakeBillingCatalogRepo struct {
	repository.CatalogueRepo
}

func (f *fakeBillingCatalogRepo) CreateCategory(_ context.Context, _ uuid.UUID, _, _ string) error {
	return nil
}
func (f *fakeBillingCatalogRepo) CreateUnit(_ context.Context, _ uuid.UUID, _ string) error {
	return nil
}
func (f *fakeBillingCatalogRepo) CreateExpenseCategory(_ context.Context, _ uuid.UUID, _, _ string) error {
	return nil
}

type fakeBillingSettingRepo struct {
	repository.SettingRepo
}

func (f *fakeBillingSettingRepo) UpsertMany(_ context.Context, _ uuid.UUID, _ []repository.SettingRow) error {
	return nil
}

func TestBillingSeatAddonFlow(t *testing.T) {
	const serverKey = "SB-Mid-server-secret"
	now := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	storeID := uuid.New()
	ownerID := uuid.New()
	owner := domain.Actor{StoreID: storeID, UserID: ownerID, Role: domain.RoleOwner}

	bRepo := &fakeBillingRepo{orders: map[string]domain.BillingOrder{}}
	expired := now.AddDate(0, 0, -1)
	lRepo := &fakeLicenseRepo{lic: &domain.License{
		StoreID:     storeID,
		Plan:        domain.PlanStandard,
		Mode:        domain.ModeOnline,
		DeviceSeats: 2,
		ExpiresAt:   &expired,
	}}
	sRepo := &fakeBillingStoreRepo{stores: map[uuid.UUID]domain.Store{
		storeID: {ID: storeID, Name: "Toko Utama"},
	}}
	uRepo := &fakeBillingUserRepo{user: domain.User{ID: ownerID, FullName: "Owner", Email: "owner@test.id"}}
	aRepo := &fakeBillingAuditRepo{}
	repos := repository.Repository{Billing: bRepo, License: lRepo, Store: sRepo, User: uRepo, Audit: aRepo}
	svc := NewBillingService(repos, fakeBillingTxManager{repos: repos}, fakeSnap{enabled: true}, serverKey, "client", false, domain.DefaultBillingPricing(), func() time.Time { return now })

	// Expired online license cannot buy a seat add-on.
	if _, err := svc.Checkout(t.Context(), owner, CheckoutBillingInput{
		PlanCode:    domain.BillingPlanStarter,
		Cycle:       domain.BillingCycleMonthly,
		ExtraSeats:  1,
		IsSeatAddon: true,
	}); err == nil {
		t.Fatal("expected error for expired license seat add-on")
	}

	// Active license with 60 days left (2 months) -> 59k * 2 = 118k per +1 seat regardless of requested cycle.
	activeExp := now.AddDate(0, 0, 60)
	lRepo.lic.ExpiresAt = &activeExp
	order1, err := svc.Checkout(t.Context(), owner, CheckoutBillingInput{
		PlanCode:    domain.BillingPlanStarter,
		Cycle:       domain.BillingCycleMonthly,
		ExtraSeats:  1,
		IsSeatAddon: true,
	})
	if err != nil {
		t.Fatalf("checkout order1: %v", err)
	}
	if order1.AmountIDR != 118_000 || order1.DeviceSeats != 1 || order1.Months != 2 {
		t.Fatalf("unexpected order1: %+v", order1)
	}

	// Second parallel +1 seat order created before order1 settles.
	order2, err := svc.Checkout(t.Context(), owner, CheckoutBillingInput{
		PlanCode:    domain.BillingPlanStarter,
		Cycle:       domain.BillingCycleAnnual,
		ExtraSeats:  1,
		IsSeatAddon: true,
	})
	if err != nil {
		t.Fatalf("checkout order2: %v", err)
	}

	// Settle both orders; seats must accumulate 2 -> 3 -> 4 and keep original expiry.
	for _, o := range []BillingOrderView{order1, order2} {
		gross := fmt.Sprintf("%d.00", o.AmountIDR)
		if err := svc.HandleMidtransWebhook(t.Context(), MidtransWebhookInput{
			OrderID:           o.OrderCode,
			StatusCode:        "200",
			GrossAmount:       gross,
			SignatureKey:      signMidtrans(o.OrderCode, "200", gross, serverKey),
			TransactionID:     "tx-" + o.OrderCode,
			TransactionStatus: "settlement",
			PaymentType:       "qris",
		}); err != nil {
			t.Fatalf("settle %s: %v", o.OrderCode, err)
		}
	}
	if lRepo.lic.DeviceSeats != 4 {
		t.Fatalf("expected 4 seats after two +1 add-ons, got %d", lRepo.lic.DeviceSeats)
	}
	if lRepo.lic.ExpiresAt == nil || !lRepo.lic.ExpiresAt.Equal(activeExp) {
		t.Fatalf("expected expiry unchanged at %v, got %v", activeExp, lRepo.lic.ExpiresAt)
	}

	// Revoked/missing license on webhook must fail rather than granting a full license.
	order3, err := svc.Checkout(t.Context(), owner, CheckoutBillingInput{
		PlanCode:    domain.BillingPlanStarter,
		Cycle:       domain.BillingCycleMonthly,
		ExtraSeats:  1,
		IsSeatAddon: true,
	})
	if err != nil {
		t.Fatalf("checkout order3: %v", err)
	}
	lRepo.lic = nil
	gross3 := fmt.Sprintf("%d.00", order3.AmountIDR)
	if err := svc.HandleMidtransWebhook(t.Context(), MidtransWebhookInput{
		OrderID:           order3.OrderCode,
		StatusCode:        "200",
		GrossAmount:       gross3,
		SignatureKey:      signMidtrans(order3.OrderCode, "200", gross3, serverKey),
		TransactionID:     "tx-3",
		TransactionStatus: "settlement",
		PaymentType:       "qris",
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for revoked license seat add-on, got %v", err)
	}
	if lRepo.lic != nil {
		t.Fatalf("expected no license created for revoked seat add-on, got %+v", lRepo.lic)
	}
}

func TestBillingNewBranchFlow(t *testing.T) {
	const serverKey = "SB-Mid-server-secret"
	now := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	storeID := uuid.New()
	ownerID := uuid.New()
	owner := domain.Actor{StoreID: storeID, UserID: ownerID, Role: domain.RoleOwner}

	bRepo := &fakeBillingRepo{orders: map[string]domain.BillingOrder{}}
	lRepo := &fakeLicenseRepo{byStore: map[uuid.UUID]domain.License{}}
	sRepo := &fakeBillingStoreRepo{stores: map[uuid.UUID]domain.Store{
		storeID: {ID: storeID, Name: "Cabang Utama"},
	}}
	mRepo := &fakeBillingMemberRepo{}
	uRepo := &fakeBillingUserRepo{user: domain.User{ID: ownerID, FullName: "Owner", Email: "owner@test.id"}}
	aRepo := &fakeBillingAuditRepo{}
	repos := repository.Repository{
		Billing: bRepo,
		License: lRepo,
		Store:   sRepo,
		Member:  mRepo,
		User:    uRepo,
		Catalog: &fakeBillingCatalogRepo{},
		Setting: &fakeBillingSettingRepo{},
		Audit:   aRepo,
	}
	svc := NewBillingService(repos, fakeBillingTxManager{repos: repos}, fakeSnap{enabled: true}, serverKey, "client", false, domain.DefaultBillingPricing(), func() time.Time { return now })

	order, err := svc.Checkout(t.Context(), owner, CheckoutBillingInput{
		PlanCode:         domain.BillingPlanStarter,
		Cycle:            domain.BillingCycleMonthly,
		ExtraSeats:       0,
		NewStoreName:     "Cabang Bandung",
		NewStoreTimezone: "Asia/Jakarta",
	})
	if err != nil {
		t.Fatalf("checkout new branch: %v", err)
	}
	if order.AmountIDR != 99_000 || order.NewStoreName != "Cabang Bandung" {
		t.Fatalf("unexpected new branch order: %+v", order)
	}

	gross := fmt.Sprintf("%d.00", order.AmountIDR)
	in := MidtransWebhookInput{
		OrderID:           order.OrderCode,
		StatusCode:        "200",
		GrossAmount:       gross,
		SignatureKey:      signMidtrans(order.OrderCode, "200", gross, serverKey),
		TransactionID:     "tx-branch-1",
		TransactionStatus: "settlement",
		PaymentType:       "qris",
	}
	if err := svc.HandleMidtransWebhook(t.Context(), in); err != nil {
		t.Fatalf("webhook settle new branch: %v", err)
	}
	if len(sRepo.created) != 1 || sRepo.created[0].Name != "Cabang Bandung" {
		t.Fatalf("expected 1 created store, got %+v", sRepo.created)
	}
	newID := sRepo.created[0].ID
	if len(mRepo.created) != 1 || mRepo.created[0].StoreID != newID || mRepo.created[0].UserID != ownerID {
		t.Fatalf("expected owner membership on new branch, got %+v", mRepo.created)
	}
	if lic, ok := lRepo.byStore[newID]; !ok || lic.DeviceSeats != 2 || lic.Mode != domain.ModeOnline {
		t.Fatalf("expected online 2-seat license on new branch, got %+v", lic)
	}
	if got := bRepo.orders[order.OrderCode].CreatedStoreID; got == nil || *got != newID {
		t.Fatalf("expected CreatedStoreID=%s, got %v", newID, got)
	}

	// Duplicate webhook must not create a second store.
	if err := svc.HandleMidtransWebhook(t.Context(), in); err != nil {
		t.Fatalf("duplicate webhook: %v", err)
	}
	if len(sRepo.created) != 1 {
		t.Fatalf("duplicate webhook created extra store: %d", len(sRepo.created))
	}
}

func TestBillingCheckoutAllBranchesFlow(t *testing.T) {
	const serverKey = "SB-Mid-server-secret"
	now := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	storeA := uuid.New()
	storeB := uuid.New()
	storePerpetual := uuid.New()
	ownerID := uuid.New()
	owner := domain.Actor{StoreID: storeA, UserID: ownerID, Role: domain.RoleOwner}

	expA := now.AddDate(0, 0, 10)
	bRepo := &fakeBillingRepo{orders: map[string]domain.BillingOrder{}}
	lRepo := &fakeLicenseRepo{byStore: map[uuid.UUID]domain.License{
		storeA: {
			StoreID: storeA, Plan: domain.PlanStandard, Mode: domain.ModeOnline,
			DeviceSeats: 3, ExpiresAt: &expA,
		},
		storeB: {
			StoreID: storeB, Plan: domain.PlanStandard, Mode: domain.ModeOffline,
			DeviceSeats: 2,
		},
		storePerpetual: {
			StoreID: storePerpetual, Plan: domain.PlanStandard, Mode: domain.ModeOnline,
			DeviceSeats: 5, ExpiresAt: nil,
		},
	}}
	sRepo := &fakeBillingStoreRepo{
		forUser: []domain.StoreWithRole{
			{ID: storeA, Name: "Cabang A", Role: domain.RoleOwner},
			{ID: storeB, Name: "Cabang B", Role: domain.RoleOwner},
			{ID: storePerpetual, Name: "Cabang Perpetual", Role: domain.RoleOwner},
		},
	}
	uRepo := &fakeBillingUserRepo{user: domain.User{ID: ownerID, FullName: "Owner", Email: "owner@test.id"}}
	aRepo := &fakeBillingAuditRepo{}
	repos := repository.Repository{Billing: bRepo, License: lRepo, Store: sRepo, User: uRepo, Audit: aRepo}
	svc := NewBillingService(repos, fakeBillingTxManager{repos: repos}, fakeSnap{enabled: true}, serverKey, "client", false, domain.DefaultBillingPricing(), func() time.Time { return now })

	order, err := svc.CheckoutAllBranches(t.Context(), owner, domain.BillingCycleMonthly)
	if err != nil {
		t.Fatalf("checkout all branches: %v", err)
	}
	// storeA (3 seats = 158k) + storeB (2 seats = 99k) = 257k; storePerpetual skipped.
	if order.AmountIDR != 257_000 || order.DeviceSeats != 5 {
		t.Fatalf("unexpected combined order: %+v", order)
	}
	if got := len(bRepo.items[order.ID]); got != 2 {
		t.Fatalf("expected 2 order items (skipping perpetual), got %d", got)
	}

	gross := fmt.Sprintf("%d.00", order.AmountIDR)
	if err := svc.HandleMidtransWebhook(t.Context(), MidtransWebhookInput{
		OrderID:           order.OrderCode,
		StatusCode:        "200",
		GrossAmount:       gross,
		SignatureKey:      signMidtrans(order.OrderCode, "200", gross, serverKey),
		TransactionID:     "tx-all-1",
		TransactionStatus: "settlement",
		PaymentType:       "qris",
	}); err != nil {
		t.Fatalf("settle combined order: %v", err)
	}

	wantExpA := expA.AddDate(0, 1, 0)
	if licA := lRepo.byStore[storeA]; licA.ExpiresAt == nil || !licA.ExpiresAt.Equal(wantExpA) || licA.DeviceSeats != 3 {
		t.Fatalf("unexpected storeA license: %+v", licA)
	}
	wantExpB := now.AddDate(0, 1, 0)
	if licB := lRepo.byStore[storeB]; licB.ExpiresAt == nil || !licB.ExpiresAt.Equal(wantExpB) || licB.DeviceSeats != 2 {
		t.Fatalf("unexpected storeB license: %+v", licB)
	}
	if licP := lRepo.byStore[storePerpetual]; licP.ExpiresAt != nil || licP.DeviceSeats != 5 {
		t.Fatalf("perpetual branch should remain perpetual: %+v", licP)
	}
}

func TestHandleMidtransWebhookRefundedTerminalAndLateSettlement(t *testing.T) {
	const serverKey = "SB-Mid-server-secret"
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	storeID := uuid.New()
	refundedCode := "TNQ-20261230-REFUND01"
	expiredCode := "TNQ-20261230-EXPIRE01"

	billingRepo := &fakeBillingRepo{orders: map[string]domain.BillingOrder{
		refundedCode: {
			ID: uuid.New(), OrderCode: refundedCode, StoreID: storeID, CreatedByUserID: uuid.New(),
			PlanCode: domain.BillingPlanStarter, Cycle: domain.BillingCycleMonthly,
			Months: 1, DeviceSeats: 2, AmountIDR: 99_000, Status: domain.BillingStatusRefunded,
		},
		expiredCode: {
			ID: uuid.New(), OrderCode: expiredCode, StoreID: storeID, CreatedByUserID: uuid.New(),
			PlanCode: domain.BillingPlanStarter, Cycle: domain.BillingCycleMonthly,
			Months: 1, DeviceSeats: 2, AmountIDR: 99_000, Status: domain.BillingStatusExpired,
		},
	}}
	licRepo := &fakeLicenseRepo{lic: &domain.License{
		StoreID: storeID, Plan: domain.PlanStandard, Mode: domain.ModeOnline, DeviceSeats: 2,
	}}
	repos := repository.Repository{Billing: billingRepo, License: licRepo, Audit: &fakeBillingAuditRepo{}}
	svc := NewBillingService(repos, fakeBillingTxManager{repos: repos}, fakeSnap{enabled: true}, serverKey, "client", false, domain.DefaultBillingPricing(), func() time.Time { return now })

	// Replayed settlement on a refunded order must not re-grant a license or flip status back to paid.
	if err := svc.HandleMidtransWebhook(t.Context(), MidtransWebhookInput{
		OrderID: refundedCode, StatusCode: "200", GrossAmount: "99000.00",
		SignatureKey:  signMidtrans(refundedCode, "200", "99000.00", serverKey),
		TransactionID: "tx-ref", TransactionStatus: "settlement",
	}); err != nil {
		t.Fatalf("refunded webhook: %v", err)
	}
	if billingRepo.orders[refundedCode].Status != domain.BillingStatusRefunded || licRepo.renewCnt != 0 {
		t.Fatalf("refunded order must stay terminal: status=%s renewCnt=%d",
			billingRepo.orders[refundedCode].Status, licRepo.renewCnt)
	}

	// Late settlement on an expired order must still mark paid and grant the license.
	if err := svc.HandleMidtransWebhook(t.Context(), MidtransWebhookInput{
		OrderID: expiredCode, StatusCode: "200", GrossAmount: "99000.00",
		SignatureKey:  signMidtrans(expiredCode, "200", "99000.00", serverKey),
		TransactionID: "tx-exp", TransactionStatus: "settlement",
	}); err != nil {
		t.Fatalf("late settlement webhook: %v", err)
	}
	if billingRepo.orders[expiredCode].Status != domain.BillingStatusPaid || licRepo.renewCnt != 1 {
		t.Fatalf("expired order should settle: status=%s renewCnt=%d",
			billingRepo.orders[expiredCode].Status, licRepo.renewCnt)
	}
}
