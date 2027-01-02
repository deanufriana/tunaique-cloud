package dto

import (
	"strconv"
	"uuid"

	"tunaique-cloud/internal/domain"
)

func formatInt32(id int32) string {
	return strconv.FormatInt(int64(id), 10)
}

func formatInt32Ptr(id *int32) *string {
	if id == nil {
		return nil
	}
	return new(formatInt32(*id))
}

type CategoryRequest struct {
	Name string `json:"name" binding:"required"`
}

type UnitRequest struct {
	Name string `json:"name" binding:"required"`
}

type CategoryResponse struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Slug      string  `json:"slug"`
	IsActive  bool    `json:"isActive"`
	ServerSeq int64   `json:"serverSeq"`
	DeletedAt *string `json:"deletedAt,omitempty"`
}

type UnitResponse struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ServerSeq int64   `json:"serverSeq"`
	DeletedAt *string `json:"deletedAt,omitempty"`
}

type ExpenseCategoryResponse struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Slug      string  `json:"slug"`
	IsActive  bool    `json:"isActive"`
	ServerSeq int64   `json:"serverSeq"`
	DeletedAt *string `json:"deletedAt,omitempty"`
}

// ProductRequest rejects Stock on create/update; use OpeningStock or stock-adjust (§5.5, §9.5).
type ProductRequest struct {
	ID           *uuid.UUID `json:"id"`
	Code         *string    `json:"code"`
	Barcode      string     `json:"barcode"`
	Name         string     `json:"name" binding:"required"`
	CategoryID   *string    `json:"categoryId"`
	UnitID       *string    `json:"unitId"`
	BuyPrice     int64      `json:"buyPrice"`
	SellPrice    int64      `json:"sellPrice"`
	MinStock     int        `json:"minStock"`
	IsActive     *bool      `json:"isActive"`
	ImageURL     string     `json:"imageUrl"`
	Description  string     `json:"description"`
	OpeningStock int        `json:"openingStock"`
	Stock        *int       `json:"stock"` // accepted only to return a field-specific error
}

type UpdateProductRequest struct {
	Code        *string `json:"code"`
	Barcode     *string `json:"barcode"`
	Name        *string `json:"name"`
	CategoryID  *string `json:"categoryId"`
	UnitID      *string `json:"unitId"`
	BuyPrice    *int64  `json:"buyPrice"`
	SellPrice   *int64  `json:"sellPrice"`
	MinStock    *int    `json:"minStock"`
	IsActive    *bool   `json:"isActive"`
	ImageURL    *string `json:"imageUrl"`
	Description *string `json:"description"`
	Stock       *int    `json:"stock"`
}

type ProductResponse struct {
	ID           uuid.UUID `json:"id"`
	Code         string    `json:"code"`
	Barcode      string    `json:"barcode"`
	Name         string    `json:"name"`
	CategoryID   *string   `json:"categoryId,omitempty"`
	CategoryName string    `json:"categoryName,omitempty"`
	UnitID       *string   `json:"unitId,omitempty"`
	UnitName     string    `json:"unitName,omitempty"`
	BuyPrice     int64     `json:"buyPrice"`
	SellPrice    int64     `json:"sellPrice"`
	Stock        int       `json:"stock"`
	MinStock     int       `json:"minStock"`
	IsActive     bool      `json:"isActive"`
	IsLowStock   bool      `json:"isLowStock"`
	ImageURL     string    `json:"imageUrl"`
	Description  string    `json:"description"`
	CreatedAt    string    `json:"createdAt"`
	UpdatedAt    string    `json:"updatedAt"`
	DeletedAt    *string   `json:"deletedAt,omitempty"`
}

type StockAdjustRequest struct {
	Type      string `json:"type" binding:"required"`
	TargetQty *int   `json:"targetQty"`
	Delta     *int   `json:"delta"`
	Note      string `json:"note"`
}

type StockMovementResponse struct {
	ID         string     `json:"id"`
	ProductID  uuid.UUID  `json:"productId"`
	Type       string     `json:"type"`
	QtyDelta   int        `json:"qtyDelta"`
	StockAfter int        `json:"stockAfter"`
	RefType    string     `json:"refType"`
	Note       string     `json:"note"`
	CreatedBy  *uuid.UUID `json:"createdBy,omitempty"`
	CreatedAt  string     `json:"createdAt"`
}

type SoftDeleteResponse struct {
	SoftDeleted bool   `json:"softDeleted"`
	Note        string `json:"note,omitempty"`
}

func CategoryFrom(c domain.Category) CategoryResponse {
	return CategoryResponse{
		ID: formatInt32(c.ID), Name: c.Name, Slug: c.Slug,
		IsActive: c.IsActive, ServerSeq: c.ServerSeq,
		DeletedAt: formatTimePtr(c.DeletedAt),
	}
}

func UnitFrom(u domain.Unit) UnitResponse {
	return UnitResponse{
		ID: formatInt32(u.ID), Name: u.Name, ServerSeq: u.ServerSeq,
		DeletedAt: formatTimePtr(u.DeletedAt),
	}
}

func ExpenseCategoryFrom(c domain.ExpenseCategory) ExpenseCategoryResponse {
	return ExpenseCategoryResponse{
		ID: formatInt32(c.ID), Name: c.Name, Slug: c.Slug,
		IsActive: c.IsActive, ServerSeq: c.ServerSeq,
		DeletedAt: formatTimePtr(c.DeletedAt),
	}
}

func ProductFrom(p domain.Product) ProductResponse {
	return ProductResponse{
		ID:           p.ID,
		Code:         p.Code,
		Barcode:      p.Barcode,
		Name:         p.Name,
		CategoryID:   formatInt32Ptr(p.CategoryID),
		CategoryName: p.CategoryName,
		UnitID:       formatInt32Ptr(p.UnitID),
		UnitName:     p.UnitName,
		BuyPrice:     p.BuyPrice,
		SellPrice:    p.SellPrice,
		Stock:        p.Stock,
		MinStock:     p.MinStock,
		IsActive:     p.IsActive,
		IsLowStock:   p.LowStock(), // §6.3
		ImageURL:     p.ImageURL,
		Description:  p.Description,
		CreatedAt:    p.CreatedAt.Format(rfc3339),
		UpdatedAt:    p.UpdatedAt.Format(rfc3339),
		DeletedAt:    formatTimePtr(p.DeletedAt),
	}
}

// ProductFromForRole strips buyPrice for kasir callers so cost data stays private (RBAC §7.3).
func ProductFromForRole(p domain.Product, role domain.Role) ProductResponse {
	resp := ProductFrom(p)
	if !role.AtLeast(domain.RoleAdmin) {
		resp.BuyPrice = 0
	}
	return resp
}

func ProductsFrom(items []domain.Product) []ProductResponse {
	out := make([]ProductResponse, 0, len(items))
	for _, p := range items {
		out = append(out, ProductFrom(p))
	}
	return out
}

// ProductsFromForRole maps products while stripping buyPrice for kasir callers (RBAC §7.3).
func ProductsFromForRole(items []domain.Product, role domain.Role) []ProductResponse {
	out := make([]ProductResponse, 0, len(items))
	for _, p := range items {
		out = append(out, ProductFromForRole(p, role))
	}
	return out
}

func MovementFrom(m domain.StockMovement) StockMovementResponse {
	return StockMovementResponse{
		ID:         strconv.FormatInt(m.ID, 10),
		ProductID:  m.ProductID,
		Type:       string(m.Type),
		QtyDelta:   m.QtyDelta,
		StockAfter: m.StockAfter,
		RefType:    m.RefType,
		Note:       m.Note,
		CreatedBy:  m.CreatedBy,
		CreatedAt:  m.CreatedAt.Format(rfc3339),
	}
}

func MovementsFrom(items []domain.StockMovement) []StockMovementResponse {
	out := make([]StockMovementResponse, 0, len(items))
	for _, m := range items {
		out = append(out, MovementFrom(m))
	}
	return out
}

type GlobalProductResponse struct {
	Barcode  string `json:"barcode"`
	Name     string `json:"name"`
	Code     string `json:"code"`
	ImageURL string `json:"imageUrl,omitempty"`
}

func GlobalProductFrom(p domain.GlobalProduct) GlobalProductResponse {
	return GlobalProductResponse{
		Barcode:  p.Barcode,
		Name:     p.Name,
		Code:     p.Code,
		ImageURL: p.ImageURL,
	}
}
