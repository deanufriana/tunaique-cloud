// Package http builds the gin router and wires the middleware chain.
package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	"tunaique-cloud/internal/adapter/http/handler"
	"tunaique-cloud/internal/adapter/http/middleware"
	"tunaique-cloud/internal/config"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/platform/logger"
	"tunaique-cloud/internal/usecase"
)

// APIv1BasePath is the URL prefix for the v1 HTTP API.
const APIv1BasePath = "/api/v1"

type Deps struct {
	Config config.Config

	Auth             usecase.AuthUsecase
	Store            usecase.StoreUsecase
	User             usecase.UserUsecase
	Catalogue        usecase.CatalogueUsecase
	Expense          usecase.ExpenseUsecase
	Product          usecase.ProductUsecase
	Stock            usecase.StockUsecase
	Txn              usecase.TxnUsecase
	Settings         usecase.SettingsUsecase
	License          usecase.LicenseUsecase
	Billing          usecase.BillingUsecase
	Report           usecase.ReportUsecase
	Device           usecase.DeviceUsecase
	Sync             usecase.SyncUsecase
	InvoiceBlock     usecase.InvoiceBlockUsecase
	TableOrder       usecase.TableOrderUsecase
	TableOrderBroker usecase.TableOrderEventBroker
	Admin            usecase.AdminUsecase // cross-tenant; never scope from caller's store
	Idem             *usecase.IdempotencyGuard

	Member MemberLookup

	Health      *handler.HealthHandler
	Metrics     *handler.MetricsHandler
	Media       *handler.MediaHandler
	Images      *handler.ImageHandler
	MediaURLFor func(key string) string
	MetricsR    *httpx.Metrics
	OpenAPISpec []byte
}

type MemberLookup interface {
	ActiveMembership(ctx context.Context, storeID, userID uuid.UUID) (domain.Role, error)
}

// New builds the router with §11.2 middleware order.
func New(d Deps) *gin.Engine {
	if !d.Config.IsProduction() {
		gin.SetMode(gin.DebugMode)
	}
	r := gin.New()
	if len(d.Config.Server.TrustedProxies) == 0 {
		_ = r.SetTrustedProxies(nil)
	} else {
		_ = r.SetTrustedProxies(d.Config.Server.TrustedProxies)
	}
	r.RedirectTrailingSlash = false
	r.HandleMethodNotAllowed = true

	const maxBody = 1 << 20 // uploads use per-route limits (§8.3)

	r.Use(middleware.RequestID())
	r.Use(middleware.Logger())

	r.Use(gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, recovered any) {
		// Log the panic with stack here; never echo it to the client.
		logger.From(c.Request.Context()).Error("panic",
			slog.Any("panic", recovered),
			slog.String("stack", string(debug.Stack())))
		httpx.Fail(c, domain.ErrInternal)
	}))
	r.Use(middleware.CORS(d.Config.CORS.AllowedOrigins))
	r.Use(httpx.MetricsMiddleware(d.MetricsR))

	loginLimiter := httpx.NewRateLimiter(d.Config.Auth.LoginRateLimit, d.Config.Auth.LoginRateWindow)
	forgotLimiter := httpx.NewRateLimiter(3, time.Minute)
	refreshLimiter := httpx.NewRateLimiter(60, time.Minute)
	userLimiter := httpx.NewRateLimiter(d.Config.Auth.CheckoutRateLimit, d.Config.Auth.RateWindow)

	hs := &handlerSet{
		auth:      handler.NewAuthHandler(d.Auth, d.Idem, d.Config.Auth.RefreshTTL, d.Config.IsProduction()),
		store:     handler.NewStoreHandler(d.Store),
		user:      handler.NewUserHandler(d.User, d.Config.Limits.MaxPerPage),
		catalogue: handler.NewCatalogueHandler(d.Catalogue, d.Config.Limits.MaxPerPage),
		expense:   handler.NewExpenseHandler(d.Expense, d.Config.Limits.MaxPerPage),
		product: handler.NewProductHandler(
			d.Product, d.Stock, d.Idem, d.Config.Limits.MaxExcelBytes, d.Config.Limits.MaxPerPage, d.MediaURLFor,
		),
		txn:          handler.NewTxnHandler(d.Txn, d.Idem),
		settings:     handler.NewSettingsHandler(d.Settings),
		license:      handler.NewLicenseHandler(d.License),
		billing:      handler.NewBillingHandler(d.Billing, d.Idem),
		admin:        handler.NewAdminHandler(d.Admin, d.Idem, d.Config.Limits.MaxPerPage),
		report:       handler.NewReportHandler(d.Report, d.MediaURLFor),
		device:       handler.NewDeviceHandler(d.Device),
		sync:         handler.NewSyncHandler(d.Sync),
		invoiceBlock: handler.NewInvoiceBlockHandler(d.InvoiceBlock),
		tableOrder:   handler.NewTableOrderHandler(d.TableOrder, d.MediaURLFor),
	}

	auth := middleware.Authenticator(d.Auth)
	requireStore := middleware.StoreResolver(d.Member)
	adminOnly := middleware.RequireRole(domain.RoleAdmin)
	ownerOnly := middleware.RequireRole(domain.RoleOwner)
	kasirOrAbove := middleware.RequireRole(domain.RoleKasir) // §9.5

	// operational (unprefixed for probes/orchestrators)
	registerOps := func(group *gin.RouterGroup) {
		group.GET("/healthz", d.Health.Liveness)
		group.GET("/readyz", d.Health.Readiness)
		group.GET("/metrics", d.Metrics.Get)
	}
	registerOps(r.Group(""))
	if d.Config.Server.DualHealthRoutes {
		registerOps(r.Group(APIv1BasePath))
	}
	r.GET("/", d.Health.Root)
	if spec := d.OpenAPISpec; len(spec) > 0 {
		r.GET("/openapi.yaml", func(c *gin.Context) {
			c.Data(http.StatusOK, "application/yaml; charset=utf-8", spec)
		})
	}
	if d.Media != nil {
		r.GET("/media/*path", d.Media.Get)
	}

	// Public updater endpoints: verified by artefact signature, not auth.
	if dir := d.Config.Updates.Dir; dir != "" {
		serveFromRoot := func(c *gin.Context, rootDir, name string) {
			root, err := os.OpenRoot(rootDir)
			if err != nil {
				httpx.Fail(c, domain.ErrNotFound)
				return
			}
			defer func() { _ = root.Close() }()
			f, err := root.Open(name)
			if err != nil {
				httpx.Fail(c, domain.ErrNotFound)
				return
			}
			defer func() { _ = f.Close() }()
			info, err := f.Stat()
			if err != nil || info.IsDir() {
				httpx.Fail(c, domain.ErrNotFound)
				return
			}
			http.ServeContent(c.Writer, c.Request, name, info.ModTime(), f)
		}

		manifest := func(c *gin.Context) {
			c.Header("Content-Type", "application/json")
			c.Header("Cache-Control", "no-store")
			serveFromRoot(c, dir, "latest.json")
		}

		artefact := func(c *gin.Context) {
			name := c.Param("name")
			if !validUpdateName(name) {
				httpx.Fail(c, domain.ErrNotFound)
				return
			}
			c.Header("Content-Type", "application/octet-stream")
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
			serveFromRoot(c, filepath.Join(dir, "files"), name)
		}

		// HEAD required for `curl -I` health checks.
		r.GET("/updates/latest.json", manifest)
		r.HEAD("/updates/latest.json", manifest)
		r.GET("/updates/files/:name", artefact)
		r.HEAD("/updates/files/:name", artefact)
	}

	v1 := r.Group(APIv1BasePath)

	// auth (§9.1: IP rate limit on login/register)
	authGroup := v1.Group("/auth")
	authGroup.POST("/register", maxBodyMiddleware(maxBody),
		middleware.RateLimit(loginLimiter, middleware.IPKey), hs.auth.Register)
	authGroup.POST("/login", maxBodyMiddleware(maxBody),
		middleware.RateLimit(loginLimiter, middleware.IPKey), hs.auth.Login)
	authGroup.GET("/config", hs.auth.Config)
	authGroup.POST("/google", maxBodyMiddleware(maxBody),
		middleware.RateLimit(loginLimiter, middleware.IPKey), hs.auth.GoogleLogin)
	authGroup.POST("/refresh", maxBodyMiddleware(maxBody),
		middleware.RateLimit(refreshLimiter, middleware.IPKey), hs.auth.Refresh)
	authGroup.POST("/forgot-password", maxBodyMiddleware(maxBody),
		middleware.RateLimit(forgotLimiter, middleware.IPKey), hs.auth.ForgotPassword)
	authGroup.POST("/reset-password", maxBodyMiddleware(maxBody),
		middleware.RateLimit(loginLimiter, middleware.IPKey), hs.auth.ResetPassword)
	authGroup.POST("/verify-email", maxBodyMiddleware(maxBody),
		middleware.RateLimit(loginLimiter, middleware.IPKey), hs.auth.VerifyEmail)
	authGroup.POST("/resend-verification", maxBodyMiddleware(maxBody),
		middleware.RateLimit(forgotLimiter, middleware.IPKey), hs.auth.ResendVerification)

	authed := v1.Group("", auth, middleware.RateLimit(userLimiter, middleware.UserKey))
	authed.POST("/auth/logout", maxBodyMiddleware(maxBody), hs.auth.Logout)
	authed.POST("/auth/change-password", maxBodyMiddleware(maxBody), hs.auth.ChangePassword)
	authed.POST("/auth/google/link", maxBodyMiddleware(maxBody), hs.auth.LinkGoogle)
	authed.GET("/auth/me", hs.auth.Me)

	if d.Config.Auth.DevResetTokenLogging && !d.Config.IsProduction() {
		v1.POST("/dev/reset-link", maxBodyMiddleware(maxBody), hs.auth.IssueResetLink)
	}

	// stores
	stores := authed.Group("/stores")
	stores.GET("", hs.store.List)
	stores.GET("/:id", requireStore, hs.store.Get)
	stores.PATCH("/:id", requireStore, adminOnly, maxBodyMiddleware(maxBody), hs.store.Update)
	stores.POST("/:id/invoice-format/preview", requireStore, adminOnly,
		maxBodyMiddleware(maxBody), hs.store.PreviewInvoiceFormat)
	stores.POST("/:id/supervisor-auth", requireStore,
		middleware.RateLimit(loginLimiter, middleware.UserKey),
		maxBodyMiddleware(maxBody), hs.store.SupervisorAuth)

	// Super-admin only at the router layer (also checked in the usecase).
	authed.POST("/stores", middleware.RequireSuperAdmin(), maxBodyMiddleware(maxBody), hs.store.Create)

	// users
	users := authed.Group("/users", requireStore)
	users.GET("", adminOnly, hs.user.List)
	users.POST("", adminOnly, maxBodyMiddleware(maxBody), hs.user.Create)
	users.GET("/:id", hs.user.Get)
	users.PATCH("/:id", maxBodyMiddleware(maxBody), hs.user.Update)
	users.DELETE("/:id", adminOnly, hs.user.Delete)
	users.POST("/:id/reset-password", adminOnly, maxBodyMiddleware(maxBody), hs.user.ResetPassword)
	users.POST("/:id/memberships", adminOnly, maxBodyMiddleware(maxBody), hs.user.AddMembership)
	users.PATCH("/:id/memberships/:storeId", adminOnly, maxBodyMiddleware(maxBody), hs.user.UpdateMembership)
	users.DELETE("/:id/memberships/:storeId", adminOnly, hs.user.RemoveMembership)

	// categories & units (§9.4)
	catalogue := authed.Group("", requireStore)
	catalogue.GET("/categories", hs.catalogue.ListCategories)
	catalogue.GET("/categories/suggestions", hs.catalogue.SuggestCategories)
	catalogue.POST("/categories", adminOnly, maxBodyMiddleware(maxBody), hs.catalogue.CreateCategory)
	catalogue.PATCH("/categories/:id", adminOnly, maxBodyMiddleware(maxBody), hs.catalogue.UpdateCategory)
	catalogue.DELETE("/categories/:id", adminOnly, hs.catalogue.DeleteCategory)

	catalogue.GET("/units", hs.catalogue.ListUnits)
	catalogue.GET("/units/suggestions", hs.catalogue.SuggestUnits)
	catalogue.POST("/units", adminOnly, maxBodyMiddleware(maxBody), hs.catalogue.CreateUnit)
	catalogue.PATCH("/units/:id", adminOnly, maxBodyMiddleware(maxBody), hs.catalogue.UpdateUnit)
	catalogue.DELETE("/units/:id", adminOnly, hs.catalogue.DeleteUnit)

	catalogue.GET("/expense-categories", hs.catalogue.ListExpenseCategories)
	catalogue.POST("/expense-categories", adminOnly, maxBodyMiddleware(maxBody), hs.expense.CreateCategory)
	catalogue.PATCH("/expense-categories/:id", adminOnly, maxBodyMiddleware(maxBody), hs.expense.UpdateCategory)
	catalogue.DELETE("/expense-categories/:id", adminOnly, hs.expense.DeleteCategory)

	// expenses (§9.8)
	expenses := authed.Group("/expenses", requireStore)
	expenses.GET("", hs.expense.List)
	expenses.POST("", kasirOrAbove, maxBodyMiddleware(maxBody), hs.expense.Create)
	expenses.GET("/:id", hs.expense.Get)
	expenses.PATCH("/:id", adminOnly, maxBodyMiddleware(maxBody), hs.expense.Update)
	expenses.DELETE("/:id", adminOnly, hs.expense.Delete)

	// products: static routes must precede /:id
	products := authed.Group("/products", requireStore)
	products.GET("", hs.product.List)
	products.POST("", kasirOrAbove, maxBodyMiddleware(maxBody), hs.product.Create)
	products.GET("/lookup", hs.product.LookupGlobal)
	products.GET("/low-stock", hs.product.LowStock)

	products.GET("/export", hs.product.Export)
	products.GET("/import-template", hs.product.ImportTemplate)
	products.POST("/import", adminOnly, maxBodyMiddleware(d.Config.Limits.MaxExcelBytes+(1<<20)), hs.product.Import)
	products.GET("/:id", hs.product.Get)
	products.PATCH("/:id", kasirOrAbove, maxBodyMiddleware(maxBody), hs.product.Update)
	products.PATCH("/:id/pricing", adminOnly, maxBodyMiddleware(maxBody), hs.product.UpdatePricing)
	products.DELETE("/:id", adminOnly, hs.product.Delete)
	products.POST("/:id/stock-adjust", kasirOrAbove, maxBodyMiddleware(maxBody), hs.product.StockAdjust)
	products.GET("/:id/movements", hs.product.Movements)
	if d.Images != nil {
		products.POST("/:id/image", kasirOrAbove, maxBodyMiddleware(d.Config.Limits.MaxImageBytes+(64<<10)), d.Images.Upload)
	}

	// transactions (§9.7): static routes must precede /:id
	txns := authed.Group("/transactions", requireStore)
	txns.POST("/checkout", kasirOrAbove, maxBodyMiddleware(maxBody), hs.txn.Checkout)
	txns.GET("", hs.txn.List)
	txns.GET("/export", adminOnly, hs.txn.Export)
	txns.GET("/:id", hs.txn.Get)
	txns.POST("/:id/void", maxBodyMiddleware(maxBody), hs.txn.Void)
	txns.POST("/:id/refund", adminOnly, maxBodyMiddleware(maxBody), hs.txn.Refund)
	txns.GET("/:id/receipt", hs.txn.Receipt)

	// settings (§9.9)
	settings := authed.Group("/settings", requireStore)
	settings.GET("", hs.settings.Get)
	settings.PATCH("", adminOnly, maxBodyMiddleware(maxBody), hs.settings.Update)

	// license: never blocks sales when expired
	license := authed.Group("/license", requireStore)
	license.GET("/status", hs.license.Status)
	license.GET("/summary", adminOnly, hs.license.Summary)
	// /activate has no payment check (super-admin only); owners use /redeem.
	license.POST("/activate", middleware.RequireSuperAdmin(), maxBodyMiddleware(maxBody), hs.license.Activate)
	license.POST("/redeem", ownerOnly, maxBodyMiddleware(maxBody), hs.license.Redeem)
	license.POST("/revoke", middleware.RequireSuperAdmin(), hs.license.Revoke)

	// Super-admin only at the router layer (also checked in the usecase).
	authed.POST("/license/keys", middleware.RequireSuperAdmin(), maxBodyMiddleware(maxBody), hs.license.CreateKey)

	// billing (Midtrans Snap checkout, public pricing catalog & signature-verified webhook)
	if d.Billing != nil {
		v1.GET("/public/pricing", hs.billing.PublicPricing)
		v1.POST("/billing/webhook/midtrans", maxBodyMiddleware(maxBody), hs.billing.MidtransWebhook)
		billing := authed.Group("/billing", requireStore)
		billing.GET("/config", hs.billing.Config)
		billing.GET("/orders", adminOnly, hs.billing.ListOrders)
		billing.POST("/orders/:orderCode/sync", adminOnly, hs.billing.SyncOrderStatus)
		billing.POST("/checkout", ownerOnly, maxBodyMiddleware(maxBody), hs.billing.Checkout)
		billing.POST("/checkout-all", ownerOnly, maxBodyMiddleware(maxBody), hs.billing.CheckoutAllBranches)
	}

	// reports (§9.10)
	reports := authed.Group("/reports", requireStore)
	reports.GET("/dashboard", hs.report.Dashboard)
	reports.GET("/sales-trend", hs.report.SalesTrend)
	reports.GET("/profit", adminOnly, hs.report.Profit)
	reports.GET("/payment-breakdown", hs.report.PaymentBreakdown)
	reports.GET("/expense-breakdown", hs.report.ExpenseBreakdown)
	reports.GET("/top-products", hs.report.TopProducts)
	reports.GET("/cashier-performance", adminOnly, hs.report.CashierPerformance)
	reports.GET("/inventory-value", adminOnly, hs.report.InventoryValue)
	reports.GET("/inventory-alerts", hs.report.InventoryAlerts)
	reports.GET("/device-performance", adminOnly, hs.report.DevicePerformance)
	reports.GET("/multi-store/dashboard", hs.report.MultiStoreDashboard)
	reports.GET("/multi-store/sales-trend", hs.report.MultiStoreTrend)

	publicOrderLimiter := httpx.NewRateLimiter(30, time.Minute)
	publicTables := v1.Group("/public")
	publicTables.GET("/tables/:token/menu", middleware.RateLimit(refreshLimiter, middleware.IPKey), hs.tableOrder.PublicMenu)
	publicTables.GET("/stores/by-slug/:slug/menu", middleware.RateLimit(refreshLimiter, middleware.IPKey), hs.tableOrder.PublicMenuBySlug)
	publicTables.POST("/tables/:token/orders", maxBodyMiddleware(maxBody),
		middleware.RateLimit(publicOrderLimiter, middleware.IPKey), hs.tableOrder.CreatePublicOrder)
	publicTables.GET("/orders/:id", middleware.RateLimit(refreshLimiter, middleware.IPKey), hs.tableOrder.GetPublicOrder)

	// tables & QR table ordering (online mode only)
	tablesGroup := authed.Group("/tables", requireStore)
	tablesGroup.GET("", hs.tableOrder.ListTables)
	tablesGroup.POST("", adminOnly, maxBodyMiddleware(maxBody), hs.tableOrder.CreateTable)
	tablesGroup.PATCH("/:id", adminOnly, maxBodyMiddleware(maxBody), hs.tableOrder.UpdateTable)
	tablesGroup.DELETE("/:id", adminOnly, hs.tableOrder.DeleteTable)
	tablesGroup.POST("/:id/regenerate-qr", adminOnly, hs.tableOrder.RegenerateQR)

	tableOrdersGroup := authed.Group("/table-orders", requireStore)
	tableOrdersGroup.GET("", kasirOrAbove, hs.tableOrder.ListOrders)
	tableOrdersGroup.GET("/stream", kasirOrAbove, hs.tableOrder.StreamOrders)
	tableOrdersGroup.PATCH("/:id/status", kasirOrAbove, maxBodyMiddleware(maxBody), hs.tableOrder.UpdateOrderStatus)

	// sync (§9.11): terminal registration, listing, status, delta changes & offline invoice blocks
	syncGroup := authed.Group("/sync", requireStore)
	syncGroup.GET("/status", kasirOrAbove, hs.sync.Status)
	syncGroup.GET("/changes", kasirOrAbove, hs.sync.Changes)
	syncGroup.POST("/devices/register", kasirOrAbove, maxBodyMiddleware(maxBody), hs.device.Register)
	syncGroup.GET("/devices", adminOnly, hs.device.List)
	syncGroup.POST("/devices/:deviceId/release-seat", adminOnly, hs.device.ReleaseSeat)
	syncGroup.POST("/invoice-blocks", kasirOrAbove, maxBodyMiddleware(maxBody), hs.invoiceBlock.Allocate)
	syncGroup.POST("/invoice-blocks/:id/commit", kasirOrAbove, maxBodyMiddleware(maxBody), hs.invoiceBlock.Commit)

	// super admin (BR-002+): cross-tenant, deliberately outside requireStore
	superAdmin := middleware.RequireSuperAdmin()
	adminGroup := authed.Group("/admin", superAdmin)
	adminGroup.GET("/stores", hs.admin.ListTenants)
	adminGroup.POST("/stores", maxBodyMiddleware(maxBody), hs.admin.ProvisionTenant)
	adminGroup.GET("/stores/:storeId", hs.admin.GetTenant)
	adminGroup.PATCH("/stores/:storeId", maxBodyMiddleware(maxBody), hs.admin.UpdateTenant)
	adminGroup.GET("/stores/:storeId/license", hs.admin.TenantLicense)
	adminGroup.PUT("/stores/:storeId/license", maxBodyMiddleware(maxBody), hs.admin.SetTenantLicense)
	adminGroup.POST("/stores/:storeId/license/revoke", maxBodyMiddleware(maxBody), hs.admin.RevokeTenantLicense)
	adminGroup.GET("/stores/:storeId/devices", hs.admin.TenantDevices)
	adminGroup.POST("/stores/:storeId/devices/:deviceId/release-seat",
		maxBodyMiddleware(maxBody), hs.admin.ReleaseSeat)
	adminGroup.GET("/stores/:storeId/audit", hs.admin.ListAudit)
	adminGroup.GET("/license-keys", hs.admin.ListLicenseKeys)

	r.NoRoute(func(c *gin.Context) {
		httpx.Fail(c, domain.ErrNotFound)
	})
	r.NoMethod(func(c *gin.Context) {
		httpx.Fail(c, domain.ErrNotFound)
	})
	return r
}

type handlerSet struct {
	auth         *handler.AuthHandler
	store        *handler.StoreHandler
	user         *handler.UserHandler
	catalogue    *handler.CatalogueHandler
	expense      *handler.ExpenseHandler
	product      *handler.ProductHandler
	txn          *handler.TxnHandler
	settings     *handler.SettingsHandler
	license      *handler.LicenseHandler
	billing      *handler.BillingHandler
	admin        *handler.AdminHandler
	report       *handler.ReportHandler
	device       *handler.DeviceHandler
	sync         *handler.SyncHandler
	invoiceBlock *handler.InvoiceBlockHandler
	tableOrder   *handler.TableOrderHandler
}

// validUpdateName restricts /updates/files/:name to a flat filename (no path traversal).
func validUpdateName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func maxBodyMiddleware(max int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, max)
		c.Next()
	}
}

// Server starts the HTTP listener with graceful shutdown (§11.4).
func Server(ctx context.Context, addr string, handler http.Handler, shutdownTimeout time.Duration) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func LocalSpecFile(path string) []byte {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}
