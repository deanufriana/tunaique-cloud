package usecase

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/money"
	"tunaique-cloud/internal/platform/logger"
	"tunaique-cloud/internal/repository"
)

// ProductUsecase covers §9.5 apart from stock movement, which lives on StockUsecase.
type ProductUsecase interface {
	List(ctx context.Context, actor domain.Actor, f domain.ProductFilter) (domain.Page[domain.Product], error)
	Get(ctx context.Context, actor domain.Actor, id uuid.UUID) (domain.Product, error)
	Create(ctx context.Context, actor domain.Actor, in domain.NewProductInput) (domain.Product, error)
	Update(ctx context.Context, actor domain.Actor, id uuid.UUID, in domain.ProductPatch) (domain.Product, error)
	UpdatePricing(ctx context.Context, actor domain.Actor, id uuid.UUID, in domain.ProductPricingPatch) (domain.Product, domain.ProductPriceAudit, error)
	Delete(ctx context.Context, actor domain.Actor, id uuid.UUID) (bool, error)
	LowStock(ctx context.Context, actor domain.Actor, limit int) ([]domain.Product, error)
	Export(ctx context.Context, actor domain.Actor, f domain.ProductFilter) ([]domain.Product, error)
	// ExportBytes serialises the export (§10.1) and returns the body plus its content type.
	ExportBytes(ctx context.Context, actor domain.Actor, f domain.ProductFilter) ([]byte, string, error)
	// ImportProducts validates the whole file, then inserts the valid rows in one
	// transaction, returning a per-row report (§10.2).
	ImportProducts(ctx context.Context, actor domain.Actor, data []byte, fileName string) (ImportReport, error)
	// LookupGlobal looks up a product by barcode in the shared global catalog.
	LookupGlobal(ctx context.Context, actor domain.Actor, barcode string) (domain.GlobalProduct, error)
}

// BarcodeLookup resolves a barcode from an external catalog when global_products misses.
type BarcodeLookup interface {
	Lookup(ctx context.Context, barcode string) (name, imageURL string, found bool, err error)
}

// ProductOption configures optional dependencies on productService.
type ProductOption func(*productService)

// WithBarcodeLookup enables external barcode fallback in LookupGlobal.
func WithBarcodeLookup(lookup BarcodeLookup) ProductOption {
	return func(s *productService) {
		s.externalLookup = lookup
	}
}

type productService struct {
	repos          repository.Repository
	txm            repository.TxManager
	externalLookup BarcodeLookup
}

func NewProductService(repos repository.Repository, txm repository.TxManager, opts ...ProductOption) *productService {
	s := &productService{repos: repos, txm: txm}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *productService) List(ctx context.Context, actor domain.Actor, f domain.ProductFilter) (domain.Page[domain.Product], error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Page[domain.Product]{}, err
	}
	return s.repos.Product.List(ctx, actor.StoreID, f)
}

func (s *productService) Get(ctx context.Context, actor domain.Actor, id uuid.UUID) (domain.Product, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Product{}, err
	}
	return s.repos.Product.Get(ctx, actor.StoreID, id)
}

// Create auto-generates BRG-%03d with retries when code is omitted (§6.3);
// client-supplied codes fail with 409 on collision.
func (s *productService) Create(ctx context.Context, actor domain.Actor, in domain.NewProductInput) (domain.Product, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Product{}, err
	}
	if !actor.Role.AtLeast(domain.RoleKasir) && !actor.IsSuperAdmin {
		return domain.Product{}, domain.ErrForbidden
	}

	if err := validateProductInput(in); err != nil {
		return domain.Product{}, err
	}
	if err := s.checkCategoryAndUnit(ctx, actor.StoreID, in.CategoryID, in.UnitID); err != nil {
		return domain.Product{}, err
	}

	id := uuid.NewV7()
	if in.ID != nil {
		id = *in.ID
	}
	isActive := true
	if in.IsActive != nil {
		isActive = *in.IsActive
	}

	// Retry runs outside a shared tx so a unique violation doesn't abort subsequent attempts.
	const maxAttempts = 5
	var lastErr error
	for attempt := range maxAttempts {
		code := ""
		if in.Code != nil && *in.Code != "" {
			code = NormaliseCode(*in.Code)
		} else {
			count, err := s.repos.Product.Count(ctx, actor.StoreID)
			if err != nil {
				return domain.Product{}, err
			}
			code = FormatGeneratedCode(count + 1 + int64(attempt))
		}

		product := domain.Product{
			ID:          id,
			StoreID:     actor.StoreID,
			Code:        code,
			Barcode:     strings.TrimSpace(in.Barcode),
			Name:        strings.TrimSpace(in.Name),
			CategoryID:  in.CategoryID,
			UnitID:      in.UnitID,
			BuyPrice:    in.BuyPrice,
			SellPrice:   in.SellPrice,
			Stock:       0,
			MinStock:    in.MinStock,
			IsActive:    isActive,
			ImageURL:    strings.TrimSpace(in.ImageURL),
			Description: in.Description,
		}

		created, err := s.createWithStock(ctx, actor, product, in.OpeningStock)
		if err == nil {
			if created.Barcode != "" {
				_ = s.repos.Product.UpsertGlobal(ctx, domain.GlobalProduct{
					Barcode:  created.Barcode,
					Name:     created.Name,
					Code:     created.Code,
					ImageURL: sharedExternalImageURL(created.ImageURL),
				})
			}
			_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
				StoreID: &actor.StoreID, ActorID: &actor.UserID,
				Action: "product.create", EntityType: "product", EntityID: &created.ID,
				After: jsonRaw(map[string]any{
					"code": created.Code, "name": created.Name,
					"sellPrice": created.SellPrice, "openingStock": in.OpeningStock,
				}),
			})
			return created, nil
		}

		if in.Code != nil && *in.Code != "" {
			return domain.Product{}, err
		}
		if !errors.Is(err, domain.ErrDuplicate) {
			return domain.Product{}, err
		}
		lastErr = err
	}
	return domain.Product{}, lastErr
}

func (s *productService) createWithStock(
	ctx context.Context, actor domain.Actor, p domain.Product, openingStock int,
) (domain.Product, error) {
	var created domain.Product
	err := s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		out, err := repos.Product.Create(ctx, p)
		if err != nil {
			return err
		}
		created = out

		if openingStock > 0 {
			if _, err := repos.Stock.ApplyStockChange(ctx, domain.Movement{
				StoreID:   actor.StoreID,
				ProductID: p.ID,
				Type:      domain.MovementInitial,
				QtyDelta:  openingStock,
				RefType:   "manual",
				Note:      "opening stock",
				CreatedBy: &actor.UserID,
				Mode:      domain.MovementOnline,
			}); err != nil {
				return err
			}
			// Re-read so the response carries the post-movement stock.
			out, err = repos.Product.Get(ctx, actor.StoreID, p.ID)
			if err != nil {
				return err
			}
			created = out
		}
		return nil
	})
	if err != nil {
		return domain.Product{}, err
	}
	return created, nil
}

// UpdatePricing updates product prices and appends an immutable audit row (RBAC §7.2).
func (s *productService) UpdatePricing(
	ctx context.Context, actor domain.Actor, id uuid.UUID, in domain.ProductPricingPatch,
) (domain.Product, domain.ProductPriceAudit, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Product{}, domain.ProductPriceAudit{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.Product{}, domain.ProductPriceAudit{}, domain.ErrForbidden
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return domain.Product{}, domain.ProductPriceAudit{}, domain.NewValidation(
			"reason is required for price updates",
			domain.FieldError{Field: "reason", Message: "is required"},
		)
	}
	if in.SellPrice != nil && *in.SellPrice < 0 {
		return domain.Product{}, domain.ProductPriceAudit{}, domain.NewValidation(
			"price must not be negative",
			domain.FieldError{Field: "price", Message: "must be >= 0"},
		)
	}
	if in.BuyPrice != nil && *in.BuyPrice < 0 {
		return domain.Product{}, domain.ProductPriceAudit{}, domain.NewValidation(
			"buyPrice must not be negative",
			domain.FieldError{Field: "buyPrice", Message: "must be >= 0"},
		)
	}
	if in.MinPrice != nil && *in.MinPrice < 0 {
		return domain.Product{}, domain.ProductPriceAudit{}, domain.NewValidation(
			"minPrice must not be negative",
			domain.FieldError{Field: "minPrice", Message: "must be >= 0"},
		)
	}
	if in.SellPrice != nil && in.MinPrice != nil && *in.MinPrice > *in.SellPrice {
		return domain.Product{}, domain.ProductPriceAudit{}, domain.NewValidation(
			"minPrice cannot exceed sellPrice",
			domain.FieldError{Field: "minPrice", Message: "must be <= price"},
		)
	}
	in.Reason = reason

	var updated domain.Product
	var auditRow domain.ProductPriceAudit
	err := s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		var err error
		updated, auditRow, err = repos.Product.UpdatePricing(ctx, actor.StoreID, id, in, actor.UserID)
		return err
	})
	if err != nil {
		return domain.Product{}, domain.ProductPriceAudit{}, err
	}
	return updated, auditRow, nil
}

func (s *productService) Update(ctx context.Context, actor domain.Actor, id uuid.UUID, in domain.ProductPatch) (domain.Product, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Product{}, err
	}
	if !actor.Role.AtLeast(domain.RoleKasir) && !actor.IsSuperAdmin {
		return domain.Product{}, domain.ErrForbidden
	}
	before, err := s.repos.Product.Get(ctx, actor.StoreID, id)
	if err != nil {
		return domain.Product{}, err
	}
	if in.Code != nil {
		normalised := NormaliseCode(*in.Code)
		in.Code = &normalised
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return domain.Product{}, domain.NewValidation("product name is required",
				domain.FieldError{Field: "name", Message: "is required"})
		}
		in.Name = &name
	}
	if err := validatePriceField("buyPrice", in.BuyPrice); err != nil {
		return domain.Product{}, err
	}
	if err := validatePriceField("sellPrice", in.SellPrice); err != nil {
		return domain.Product{}, err
	}
	if in.MinStock != nil && *in.MinStock < 0 {
		return domain.Product{}, domain.NewValidation("minimum stock must not be negative",
			domain.FieldError{Field: "minStock", Message: "must be >= 0"})
	}
	if in.ImageURL != nil {
		trimmed := strings.TrimSpace(*in.ImageURL)
		if err := validateImageURL(trimmed); err != nil {
			return domain.Product{}, err
		}
		in.ImageURL = &trimmed
	}
	if in.ClearFields.Category || in.ClearFields.Unit {
		if err := s.checkCategoryAndUnit(ctx, actor.StoreID, in.CategoryID, in.UnitID); err != nil {
			return domain.Product{}, err
		}
	}

	updated, err := s.repos.Product.Update(ctx, actor.StoreID, id, in)
	if err != nil {
		return domain.Product{}, err
	}
	if updated.Barcode != "" {
		_ = s.repos.Product.UpsertGlobal(ctx, domain.GlobalProduct{
			Barcode:  updated.Barcode,
			Name:     updated.Name,
			Code:     updated.Code,
			ImageURL: sharedExternalImageURL(updated.ImageURL),
		})
	}

	action := "product.update"
	if in.SellPrice != nil && *in.SellPrice != before.SellPrice {
		action = "product.price_change" // §5.4
	}
	after := map[string]any{}
	if in.SellPrice != nil {
		after["sellPrice"] = *in.SellPrice
	}
	if in.BuyPrice != nil {
		after["buyPrice"] = *in.BuyPrice
	}
	if in.MinStock != nil {
		after["minStock"] = *in.MinStock
	}
	if in.IsActive != nil {
		after["isActive"] = *in.IsActive
	}
	if in.Name != nil {
		after["name"] = *in.Name
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: action, EntityType: "product", EntityID: &id,
		Before: jsonRaw(map[string]any{
			"sellPrice": before.SellPrice, "buyPrice": before.BuyPrice,
			"minStock": before.MinStock, "isActive": before.IsActive,
		}),
		After: afterJSON(after),
	})
	return updated, nil
}

// Delete always soft-deletes so transaction snapshots stay intact (§6.3, §12.3).
func (s *productService) Delete(ctx context.Context, actor domain.Actor, id uuid.UUID) (bool, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return false, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return false, domain.ErrForbidden
	}
	before, err := s.repos.Product.Get(ctx, actor.StoreID, id)
	if err != nil {
		return false, err
	}
	txnCount, err := s.repos.Product.CountTransactions(ctx, actor.StoreID, id)
	if err != nil {
		return false, err
	}
	if _, err := s.repos.Product.SoftDelete(ctx, actor.StoreID, id); err != nil {
		return false, err
	}
	note := "soft delete"
	if txnCount > 0 {
		note = "soft delete; product appears in transactions; history preserved by snapshots"
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "product.delete", EntityType: "product", EntityID: &id,
		Before: jsonRaw(map[string]any{
			"code": before.Code, "name": before.Name,
			"isActive": before.IsActive, "stock": before.Stock,
		}),
		After: jsonRaw(map[string]any{"softDeleted": true, "note": note, "transactionCount": txnCount}),
	})
	return true, nil
}

func (s *productService) LowStock(ctx context.Context, actor domain.Actor, limit int) ([]domain.Product, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return nil, err
	}
	return s.repos.Product.LowStock(ctx, actor.StoreID, limit)
}

func (s *productService) Export(ctx context.Context, actor domain.Actor, f domain.ProductFilter) ([]domain.Product, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return nil, err
	}
	return s.repos.Product.Export(ctx, actor.StoreID, f)
}

func (s *productService) LookupGlobal(ctx context.Context, actor domain.Actor, barcode string) (domain.GlobalProduct, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.GlobalProduct{}, err
	}
	barcode = strings.TrimSpace(barcode)
	if barcode == "" {
		return domain.GlobalProduct{}, domain.NewValidation("barcode query parameter is required",
			domain.FieldError{Field: "barcode", Message: "cannot be empty"})
	}
	p, err := s.repos.Product.GetGlobalByBarcode(ctx, barcode)
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, domain.ErrNotFound) || s.externalLookup == nil {
		return domain.GlobalProduct{}, err
	}
	name, imageURL, found, extErr := s.externalLookup.Lookup(ctx, barcode)
	if extErr != nil {
		logger.From(ctx).Warn("external barcode lookup failed",
			slog.String("barcode", barcode),
			slog.Any("err", extErr))
		return domain.GlobalProduct{}, domain.ErrNotFound
	}
	if !found {
		return domain.GlobalProduct{}, domain.ErrNotFound
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.GlobalProduct{}, domain.ErrNotFound
	}
	now := time.Now().UTC()
	entry := domain.GlobalProduct{
		Barcode:   barcode,
		Name:      name,
		ImageURL:  sharedExternalImageURL(imageURL),
		CreatedAt: now,
		UpdatedAt: now,
	}
	// Best-effort cache write; a failed upsert must not fail the lookup response.
	_ = s.repos.Product.UpsertGlobal(ctx, entry)
	return entry, nil
}

func (s *productService) checkCategoryAndUnit(ctx context.Context, storeID uuid.UUID, categoryID, unitID *int32) error {
	if categoryID != nil {
		if _, err := s.repos.Category.Get(ctx, storeID, *categoryID); err != nil {
			return domain.NewValidation("unknown category",
				domain.FieldError{Field: "categoryId", Message: "not found"})
		}
	}
	if unitID != nil {
		if _, err := s.repos.Unit.Get(ctx, storeID, *unitID); err != nil {
			return domain.NewValidation("unknown unit",
				domain.FieldError{Field: "unitId", Message: "not found"})
		}
	}
	return nil
}

func validateProductInput(in domain.NewProductInput) error {
	var fields []domain.FieldError
	if strings.TrimSpace(in.Name) == "" {
		fields = append(fields, domain.FieldError{Field: "name", Message: "is required"})
	}
	if err := validatePriceField("sellPrice", &in.SellPrice); err != nil {
		if v, ok := errors.AsType[*domain.ValidationError](err); ok {
			fields = append(fields, v.Fields...)
		}
	}
	if err := validatePriceField("buyPrice", &in.BuyPrice); err != nil {
		if v, ok := errors.AsType[*domain.ValidationError](err); ok {
			fields = append(fields, v.Fields...)
		}
	}
	if in.MinStock < 0 {
		fields = append(fields, domain.FieldError{Field: "minStock", Message: "must be >= 0"})
	}
	if in.OpeningStock < 0 {
		fields = append(fields, domain.FieldError{Field: "openingStock", Message: "must be >= 0"})
	}
	if err := validateImageURL(strings.TrimSpace(in.ImageURL)); err != nil {
		if v, ok := errors.AsType[*domain.ValidationError](err); ok {
			fields = append(fields, v.Fields...)
		}
	}
	if len(fields) > 0 {
		return domain.NewValidation("invalid product", fields...)
	}
	return nil
}

// validateImageURL allows empty, a local storage key (e.g. "products/abc.jpg"),
// or an external https:// URL; rejects unsafe schemes like javascript: or data:.
func validateImageURL(raw string) error {
	if raw == "" {
		return nil
	}
	if len(raw) > 2048 {
		return domain.NewValidation("invalid image url",
			domain.FieldError{Field: "imageUrl", Message: "is too long"})
	}
	if strings.Contains(raw, "://") {
		if sharedExternalImageURL(raw) == "" {
			return domain.NewValidation("invalid image url",
				domain.FieldError{Field: "imageUrl", Message: "must be a valid https:// URL"})
		}
		return nil
	}
	if strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") || strings.Contains(raw, "..") {
		return domain.NewValidation("invalid image url",
			domain.FieldError{Field: "imageUrl", Message: "must be a valid https:// URL"})
	}
	return nil
}

func sharedExternalImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return raw
}

// validatePriceField is shared by create, update and import so the money bound cannot drift.
func validatePriceField(field string, value *int64) error {
	if value == nil {
		return nil
	}
	if *value < 0 {
		return domain.NewValidation("invalid price",
			domain.FieldError{Field: field, Message: "must be >= 0"})
	}
	if *value > money.MaxAmount {
		return domain.NewValidation("invalid price",
			domain.FieldError{Field: field, Message: "is unrealistically large"})
	}
	return nil
}

func afterJSON(m map[string]any) []byte { return jsonRaw(m) }
