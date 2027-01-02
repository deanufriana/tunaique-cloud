package domain

import (
	"time"
	"uuid"
)

// ExpensePaidFrom mirrors the DB CHECK constraint on expenses.paid_from (§5.4, §9.8).
type ExpensePaidFrom string

const (
	PaidFromCash     ExpensePaidFrom = "cash"
	PaidFromQRIS     ExpensePaidFrom = "qris"
	PaidFromTransfer ExpensePaidFrom = "transfer"
	PaidFromExternal ExpensePaidFrom = "external"
)

func (p ExpensePaidFrom) Valid() bool {
	switch p {
	case PaidFromCash, PaidFromQRIS, PaidFromTransfer, PaidFromExternal:
		return true
	}
	return false
}

// Expense is a store-scoped operational expense (§9.8).
// Amount is integer rupiah (> 0). SpentOn is a store-local calendar date (YYYY-MM-DD).
type Expense struct {
	ID              uuid.UUID
	StoreID         uuid.UUID
	CategoryID      *int32
	CategoryName    string
	Description     string
	Amount          int64
	SpentOn         time.Time
	PaidFrom        ExpensePaidFrom
	ReceiptImageURL string
	CreatedBy       *uuid.UUID
	CreatedByName   string
	ClientCreatedAt *time.Time
	ServerSeq       int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
	DeletedAt       *time.Time
}

type ExpenseFilter struct {
	From       *time.Time
	To         *time.Time
	CategoryID *int32
	Search     *string
	Page       int
	PerPage    int
}

type ExpenseInput struct {
	CategoryID  *int32
	Description string
	Amount      int64
	SpentOn     string // YYYY-MM-DD
	PaidFrom    ExpensePaidFrom
}
