package dto

import (
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/usecase"
)

type CreateDiningTableRequest struct {
	Label string `json:"label"`
}

type UpdateDiningTableRequest struct {
	Label    *string `json:"label"`
	IsActive *bool   `json:"isActive"`
}

type DiningTableResponse struct {
	ID        uuid.UUID `json:"id"`
	StoreID   uuid.UUID `json:"storeId"`
	Label     string    `json:"label"`
	QRToken   string    `json:"qrToken"`
	IsActive  bool      `json:"isActive"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func DiningTableFrom(t domain.DiningTable) DiningTableResponse {
	return DiningTableResponse{
		ID:        t.ID,
		StoreID:   t.StoreID,
		Label:     t.Label,
		QRToken:   t.QRToken,
		IsActive:  t.IsActive,
		CreatedAt: t.CreatedAt,
		UpdatedAt: t.UpdatedAt,
	}
}

type TableOrderItemResponse struct {
	ID          uuid.UUID  `json:"id"`
	ProductID   *uuid.UUID `json:"productId"`
	ProductCode string     `json:"productCode"`
	ProductName string     `json:"productName"`
	Price       int64      `json:"price"`
	Qty         int        `json:"qty"`
	Note        string     `json:"note"`
}

type TableOrderResponse struct {
	ID            uuid.UUID                `json:"id"`
	StoreID       uuid.UUID                `json:"storeId"`
	TableID       uuid.UUID                `json:"tableId"`
	TableLabel    string                   `json:"tableLabel"`
	OrderNo       string                   `json:"orderNo"`
	Status        string                   `json:"status"`
	CustomerName  string                   `json:"customerName"`
	Note          string                   `json:"note"`
	Subtotal      int64                    `json:"subtotal"`
	TransactionID *uuid.UUID               `json:"transactionId"`
	Items         []TableOrderItemResponse `json:"items"`
	CreatedAt     time.Time                `json:"createdAt"`
	UpdatedAt     time.Time                `json:"updatedAt"`
}

func TableOrderFrom(o domain.TableOrder) TableOrderResponse {
	items := make([]TableOrderItemResponse, 0, len(o.Items))
	for _, it := range o.Items {
		items = append(items, TableOrderItemResponse{
			ID:          it.ID,
			ProductID:   it.ProductID,
			ProductCode: it.ProductCode,
			ProductName: it.ProductName,
			Price:       it.Price,
			Qty:         it.Qty,
			Note:        it.Note,
		})
	}
	return TableOrderResponse{
		ID:            o.ID,
		StoreID:       o.StoreID,
		TableID:       o.TableID,
		TableLabel:    o.TableLabel,
		OrderNo:       o.OrderNo,
		Status:        o.Status,
		CustomerName:  o.CustomerName,
		Note:          o.Note,
		Subtotal:      o.Subtotal,
		TransactionID: o.TransactionID,
		Items:         items,
		CreatedAt:     o.CreatedAt,
		UpdatedAt:     o.UpdatedAt,
	}
}

type UpdateTableOrderStatusRequest struct {
	Status        string     `json:"status"`
	TransactionID *uuid.UUID `json:"transactionId"`
}

type PublicOrderItemRequest struct {
	ProductID uuid.UUID `json:"productId"`
	Qty       int       `json:"qty"`
	Note      string    `json:"note"`
}

type CreatePublicOrderRequest struct {
	CustomerName string                   `json:"customerName"`
	Note         string                   `json:"note"`
	Items        []PublicOrderItemRequest `json:"items"`
}

type PublicMenuProduct struct {
	ID          uuid.UUID `json:"id"`
	CategoryID  *string   `json:"categoryId"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	SellPrice   int64     `json:"sellPrice"`
	ImageURL    string    `json:"imageUrl"`
	Description string    `json:"description"`
	Stock       int       `json:"stock"`
}

type PublicMenuCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type PublicMenuResponse struct {
	StoreName  string               `json:"storeName"`
	StoreLogo  string               `json:"storeLogo"`
	Currency   string               `json:"currency"`
	TableLabel string               `json:"tableLabel"`
	Categories []PublicMenuCategory `json:"categories"`
	Products   []PublicMenuProduct  `json:"products"`
}

func PublicMenuFrom(v usecase.PublicMenuView, mediaURLFor func(string) string) PublicMenuResponse {
	cats := make([]PublicMenuCategory, 0, len(v.Categories))
	for _, c := range v.Categories {
		if !c.IsActive {
			continue
		}
		cats = append(cats, PublicMenuCategory{ID: formatInt32(c.ID), Name: c.Name})
	}
	prods := make([]PublicMenuProduct, 0, len(v.Products))
	for _, p := range v.Products {
		if !p.IsActive {
			continue
		}
		img := p.ImageURL
		if img != "" && mediaURLFor != nil && IsStoredMediaKey(img) {
			img = mediaURLFor(img)
		}
		prods = append(prods, PublicMenuProduct{
			ID:          p.ID,
			CategoryID:  formatInt32Ptr(p.CategoryID),
			Code:        p.Code,
			Name:        p.Name,
			SellPrice:   p.SellPrice,
			ImageURL:    img,
			Description: p.Description,
			Stock:       p.Stock,
		})
	}
	return PublicMenuResponse{
		StoreName:  v.StoreName,
		StoreLogo:  v.StoreLogo,
		Currency:   v.Currency,
		TableLabel: v.TableLabel,
		Categories: cats,
		Products:   prods,
	}
}

// IsStoredMediaKey reports whether raw is a relative object-storage key rather than a URL,
// data URI, or rooted path.
func IsStoredMediaKey(raw string) bool {
	return !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") &&
		!strings.HasPrefix(raw, "data:") && !strings.HasPrefix(raw, "/")
}
