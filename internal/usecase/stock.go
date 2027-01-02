package usecase

import (
	"context"
	"strings"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

// StockUsecase handles non-sale stock mutations via StockRepo.ApplyStockChange (§9.5).
type StockUsecase interface {
	Adjust(ctx context.Context, actor domain.Actor, productID uuid.UUID, in domain.StockAdjustInput) (domain.Product, error)
	Movements(ctx context.Context, actor domain.Actor, productID uuid.UUID, limit int) ([]domain.StockMovement, error)
	Oversold(ctx context.Context, actor domain.Actor, limit int) ([]domain.Product, error)
	// VerifyInvariant is the §11.5 assertion, exposed so a test or a health check can run
	// it over one store's whole catalogue.
	VerifyInvariant(ctx context.Context, actor domain.Actor) ([]InvariantBreach, error)
}

type stockService struct {
	repos repository.Repository
	txm   repository.TxManager
}

func NewStockService(repos repository.Repository, txm repository.TxManager) *stockService {
	return &stockService{repos: repos, txm: txm}
}

// Adjust accepts an optional note and either targetQty (opname) or delta (adjustment); rejects negative stock (§9.5, §6.3, deviation #22).
func (s *stockService) Adjust(
	ctx context.Context, actor domain.Actor, productID uuid.UUID, in domain.StockAdjustInput,
) (domain.Product, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Product{}, err
	}
	if !actor.Role.AtLeast(domain.RoleKasir) && !actor.IsSuperAdmin {
		return domain.Product{}, domain.ErrForbidden
	}

	note := strings.TrimSpace(in.Note)
	if !in.Type.Valid() {
		return domain.Product{}, domain.NewValidation("invalid movement type",
			domain.FieldError{Field: "type", Message: "must be adjustment, opname or initial"})
	}
	switch in.Type {
	case domain.MovementOpname:
		if in.TargetQty == nil {
			return domain.Product{}, domain.NewValidation("opname requires targetQty",
				domain.FieldError{Field: "targetQty", Message: "is required for an opname"})
		}
		if *in.TargetQty < 0 {
			return domain.Product{}, domain.NewValidation("targetQty must not be negative",
				domain.FieldError{Field: "targetQty", Message: "must be >= 0"})
		}
	case domain.MovementAdjustment:
		if in.Delta == nil {
			return domain.Product{}, domain.NewValidation("adjustment requires delta",
				domain.FieldError{Field: "delta", Message: "is required for an adjustment"})
		}
		if *in.Delta == 0 {
			return domain.Product{}, domain.NewValidation("delta must not be zero",
				domain.FieldError{Field: "delta", Message: "must not be zero"})
		}
	default:
		return domain.Product{}, domain.NewValidation("invalid movement type for this endpoint",
			domain.FieldError{Field: "type", Message: "must be adjustment or opname"})
	}

	product, err := s.repos.Product.Get(ctx, actor.StoreID, productID)
	if err != nil {
		return domain.Product{}, err
	}

	var delta int
	if in.TargetQty != nil {
		delta = *in.TargetQty - product.Stock
	} else {
		delta = *in.Delta
	}

	var after domain.Product
	err = s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		if _, err := repos.Stock.ApplyStockChange(ctx, domain.Movement{
			StoreID:   actor.StoreID,
			ProductID: productID,
			Type:      in.Type,
			QtyDelta:  delta,
			RefType:   "manual",
			Note:      note,
			CreatedBy: &actor.UserID,
			Mode:      domain.MovementOnline,
		}); err != nil {
			return err
		}
		out, err := repos.Product.Get(ctx, actor.StoreID, productID)
		if err != nil {
			return err
		}
		after = out
		return nil
	})
	if err != nil {
		return domain.Product{}, err
	}

	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "product.stock_adjust", EntityType: "product", EntityID: &productID,
		Before: jsonRaw(map[string]any{"stock": product.Stock}),
		After:  jsonRaw(map[string]any{"stock": after.Stock, "delta": delta, "type": string(in.Type)}),
	})
	return after, nil
}

func (s *stockService) Movements(ctx context.Context, actor domain.Actor, productID uuid.UUID, limit int) ([]domain.StockMovement, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return nil, err
	}
	if _, err := s.repos.Product.Get(ctx, actor.StoreID, productID); err != nil {
		return nil, err
	}
	return s.repos.Stock.List(ctx, actor.StoreID, productID, limit)
}

func (s *stockService) Oversold(ctx context.Context, actor domain.Actor, limit int) ([]domain.Product, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return nil, err
	}
	return s.repos.Product.Oversold(ctx, actor.StoreID, limit)
}

type InvariantBreach struct {
	ProductID uuid.UUID `json:"productId"`
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	Counter   int       `json:"counter"`
	Ledger    int64     `json:"ledger"`
}

// VerifyInvariant checks products.stock == SUM(stock_movements.qty_delta) in SQL (§11.5).
func (s *stockService) VerifyInvariant(ctx context.Context, actor domain.Actor) ([]InvariantBreach, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return nil, err
	}
	breaches, err := s.repos.Stock.FindBreaches(ctx, actor.StoreID)
	if err != nil {
		return nil, err
	}
	out := make([]InvariantBreach, 0, len(breaches))
	for _, b := range breaches {
		out = append(out, InvariantBreach{
			ProductID: b.ProductID, Code: b.Code, Name: b.Name,
			Counter: b.Counter, Ledger: b.Ledger,
		})
	}
	return out, nil
}
