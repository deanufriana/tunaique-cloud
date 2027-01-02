package handler

import (
	"context"
	"net/http"
	"strconv"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	"tunaique-cloud/internal/adapter/http/dto"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/usecase"
)

// AdminHandler serves the Super Admin surface (BR-002, BR-003, BR-005, BR-006).
type AdminHandler struct {
	admin      usecase.AdminUsecase
	idem       *usecase.IdempotencyGuard
	maxPerPage int
}

func NewAdminHandler(admin usecase.AdminUsecase, idem *usecase.IdempotencyGuard, maxPerPage int) *AdminHandler {
	if maxPerPage <= 0 || maxPerPage > usecase.MaxAdminPerPage {
		maxPerPage = usecase.MaxAdminPerPage
	}
	return &AdminHandler{admin: admin, idem: idem, maxPerPage: maxPerPage}
}

func (h *AdminHandler) ListTenants(c *gin.Context) {
	ctx := c.Request.Context()
	page := httpx.ParsePage(c, h.maxPerPage)

	in := usecase.TenantFilterInput{
		Search:       c.Query("search"),
		LicenseState: c.Query("licenseState"),
		Mode:         c.Query("mode"),
		SyncStatus:   c.Query("syncStatus"),
		City:         c.Query("city"),
		Province:     c.Query("province"),
		Page:         page.Page,
		PerPage:      page.PerPage,
	}
	if raw := c.Query("isActive"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			httpx.Fail(c, domain.NewValidation("invalid isActive",
				domain.FieldError{Field: "isActive", Message: "must be true or false"}))
			return
		}
		in.IsActive = &v
	}
	if raw := c.Query("createdFrom"); raw != "" {
		t, err := parseDateParam(raw, false)
		if err != nil {
			httpx.Fail(c, invalidDate("createdFrom"))
			return
		}
		in.CreatedFrom = t
	}
	if raw := c.Query("createdTo"); raw != "" {
		t, err := parseDateParam(raw, true)
		if err != nil {
			httpx.Fail(c, invalidDate("createdTo"))
			return
		}
		in.CreatedTo = t
	}

	out, err := h.admin.ListTenants(ctx, authInput(c), in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Envelope[usecase.TenantSummary]{
		Data: out.Data,
		Meta: httpx.Meta{
			Page: out.Page, PerPage: out.PerPage, Total: out.Total,
			TotalPages: totalPages(out.Total, out.PerPage), HasMore: out.HasMore,
		},
	})
}

func (h *AdminHandler) GetTenant(c *gin.Context) {
	ctx := c.Request.Context()
	storeID, ok := storeIDParam(c)
	if !ok {
		return
	}
	out, err := h.admin.GetTenant(ctx, authInput(c), storeID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, out)
}

// ProvisionTenant is idempotent (BR-003).
func (h *AdminHandler) ProvisionTenant(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.ProvisionTenantRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	body := usecase.ProvisionTenantInput{
		Store:    in.Store.ToUsecase(),
		OwnerID:  in.OwnerID,
		Username: in.Username,
		Email:    in.Email,
		FullName: in.FullName,
		Phone:    in.Phone,
		Password: in.Password,
	}
	if in.License != nil {
		body.License = in.License.ToUsecase()
	}

	outcome, err := h.idem.Do(ctx, usecase.Request{
		Endpoint: "POST /admin/stores",
		Key:      c.GetHeader(httpx.HeaderIdempotency),
		Body:     body,
	}, func(ctx context.Context) (int, any, error) {
		detail, err := h.admin.ProvisionTenant(ctx, authInput(c), body)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusCreated, detail, nil
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	if outcome.Replayed {
		c.Header(httpx.HeaderIdemReplayed, "true")
	}
	c.Data(outcome.Status, "application/json; charset=utf-8", outcome.Body)
}

func (h *AdminHandler) UpdateTenant(c *gin.Context) {
	ctx := c.Request.Context()
	storeID, ok := storeIDParam(c)
	if !ok {
		return
	}
	var in dto.UpdateTenantRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	store, err := h.admin.UpdateTenant(ctx, authInput(c), storeID, in.ToUsecase())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, dto.StoreFrom(store))
}

func (h *AdminHandler) TenantLicense(c *gin.Context) {
	ctx := c.Request.Context()
	storeID, ok := storeIDParam(c)
	if !ok {
		return
	}
	view, err := h.admin.TenantLicense(ctx, authInput(c), storeID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, view)
}

func (h *AdminHandler) SetTenantLicense(c *gin.Context) {
	ctx := c.Request.Context()
	storeID, ok := storeIDParam(c)
	if !ok {
		return
	}
	var in dto.SetLicenseRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	view, err := h.admin.SetTenantLicense(ctx, authInput(c), storeID, *in.ToUsecase())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, view)
}

func (h *AdminHandler) RevokeTenantLicense(c *gin.Context) {
	ctx := c.Request.Context()
	storeID, ok := storeIDParam(c)
	if !ok {
		return
	}
	var in dto.RevokeLicenseRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	if err := h.admin.RevokeTenantLicense(ctx, authInput(c), storeID, in.Reason); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, gin.H{"status": "revoked", "storeId": storeID})
}

func (h *AdminHandler) TenantDevices(c *gin.Context) {
	ctx := c.Request.Context()
	storeID, ok := storeIDParam(c)
	if !ok {
		return
	}
	devices, err := h.admin.TenantDevices(ctx, authInput(c), storeID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, gin.H{"data": devices})
}

func (h *AdminHandler) ReleaseSeat(c *gin.Context) {
	ctx := c.Request.Context()
	storeID, ok := storeIDParam(c)
	if !ok {
		return
	}
	deviceID, err := uuid.Parse(c.Param("deviceId"))
	if err != nil {
		httpx.Fail(c, domain.NewValidation("invalid deviceId",
			domain.FieldError{Field: "deviceId", Message: "must be a uuid"}))
		return
	}
	var in dto.ReleaseSeatRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	err = h.admin.ReleaseSeat(ctx, authInput(c), storeID, deviceID, in.ToUsecase())
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, gin.H{
		"status": "released", "deviceId": deviceID,
		"pendingDataOnTerminal": "stranded",
	})
}

func (h *AdminHandler) ListLicenseKeys(c *gin.Context) {
	ctx := c.Request.Context()
	page := httpx.ParsePage(c, h.maxPerPage)

	var used *bool
	if raw := c.Query("used"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			httpx.Fail(c, domain.NewValidation("invalid used",
				domain.FieldError{Field: "used", Message: "must be true or false"}))
			return
		}
		used = &v
	}
	out, err := h.admin.ListLicenseKeys(ctx, authInput(c), usecase.LicenseKeyFilter{
		Used: used, Page: page.Page, PerPage: page.PerPage,
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Envelope[usecase.LicenseKeyDTO]{Data: out.Data})
}

func (h *AdminHandler) ListAudit(c *gin.Context) {
	ctx := c.Request.Context()
	storeID, ok := storeIDParam(c)
	if !ok {
		return
	}
	in := usecase.AuditQuery{
		Action:     c.Query("action"),
		EntityType: c.Query("entityType"),
		Limit:      httpx.ParsePage(c, h.maxPerPage).PerPage,
	}
	if raw := c.Query("actorId"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			httpx.Fail(c, domain.NewValidation("invalid actorId",
				domain.FieldError{Field: "actorId", Message: "must be a uuid"}))
			return
		}
		in.ActorID = &id
	}
	if raw := c.Query("after"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			httpx.Fail(c, invalidDate("after"))
			return
		}
		in.AfterTime = &t
		if id, err := strconv.ParseInt(c.Query("afterId"), 10, 64); err == nil && id > 0 {
			in.AfterID = &id
		}
	}
	page, err := h.admin.ListAudit(ctx, authInput(c), storeID, in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	var cursor string
	if page.NextCursor != nil {
		cursor = page.NextCursor.CreatedAt.UTC().Format(time.RFC3339) + "|" + strconv.FormatInt(page.NextCursor.ID, 10)
	}
	c.JSON(http.StatusOK, httpx.CursorEnvelope[usecase.AuditEntry]{Data: page.Data, NextCursor: cursor})
}

func storeIDParam(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("storeId"))
	if err != nil {
		httpx.Fail(c, domain.NewValidation("invalid storeId",
			domain.FieldError{Field: "storeId", Message: "must be a uuid"}))
		return uuid.Nil(), false
	}
	return id, true
}

// parseDateParam parses YYYY-MM-DD; endOfDay makes upper bounds inclusive.
func parseDateParam(raw string, endOfDay bool) (*time.Time, error) {
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return nil, err
	}
	if endOfDay {
		t = t.Add(24*time.Hour - time.Nanosecond)
	}
	t = t.UTC()
	return &t, nil
}

func invalidDate(field string) error {
	return domain.NewValidation("invalid "+field,
		domain.FieldError{Field: field, Message: "must be YYYY-MM-DD"})
}

func totalPages(total int64, perPage int) int {
	if perPage <= 0 {
		return 0
	}
	return int((total + int64(perPage) - 1) / int64(perPage))
}
