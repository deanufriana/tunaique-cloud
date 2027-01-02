package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"tunaique-cloud/internal/adapter/http/dto"
	"tunaique-cloud/internal/adapter/http/middleware"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/usecase"
)

// CatalogueHandler serves §9.4 (categories and units) and §9.8's expense categories.
type CatalogueHandler struct {
	cat        usecase.CatalogueUsecase
	maxPerPage int
}

func NewCatalogueHandler(cat usecase.CatalogueUsecase, maxPerPage int) *CatalogueHandler {
	return &CatalogueHandler{cat: cat, maxPerPage: maxPerPage}
}

func (h *CatalogueHandler) SuggestCategories(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	names, err := h.cat.SuggestCategoryNames(c.Request.Context(), middleware.MustActor(c), c.Query("q"), limit)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": names})
}

func (h *CatalogueHandler) SuggestUnits(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	names, err := h.cat.SuggestUnitNames(c.Request.Context(), middleware.MustActor(c), c.Query("q"), limit)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": names})
}

func (h *CatalogueHandler) ListCategories(c *gin.Context) {
	ctx := c.Request.Context()

	page := httpx.ParsePage(c, h.maxPerPage)
	search := c.Query("search")
	f := domain.CategoryFilter{Page: page.Page, PerPage: page.PerPage}
	if search != "" {
		f.Search = &search
	}

	result, err := h.cat.ListCategories(ctx, middleware.MustActor(c), f)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	data := make([]dto.CategoryResponse, 0, len(result.Items))
	for _, item := range result.Items {
		data = append(data, dto.CategoryFrom(item))
	}
	c.JSON(http.StatusOK, httpx.Envelope[dto.CategoryResponse]{
		Data: data,
		Meta: httpx.Meta{
			Page: result.Page, PerPage: result.PerPage,
			Total: result.Total, TotalPages: result.TotalPages,
		},
	})
}

func (h *CatalogueHandler) CreateCategory(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.CategoryRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	created, err := h.cat.CreateCategory(ctx, middleware.MustActor(c), in.Name)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.Created(c, dto.CategoryFrom(created))
}

func (h *CatalogueHandler) UpdateCategory(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathInt32(c, "id")
	if !ok {
		return
	}
	var in dto.CategoryRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	updated, err := h.cat.UpdateCategory(ctx, middleware.MustActor(c), id, in.Name)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, dto.CategoryFrom(updated))
}

func (h *CatalogueHandler) DeleteCategory(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathInt32(c, "id")
	if !ok {
		return
	}
	if err := h.cat.DeleteCategory(ctx, middleware.MustActor(c), id); err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *CatalogueHandler) ListUnits(c *gin.Context) {
	ctx := c.Request.Context()

	page := httpx.ParsePage(c, h.maxPerPage)
	search := c.Query("search")
	f := domain.UnitFilter{Page: page.Page, PerPage: page.PerPage}
	if search != "" {
		f.Search = &search
	}

	result, err := h.cat.ListUnits(ctx, middleware.MustActor(c), f)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	data := make([]dto.UnitResponse, 0, len(result.Items))
	for _, item := range result.Items {
		data = append(data, dto.UnitFrom(item))
	}
	c.JSON(http.StatusOK, httpx.Envelope[dto.UnitResponse]{
		Data: data,
		Meta: httpx.Meta{
			Page: result.Page, PerPage: result.PerPage,
			Total: result.Total, TotalPages: result.TotalPages,
		},
	})
}

func (h *CatalogueHandler) CreateUnit(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.UnitRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	created, err := h.cat.CreateUnit(ctx, middleware.MustActor(c), in.Name)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.Created(c, dto.UnitFrom(created))
}

func (h *CatalogueHandler) UpdateUnit(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathInt32(c, "id")
	if !ok {
		return
	}
	var in dto.UnitRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	updated, err := h.cat.UpdateUnit(ctx, middleware.MustActor(c), id, in.Name)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, dto.UnitFrom(updated))
}

func (h *CatalogueHandler) DeleteUnit(c *gin.Context) {
	ctx := c.Request.Context()

	id, ok := pathInt32(c, "id")
	if !ok {
		return
	}
	if err := h.cat.DeleteUnit(ctx, middleware.MustActor(c), id); err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListExpenseCategories handles GET /expense-categories. Defined here because it shares
// the catalogue service; the expenses phase adds the write endpoints.
func (h *CatalogueHandler) ListExpenseCategories(c *gin.Context) {
	ctx := c.Request.Context()

	items, err := h.cat.ListExpenseCategories(ctx, middleware.MustActor(c))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	data := make([]dto.ExpenseCategoryResponse, 0, len(items))
	for _, item := range items {
		data = append(data, dto.ExpenseCategoryFrom(item))
	}
	c.JSON(http.StatusOK, httpx.Envelope[dto.ExpenseCategoryResponse]{Data: data})
}
