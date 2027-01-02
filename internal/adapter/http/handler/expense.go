package handler

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"tunaique-cloud/internal/adapter/http/dto"
	"tunaique-cloud/internal/adapter/http/middleware"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/usecase"
)

// ExpenseHandler serves §9.8 (expenses and expense categories CRUD).
type ExpenseHandler struct {
	expenses   usecase.ExpenseUsecase
	maxPerPage int
}

func NewExpenseHandler(expenses usecase.ExpenseUsecase, maxPerPage int) *ExpenseHandler {
	return &ExpenseHandler{expenses: expenses, maxPerPage: maxPerPage}
}

func (h *ExpenseHandler) List(c *gin.Context) {
	page := httpx.ParsePage(c, h.maxPerPage)
	f := domain.ExpenseFilter{Page: page.Page, PerPage: page.PerPage}

	if raw := c.Query("from"); raw != "" {
		t, err := time.Parse("2006-01-02", raw)
		if err != nil {
			httpx.Fail(c, domain.NewValidation("from must be YYYY-MM-DD",
				domain.FieldError{Field: "from", Message: "must be YYYY-MM-DD"}))
			return
		}
		f.From = &t
	}
	if raw := c.Query("to"); raw != "" {
		t, err := time.Parse("2006-01-02", raw)
		if err != nil {
			httpx.Fail(c, domain.NewValidation("to must be YYYY-MM-DD",
				domain.FieldError{Field: "to", Message: "must be YYYY-MM-DD"}))
			return
		}
		f.To = &t
	}
	if raw := c.Query("categoryId"); raw != "" {
		id, err := parseOptionalInt32("categoryId", &raw)
		if err != nil {
			httpx.Fail(c, err)
			return
		}
		f.CategoryID = id
	}
	if search := c.Query("search"); search != "" {
		f.Search = &search
	}

	result, err := h.expenses.List(c.Request.Context(), middleware.MustActor(c), f)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Envelope[dto.ExpenseResponse]{
		Data: dto.ExpensesFrom(result.Items),
		Meta: httpx.Meta{
			Page: result.Page, PerPage: result.PerPage,
			Total: result.Total, TotalPages: result.TotalPages,
		},
	})
}

func (h *ExpenseHandler) Get(c *gin.Context) {
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	item, err := h.expenses.Get(c.Request.Context(), middleware.MustActor(c), id)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, dto.ExpenseFrom(item))
}

func (h *ExpenseHandler) Create(c *gin.Context) {
	var in dto.ExpenseRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	catID, err := parseOptionalInt32("categoryId", in.CategoryID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	created, err := h.expenses.Create(c.Request.Context(), middleware.MustActor(c), domain.ExpenseInput{
		CategoryID:  catID,
		Description: in.Description,
		Amount:      in.Amount,
		SpentOn:     in.SpentOn,
		PaidFrom:    domain.ExpensePaidFrom(in.PaidFrom),
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.Created(c, dto.ExpenseFrom(created))
}

func (h *ExpenseHandler) Update(c *gin.Context) {
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var in dto.ExpenseRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	catID, err := parseOptionalInt32("categoryId", in.CategoryID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	updated, err := h.expenses.Update(c.Request.Context(), middleware.MustActor(c), id, domain.ExpenseInput{
		CategoryID:  catID,
		Description: in.Description,
		Amount:      in.Amount,
		SpentOn:     in.SpentOn,
		PaidFrom:    domain.ExpensePaidFrom(in.PaidFrom),
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, dto.ExpenseFrom(updated))
}

func (h *ExpenseHandler) Delete(c *gin.Context) {
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	if err := h.expenses.Delete(c.Request.Context(), middleware.MustActor(c), id); err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *ExpenseHandler) CreateCategory(c *gin.Context) {
	var in dto.ExpenseCategoryRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	created, err := h.expenses.CreateCategory(c.Request.Context(), middleware.MustActor(c), in.Name)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.Created(c, dto.ExpenseCategoryFrom(created))
}

func (h *ExpenseHandler) UpdateCategory(c *gin.Context) {
	id, ok := pathInt32(c, "id")
	if !ok {
		return
	}
	var in dto.ExpenseCategoryRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	updated, err := h.expenses.UpdateCategory(c.Request.Context(), middleware.MustActor(c), id, in.Name)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, dto.ExpenseCategoryFrom(updated))
}

func (h *ExpenseHandler) DeleteCategory(c *gin.Context) {
	id, ok := pathInt32(c, "id")
	if !ok {
		return
	}
	if err := h.expenses.DeleteCategory(c.Request.Context(), middleware.MustActor(c), id); err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
