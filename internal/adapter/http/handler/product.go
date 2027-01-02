package handler

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"tunaique-cloud/internal/adapter/http/dto"
	"tunaique-cloud/internal/adapter/http/middleware"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/usecase"
)

// ProductHandler serves §9.5.
type ProductHandler struct {
	products   usecase.ProductUsecase
	stock      usecase.StockUsecase
	idem       *usecase.IdempotencyGuard
	maxExcel   int64
	maxPerPage int
	urlFor     func(string) string
}

// NewProductHandler builds the handler.
func NewProductHandler(
	products usecase.ProductUsecase, stock usecase.StockUsecase, idem *usecase.IdempotencyGuard,
	maxExcel int64, maxPerPage int, urlFor func(string) string,
) *ProductHandler {
	return &ProductHandler{
		products: products, stock: stock, idem: idem, maxExcel: maxExcel, maxPerPage: maxPerPage, urlFor: urlFor,
	}
}

// productFilterFrom builds the §9.5 query from the request.
func productFilterFrom(c *gin.Context, maxPerPage int) domain.ProductFilter {
	page := httpx.ParsePage(c, maxPerPage)
	f := domain.ProductFilter{
		Sort:    c.Query("sort"),
		Page:    page.Page,
		PerPage: page.PerPage,
	}
	if s := strings.TrimSpace(c.Query("search")); s != "" {
		f.Search = &s
	}
	if v := c.Query("categoryId"); v != "" {
		if id, err := parseOptionalInt32("categoryId", &v); err == nil && id != nil {
			f.CategoryID = id
		}
	}
	if v := c.Query("isActive"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			f.IsActive = &b
		}
	}
	if v := c.Query("lowStock"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			f.LowStock = &b
		}
	}
	return f
}

// List handles GET /products.
func (h *ProductHandler) List(c *gin.Context) {
	ctx := c.Request.Context()
	actor := middleware.MustActor(c)

	page, err := h.products.List(ctx, actor, productFilterFrom(c, h.maxPerPage))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Envelope[dto.ProductResponse]{
		Data: signProductImages(dto.ProductsFromForRole(page.Items, actor.Role), h.urlFor),
		Meta: httpx.Meta{
			Page: page.Page, PerPage: page.PerPage,
			Total: page.Total, TotalPages: page.TotalPages,
		},
	})
}

// LowStock handles GET /products/low-stock.
func (h *ProductHandler) LowStock(c *gin.Context) {
	ctx := c.Request.Context()
	actor := middleware.MustActor(c)

	limit := limitParam(c, 100)
	items, err := h.products.LowStock(ctx, actor, limit)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Envelope[dto.ProductResponse]{Data: signProductImages(dto.ProductsFromForRole(items, actor.Role), h.urlFor)})
}

// LookupGlobal handles GET /products/lookup.
func (h *ProductHandler) LookupGlobal(c *gin.Context) {
	ctx := c.Request.Context()
	barcode := strings.TrimSpace(c.Query("barcode"))
	if barcode == "" {
		httpx.Fail(c, domain.NewValidation("barcode query parameter is required",
			domain.FieldError{Field: "barcode", Message: "cannot be empty"}))
		return
	}
	p, err := h.products.LookupGlobal(ctx, middleware.MustActor(c), barcode)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, dto.GlobalProductFrom(p))
}

// Get handles GET /products/:id.
func (h *ProductHandler) Get(c *gin.Context) {

	ctx := c.Request.Context()

	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	actor := middleware.MustActor(c)
	p, err := h.products.Get(ctx, actor, id)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, signProductImage(dto.ProductFromForRole(p, actor.Role), h.urlFor))
}

// Create handles POST /products.
func (h *ProductHandler) Create(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.ProductRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	// §9.5: stock is never accepted here either. Opening stock goes through the ledger.
	if in.Stock != nil {
		httpx.Fail(c, domain.NewValidation("stock must be set through the stock ledger",
			domain.FieldError{
				Field:   "stock",
				Message: "use POST /products/{id}/stock-adjust or openingStock",
			}))
		return
	}
	if err := validateClientImageURL(in.ImageURL); err != nil {
		httpx.Fail(c, err)
		return
	}

	catID, err := parseOptionalInt32("categoryId", in.CategoryID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	unitID, err := parseOptionalInt32("unitId", in.UnitID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	actor := middleware.MustActor(c)
	key := c.GetHeader(httpx.HeaderIdempotency)
	input := domain.NewProductInput{
		ID: in.ID, Code: in.Code, Barcode: in.Barcode, Name: in.Name,
		CategoryID: catID, UnitID: unitID,
		BuyPrice: in.BuyPrice, SellPrice: in.SellPrice, MinStock: in.MinStock,
		IsActive: in.IsActive, ImageURL: in.ImageURL, Description: in.Description,
		OpeningStock: in.OpeningStock,
	}

	outcome, err := h.idem.Do(ctx, usecase.Request{
		StoreID:  actor.StoreID,
		Endpoint: "POST /products",
		Key:      key,
		Body:     in,
	}, func(ctx context.Context) (int, any, error) {
		created, err := h.products.Create(ctx, actor, input)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusCreated, signProductImage(dto.ProductFromForRole(created, actor.Role), h.urlFor), nil
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	writeOutcome(c, outcome)
}

// Update handles PATCH /products/:id.
func (h *ProductHandler) Update(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	rawBody, err := io.ReadAll(c.Request.Body)
	if err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	var in dto.UpdateProductRequest
	if err := json.Unmarshal(rawBody, &in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	// Detect explicit JSON null keys so {"categoryId": null} clears the reference instead
	// of looking identical to an omitted field.
	var rawKeys map[string]jsontext.Value
	_ = json.Unmarshal(rawBody, &rawKeys)
	isExplicitNull := func(field string) bool {
		val, exists := rawKeys[field]
		return exists && bytes.Equal(bytes.TrimSpace(val), []byte("null"))
	}
	// §9.5 mandates a 400 naming the field, so the mistake is explicit rather than a
	// silently ignored value.
	if in.Stock != nil {
		httpx.Fail(c, domain.NewValidation("stock cannot be set here",
			domain.FieldError{
				Field:   "stock",
				Message: "use POST /products/{id}/stock-adjust",
			}))
		return
	}
	if in.ImageURL != nil {
		if err := validateClientImageURL(*in.ImageURL); err != nil {
			httpx.Fail(c, err)
			return
		}
	}

	patch := domain.ProductPatch{
		Code: in.Code, Barcode: in.Barcode, Name: in.Name,
		BuyPrice: in.BuyPrice, SellPrice: in.SellPrice, MinStock: in.MinStock,
		IsActive: in.IsActive, ImageURL: in.ImageURL, Description: in.Description,
		ClearFields: domain.CategoryClear{
			Category: in.CategoryID != nil || isExplicitNull("categoryId"),
			Unit:     in.UnitID != nil || isExplicitNull("unitId"),
		},
	}
	catID, err := parseOptionalInt32("categoryId", in.CategoryID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	unitID, err := parseOptionalInt32("unitId", in.UnitID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	if catID != nil {
		patch.CategoryID = catID
	}
	if unitID != nil {
		patch.UnitID = unitID
	}

	actor := middleware.MustActor(c)
	key := c.GetHeader(httpx.HeaderIdempotency)

	outcome, err := h.idem.Do(ctx, usecase.Request{
		StoreID:  actor.StoreID,
		Endpoint: "PATCH /products/{id}",
		Key:      key,
		Body:     map[string]any{"productId": id.String(), "patch": in},
	}, func(ctx context.Context) (int, any, error) {
		updated, err := h.products.Update(ctx, actor, id, patch)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, signProductImage(dto.ProductFromForRole(updated, actor.Role), h.urlFor), nil
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	writeOutcome(c, outcome)
}

// UpdatePricing handles PATCH /products/:id/pricing with a mandatory audit reason (RBAC §7.2).
func (h *ProductHandler) UpdatePricing(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var in struct {
		Price     *int64 `json:"price"`
		SellPrice *int64 `json:"sellPrice"`
		BuyPrice  *int64 `json:"buyPrice"`
		MinPrice  *int64 `json:"minPrice"`
		Reason    string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	sellPrice := in.SellPrice
	if sellPrice == nil {
		sellPrice = in.Price
	}
	actor := middleware.MustActor(c)
	updated, auditRow, err := h.products.UpdatePricing(ctx, actor, id, domain.ProductPricingPatch{
		SellPrice: sellPrice,
		BuyPrice:  in.BuyPrice,
		MinPrice:  in.MinPrice,
		Reason:    in.Reason,
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, gin.H{
		"product": signProductImage(dto.ProductFromForRole(updated, actor.Role), h.urlFor),
		"auditId": auditRow.ID,
	})
}

// Delete handles DELETE /products/:id. Always a soft delete (§6.3).
func (h *ProductHandler) Delete(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	softDeleted, err := h.products.Delete(ctx, middleware.MustActor(c), id)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, dto.SoftDeleteResponse{
		SoftDeleted: softDeleted,
		Note:        "produk dihapus secara soft; riwayat transaksi tetap utuh",
	})
}

// StockAdjust handles POST /products/:id/stock-adjust. Requires Idempotency-Key (§9.5).
func (h *ProductHandler) StockAdjust(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var in dto.StockAdjustRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}

	actor := middleware.MustActor(c)
	endpoint := "POST /products/{id}/stock-adjust"
	key := c.GetHeader(httpx.HeaderIdempotency)

	outcome, err := h.idem.Do(ctx, usecase.Request{
		StoreID:  actor.StoreID,
		Endpoint: endpoint,
		Key:      key,
		Body:     map[string]any{"productId": id.String(), "type": in.Type, "targetQty": in.TargetQty, "delta": in.Delta, "note": in.Note},
	}, func(ctx context.Context) (int, any, error) {
		p, err := h.stock.Adjust(ctx, actor, id, domain.StockAdjustInput{
			Type:      domain.MovementType(in.Type),
			TargetQty: in.TargetQty,
			Delta:     in.Delta,
			Note:      in.Note,
		})
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, signProductImage(dto.ProductFromForRole(p, actor.Role), h.urlFor), nil
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	writeOutcome(c, outcome)
}

// Movements handles GET /products/:id/movements: the ledger for one product.
func (h *ProductHandler) Movements(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	items, err := h.stock.Movements(ctx, middleware.MustActor(c), id, limitParam(c, 50))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Envelope[dto.StockMovementResponse]{
		Data: dto.MovementsFrom(items),
	})
}

// Export handles GET /products/export, honouring the active filters.
func (h *ProductHandler) Export(c *gin.Context) {
	ctx := c.Request.Context()

	data, contentType, err := h.products.ExportBytes(ctx, middleware.MustActor(c), productFilterFrom(c, h.maxPerPage))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	download(c, contentType, "barang.xlsx", data)
}

// ImportTemplate handles GET /products/import-template.
func (h *ProductHandler) ImportTemplate(c *gin.Context) {
	data, err := usecase.ImportTemplate()
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	download(c,
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"template-import-barang.xlsx", data)
}

// Import handles POST /products/import. Idempotent via the Idempotency-Key header (§9.5).
func (h *ProductHandler) Import(c *gin.Context) {
	ctx := c.Request.Context()

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		httpx.Fail(c, domain.NewValidation("file is required",
			domain.FieldError{Field: "file", Message: "multipart field \"file\" is required"}))
		return
	}
	defer func() { _ = file.Close() }()

	if header.Size > h.maxExcel {
		httpx.Fail(c, domain.ErrPayloadTooLarge)
		return
	}
	name := strings.ToLower(header.Filename)
	if !strings.HasSuffix(name, ".xlsx") {
		httpx.Fail(c, domain.ErrUnsupportedMediaType)
		return
	}

	// Read one byte past the limit so an oversized stream is rejected instead of truncated.
	data, err := io.ReadAll(io.LimitReader(file, h.maxExcel+1))
	if err != nil {
		httpx.Fail(c, domain.NewValidation("file could not be read",
			domain.FieldError{Field: "file", Message: err.Error()}))
		return
	}
	if int64(len(data)) > h.maxExcel {
		httpx.Fail(c, domain.ErrPayloadTooLarge)
		return
	}

	actor := middleware.MustActor(c)
	key := c.GetHeader(httpx.HeaderIdempotency)

	// A spreadsheet has no struct to canonicalise, so the hash is over the raw bytes.
	outcome, err := h.idem.Do(ctx, usecase.Request{
		StoreID:  actor.StoreID,
		Endpoint: "POST /products/import",
		Key:      key,
		Body:     nil,
		HashBody: usecase.HashBody(data),
	}, func(ctx context.Context) (int, any, error) {
		report, err := h.products.ImportProducts(ctx, actor, data, header.Filename)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, report, nil
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	writeOutcome(c, outcome)
}

func limitParam(c *gin.Context, def int) int {
	raw := c.Query("limit")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return def
	}
	return min(n, 500)
}

// validateClientImageURL restricts JSON-supplied product imageUrl values to empty or https://
// so callers cannot point a product at another tenant's local storage key.
func validateClientImageURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if !strings.HasPrefix(trimmed, "https://") {
		return domain.NewValidation("invalid image url",
			domain.FieldError{Field: "imageUrl", Message: "must be a valid https:// URL or uploaded via POST /products/{id}/image"})
	}
	return nil
}
