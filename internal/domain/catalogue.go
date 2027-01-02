package domain

import (
	"time"
	"uuid"
)

type Category struct {
	ID        int32
	StoreID   uuid.UUID
	Name      string
	Slug      string
	IsActive  bool
	ServerSeq int64
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

type Unit struct {
	ID        int32
	StoreID   uuid.UUID
	Name      string
	ServerSeq int64
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

type ExpenseCategory struct {
	ID        int32
	StoreID   uuid.UUID
	Name      string
	Slug      string
	IsActive  bool
	ServerSeq int64
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

type CategoryFilter struct {
	Search  *string
	Page    int
	PerPage int
}

type UnitFilter struct {
	Search  *string
	Page    int
	PerPage int
}

type ExpenseCategoryFilter struct {
	Search  *string
	Page    int
	PerPage int
}

// Seed data applied in the store-creation transaction (§9.2).
var (
	SeedCategories = []struct{ Name, Slug string }{
		{"Makanan", "makanan"},
		{"Minuman", "minuman"},
		{"Cemilan", "cemilan"},
		{"Sembako", "sembako"},
		{"Lainnya", "lainnya"},
	}

	SeedUnits = []string{"Pcs", "Botol", "Cup", "Bungkus", "Box"}

	SeedExpenseCategories = []struct{ Name, Slug string }{
		{"Listrik", "listrik"},
		{"Air", "air"},
		{"Internet", "internet"},
		{"Sewa Toko", "sewa_toko"},
		{"Gaji", "gaji"},
		{"Transportasi", "transportasi"},
		{"Perlengkapan", "perlengkapan"},
		{"Operasional", "operasional"},
	}
)

// Setting groups (§5.4). Tax/rounding/invoice live on stores, not here.
const (
	SettingGroupTax           = "tax"
	SettingGroupReceipt       = "receipt"
	SettingGroupPrinter       = "printer"
	SettingGroupOffline       = "offline"
	SettingGroupTableOrdering = "table_ordering"
	SettingGroupPayment       = "payment"
)

var SettingDefaults = []struct {
	Group   string
	Key     string
	Default string // JSON literal
}{
	{SettingGroupTax, "max_discount", `null`}, // no cap unless set; IDR amount
	{SettingGroupTax, "discount_type", `"percent"`},
	{SettingGroupReceipt, "auto_print", `true`},
	{SettingGroupReceipt, "footer_note", `""`},
	{SettingGroupPrinter, "paper_size", `"thermal-88"`},
	{SettingGroupPrinter, "margin", `0`},
	{SettingGroupOffline, "max_offline_days", `0`}, // 0 = no limit
	{SettingGroupOffline, "stale_after_hours", `6`},
	{SettingGroupOffline, "on_exceed", `"warn"`},
	{SettingGroupPayment, "qris_static", `""`},
	{SettingGroupPayment, "nmid", `""`},
}

var PaperSizes = []string{"thermal-58", "thermal-80", "thermal-88"}
