package dto

import (
	"uuid"

	"tunaique-cloud/internal/domain"
)

type ExpenseCategoryRequest struct {
	Name string `json:"name" binding:"required"`
}

type ExpenseRequest struct {
	CategoryID  *string `json:"categoryId"`
	Description string  `json:"description" binding:"required"`
	Amount      int64   `json:"amount" binding:"required"`
	SpentOn     string  `json:"spentOn" binding:"required"`
	PaidFrom    string  `json:"paidFrom"`
}

type ExpenseResponse struct {
	ID              uuid.UUID  `json:"id"`
	CategoryID      *string    `json:"categoryId,omitempty"`
	CategoryName    string     `json:"categoryName"`
	Description     string     `json:"description"`
	Amount          int64      `json:"amount"`
	SpentOn         string     `json:"spentOn"`
	PaidFrom        string     `json:"paidFrom"`
	ReceiptImageURL string     `json:"receiptImageUrl"`
	CreatedBy       *uuid.UUID `json:"createdBy,omitempty"`
	CreatedByName   string     `json:"createdByName"`
	ServerSeq       int64      `json:"serverSeq"`
	CreatedAt       string     `json:"createdAt"`
	UpdatedAt       string     `json:"updatedAt"`
	DeletedAt       *string    `json:"deletedAt,omitempty"`
}

func ExpenseFrom(e domain.Expense) ExpenseResponse {
	return ExpenseResponse{
		ID:              e.ID,
		CategoryID:      formatInt32Ptr(e.CategoryID),
		CategoryName:    e.CategoryName,
		Description:     e.Description,
		Amount:          e.Amount,
		SpentOn:         e.SpentOn.Format("2006-01-02"),
		PaidFrom:        string(e.PaidFrom),
		ReceiptImageURL: e.ReceiptImageURL,
		CreatedBy:       e.CreatedBy,
		CreatedByName:   e.CreatedByName,
		ServerSeq:       e.ServerSeq,
		CreatedAt:       e.CreatedAt.UTC().Format(rfc3339),
		UpdatedAt:       e.UpdatedAt.UTC().Format(rfc3339),
		DeletedAt:       formatTimePtr(e.DeletedAt),
	}
}

func ExpensesFrom(items []domain.Expense) []ExpenseResponse {
	out := make([]ExpenseResponse, 0, len(items))
	for _, item := range items {
		out = append(out, ExpenseFrom(item))
	}
	return out
}
