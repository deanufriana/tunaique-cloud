package usecase

import (
	"context"
	"testing"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

type catStubMemberRepo struct{ repository.MemberRepo }

func (catStubMemberRepo) GetActive(_ context.Context, storeID, userID uuid.UUID) (domain.StoreMember, error) {
	return domain.StoreMember{StoreID: storeID, UserID: userID, Role: domain.RoleAdmin}, nil
}

type catStubAuditRepo struct{ repository.AuditRepo }

func (catStubAuditRepo) Create(_ context.Context, _ repository.AuditEntry) error { return nil }

type stubCategoryRenameRepo struct {
	repository.CategoryRepo
	items       map[int32]domain.Category
	nextID      int32
	ops         []string
	reassigned  [2]int32
	softDeleted int32
}

func (r *stubCategoryRenameRepo) Get(_ context.Context, _ uuid.UUID, id int32) (domain.Category, error) {
	c, ok := r.items[id]
	if !ok {
		return domain.Category{}, domain.ErrNotFound
	}
	return c, nil
}

func (r *stubCategoryRenameRepo) Create(_ context.Context, c domain.Category) (domain.Category, error) {
	r.ops = append(r.ops, "create")
	r.nextID++
	c.ID = r.nextID
	r.items[c.ID] = c
	return c, nil
}

func (r *stubCategoryRenameRepo) ReassignProducts(_ context.Context, _ uuid.UUID, fromID, toID int32) error {
	r.ops = append(r.ops, "reassign")
	r.reassigned = [2]int32{fromID, toID}
	return nil
}

func (r *stubCategoryRenameRepo) SoftDelete(_ context.Context, _ uuid.UUID, id int32) (domain.Category, error) {
	r.ops = append(r.ops, "delete")
	r.softDeleted = id
	return r.items[id], nil
}

type stubUnitRenameRepo struct {
	repository.UnitRepo
	items       map[int32]domain.Unit
	nextID      int32
	ops         []string
	reassigned  [2]int32
	softDeleted int32
}

func (r *stubUnitRenameRepo) Get(_ context.Context, _ uuid.UUID, id int32) (domain.Unit, error) {
	u, ok := r.items[id]
	if !ok {
		return domain.Unit{}, domain.ErrNotFound
	}
	return u, nil
}

func (r *stubUnitRenameRepo) Create(_ context.Context, u domain.Unit) (domain.Unit, error) {
	r.ops = append(r.ops, "create")
	r.nextID++
	u.ID = r.nextID
	r.items[u.ID] = u
	return u, nil
}

func (r *stubUnitRenameRepo) ReassignProducts(_ context.Context, _ uuid.UUID, fromID, toID int32) error {
	r.ops = append(r.ops, "reassign")
	r.reassigned = [2]int32{fromID, toID}
	return nil
}

func (r *stubUnitRenameRepo) SoftDelete(_ context.Context, _ uuid.UUID, id int32) (domain.Unit, error) {
	r.ops = append(r.ops, "delete")
	r.softDeleted = id
	return r.items[id], nil
}

type stubExpCatRenameRepo struct {
	repository.ExpenseCategoryRepo
	items       map[int32]domain.ExpenseCategory
	nextID      int32
	ops         []string
	reassigned  [2]int32
	newName     string
	softDeleted int32
}

func (r *stubExpCatRenameRepo) Get(_ context.Context, _ uuid.UUID, id int32) (domain.ExpenseCategory, error) {
	c, ok := r.items[id]
	if !ok {
		return domain.ExpenseCategory{}, domain.ErrNotFound
	}
	return c, nil
}

func (r *stubExpCatRenameRepo) Create(_ context.Context, c domain.ExpenseCategory) (domain.ExpenseCategory, error) {
	r.ops = append(r.ops, "create")
	r.nextID++
	c.ID = r.nextID
	r.items[c.ID] = c
	return c, nil
}

func (r *stubExpCatRenameRepo) ReassignExpenses(_ context.Context, _ uuid.UUID, fromID, toID int32, newName string) error {
	r.ops = append(r.ops, "reassign")
	r.reassigned = [2]int32{fromID, toID}
	r.newName = newName
	return nil
}

func (r *stubExpCatRenameRepo) SoftDelete(_ context.Context, _ uuid.UUID, id int32) (domain.ExpenseCategory, error) {
	r.ops = append(r.ops, "delete")
	r.softDeleted = id
	return r.items[id], nil
}

type recordingTxManager struct {
	repos repository.Repository
	calls int
}

func (m *recordingTxManager) InTx(ctx context.Context, fn func(context.Context, repository.Repository) error) error {
	m.calls++
	return fn(ctx, m.repos)
}

func TestRenameByRepointUsesTxAndIsNoOpOnSameKey(t *testing.T) {
	storeID := uuid.NewV7()
	actor := domain.Actor{StoreID: storeID, UserID: uuid.NewV7(), Role: domain.RoleAdmin}

	catRepo := &stubCategoryRenameRepo{
		items:  map[int32]domain.Category{1: {ID: 1, StoreID: storeID, Name: "Makanan", Slug: "makanan"}},
		nextID: 1,
	}
	unitRepo := &stubUnitRenameRepo{
		items:  map[int32]domain.Unit{10: {ID: 10, StoreID: storeID, Name: "Pcs"}},
		nextID: 10,
	}
	expCatRepo := &stubExpCatRenameRepo{
		items:  map[int32]domain.ExpenseCategory{20: {ID: 20, StoreID: storeID, Name: "Listrik", Slug: "listrik"}},
		nextID: 20,
	}
	repos := repository.Repository{
		Member:          catStubMemberRepo{},
		Audit:           catStubAuditRepo{},
		Category:        catRepo,
		Unit:            unitRepo,
		ExpenseCategory: expCatRepo,
	}
	txm := &recordingTxManager{repos: repos}
	catSvc := NewCatalogueService(repos, txm)
	expSvc := NewExpenseService(repos, txm)
	expSvc.now = func() time.Time { return time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC) }

	// No-op when slug / name unchanged.
	if _, err := catSvc.UpdateCategory(t.Context(), actor, 1, "  makanan "); err != nil {
		t.Fatalf("UpdateCategory no-op: %v", err)
	}
	if _, err := catSvc.UpdateUnit(t.Context(), actor, 10, "pcs"); err != nil {
		t.Fatalf("UpdateUnit no-op: %v", err)
	}
	if _, err := expSvc.UpdateCategory(t.Context(), actor, 20, "Listrik"); err != nil {
		t.Fatalf("Expense.UpdateCategory no-op: %v", err)
	}
	if txm.calls != 0 || len(catRepo.ops) != 0 || len(unitRepo.ops) != 0 || len(expCatRepo.ops) != 0 {
		t.Fatalf("expected zero writes for no-op renames, tx=%d", txm.calls)
	}

	// Rename-by-repoint runs create -> reassign -> delete inside InTx.
	gotCat, err := catSvc.UpdateCategory(t.Context(), actor, 1, "Snack")
	if err != nil {
		t.Fatalf("UpdateCategory rename: %v", err)
	}
	if gotCat.ID != 2 || catRepo.reassigned != [2]int32{1, 2} || catRepo.softDeleted != 1 {
		t.Fatalf("unexpected category rename state: %+v %+v", gotCat, catRepo)
	}
	if len(catRepo.ops) != 3 || catRepo.ops[0] != "create" || catRepo.ops[1] != "reassign" || catRepo.ops[2] != "delete" {
		t.Fatalf("unexpected category op order: %v", catRepo.ops)
	}

	gotUnit, err := catSvc.UpdateUnit(t.Context(), actor, 10, "Box")
	if err != nil {
		t.Fatalf("UpdateUnit rename: %v", err)
	}
	if gotUnit.ID != 11 || unitRepo.reassigned != [2]int32{10, 11} || unitRepo.softDeleted != 10 {
		t.Fatalf("unexpected unit rename state: %+v %+v", gotUnit, unitRepo)
	}

	gotExpCat, err := expSvc.UpdateCategory(t.Context(), actor, 20, "PLN")
	if err != nil {
		t.Fatalf("Expense.UpdateCategory rename: %v", err)
	}
	if gotExpCat.ID != 21 || expCatRepo.reassigned != [2]int32{20, 21} || expCatRepo.newName != "PLN" || expCatRepo.softDeleted != 20 {
		t.Fatalf("unexpected expense category rename state: %+v %+v", gotExpCat, expCatRepo)
	}
	if txm.calls != 3 {
		t.Fatalf("expected 3 InTx calls, got %d", txm.calls)
	}
}
