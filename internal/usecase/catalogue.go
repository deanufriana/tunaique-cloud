package usecase

import (
	"context"
	"errors"
	"strings"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

// CatalogueUsecase covers categories and units (§9.4).
type CatalogueUsecase interface {
	ListCategories(ctx context.Context, actor domain.Actor, f domain.CategoryFilter) (domain.Page[domain.Category], error)
	SuggestCategoryNames(ctx context.Context, actor domain.Actor, search string, limit int) ([]string, error)
	CreateCategory(ctx context.Context, actor domain.Actor, name string) (domain.Category, error)
	UpdateCategory(ctx context.Context, actor domain.Actor, id int32, name string) (domain.Category, error)
	DeleteCategory(ctx context.Context, actor domain.Actor, id int32) error

	ListUnits(ctx context.Context, actor domain.Actor, f domain.UnitFilter) (domain.Page[domain.Unit], error)
	SuggestUnitNames(ctx context.Context, actor domain.Actor, search string, limit int) ([]string, error)
	CreateUnit(ctx context.Context, actor domain.Actor, name string) (domain.Unit, error)
	UpdateUnit(ctx context.Context, actor domain.Actor, id int32, name string) (domain.Unit, error)
	DeleteUnit(ctx context.Context, actor domain.Actor, id int32) error

	ListExpenseCategories(ctx context.Context, actor domain.Actor) ([]domain.ExpenseCategory, error)
}

type catalogueService struct {
	repos repository.Repository
	txm   repository.TxManager
}

func NewCatalogueService(repos repository.Repository, txm repository.TxManager) *catalogueService {
	return &catalogueService{repos: repos, txm: txm}
}

func (s *catalogueService) inTx(ctx context.Context, fn func(context.Context, repository.Repository) error) error {
	if s.txm != nil {
		return s.txm.InTx(ctx, fn)
	}
	return fn(ctx, s.repos)
}

func normalizeSuggestionLimit(limit int) int {
	if limit <= 0 {
		return 20
	}
	if limit > 50 {
		return 50
	}
	return limit
}

func (s *catalogueService) SuggestCategoryNames(ctx context.Context, actor domain.Actor, search string, limit int) ([]string, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return nil, err
	}
	return s.repos.Category.SuggestNames(ctx, strings.TrimSpace(search), normalizeSuggestionLimit(limit))
}

func (s *catalogueService) SuggestUnitNames(ctx context.Context, actor domain.Actor, search string, limit int) ([]string, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return nil, err
	}
	return s.repos.Unit.SuggestNames(ctx, strings.TrimSpace(search), normalizeSuggestionLimit(limit))
}

func (s *catalogueService) ListCategories(ctx context.Context, actor domain.Actor, f domain.CategoryFilter) (domain.Page[domain.Category], error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Page[domain.Category]{}, err
	}
	return s.repos.Category.List(ctx, actor.StoreID, f)
}

func (s *catalogueService) CreateCategory(ctx context.Context, actor domain.Actor, name string) (domain.Category, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Category{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.Category{}, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.Category{}, domain.NewValidation("category name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}

	slug := Slugify(name)
	existing, err := s.repos.Category.GetBySlug(ctx, actor.StoreID, slug)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return domain.Category{}, err
	}

	created, err := s.repos.Category.Create(ctx, domain.Category{
		StoreID: actor.StoreID,
		Name:    name,
		Slug:    slug,
	})
	if err != nil {
		return domain.Category{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "category.create", EntityType: "category",
		After: jsonRaw(map[string]any{"id": created.ID, "name": created.Name, "slug": created.Slug}),
	})
	return created, nil
}

// UpdateCategory renames a global category for the calling store only:
// upserts/attaches the target canonical row, repoints this store's products, and detaches the old link.
func (s *catalogueService) UpdateCategory(ctx context.Context, actor domain.Actor, id int32, name string) (domain.Category, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Category{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.Category{}, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.Category{}, domain.NewValidation("category name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	before, err := s.repos.Category.Get(ctx, actor.StoreID, id)
	if err != nil {
		return domain.Category{}, err
	}
	slug := Slugify(name)
	if slug == before.Slug {
		return before, nil
	}
	var updated domain.Category
	err = s.inTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		var txErr error
		updated, txErr = repos.Category.Create(ctx, domain.Category{
			StoreID: actor.StoreID,
			Name:    name,
			Slug:    slug,
		})
		if txErr != nil {
			return txErr
		}
		if txErr = repos.Category.ReassignProducts(ctx, actor.StoreID, before.ID, updated.ID); txErr != nil {
			return txErr
		}
		_, txErr = repos.Category.SoftDelete(ctx, actor.StoreID, before.ID)
		return txErr
	})
	if err != nil {
		return domain.Category{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "category.update", EntityType: "category",
		Before: jsonRaw(map[string]any{"id": before.ID, "name": before.Name, "slug": before.Slug}),
		After:  jsonRaw(map[string]any{"id": updated.ID, "name": updated.Name, "slug": updated.Slug}),
	})
	return updated, nil
}

// DeleteCategory detaches the store link and publishes a tombstone, refusing while
// products still reference the category (§9.4).
func (s *catalogueService) DeleteCategory(ctx context.Context, actor domain.Actor, id int32) error {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	if _, err := s.repos.Category.Get(ctx, actor.StoreID, id); err != nil {
		return err
	}
	count, err := s.repos.Category.CountProductsIn(ctx, actor.StoreID, id)
	if err != nil {
		return err
	}
	if count > 0 {
		return &domain.StateConflictError{
			Message: "kategori masih dipakai produk",
			Current: "in_use",
		}
	}
	if _, err := s.repos.Category.SoftDelete(ctx, actor.StoreID, id); err != nil {
		return err
	}
	return audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "category.delete", EntityType: "category",
		Before: jsonRaw(map[string]any{"id": id}),
	})
}

func (s *catalogueService) ListUnits(ctx context.Context, actor domain.Actor, f domain.UnitFilter) (domain.Page[domain.Unit], error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Page[domain.Unit]{}, err
	}
	return s.repos.Unit.List(ctx, actor.StoreID, f)
}

func (s *catalogueService) CreateUnit(ctx context.Context, actor domain.Actor, name string) (domain.Unit, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Unit{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.Unit{}, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.Unit{}, domain.NewValidation("unit name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	existing, err := s.repos.Unit.GetByName(ctx, actor.StoreID, name)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return domain.Unit{}, err
	}

	created, err := s.repos.Unit.Create(ctx, domain.Unit{
		StoreID: actor.StoreID,
		Name:    name,
	})
	if err != nil {
		return domain.Unit{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "unit.create", EntityType: "unit",
		After: jsonRaw(map[string]any{"id": created.ID, "name": created.Name}),
	})
	return created, nil
}

// UpdateUnit renames a global unit for the calling store only:
// upserts/attaches the target canonical row, repoints this store's products, and detaches the old link.
func (s *catalogueService) UpdateUnit(ctx context.Context, actor domain.Actor, id int32, name string) (domain.Unit, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Unit{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.Unit{}, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.Unit{}, domain.NewValidation("unit name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	before, err := s.repos.Unit.Get(ctx, actor.StoreID, id)
	if err != nil {
		return domain.Unit{}, err
	}
	if strings.EqualFold(name, before.Name) {
		return before, nil
	}
	var updated domain.Unit
	err = s.inTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		var txErr error
		updated, txErr = repos.Unit.Create(ctx, domain.Unit{
			StoreID: actor.StoreID,
			Name:    name,
		})
		if txErr != nil {
			return txErr
		}
		if txErr = repos.Unit.ReassignProducts(ctx, actor.StoreID, before.ID, updated.ID); txErr != nil {
			return txErr
		}
		_, txErr = repos.Unit.SoftDelete(ctx, actor.StoreID, before.ID)
		return txErr
	})
	if err != nil {
		return domain.Unit{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "unit.update", EntityType: "unit",
		Before: jsonRaw(map[string]any{"id": before.ID, "name": before.Name}),
		After:  jsonRaw(map[string]any{"id": updated.ID, "name": updated.Name}),
	})
	return updated, nil
}

func (s *catalogueService) DeleteUnit(ctx context.Context, actor domain.Actor, id int32) error {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	if _, err := s.repos.Unit.Get(ctx, actor.StoreID, id); err != nil {
		return err
	}
	count, err := s.repos.Unit.CountProductsIn(ctx, actor.StoreID, id)
	if err != nil {
		return err
	}
	if count > 0 {
		return &domain.StateConflictError{Message: "satuan masih dipakai produk", Current: "in_use"}
	}
	if _, err := s.repos.Unit.SoftDelete(ctx, actor.StoreID, id); err != nil {
		return err
	}
	return audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "unit.delete", EntityType: "unit",
		Before: jsonRaw(map[string]any{"id": id}),
	})
}

func (s *catalogueService) ListExpenseCategories(ctx context.Context, actor domain.Actor) ([]domain.ExpenseCategory, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return nil, err
	}
	return s.repos.ExpenseCategory.List(ctx, actor.StoreID)
}
