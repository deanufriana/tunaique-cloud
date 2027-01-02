package usecase

import (
	"cmp"
	"context"
	"fmt"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/repository"
)

const (
	DefaultInvoiceBlockSize = 1000
	MinInvoiceBlockSize     = 100
	MaxInvoiceBlockSize     = 5000
)

type AllocateInvoiceBlockInput struct {
	DeviceID uuid.UUID
	Count    int
}

// InvoiceBlockUsecase allocates and reconciles offline invoice number blocks (§7.3).
type InvoiceBlockUsecase interface {
	Allocate(ctx context.Context, actor domain.Actor, in AllocateInvoiceBlockInput) (domain.NumberBlock, error)
	Commit(ctx context.Context, actor domain.Actor, id uuid.UUID, used int64) (domain.NumberBlock, error)
}

type invoiceBlockService struct {
	repos repository.Repository
	txm   repository.TxManager
	clock func() time.Time
}

func NewInvoiceBlockService(repos repository.Repository, txm repository.TxManager) *invoiceBlockService {
	return &invoiceBlockService{repos: repos, txm: txm, clock: time.Now}
}

func (s *invoiceBlockService) Allocate(ctx context.Context, actor domain.Actor, in AllocateInvoiceBlockInput) (domain.NumberBlock, error) {
	if !actor.Role.AtLeast(domain.RoleKasir) && !actor.IsSuperAdmin {
		return domain.NumberBlock{}, domain.ErrForbidden
	}
	if in.DeviceID == uuid.Nil() {
		return domain.NumberBlock{}, domain.NewValidation("deviceId is required",
			domain.FieldError{Field: "deviceId", Message: "cannot be empty"})
	}
	count := cmp.Or(in.Count, DefaultInvoiceBlockSize)
	if count < MinInvoiceBlockSize || count > MaxInvoiceBlockSize {
		return domain.NumberBlock{}, domain.NewValidation(
			fmt.Sprintf("count must be between %d and %d", MinInvoiceBlockSize, MaxInvoiceBlockSize),
			domain.FieldError{Field: "count", Message: fmt.Sprintf("must be %d..%d", MinInvoiceBlockSize, MaxInvoiceBlockSize)},
		)
	}
	if _, err := s.repos.Device.Get(ctx, actor.StoreID, in.DeviceID); err != nil {
		return domain.NumberBlock{}, err
	}
	store, err := s.repos.Store.Get(ctx, actor.StoreID)
	if err != nil {
		return domain.NumberBlock{}, err
	}
	loc := storeLocationOrUTC(store.Timezone)
	now := s.clock()
	businessDate, err := ResolveBusinessDate(loc, new(now))
	if err != nil {
		businessDate = now.In(loc)
	}
	periodKey := invoice.PeriodKey(store.InvoiceFormat, businessDate)
	prefix := invoice.DefaultPrefix

	var created domain.NumberBlock
	err = s.txm.InTx(ctx, func(ctx context.Context, txRepos repository.Repository) error {
		endNo, err := txRepos.Txn.AllocateInvoiceBlock(ctx, actor.StoreID, periodKey, prefix, count)
		if err != nil {
			return err
		}
		startNo := endNo - int64(count) + 1
		block, err := txRepos.NumberBlock.Create(ctx, domain.NumberBlock{
			ID:        uuid.NewV7(),
			StoreID:   actor.StoreID,
			DeviceID:  in.DeviceID,
			PeriodKey: periodKey,
			Prefix:    prefix,
			StartNo:   startNo,
			EndNo:     endNo,
			BlockSize: count,
			UsedCount: 0,
		})
		if err != nil {
			return err
		}
		created = block
		return nil
	})
	if err != nil {
		return domain.NumberBlock{}, err
	}
	if s.repos.Audit != nil {
		id := created.ID
		_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
			Action:     "invoice_block.allocate",
			EntityType: "number_block", EntityID: &id,
			After: jsonRaw(map[string]any{
				"deviceId":  created.DeviceID.String(),
				"periodKey": created.PeriodKey,
				"startNo":   created.StartNo,
				"endNo":     created.EndNo,
				"blockSize": created.BlockSize,
			}),
		})
	}
	return created, nil
}

func (s *invoiceBlockService) Commit(ctx context.Context, actor domain.Actor, id uuid.UUID, used int64) (domain.NumberBlock, error) {
	if !actor.Role.AtLeast(domain.RoleKasir) && !actor.IsSuperAdmin {
		return domain.NumberBlock{}, domain.ErrForbidden
	}
	if used < 0 {
		return domain.NumberBlock{}, domain.NewValidation("used must not be negative",
			domain.FieldError{Field: "used", Message: "must be >= 0"})
	}

	var result domain.NumberBlock
	var newlyCommitted bool
	err := s.txm.InTx(ctx, func(ctx context.Context, txRepos repository.Repository) error {
		block, err := txRepos.NumberBlock.GetForUpdate(ctx, actor.StoreID, id)
		if err != nil {
			return err
		}
		if used > int64(block.BlockSize) {
			return domain.NewValidation("used exceeds block size",
				domain.FieldError{Field: "used", Message: fmt.Sprintf("must be <= %d", block.BlockSize)})
		}
		if block.CommittedAt != nil {
			if block.UsedCount == used {
				result = block
				return nil
			}
			return &domain.StateConflictError{
				Message: fmt.Sprintf("invoice block was already committed with used=%d", block.UsedCount),
				Current: "committed",
			}
		}
		committed, err := txRepos.NumberBlock.Commit(ctx, actor.StoreID, id, used)
		if err != nil {
			return err
		}
		if used < int64(block.BlockSize) {
			newLast := block.StartNo + used - 1
			if err := txRepos.NumberBlock.ReclaimTail(ctx, actor.StoreID, block.PeriodKey, block.Prefix, newLast, block.EndNo); err != nil {
				return err
			}
		}
		result = committed
		newlyCommitted = true
		return nil
	})
	if err != nil {
		return domain.NumberBlock{}, err
	}
	if newlyCommitted && s.repos.Audit != nil {
		entityID := result.ID
		_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
			Action:     "invoice_block.commit",
			EntityType: "number_block", EntityID: &entityID,
			After: jsonRaw(map[string]any{
				"usedCount": result.UsedCount,
				"blockSize": result.BlockSize,
			}),
		})
	}
	return result, nil
}

func storeLocationOrUTC(tz string) *time.Location {
	if loc, err := time.LoadLocation(tz); err == nil {
		return loc
	}
	return time.UTC
}
