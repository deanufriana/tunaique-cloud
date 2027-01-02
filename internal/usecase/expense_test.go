package usecase

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

type expStubMemberRepo struct {
	repository.MemberRepo
}

func (s *expStubMemberRepo) GetActive(_ context.Context, storeID, userID uuid.UUID) (domain.StoreMember, error) {
	return domain.StoreMember{StoreID: storeID, UserID: userID, Role: domain.RoleAdmin}, nil
}

type expStubStoreRepo struct {
	repository.StoreRepo
	store domain.Store
}

func (s *expStubStoreRepo) Get(_ context.Context, _ uuid.UUID) (domain.Store, error) {
	return s.store, nil
}

type expStubUserRepo struct {
	repository.UserRepo
	user domain.User
}

func (s *expStubUserRepo) Get(_ context.Context, _ uuid.UUID) (domain.User, error) {
	return s.user, nil
}

type expStubAuditRepo struct {
	repository.AuditRepo
}

func (s *expStubAuditRepo) Create(_ context.Context, _ repository.AuditEntry) error { return nil }

type stubExpenseRepo struct {
	repository.ExpenseRepo
	lastFilter domain.ExpenseFilter
	created    domain.Expense
	existing   domain.Expense
}

func (s *stubExpenseRepo) Create(_ context.Context, e domain.Expense) (domain.Expense, error) {
	s.created = e
	return e, nil
}

func (s *stubExpenseRepo) Get(_ context.Context, _, _ uuid.UUID) (domain.Expense, error) {
	return s.existing, nil
}

func (s *stubExpenseRepo) List(_ context.Context, _ uuid.UUID, f domain.ExpenseFilter) (domain.Page[domain.Expense], error) {
	s.lastFilter = f
	return domain.NewOffsetPage([]domain.Expense{}, 0, f.Page, f.PerPage), nil
}

func (s *stubExpenseRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) (domain.Expense, error) {
	return s.existing, nil
}

type stubExpenseCatRepo struct {
	repository.ExpenseCategoryRepo
	cat          domain.ExpenseCategory
	expenseCount int64
}

func (s *stubExpenseCatRepo) Get(_ context.Context, _ uuid.UUID, _ int32) (domain.ExpenseCategory, error) {
	if s.cat.ID == 0 {
		return domain.ExpenseCategory{}, domain.ErrNotFound
	}
	return s.cat, nil
}

func (s *stubExpenseCatRepo) CountExpensesIn(_ context.Context, _ uuid.UUID, _ int32) (int64, error) {
	return s.expenseCount, nil
}

func (s *stubExpenseCatRepo) SoftDelete(_ context.Context, _ uuid.UUID, _ int32) (domain.ExpenseCategory, error) {
	return s.cat, nil
}

func newTestExpenseService(now time.Time, expRepo *stubExpenseRepo, catRepo *stubExpenseCatRepo) *expenseService {
	svc := NewExpenseService(repository.Repository{
		Member:          &expStubMemberRepo{},
		Store:           &expStubStoreRepo{store: domain.Store{Timezone: "Asia/Jakarta"}},
		User:            &expStubUserRepo{user: domain.User{FullName: "Kasir Satu"}},
		Audit:           &expStubAuditRepo{},
		Expense:         expRepo,
		ExpenseCategory: catRepo,
	}, nil)
	svc.now = func() time.Time { return now }
	return svc
}

func TestExpenseCreateDateAndDefaults(t *testing.T) {
	// 2027-01-02 18:00 UTC == 2027-01-03 01:00 Asia/Jakarta
	now := time.Date(2027, 1, 2, 18, 0, 0, 0, time.UTC)
	expRepo := &stubExpenseRepo{}
	svc := newTestExpenseService(now, expRepo, &stubExpenseCatRepo{})
	actor := domain.Actor{StoreID: uuid.NewV7(), UserID: uuid.NewV7(), Role: domain.RoleKasir}

	// Store-local today is 2027-01-03, so 2027-01-03 must succeed.
	created, err := svc.Create(context.Background(), actor, domain.ExpenseInput{
		Description: "  Beli Galon  ",
		Amount:      25000,
		SpentOn:     "2027-01-03",
	})
	if err != nil {
		t.Fatalf("expected store-local today to succeed, got %v", err)
	}
	if created.Description != "Beli Galon" || created.CategoryName != "Lainnya" || created.PaidFrom != domain.PaidFromExternal {
		t.Fatalf("unexpected defaults: %+v", created)
	}

	// Tomorrow in store timezone (2027-01-04) must fail.
	if _, err := svc.Create(context.Background(), actor, domain.ExpenseInput{
		Description: "Besok",
		Amount:      1000,
		SpentOn:     "2027-01-04",
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for future date, got %v", err)
	}

	// 91 days ago must fail.
	if _, err := svc.Create(context.Background(), actor, domain.ExpenseInput{
		Description: "Lama",
		Amount:      1000,
		SpentOn:     "2026-10-04",
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for >90 days backdate, got %v", err)
	}

	// Non-positive amount must fail.
	if _, err := svc.Create(context.Background(), actor, domain.ExpenseInput{
		Description: "Nol",
		Amount:      0,
		SpentOn:     "2027-01-03",
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for zero amount, got %v", err)
	}
}

func TestExpenseListDefaultsToStoreMonth(t *testing.T) {
	// 2027-01-31 18:00 UTC == 2027-02-01 01:00 Asia/Jakarta (already February in store TZ).
	now := time.Date(2027, 1, 31, 18, 0, 0, 0, time.UTC)
	expRepo := &stubExpenseRepo{}
	svc := newTestExpenseService(now, expRepo, &stubExpenseCatRepo{})
	actor := domain.Actor{StoreID: uuid.NewV7(), UserID: uuid.NewV7(), Role: domain.RoleAdmin}

	if _, err := svc.List(context.Background(), actor, domain.ExpenseFilter{Page: 1, PerPage: 20}); err != nil {
		t.Fatalf("List: %v", err)
	}
	if expRepo.lastFilter.From == nil || expRepo.lastFilter.To == nil {
		t.Fatalf("expected default From/To")
	}
	if got := expRepo.lastFilter.From.Format("2006-01-02"); got != "2027-02-01" {
		t.Fatalf("expected From=2027-02-01, got %s", got)
	}
	if got := expRepo.lastFilter.To.Format("2006-01-02"); got != "2027-02-28" {
		t.Fatalf("expected To=2027-02-28, got %s", got)
	}
}

func TestExpenseDeleteGuards(t *testing.T) {
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	catID := int32(42)
	catRepo := &stubExpenseCatRepo{
		cat:          domain.ExpenseCategory{ID: catID, Name: "Listrik"},
		expenseCount: 2,
	}
	svc := newTestExpenseService(now, &stubExpenseRepo{}, catRepo)

	kasir := domain.Actor{StoreID: uuid.NewV7(), UserID: uuid.NewV7(), Role: domain.RoleKasir}
	if err := svc.Delete(context.Background(), kasir, uuid.NewV7()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for kasir delete, got %v", err)
	}

	admin := domain.Actor{StoreID: uuid.NewV7(), UserID: uuid.NewV7(), Role: domain.RoleAdmin}
	var conflict *domain.StateConflictError
	if err := svc.DeleteCategory(context.Background(), admin, catID); !errors.As(err, &conflict) {
		t.Fatalf("expected StateConflictError for in-use category, got %v", err)
	}
}
