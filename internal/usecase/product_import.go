package usecase

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/money"
	"tunaique-cloud/internal/repository"
)

// RowError is one rejected import row (§10.2).
type RowError struct {
	Row     int    `json:"row"`
	Field   string `json:"field"`
	Message string `json:"message"`
	Value   string `json:"value"`
}

type ImportReport struct {
	Total   int        `json:"total"`
	Success int        `json:"success"`
	Failed  int        `json:"failed"`
	Errors  []RowError `json:"errors"`
}

// ImportProducts validates the whole file first, then inserts valid rows in one transaction (§10.2).
func (s *productService) ImportProducts(
	ctx context.Context, actor domain.Actor, data []byte, fileName string,
) (ImportReport, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return ImportReport{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return ImportReport{}, domain.ErrForbidden
	}

	rows, err := parseProductSheet(data, fileName)
	if err != nil {
		return ImportReport{}, err
	}

	report := ImportReport{Total: len(rows), Errors: []RowError{}}
	valid := make([]parsedRow, 0, len(rows))

	categories := map[string]int32{}
	units := map[string]int32{}
	codes := map[string]bool{}

	for _, r := range rows {
		if len(r.parseErrs) > 0 {
			report.Failed++
			report.Errors = append(report.Errors, r.parseErrs...)
			continue
		}
		if strings.TrimSpace(r.name) == "" {
			report.fail(r.row, ColName, "nama barang wajib diisi", "")
			continue
		}
		if r.sellPrice < 0 {
			report.fail(r.row, ColSellPrice, "harus angka bulat", strconv.FormatInt(r.sellPrice, 10))
			continue
		}
		if r.buyPrice < 0 {
			report.fail(r.row, ColBuyPrice, "harus angka bulat", strconv.FormatInt(r.buyPrice, 10))
			continue
		}
		if r.sellPrice > money.MaxAmount {
			report.fail(r.row, ColSellPrice, "harga terlalu besar", strconv.FormatInt(r.sellPrice, 10))
			continue
		}
		if r.buyPrice > money.MaxAmount {
			report.fail(r.row, ColBuyPrice, "harga terlalu besar", strconv.FormatInt(r.buyPrice, 10))
			continue
		}
		if r.stock < 0 {
			report.fail(r.row, ColStock, "tidak boleh negatif", strconv.Itoa(r.stock))
			continue
		}
		if r.minStock < 0 {
			report.fail(r.row, ColMinStock, "tidak boleh negatif", strconv.Itoa(r.minStock))
			continue
		}
		if r.code != "" {
			if codes[r.code] {
				report.fail(r.row, ColCode, "kode duplikat di dalam file", r.code)
				continue
			}
			if _, err := s.repos.Product.GetByCode(ctx, actor.StoreID, r.code); err == nil {
				report.fail(r.row, ColCode, "kode sudah dipakai produk lain", r.code)
				continue
			} else if !errors.Is(err, domain.ErrNotFound) {
				return ImportReport{}, err
			}
			codes[r.code] = true
		}
		valid = append(valid, r)
	}

	if len(valid) == 0 {
		return report, nil
	}

	var globals []domain.GlobalProduct
	err = s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		globals = nil
		var nextCodeSeq int64
		for _, r := range valid {
			categoryID, err := ensureCategory(ctx, repos, actor.StoreID, r.category, categories)
			if err != nil {
				return err
			}
			unitID, err := ensureUnit(ctx, repos, actor.StoreID, r.unit, units)
			if err != nil {
				return err
			}

			code := r.code
			if code == "" {
				generated, err := nextGeneratedCode(ctx, repos, actor.StoreID, &nextCodeSeq, codes)
				if err != nil {
					return err
				}
				code = generated
			}

			id := uuid.NewV7()
			created, err := repos.Product.Create(ctx, domain.Product{
				ID: id, StoreID: actor.StoreID, Code: code,
				Barcode: r.barcode, Name: r.name,
				CategoryID: categoryID, UnitID: unitID,
				BuyPrice: r.buyPrice, SellPrice: r.sellPrice,
				Stock: 0, MinStock: r.minStock, IsActive: r.isActive,
				Description: r.description,
			})
			if err != nil {
				return err
			}
			if r.stock > 0 {
				// Opening stock goes through Stock.ApplyStockChange (§10.2).
				if _, err := repos.Stock.ApplyStockChange(ctx, domain.Movement{
					StoreID: actor.StoreID, ProductID: id,
					Type: domain.MovementInitial, QtyDelta: r.stock,
					RefType: "import", Note: "import stok awal",
					CreatedBy: &actor.UserID, Mode: domain.MovementOnline,
				}); err != nil {
					return err
				}
			}
			report.Success++
			if created.Barcode != "" {
				globals = append(globals, domain.GlobalProduct{
					Barcode: created.Barcode,
					Name:    created.Name,
					Code:    created.Code,
				})
			}
		}
		return nil
	})
	if err != nil {
		return ImportReport{}, err
	}
	for _, g := range globals {
		// Best-effort outside the committed transaction so a failure cannot abort the import.
		_ = s.repos.Product.UpsertGlobal(ctx, g)
	}

	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "product.import", EntityType: "product",
		After: jsonRaw(map[string]any{
			"total": report.Total, "success": report.Success, "failed": report.Failed,
		}),
	})
	return report, nil
}

// nextGeneratedCode finds the first BRG-NNN code free in this store and the current batch.
// Advancing nextSeq across rows avoids re-scanning existing code gaps on every uncoded row.
func nextGeneratedCode(
	ctx context.Context, repos repository.Repository, storeID uuid.UUID,
	nextSeq *int64, reserved map[string]bool,
) (string, error) {
	if *nextSeq == 0 {
		count, err := repos.Product.Count(ctx, storeID)
		if err != nil {
			return "", err
		}
		*nextSeq = count + 1
	}
	for range 10_000 {
		code := FormatGeneratedCode(*nextSeq)
		*nextSeq++
		if reserved[code] {
			continue
		}
		_, err := repos.Product.GetByCode(ctx, storeID, code)
		if errors.Is(err, domain.ErrNotFound) {
			reserved[code] = true
			return code, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", &domain.StateConflictError{Message: "tidak dapat membuat kode produk otomatis"}
}

func (r *ImportReport) fail(row int, field, msg, value string) {
	r.Failed++
	r.Errors = append(r.Errors, RowError{Row: row, Field: field, Message: msg, Value: value})
}

func ensureCategory(
	ctx context.Context, repos repository.Repository, storeID uuid.UUID, name string, cache map[string]int32,
) (*int32, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	key := strings.ToLower(name)
	if id, ok := cache[key]; ok {
		return &id, nil
	}
	existing, err := repos.Category.GetByName(ctx, storeID, name)
	if err == nil {
		cache[key] = existing.ID
		return &existing.ID, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	created, err := repos.Category.Create(ctx, domain.Category{
		StoreID: storeID, Name: name, Slug: Slugify(name),
	})
	if err != nil {
		return nil, err
	}
	cache[key] = created.ID
	return &created.ID, nil
}

func ensureUnit(
	ctx context.Context, repos repository.Repository, storeID uuid.UUID, name string, cache map[string]int32,
) (*int32, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	key := strings.ToLower(name)
	if id, ok := cache[key]; ok {
		return &id, nil
	}
	existing, err := repos.Unit.GetByName(ctx, storeID, name)
	if err == nil {
		cache[key] = existing.ID
		return &existing.ID, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	created, err := repos.Unit.Create(ctx, domain.Unit{
		StoreID: storeID, Name: name,
	})
	if err != nil {
		return nil, err
	}
	cache[key] = created.ID
	return &created.ID, nil
}
