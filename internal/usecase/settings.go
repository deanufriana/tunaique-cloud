package usecase

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"
	"time"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/pkg/money"
	"tunaique-cloud/internal/repository"
)

// SettingsUsecase is GET /settings and PATCH /settings (§9.9).
//
// The endpoint is a composition, not a table read. `stores` owns the values checkout reads on
// the hot path (tax rate, rounding, invoice identity) and the `settings` table owns everything
// with no column of its own. The client sees one document either way, so the frontend contract
// does not have to know which is which.
type SettingsUsecase interface {
	Get(ctx context.Context, actor domain.Actor) (SettingsView, error)
	Update(ctx context.Context, actor domain.Actor, patch SettingsPatch) (SettingsView, error)
}

// SettingsView is the composed response.
//
// Tax has exactly one knob. `taxRate` of 0 means no tax; there is deliberately no
// `taxEnabled` flag, because two fields for one decision is how a store ends up with a
// configuration that contradicts itself.
type SettingsView struct {
	Store         SettingsStoreGroup         `json:"store"`
	Tax           SettingsTaxGroup           `json:"tax"`
	Receipt       SettingsReceiptGroup       `json:"receipt"`
	Printer       SettingsPrinterGroup       `json:"printer"`
	Offline       SettingsOfflineGroup       `json:"offline"`
	TableOrdering SettingsTableOrderingGroup `json:"tableOrdering"`
	Payment       SettingsPaymentGroup       `json:"payment"`
}

// SettingsPaymentGroup stores synced static QRIS metadata (no acquirer credentials).
type SettingsPaymentGroup struct {
	QrisStatic string `json:"qrisStatic"`
	NMID       string `json:"nmid"`
}

// SettingsTableOrderingGroup controls opt-in QR table ordering and optional custom subdomain slug.
type SettingsTableOrderingGroup struct {
	Enabled bool   `json:"enabled"`
	Slug    string `json:"slug"`
}

// SettingsStoreGroup mirrors the stores columns that are settings from the user's point of view.
type SettingsStoreGroup struct {
	Name            string `json:"name"`
	Address         string `json:"address"`
	Phone           string `json:"phone"`
	Whatsapp        string `json:"whatsapp"`
	NPWP            string `json:"npwp"`
	LogoURL         string `json:"logoUrl"`
	Timezone        string `json:"timezone"`
	Currency        string `json:"currency"`
	InvoiceFormat   string `json:"invoiceFormat"`
	InvoiceSeqWidth int    `json:"invoiceSeqWidth"`
}

// SettingsTaxGroup is the tax configuration.
type SettingsTaxGroup struct {
	// TaxRate is the VAT fraction as an exact decimal string, e.g. "0.1100". A string, not a
	// float: 0.11 has no exact binary representation and a round-tripped 0.11 that became
	// 0.11000000000000001 would show up in the owner's tax report.
	TaxRate string `json:"taxRate"`
	// PriceRounding rounds each sale's TOTAL DOWN to the nearest step: 0, 10, 50, 100 or
	// 1000. It is a discount, not a tax adjustment, so the tax figure on the receipt is the
	// exact tax and never moves to fit.
	PriceRounding int `json:"priceRounding"`
	// MaxDiscount caps a single sale's discount in rupiah. Nil means no cap.
	MaxDiscount *int64 `json:"maxDiscount"`
	// DiscountType is the default discount type for the till: percent or fixed.
	DiscountType string `json:"discountType"`
}

// SettingsReceiptGroup is receipt printing.
type SettingsReceiptGroup struct {
	AutoPrint  bool   `json:"autoPrint"`
	FooterNote string `json:"footerNote"`
}

// SettingsPrinterGroup is the thermal printer.
type SettingsPrinterGroup struct {
	PaperSize string `json:"paperSize"`
	Margin    int    `json:"margin"`
}

// SettingsOfflineGroup is the staleness policy (§7.12).
type SettingsOfflineGroup struct {
	MaxOfflineDays  int    `json:"maxOfflineDays"`
	StaleAfterHours int    `json:"staleAfterHours"`
	OnExceed        string `json:"onExceed"`
}

// SettingsPatch is a partial update. A nil field is left alone, which is what lets the client
// send one group without restating the others.
type SettingsPatch struct {
	Name            *string
	Address         *string
	Phone           *string
	Whatsapp        *string
	NPWP            *string
	LogoURL         *string
	Timezone        *string
	InvoiceFormat   *string
	InvoiceSeqWidth *int

	TaxRate       *string
	PriceRounding *int64
	MaxDiscount   *int64
	DiscountType  *string

	AutoPrint  *bool
	FooterNote *string

	PaperSize *string
	Margin    *int64

	MaxOfflineDays  *int64
	StaleAfterHours *int64
	OnExceed        *string

	TableOrderingEnabled *bool
	StoreSlug            *string

	QrisStatic *string
	NMID       *string
}

var reservedStoreSlugs = []string{
	"www", "api", "app", "admin", "ops", "mail", "status", "docs", "cdn", "static",
	"staging", "dev", "beta", "login", "signup", "pricing", "download", "help", "m",
}

func validateStoreSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if slug == "" {
		return "", nil
	}
	if len(slug) < 3 || len(slug) > 32 {
		return "", domain.NewValidation("subdomain must be 3-32 characters",
			domain.FieldError{Field: "storeSlug", Message: "must be 3-32 characters"})
	}
	if slug[0] == '-' || slug[len(slug)-1] == '-' {
		return "", domain.NewValidation("subdomain cannot start or end with a hyphen",
			domain.FieldError{Field: "storeSlug", Message: "cannot start or end with '-'"})
	}
	for _, r := range slug {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return "", domain.NewValidation("subdomain may only contain lowercase letters, numbers, and hyphens",
				domain.FieldError{Field: "storeSlug", Message: "use only a-z, 0-9, and '-'"})
		}
	}
	if slices.Contains(reservedStoreSlugs, slug) {
		return "", domain.NewValidation("subdomain is reserved",
			domain.FieldError{Field: "storeSlug", Message: "reserved name"})
	}
	return slug, nil
}

type settingsService struct {
	repos repository.Repository
	txm   repository.TxManager
}

// NewSettingsService builds the usecase.
func NewSettingsService(repos repository.Repository, txm repository.TxManager) *settingsService {
	return &settingsService{repos: repos, txm: txm}
}

func (s *settingsService) Get(ctx context.Context, actor domain.Actor) (SettingsView, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return SettingsView{}, err
	}
	store, err := s.repos.Store.Get(ctx, actor.StoreID)
	if err != nil {
		return SettingsView{}, err
	}
	rows, err := s.repos.Setting.ListGroup(ctx, actor.StoreID, "")
	if err != nil {
		return SettingsView{}, err
	}

	view := SettingsView{
		Store: SettingsStoreGroup{
			Name: store.Name, Address: store.Address, Phone: store.Phone,
			Whatsapp: store.Whatsapp, NPWP: store.NPWP, LogoURL: store.LogoURL,
			Timezone: store.Timezone, Currency: store.Currency,
			InvoiceFormat: store.InvoiceFormat, InvoiceSeqWidth: store.InvoiceSeqWidth,
		},
		Tax: SettingsTaxGroup{
			TaxRate:       money.FormatRateBP(store.TaxRateBP),
			PriceRounding: int(store.PriceRounding),
		},
		TableOrdering: SettingsTableOrderingGroup{
			Enabled: false,
			Slug:    store.Slug,
		},
	}

	for _, row := range rows {
		switch row.GroupName {
		case domain.SettingGroupTax:
			switch row.Key {
			case "max_discount":
				view.Tax.MaxDiscount = decodeInt64(row.Value)
			case "discount_type":
				view.Tax.DiscountType = decodeString(row.Value, "percent")
			}
		case domain.SettingGroupReceipt:
			switch row.Key {
			case "auto_print":
				view.Receipt.AutoPrint = decodeBool(row.Value, true)
			case "footer_note":
				view.Receipt.FooterNote = decodeString(row.Value, "")
			}
		case domain.SettingGroupPrinter:
			switch row.Key {
			case "paper_size":
				view.Printer.PaperSize = decodeString(row.Value, "thermal-88")
			case "margin":
				view.Printer.Margin = int(decodeInt64Default(row.Value, 0))
			}
		case domain.SettingGroupOffline:
			switch row.Key {
			case "max_offline_days":
				view.Offline.MaxOfflineDays = int(decodeInt64Default(row.Value, 0))
			case "stale_after_hours":
				view.Offline.StaleAfterHours = int(decodeInt64Default(row.Value, 6))
			case "on_exceed":
				view.Offline.OnExceed = decodeString(row.Value, "warn")
			}
		case domain.SettingGroupTableOrdering:
			if row.Key == "enabled" {
				view.TableOrdering.Enabled = decodeBool(row.Value, false)
			}
		case domain.SettingGroupPayment:
			switch row.Key {
			case "qris_static":
				view.Payment.QrisStatic = decodeString(row.Value, "")
			case "nmid":
				view.Payment.NMID = decodeString(row.Value, "")
			}
		}
	}
	return view, nil
}

// Update applies a patch. Store-owned keys go to the stores columns and the rest to the settings
// table, in one transaction, so the composed view can never be observed half-updated.
func (s *settingsService) Update(
	ctx context.Context, actor domain.Actor, patch SettingsPatch,
) (SettingsView, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return SettingsView{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return SettingsView{}, domain.ErrForbidden
	}

	// Validate before touching anything, so a rejected patch changes nothing.
	if patch.Name != nil && strings.TrimSpace(*patch.Name) == "" {
		return SettingsView{}, domain.NewValidation("store name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	if patch.Name != nil {
		trimmed := strings.TrimSpace(*patch.Name)
		patch.Name = &trimmed
	}
	if patch.InvoiceSeqWidth != nil && (*patch.InvoiceSeqWidth < 1 || *patch.InvoiceSeqWidth > 10) {
		return SettingsView{}, domain.NewValidation("invalid invoice sequence width",
			domain.FieldError{Field: "invoiceSeqWidth", Message: "must be between 1 and 10"})
	}
	if patch.Margin != nil && (*patch.Margin < 0 || *patch.Margin > 20) {
		return SettingsView{}, domain.NewValidation("invalid printer margin",
			domain.FieldError{Field: "margin", Message: "must be between 0 and 20"})
	}
	if patch.MaxOfflineDays != nil && (*patch.MaxOfflineDays < 0 || *patch.MaxOfflineDays > 3650) {
		return SettingsView{}, domain.NewValidation("invalid offline day limit",
			domain.FieldError{Field: "maxOfflineDays", Message: "must be between 0 and 3650"})
	}
	if patch.StaleAfterHours != nil && (*patch.StaleAfterHours < 1 || *patch.StaleAfterHours > 720) {
		return SettingsView{}, domain.NewValidation("invalid stale threshold",
			domain.FieldError{Field: "staleAfterHours", Message: "must be between 1 and 720"})
	}
	if patch.TaxRate != nil {
		if _, err := validateTaxRate(*patch.TaxRate); err != nil {
			return SettingsView{}, err
		}
	}
	if patch.PriceRounding != nil && !validRounding(*patch.PriceRounding) {
		return SettingsView{}, domain.NewValidation("unsupported price rounding",
			domain.FieldError{Field: "priceRounding",
				Message: "must be 0, 10, 50, 100 or 1000"})
	}
	if patch.MaxDiscount != nil && *patch.MaxDiscount < 0 {
		return SettingsView{}, domain.NewValidation("maxDiscount must not be negative",
			domain.FieldError{Field: "maxDiscount", Message: "must be >= 0"})
	}
	if patch.DiscountType != nil && *patch.DiscountType != "percent" && *patch.DiscountType != "fixed" {
		return SettingsView{}, domain.NewValidation("unsupported discount type",
			domain.FieldError{Field: "discountType", Message: "must be percent or fixed"})
	}
	if patch.PaperSize != nil && !slices.Contains(domain.PaperSizes, *patch.PaperSize) {
		return SettingsView{}, domain.NewValidation("unsupported paper size",
			domain.FieldError{Field: "paperSize", Message: domain.PaperSizes[0] + ", " +
				domain.PaperSizes[1] + " or " + domain.PaperSizes[2]})
	}
	if patch.Timezone != nil {
		if _, err := time.LoadLocation(*patch.Timezone); err != nil {
			return SettingsView{}, domain.NewValidation("unknown timezone",
				domain.FieldError{Field: "timezone", Message: *patch.Timezone})
		}
	}
	if patch.InvoiceFormat != nil {
		current, err := s.repos.Store.Get(ctx, actor.StoreID)
		if err != nil {
			return SettingsView{}, err
		}
		if *patch.InvoiceFormat != current.InvoiceFormat {
			if err := invoice.Validate(*patch.InvoiceFormat); err != nil {
				return SettingsView{}, domain.NewValidation("invalid invoice format",
					domain.FieldError{Field: "invoiceFormat", Message: err.Error()})
			}
			if err := assertInvoiceShapeCompatible(ctx, s.repos.Store, actor.StoreID, *patch.InvoiceFormat); err != nil {
				return SettingsView{}, err
			}
		}
	}
	if patch.OnExceed != nil && *patch.OnExceed != "warn" && *patch.OnExceed != "block" {
		return SettingsView{}, domain.NewValidation("unsupported offline policy",
			domain.FieldError{Field: "onExceed", Message: "must be warn or block"})
	}
	if patch.QrisStatic != nil {
		trimmed := strings.TrimSpace(*patch.QrisStatic)
		if len(trimmed) > 1024 {
			return SettingsView{}, domain.NewValidation("qrisStatic is too long",
				domain.FieldError{Field: "qrisStatic", Message: "must be at most 1024 characters"})
		}
		patch.QrisStatic = &trimmed
	}
	if patch.NMID != nil {
		trimmed := strings.TrimSpace(*patch.NMID)
		if len(trimmed) > 64 {
			return SettingsView{}, domain.NewValidation("nmid is too long",
				domain.FieldError{Field: "nmid", Message: "must be at most 64 characters"})
		}
		patch.NMID = &trimmed
	}
	var clearSlug bool
	if patch.StoreSlug != nil {
		cleaned, err := validateStoreSlug(*patch.StoreSlug)
		if err != nil {
			return SettingsView{}, err
		}
		if cleaned != "" {
			patch.StoreSlug = &cleaned
		} else {
			patch.StoreSlug = nil
			clearSlug = true
		}
	}

	storePatch := repository.StorePatch{
		Name: patch.Name, Address: patch.Address, Phone: patch.Phone,
		Whatsapp: patch.Whatsapp, NPWP: patch.NPWP, LogoURL: patch.LogoURL,
		Timezone: patch.Timezone, Slug: patch.StoreSlug, ClearSlug: clearSlug,
	}
	if patch.TaxRate != nil {
		bp, _ := validateTaxRate(*patch.TaxRate)
		storePatch.TaxRateBP = &bp
	}
	if patch.PriceRounding != nil {
		storePatch.PriceRounding = patch.PriceRounding
	}
	storePatch.InvoiceFormat = patch.InvoiceFormat
	if patch.InvoiceSeqWidth != nil {
		v := int64(*patch.InvoiceSeqWidth)
		storePatch.InvoiceSeqWidth = &v
	}

	if err := s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		if _, err := repos.Store.Update(ctx, actor.StoreID, storePatch); err != nil {
			return err
		}
		rows := make([]repository.SettingRow, 0, 8)
		add := func(group, key string, value any) error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			rows = append(rows, repository.SettingRow{
				StoreID:   actor.StoreID,
				GroupName: group, Key: key, Value: raw,
			})
			return nil
		}
		if patch.MaxDiscount != nil {
			if err := add(domain.SettingGroupTax, "max_discount", patch.MaxDiscount); err != nil {
				return err
			}
		}
		if patch.DiscountType != nil {
			if err := add(domain.SettingGroupTax, "discount_type", *patch.DiscountType); err != nil {
				return err
			}
		}
		if patch.AutoPrint != nil {
			if err := add(domain.SettingGroupReceipt, "auto_print", *patch.AutoPrint); err != nil {
				return err
			}
		}
		if patch.FooterNote != nil {
			if err := add(domain.SettingGroupReceipt, "footer_note", *patch.FooterNote); err != nil {
				return err
			}
		}
		if patch.PaperSize != nil {
			if err := add(domain.SettingGroupPrinter, "paper_size", *patch.PaperSize); err != nil {
				return err
			}
		}
		if patch.Margin != nil {
			if err := add(domain.SettingGroupPrinter, "margin", *patch.Margin); err != nil {
				return err
			}
		}
		if patch.MaxOfflineDays != nil {
			if err := add(domain.SettingGroupOffline, "max_offline_days", *patch.MaxOfflineDays); err != nil {
				return err
			}
		}
		if patch.StaleAfterHours != nil {
			if err := add(domain.SettingGroupOffline, "stale_after_hours", *patch.StaleAfterHours); err != nil {
				return err
			}
		}
		if patch.OnExceed != nil {
			if err := add(domain.SettingGroupOffline, "on_exceed", *patch.OnExceed); err != nil {
				return err
			}
		}
		if patch.TableOrderingEnabled != nil {
			if err := add(domain.SettingGroupTableOrdering, "enabled", *patch.TableOrderingEnabled); err != nil {
				return err
			}
		}
		if patch.QrisStatic != nil {
			if err := add(domain.SettingGroupPayment, "qris_static", *patch.QrisStatic); err != nil {
				return err
			}
		}
		if patch.NMID != nil {
			if err := add(domain.SettingGroupPayment, "nmid", *patch.NMID); err != nil {
				return err
			}
		}
		if len(rows) > 0 {
			if err := repos.Setting.UpsertMany(ctx, actor.StoreID, rows); err != nil {
				return err
			}
		}
		if repos.Audit != nil {
			after := map[string]any{}
			set := func(key string, v any) { after[key] = v }
			if patch.Name != nil {
				set("name", *patch.Name)
			}
			if patch.Address != nil {
				set("address", *patch.Address)
			}
			if patch.Phone != nil {
				set("phone", *patch.Phone)
			}
			if patch.Whatsapp != nil {
				set("whatsapp", *patch.Whatsapp)
			}
			if patch.NPWP != nil {
				set("npwp", *patch.NPWP)
			}
			if patch.LogoURL != nil {
				set("logoUrl", *patch.LogoURL)
			}
			if patch.Timezone != nil {
				set("timezone", *patch.Timezone)
			}
			if patch.InvoiceFormat != nil {
				set("invoiceFormat", *patch.InvoiceFormat)
			}
			if patch.InvoiceSeqWidth != nil {
				set("invoiceSeqWidth", *patch.InvoiceSeqWidth)
			}
			if patch.TaxRate != nil {
				set("taxRate", *patch.TaxRate)
			}
			if patch.PriceRounding != nil {
				set("priceRounding", *patch.PriceRounding)
			}
			if patch.MaxDiscount != nil {
				set("maxDiscount", *patch.MaxDiscount)
			}
			if patch.DiscountType != nil {
				set("discountType", *patch.DiscountType)
			}
			if patch.AutoPrint != nil {
				set("autoPrint", *patch.AutoPrint)
			}
			if patch.FooterNote != nil {
				set("footerNote", *patch.FooterNote)
			}
			if patch.PaperSize != nil {
				set("paperSize", *patch.PaperSize)
			}
			if patch.Margin != nil {
				set("margin", *patch.Margin)
			}
			if patch.MaxOfflineDays != nil {
				set("maxOfflineDays", *patch.MaxOfflineDays)
			}
			if patch.StaleAfterHours != nil {
				set("staleAfterHours", *patch.StaleAfterHours)
			}
			if patch.OnExceed != nil {
				set("onExceed", *patch.OnExceed)
			}
			if patch.QrisStatic != nil {
				set("qrisStatic", *patch.QrisStatic)
			}
			if patch.NMID != nil {
				set("nmid", *patch.NMID)
			}
			_ = audit(ctx, repos, AuthInput{Actor: actor}, repository.AuditEntry{
				StoreID: &actor.StoreID, ActorID: &actor.UserID,
				Action: "settings.update", EntityType: "settings", EntityID: &actor.StoreID,
				After: jsonRaw(after),
			})
		}
		return nil
	}); err != nil {
		return SettingsView{}, err
	}

	return s.Get(ctx, actor)
}

func validRounding(step int64) bool {
	switch step {
	case 0, 10, 50, 100, 1000:
		return true
	default:
		return false
	}
}

// decode helpers. The settings table stores jsonb, so every read has to tolerate the row being
// absent, null, or holding an unexpected type: a settings read must never be the reason a
// cashier cannot take money.
// decodeInt64 returns nil for a JSON null, which is how "no cap" is stored. Coercing null to 0
// would be behaviourally equivalent today, since 0 also means no cap, but the settings screen
// needs to tell the owner "no limit" apart from "limit of zero rupiah".
func decodeInt64(raw []byte) *int64 {
	var v *int64
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		return nil
	}
	return v
}

func decodeInt64Default(raw []byte, def int64) int64 {
	var v int64
	if err := json.Unmarshal(raw, &v); err != nil {
		return def
	}
	return v
}

func decodeString(raw []byte, def string) string {
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return def
	}
	return v
}

func decodeBool(raw []byte, def bool) bool {
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return def
	}
	return v
}
