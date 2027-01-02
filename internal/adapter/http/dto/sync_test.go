package dto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
)

func TestSyncChangesFromIncludesTombstones(t *testing.T) {
	del := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	resp := SyncChangesFrom(domain.SyncChanges{
		Products:          []domain.Product{{ID: uuid.NewV7(), Name: "Kopi", DeletedAt: &del}},
		Categories:        []domain.Category{{ID: 1, Name: "Minuman", DeletedAt: &del}},
		Units:             []domain.Unit{{ID: 2, Name: "Pcs", DeletedAt: &del}},
		ExpenseCategories: []domain.ExpenseCategory{{ID: 3, Name: "Listrik", DeletedAt: &del}},
		Expenses:          []domain.Expense{{ID: uuid.NewV7(), Description: "Galon", DeletedAt: &del}},
	}, domain.RoleOwner)

	if resp.Changes.Products[0].DeletedAt == nil {
		t.Fatalf("expected product deletedAt")
	}
	if resp.Changes.Categories[0].DeletedAt == nil {
		t.Fatalf("expected category deletedAt")
	}
	if resp.Changes.Units[0].DeletedAt == nil {
		t.Fatalf("expected unit deletedAt")
	}
	if resp.Changes.ExpenseCategories[0].DeletedAt == nil {
		t.Fatalf("expected expenseCategory deletedAt")
	}
	if resp.Changes.Expenses[0].DeletedAt == nil {
		t.Fatalf("expected expense deletedAt")
	}

	raw, err := json.Marshal(ExpenseFrom(domain.Expense{ID: uuid.NewV7(), Description: "Aktif"}))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), "deletedAt") {
		t.Fatalf("expected active expense to omit deletedAt, got %s", raw)
	}
}
