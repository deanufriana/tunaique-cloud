// Package app is the single composition root shared by cmd/api and the integration suite.
// Nothing else may import both adapters and usecases (enforced by internal/architecture).
package app

import (
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	httpapi "tunaique-cloud/internal/adapter/http"
	"tunaique-cloud/internal/adapter/http/handler"
	"tunaique-cloud/internal/adapter/postgres"
	"tunaique-cloud/internal/config"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/email"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/platform/license"
	"tunaique-cloud/internal/platform/midtrans"
	"tunaique-cloud/internal/platform/openfacts"
	"tunaique-cloud/internal/platform/storage"
	"tunaique-cloud/internal/usecase"
)

const specFile = "docs/openapi.yaml"

func Build(cfg config.Config, pool *pgxpool.Pool, started time.Time) (httpapi.Deps, *postgres.DB, error) {
	dbx := postgres.New(pool)
	repos := dbx.Repository()

	disk, err := storage.NewLocalDisk(storage.LocalOptions{
		Root:        cfg.Storage.LocalDir,
		SigningKey:  cfg.Storage.MediaSigningKey,
		URLTTL:      cfg.Storage.MediaURLTTL,
		MediaPrefix: "/media",
	})
	if err != nil {
		return httpapi.Deps{}, nil, fmt.Errorf("storage: %w", err)
	}

	tokens := usecase.NewTokenIssuer(
		cfg.Auth.JWTSecret, cfg.Auth.Issuer,
		cfg.Auth.AccessTTL, cfg.Auth.ResetTTL, cfg.Auth.BcryptCost,
	)

	var productOpts []usecase.ProductOption
	if cfg.Env != "test" {
		productOpts = append(productOpts, usecase.WithBarcodeLookup(openfacts.NewClient()))
	}
	productSvc := usecase.NewProductService(repos, dbx, productOpts...)

	signer, err := license.NewSigner([]byte(cfg.Licence.SigningKey))
	if err != nil {
		if cfg.LicenceRequired() {
			return httpapi.Deps{}, dbx, fmt.Errorf("licence signing key: %w", err)
		}
		// Non-production fallback: ephemeral key exercises code paths without trusting prod claims.
		signer, _, err = license.GenerateSigner()
		if err != nil {
			return httpapi.Deps{}, dbx, fmt.Errorf("licence signing key: %w", err)
		}
	}

	metrics := httpx.NewMetrics()
	metrics.RegisterGaugeFunc("db_pool_total_conns", func() float64 { return float64(pool.Stat().TotalConns()) })
	metrics.RegisterGaugeFunc("db_pool_acquired_conns", func() float64 { return float64(pool.Stat().AcquiredConns()) })
	metrics.RegisterGaugeFunc("db_pool_idle_conns", func() float64 { return float64(pool.Stat().IdleConns()) })

	var googleVerifier usecase.GoogleVerifier
	if cfg.Auth.GoogleClientID != "" || cfg.Auth.GoogleDesktopClientID != "" || cfg.Auth.GoogleAndroidClientID != "" {
		googleVerifier = usecase.NewGoogleIDTokenVerifier(cfg.Auth.GoogleClientID, cfg.Auth.GoogleDesktopClientID, cfg.Auth.GoogleAndroidClientID)
	}
	var mailer usecase.Mailer
	if cfg.Email.ResendAPIKey != "" && cfg.Email.From != "" {
		mailer = email.NewResendClient(cfg.Email.ResendAPIKey, cfg.Email.From)
	}
	var snapClient usecase.SnapProvider
	clientKey := cfg.Midtrans.ClientKey
	if cfg.Billing.Enabled {
		snapClient = midtrans.NewClient(cfg.Midtrans.ServerKey, cfg.Midtrans.IsProduction)
	} else {
		clientKey = ""
	}

	tableOrderBroker := usecase.NewTableOrderEventBroker()

	return httpapi.Deps{
		Config: cfg,
		Auth: usecase.NewAuthService(repos, dbx, tokens, usecase.AuthConfig{
			AllowRegistration:     cfg.Auth.AllowRegistration,
			AllowWhenNoStores:     cfg.Auth.AllowRegistrationWhenNoStores,
			RefreshTTL:            cfg.Auth.RefreshTTL,
			ResetTTL:              cfg.Auth.ResetTTL,
			CredentialTTL:         cfg.Sync.CredentialTTL,
			AppPublicURL:          cfg.Email.AppPublicURL,
			Mailer:                mailer,
			GoogleClientID:        cfg.Auth.GoogleClientID,
			GoogleDesktopClientID: cfg.Auth.GoogleDesktopClientID,
			GoogleAndroidClientID: cfg.Auth.GoogleAndroidClientID,
			GoogleVerifier:        googleVerifier,
		}),
		Store:     usecase.NewStoreService(repos, dbx),
		User:      usecase.NewUserService(repos, tokens),
		Catalogue: usecase.NewCatalogueService(repos, dbx),
		Expense:   usecase.NewExpenseService(repos, dbx),
		Product:   productSvc,
		Stock:     usecase.NewStockService(repos, dbx),
		Txn:       usecase.NewTxnService(repos),
		Settings:  usecase.NewSettingsService(repos, dbx),
		License:   usecase.NewLicenseService(repos, dbx, signer, nil),
		Billing: usecase.NewBillingService(
			repos, dbx, snapClient,
			cfg.Midtrans.SignatureKey, clientKey, cfg.Midtrans.IsProduction,
			domain.BillingPricing{
				BaseMonthlyIDR: cfg.Billing.BaseMonthlyIDR,
				Tier2SeatIDR:   cfg.Billing.Tier2SeatIDR,
				Tier3SeatIDR:   cfg.Billing.Tier3SeatIDR,
				AnnualMonths:   cfg.Billing.AnnualMonths,
			},
			nil,
		),
		Admin:            usecase.NewAdminService(repos, dbx, tokens),
		Report:           usecase.NewReportService(repos),
		Device:           usecase.NewDeviceService(repos, dbx, cfg.Sync.CredentialTTL),
		Sync:             usecase.NewSyncService(repos, cfg.Version),
		InvoiceBlock:     usecase.NewInvoiceBlockService(repos, dbx),
		TableOrder:       usecase.NewTableOrderService(repos, dbx, usecase.WithTableOrderBroker(tableOrderBroker)),
		TableOrderBroker: tableOrderBroker,
		Idem:             usecase.NewIdempotencyGuard(repos, cfg.Jobs.IdempotencyTTL),
		Member:           dbx.MemberRoleLookup(),
		Health:           handler.NewHealthHandler(cfg.Version, cfg.Env, started, pool),
		Metrics:          handler.NewMetricsHandler(metrics.Render),
		Media:            handler.NewMediaHandler(disk),
		Images:           handler.NewImageHandler(disk, productSvc, cfg.Limits.MaxImageBytes, "products"),
		MediaURLFor:      disk.URLFor,
		MetricsR:         metrics,
		OpenAPISpec:      httpapi.LocalSpecFile(specFile),
	}, dbx, nil
}
