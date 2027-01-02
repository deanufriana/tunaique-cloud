package postgres

import (
	"cmp"
	"context"
	"strconv"
	"uuid"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

// stockRepo is the sole writer of products.stock (§5.5).
type stockRepo struct {
	q *dbgen.Queries
}

var _ repository.StockRepo = (*stockRepo)(nil)

// Lock sorts ORDER BY id in SQL so overlapping baskets do not deadlock (§5.5.3).
func (r *stockRepo) Lock(ctx context.Context, storeID uuid.UUID, ids []uuid.UUID) ([]repository.LockedProduct, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := r.q.LockProductsForUpdate(ctx, dbgen.LockProductsForUpdateParams{
		StoreID: toUUID(storeID),
		Column2: uuidSlice(ids),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.LockedProduct, 0, len(rows))
	for _, row := range rows {
		out = append(out, repository.LockedProduct{
			ID:        mustUUID(row.ID),
			Name:      row.Name,
			Code:      row.Code,
			Stock:     int(row.Stock),
			BuyPrice:  row.BuyPrice,
			SellPrice: row.SellPrice,
			IsActive:  row.IsActive,
			Deleted:   row.DeletedAt.Valid,
		})
	}
	return out, nil
}

// ApplyStockChange writes the ledger row and sets products.stock from the same projected value.
// Online rejects oversells (§5.5.1); offline allows negative stock to keep ledger parity (§7.7).
func (r *stockRepo) ApplyStockChange(ctx context.Context, m domain.Movement) (int, error) {
	row, err := r.q.GetStockForUpdate(ctx, dbgen.GetStockForUpdateParams{
		StoreID: toUUID(m.StoreID),
		ID:      toUUID(m.ProductID),
	})
	if err != nil {
		return 0, toDBErr(err)
	}
	locked := []repository.LockedProduct{{
		ID:    m.ProductID,
		Name:  row.Name,
		Stock: int(row.Stock),
	}}
	projected, err := r.applyLockedBatch(ctx, m.StoreID, locked, []domain.Movement{m})
	if err != nil {
		return 0, err
	}
	return projected[0], nil
}

// applyLockedBatch applies multiple stock movements against already-locked product rows
// in a single batch insert + bulk update, preserving the sole-writer invariant on products.stock.
func (r *stockRepo) applyLockedBatch(
	ctx context.Context,
	storeID uuid.UUID,
	locked []repository.LockedProduct,
	movements []domain.Movement,
) ([]int, error) {
	if len(movements) == 0 {
		return nil, nil
	}

	type lockedState struct {
		name  string
		stock int
	}
	state := make(map[uuid.UUID]*lockedState, len(locked))
	for _, p := range locked {
		state[p.ID] = &lockedState{name: p.Name, stock: p.Stock}
	}

	n := len(movements)
	batch := dbgen.InsertStockMovementsBatchParams{
		StoreIds:         make([]dbUUID, 0, n),
		ProductIds:       make([]dbUUID, 0, n),
		Types:            make([]string, 0, n),
		QtyDeltas:        make([]int32, 0, n),
		StockAfters:      make([]int32, 0, n),
		RefTypes:         make([]string, 0, n),
		RefIds:           make([]dbUUID, 0, n),
		Notes:            make([]string, 0, n),
		CreatedBys:       make([]dbUUID, 0, n),
		DeviceIds:        make([]dbUUID, 0, n),
		ClientCreatedAts: make([]dbTimestamptz, 0, n),
	}

	finalStocks := make(map[uuid.UUID]int32, n)
	projectedOut := make([]int, 0, n)

	for _, m := range movements {
		st, ok := state[m.ProductID]
		if !ok {
			return nil, domain.ErrNotFound
		}
		current := st.stock
		projected := current + m.QtyDelta
		note := m.Note

		if projected < 0 {
			switch m.Mode {
			case domain.MovementOfflineSync:
				note = appendOversellNote(note, projected, current)
			default:
				return nil, &domain.StockError{Items: []domain.StockShortfall{{
					ProductID: m.ProductID.String(),
					Name:      st.name,
					Requested: -m.QtyDelta,
					Available: current,
				}}}
			}
		}

		st.stock = projected
		finalStocks[m.ProductID] = int32(projected)
		projectedOut = append(projectedOut, projected)

		batch.StoreIds = append(batch.StoreIds, toUUID(m.StoreID))
		batch.ProductIds = append(batch.ProductIds, toUUID(m.ProductID))
		batch.Types = append(batch.Types, string(m.Type))
		batch.QtyDeltas = append(batch.QtyDeltas, int32(m.QtyDelta))
		batch.StockAfters = append(batch.StockAfters, int32(projected))
		batch.RefTypes = append(batch.RefTypes, m.RefType)
		batch.RefIds = append(batch.RefIds, uuidOrNil(deref(m.RefID)))
		batch.Notes = append(batch.Notes, note)
		batch.CreatedBys = append(batch.CreatedBys, uuidOrNil(deref(m.CreatedBy)))
		batch.DeviceIds = append(batch.DeviceIds, uuidOrNil(deref(m.DeviceID)))
		batch.ClientCreatedAts = append(batch.ClientCreatedAts, tsOrNil(m.ClientCreatedAt))
	}

	if err := r.q.InsertStockMovementsBatch(ctx, batch); err != nil {
		return nil, toDBErr(err)
	}

	stockIDs := make([]dbUUID, 0, len(finalStocks))
	stockVals := make([]int32, 0, len(finalStocks))
	for pid, s := range finalStocks {
		stockIDs = append(stockIDs, toUUID(pid))
		stockVals = append(stockVals, s)
	}
	if err := r.q.SetProductStocksBatch(ctx, dbgen.SetProductStocksBatchParams{
		StoreID: toUUID(storeID),
		Ids:     stockIDs,
		Stocks:  stockVals,
	}); err != nil {
		return nil, toDBErr(err)
	}

	return projectedOut, nil
}

func (r *stockRepo) Insert(ctx context.Context, m domain.StockMovement) (domain.StockMovement, error) {
	row, err := r.q.InsertStockMovement(ctx, dbgen.InsertStockMovementParams{
		StoreID:         toUUID(m.StoreID),
		ProductID:       toUUID(m.ProductID),
		Type:            string(m.Type),
		QtyDelta:        int32(m.QtyDelta),
		StockAfter:      int32(m.StockAfter),
		RefType:         m.RefType,
		RefID:           uuidOrNil(deref(m.RefID)),
		Note:            m.Note,
		CreatedBy:       uuidOrNil(deref(m.CreatedBy)),
		DeviceID:        uuidOrNil(deref(m.DeviceID)),
		ClientCreatedAt: tsOrNil(m.ClientCreatedAt),
	})
	if err != nil {
		return domain.StockMovement{}, toDBErr(err)
	}
	return movementFrom(row), nil
}

func (r *stockRepo) List(ctx context.Context, storeID, productID uuid.UUID, limit int) ([]domain.StockMovement, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.q.ListStockMovements(ctx, dbgen.ListStockMovementsParams{
		StoreID:   toUUID(storeID),
		ProductID: toUUID(productID),
		Limit:     int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]domain.StockMovement, 0, len(rows))
	for _, row := range rows {
		out = append(out, movementFrom(row))
	}
	return out, nil
}

func (r *stockRepo) SumDelta(ctx context.Context, storeID, productID uuid.UUID) (int64, error) {
	total, err := r.q.SumMovementDelta(ctx, dbgen.SumMovementDeltaParams{
		StoreID:   toUUID(storeID),
		ProductID: toUUID(productID),
	})
	if err != nil {
		return 0, toDBErr(err)
	}
	return total, nil
}

func appendOversellNote(note string, projected, current int) string {
	note = cmp.Or(note, "oversell")
	return note + " (intended stock " + strconv.Itoa(projected) + ", clamped-from-unavailable " + strconv.Itoa(current) + ")"
}

func movementFrom(row dbgen.StockMovement) domain.StockMovement {
	return domain.StockMovement{
		ID:              row.ID.Int64,
		StoreID:         mustUUID(row.StoreID),
		ProductID:       mustUUID(row.ProductID),
		Type:            domain.MovementType(row.Type),
		QtyDelta:        int(row.QtyDelta),
		StockAfter:      int(row.StockAfter),
		RefType:         row.RefType,
		RefID:           uuidPtr(row.RefID),
		Note:            row.Note,
		CreatedBy:       uuidPtr(row.CreatedBy),
		DeviceID:        uuidPtr(row.DeviceID),
		ClientCreatedAt: tsPtr(row.ClientCreatedAt),
		CreatedAt:       row.CreatedAt.Time.UTC(),
		ServerSeq:       row.ServerSeq,
	}
}

// FindBreaches implements the §11.5 invariant check in SQL.
func (r *stockRepo) FindBreaches(ctx context.Context, storeID uuid.UUID) ([]repository.StockBreach, error) {
	rows, err := r.q.FindStockInvariantBreaches(ctx, toUUID(storeID))
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.StockBreach, 0, len(rows))
	for _, row := range rows {
		out = append(out, repository.StockBreach{
			ProductID: mustUUID(row.ID),
			Code:      row.Code,
			Name:      row.Name,
			Counter:   int(row.Counter),
			Ledger:    row.Ledger,
		})
	}
	return out, nil
}
