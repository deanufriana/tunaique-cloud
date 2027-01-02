package usecase

import (
	"context"
	"errors"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

// MaxExpenseBackdateDays caps how far back an expense can be dated (§9.8).
const MaxExpenseBackdateDays = 90

// ExpenseUsecase covers expenses and expense categories CRUD (§9.8).
type ExpenseUsecase interface {
	List(ctx context.Context, actor domain.Actor, f domain.ExpenseFilter) (domain.Page[domain.Expense], error)
	Get(ctx context.Context, actor domain.Actor, id uuid.UUID) (domain.Expense, error)
	Create(ctx context.Context, actor domain.Actor, in domain.ExpenseInput) (domain.Expense, error)
	Update(ctx context.Context, actor domain.Actor, id uuid.UUID, in domain.ExpenseInput) (domain.Expense, error)
	Delete(ctx context.Context, actor domain.Actor, id uuid.UUID) error

	CreateCategory(ctx context.Context, actor domain.Actor, name string) (domain.ExpenseCategory, error)
	UpdateCategory(ctx context.Context, actor domain.Actor, id int32, name string) (domain.ExpenseCategory, error)
	DeleteCategory(ctx context.Context, actor domain.Actor, id int32) error
}

type expenseService struct {
	repos repository.Repository
	txm   repository.TxManager
	now   func() time.Time
}

func NewExpenseService(repos repository.Repository, txm repository.TxManager) *expenseService {
	return &expenseService{repos: repos, txm: txm, now: time.Now}
}

func (s *expenseService) inTx(ctx context.Context, fn func(context.Context, repository.Repository) error) error {
	if s.txm != nil {
		return s.txm.InTx(ctx, fn)
	}
	return fn(ctx, s.repos)
}

func (s *expenseService) List(ctx context.Context, actor domain.Actor, f domain.ExpenseFilter) (domain.Page[domain.Expense], error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Page[domain.Expense]{}, err
	}
	// Default to the current store-local month when no range is provided (§9.8).
	if f.From == nil && f.To == nil {
		store, err := s.repos.Store.Get(ctx, actor.StoreID)
		if err != nil {
			return domain.Page[domain.Expense]{}, err
		}
		today := domain.BusinessDateNow(store.Location(), s.now())
		firstOfMonth := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
		lastOfMonth := firstOfMonth.AddDate(0, 1, -1)
		f.From = &firstOfMonth
		f.To = &lastOfMonth
	}
	return s.repos.Expense.List(ctx, actor.StoreID, f)
}

func (s *expenseService) Get(ctx context.Context, actor domain.Actor, id uuid.UUID) (domain.Expense, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Expense{}, err
	}
	return s.repos.Expense.Get(ctx, actor.StoreID, id)
}

func (s *expenseService) Create(ctx context.Context, actor domain.Actor, in domain.ExpenseInput) (domain.Expense, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Expense{}, err
	}
	if !actor.Role.AtLeast(domain.RoleKasir) && !actor.IsSuperAdmin {
		return domain.Expense{}, domain.ErrForbidden
	}

	store, err := s.repos.Store.Get(ctx, actor.StoreID)
	if err != nil {
		return domain.Expense{}, err
	}
	catID, catName, spentOn, paidFrom, desc, err := s.validateExpenseInput(ctx, actor.StoreID, store.Location(), in)
	if err != nil {
		return domain.Expense{}, err
	}

	createdBy := actor.UserID
	createdByName := ""
	if u, uerr := s.repos.User.Get(ctx, actor.UserID); uerr == nil {
		if u.FullName != "" {
			createdByName = u.FullName
		} else {
			createdByName = u.Username
		}
	}

	created, err := s.repos.Expense.Create(ctx, domain.Expense{
		ID:            uuid.NewV7(),
		StoreID:       actor.StoreID,
		CategoryID:    catID,
		CategoryName:  catName,
		Description:   desc,
		Amount:        in.Amount,
		SpentOn:       spentOn,
		PaidFrom:      paidFrom,
		CreatedBy:     &createdBy,
		CreatedByName: createdByName,
	})
	if err != nil {
		return domain.Expense{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "expense.create", EntityType: "expense", EntityID: &created.ID,
		After: jsonRaw(map[string]any{
			"categoryName": created.CategoryName,
			"description":  created.Description,
			"amount":       created.Amount,
			"spentOn":      created.SpentOn.Format("2006-01-02"),
			"paidFrom":     created.PaidFrom,
		}),
	})
	return created, nil
}

func (s *expenseService) Update(ctx context.Context, actor domain.Actor, id uuid.UUID, in domain.ExpenseInput) (domain.Expense, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Expense{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.Expense{}, domain.ErrForbidden
	}

	before, err := s.repos.Expense.Get(ctx, actor.StoreID, id)
	if err != nil {
		return domain.Expense{}, err
	}
	store, err := s.repos.Store.Get(ctx, actor.StoreID)
	if err != nil {
		return domain.Expense{}, err
	}
	catID, catName, spentOn, paidFrom, desc, err := s.validateExpenseInput(ctx, actor.StoreID, store.Location(), in)
	if err != nil {
		return domain.Expense{}, err
	}

	updated, err := s.repos.Expense.Update(ctx, actor.StoreID, id, domain.Expense{
		CategoryID:   catID,
		CategoryName: catName,
		Description:  desc,
		Amount:       in.Amount,
		SpentOn:      spentOn,
		PaidFrom:     paidFrom,
	})
	if err != nil {
		return domain.Expense{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "expense.update", EntityType: "expense", EntityID: &id,
		Before: jsonRaw(map[string]any{"description": before.Description, "amount": before.Amount, "paidFrom": before.PaidFrom}),
		After:  jsonRaw(map[string]any{"description": updated.Description, "amount": updated.Amount, "paidFrom": updated.PaidFrom}),
	})
	return updated, nil
}

func (s *expenseService) Delete(ctx context.Context, actor domain.Actor, id uuid.UUID) error {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	before, err := s.repos.Expense.SoftDelete(ctx, actor.StoreID, id)
	if err != nil {
		return err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "expense.delete", EntityType: "expense", EntityID: &id,
		Before: jsonRaw(map[string]any{"description": before.Description, "amount": before.Amount}),
	})
	return nil
}

func (s *expenseService) CreateCategory(ctx context.Context, actor domain.Actor, name string) (domain.ExpenseCategory, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.ExpenseCategory{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ExpenseCategory{}, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.ExpenseCategory{}, domain.NewValidation("expense category name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	slug := Slugify(name)
	existing, err := s.repos.ExpenseCategory.GetBySlug(ctx, actor.StoreID, slug)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return domain.ExpenseCategory{}, err
	}
	created, err := s.repos.ExpenseCategory.Create(ctx, domain.ExpenseCategory{
		StoreID: actor.StoreID,
		Name:    name,
		Slug:    slug,
	})
	if err != nil {
		return domain.ExpenseCategory{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "expense_category.create", EntityType: "expense_category",
		After: jsonRaw(map[string]any{"id": created.ID, "name": created.Name, "slug": created.Slug}),
	})
	return created, nil
}

func (s *expenseService) UpdateCategory(ctx context.Context, actor domain.Actor, id int32, name string) (domain.ExpenseCategory, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.ExpenseCategory{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ExpenseCategory{}, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.ExpenseCategory{}, domain.NewValidation("expense category name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	before, err := s.repos.ExpenseCategory.Get(ctx, actor.StoreID, id)
	if err != nil {
		return domain.ExpenseCategory{}, err
	}
	slug := Slugify(name)
	if slug == before.Slug {
		return before, nil
	}
	var updated domain.ExpenseCategory
	err = s.inTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		var txErr error
		updated, txErr = repos.ExpenseCategory.Create(ctx, domain.ExpenseCategory{
			StoreID: actor.StoreID,
			Name:    name,
			Slug:    slug,
		})
		if txErr != nil {
			return txErr
		}
		if txErr = repos.ExpenseCategory.ReassignExpenses(ctx, actor.StoreID, before.ID, updated.ID, updated.Name); txErr != nil {
			return txErr
		}
		_, txErr = repos.ExpenseCategory.SoftDelete(ctx, actor.StoreID, before.ID)
		return txErr
	})
	if err != nil {
		return domain.ExpenseCategory{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "expense_category.update", EntityType: "expense_category",
		Before: jsonRaw(map[string]any{"id": before.ID, "name": before.Name, "slug": before.Slug}),
		After:  jsonRaw(map[string]any{"id": updated.ID, "name": updated.Name, "slug": updated.Slug}),
	})
	return updated, nil
}

func (s *expenseService) DeleteCategory(ctx context.Context, actor domain.Actor, id int32) error {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	if _, err := s.repos.ExpenseCategory.Get(ctx, actor.StoreID, id); err != nil {
		return err
	}
	n, err := s.repos.ExpenseCategory.CountExpensesIn(ctx, actor.StoreID, id)
	if err != nil {
		return err
	}
	if n > 0 {
		return &domain.StateConflictError{Message: "expense category is still used by active expenses"}
	}
	before, err := s.repos.ExpenseCategory.SoftDelete(ctx, actor.StoreID, id)
	if err != nil {
		return err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "expense_category.delete", EntityType: "expense_category",
		Before: jsonRaw(map[string]any{"id": before.ID, "name": before.Name}),
	})
	return nil
}

func (s *expenseService) validateExpenseInput(
	ctx context.Context, storeID uuid.UUID, loc *time.Location, in domain.ExpenseInput,
) (*int32, string, time.Time, domain.ExpensePaidFrom, string, error) {
	desc := strings.TrimSpace(in.Description)
	if desc == "" {
		return nil, "", time.Time{}, "", "", domain.NewValidation("description is required",
			domain.FieldError{Field: "description", Message: "is required"})
	}
	if in.Amount <= 0 {
		return nil, "", time.Time{}, "", "", domain.NewValidation("amount must be greater than zero",
			domain.FieldError{Field: "amount", Message: "must be >= 1"})
	}
	spentOn, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(in.SpentOn), loc)
	if err != nil {
		return nil, "", time.Time{}, "", "", domain.NewValidation("spentOn must be YYYY-MM-DD",
			domain.FieldError{Field: "spentOn", Message: "must be YYYY-MM-DD"})
	}
	today := domain.BusinessDateNow(loc, s.now())
	if spentOn.After(today) {
		return nil, "", time.Time{}, "", "", domain.NewValidation("spentOn cannot be in the future",
			domain.FieldError{Field: "spentOn", Message: "cannot be in the future"})
	}
	earliest := today.AddDate(0, 0, -MaxExpenseBackdateDays)
	if spentOn.Before(earliest) {
		return nil, "", time.Time{}, "", "", domain.NewValidation("spentOn cannot be older than 90 days",
			domain.FieldError{Field: "spentOn", Message: "cannot be older than 90 days"})
	}

	paidFrom := in.PaidFrom
	if paidFrom == "" {
		paidFrom = domain.PaidFromExternal
	}
	if !paidFrom.Valid() {
		return nil, "", time.Time{}, "", "", domain.NewValidation("invalid paidFrom value",
			domain.FieldError{Field: "paidFrom", Message: "must be cash, qris, transfer, or external"})
	}

	catName := "Lainnya"
	var catID *int32
	if in.CategoryID != nil && *in.CategoryID > 0 {
		cat, err := s.repos.ExpenseCategory.Get(ctx, storeID, *in.CategoryID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return nil, "", time.Time{}, "", "", domain.NewValidation("expense category not found",
					domain.FieldError{Field: "categoryId", Message: "not found"})
			}
			return nil, "", time.Time{}, "", "", err
		}
		id := cat.ID
		catID = &id
		catName = cat.Name
	}

	return catID, catName, spentOn, paidFrom, desc, nil
}
