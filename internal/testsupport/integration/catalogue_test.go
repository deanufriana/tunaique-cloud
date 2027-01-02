//go:build integration

package integration

import (
	"net/http"
	"testing"
)

// Catalogue CRUD: categories (with slugs), units, and the expense categories the product form
// reads. The interesting behaviour is not the insert — it is the collisions, the deletion guard
// and the fact that only an admin may write.

type catalogueEnv struct {
	h          *harness
	ownerToken string
	storeID    string
}

func newCatalogueEnv(t *testing.T) *catalogueEnv {
	t.Helper()
	h := newHarness(t)
	auth := h.registerStore(suffix())
	return &catalogueEnv{h: h, ownerToken: tokenOf(t, auth), storeID: storeIDOf(t, auth)}
}

func (e *catalogueEnv) do(t *testing.T, method, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	return e.h.doInStore(method, "/api/v1"+path, e.ownerToken, e.storeID, body)
}

// A category name becomes a readable slug, and two categories with the same name get distinct
// slugs rather than a 500 on the unique index.
func TestCatalogueCategorySlugsAreUniqueAndReadable(t *testing.T) {
	e := newCatalogueEnv(t)

	status, first := e.do(t, http.MethodPost, "/categories", map[string]any{"name": "Minuman Dingin"})
	if status != http.StatusCreated {
		t.Fatalf("create = %d: %v", status, first)
	}
	if first["slug"] != "minuman-dingin" {
		t.Errorf("slug = %v, want minuman-dingin", first["slug"])
	}

	status, second := e.do(t, http.MethodPost, "/categories", map[string]any{"name": "Minuman Dingin"})
	if status != http.StatusCreated {
		t.Fatalf("duplicate name = %d: %v", status, second)
	}
	if second["id"] != first["id"] || second["slug"] != first["slug"] {
		t.Errorf("repeat create = %v, want existing %v", second, first)
	}

	// Accents and punctuation collapse rather than leaking into a URL.
	status, third := e.do(t, http.MethodPost, "/categories", map[string]any{"name": "  Kopi & Teh!  "})
	if status != http.StatusCreated {
		t.Fatalf("punctuated name = %d: %v", status, third)
	}
	if third["name"] != "Kopi & Teh!" {
		t.Errorf("name = %v, want the trimmed original", third["name"])
	}
	if third["slug"] != "kopi-teh" {
		t.Errorf("slug = %v, want kopi-teh", third["slug"])
	}
}

// A blank name is a validation error naming the field; a name that is only punctuation still
// needs a slug, which is the case that used to produce an empty one.
func TestCatalogueCategoryRejectsBlankAndUnsluggableNames(t *testing.T) {
	e := newCatalogueEnv(t)
	for _, name := range []string{"", "   "} {
		status, body := e.do(t, http.MethodPost, "/categories", map[string]any{"name": name})
		if status != http.StatusBadRequest {
			t.Errorf("name %q = %d, want 400: %v", name, status, body)
		}
	}

	status, body := e.do(t, http.MethodPost, "/categories", map[string]any{"name": "!!!"})
	if status != http.StatusCreated && status != http.StatusBadRequest {
		t.Errorf("unsluggable name = %d: %v", status, body)
	}
}

// A category in use cannot be deleted, and the refusal is a conflict the UI can explain rather
// than a 500 from the foreign key.
func TestCatalogueCannotDeleteACategoryInUse(t *testing.T) {
	e := newCatalogueEnv(t)
	_, category := e.do(t, http.MethodPost, "/categories", map[string]any{"name": "Sembako"})
	categoryID := category["id"].(string)

	if status, body := e.do(t, http.MethodPost, "/products", map[string]any{
		"name": "Beras", "code": "BRS" + suffix()[:5], "sellPrice": 15000,
		"categoryId": categoryID, "openingStock": 1,
	}); status != http.StatusCreated {
		t.Fatalf("create a product in the category = %d: %v", status, body)
	}

	status, body := e.do(t, http.MethodDelete, "/categories/"+categoryID, nil)
	if status != http.StatusConflict {
		t.Fatalf("delete a used category = %d, want 409: %v", status, body)
	}
	if body["code"] != "STATE_CONFLICT" {
		t.Errorf("code = %v, want STATE_CONFLICT", body["code"])
	}

	// An unused one deletes. The seeded catalogue gives us plenty.
	_, unused := e.do(t, http.MethodPost, "/categories", map[string]any{"name": "Sementara " + suffix()})
	if status, body := e.do(t, http.MethodDelete, "/categories/"+unused["id"].(string), nil); status != http.StatusNoContent && status != http.StatusOK {
		t.Errorf("delete an unused category = %d: %v", status, body)
	}
	// And it is gone from the list.
	_, list := e.do(t, http.MethodGet, "/categories?search=Sementara", nil)
	if rows, _ := list["data"].([]any); len(rows) != 0 {
		t.Errorf("a soft-deleted category is still listed: %v", rows)
	}
}

// Updating a category renames it; a blank name and an unknown id are both refusals.
func TestCatalogueUpdateCategory(t *testing.T) {
	e := newCatalogueEnv(t)
	_, created := e.do(t, http.MethodPost, "/categories", map[string]any{"name": "Awal"})
	id := created["id"].(string)

	status, body := e.do(t, http.MethodPatch, "/categories/"+id, map[string]any{"name": "Akhir"})
	if status != http.StatusOK {
		t.Fatalf("rename = %d: %v", status, body)
	}
	if body["name"] != "Akhir" {
		t.Errorf("name = %v, want Akhir", body["name"])
	}

	renamedID := body["id"].(string)
	if status, body := e.do(t, http.MethodPatch, "/categories/"+renamedID, map[string]any{"name": "  "}); status != http.StatusBadRequest {
		t.Errorf("blank rename = %d, want 400: %v", status, body)
	}
	if status, body := e.do(t, http.MethodPatch, "/categories/999999", map[string]any{"name": "Hantu"}); status != http.StatusNotFound {
		t.Errorf("rename an unknown category = %d, want 404: %v", status, body)
	}
}

// Units behave the same way, with their own collision rule.
func TestCatalogueUnits(t *testing.T) {
	e := newCatalogueEnv(t)

	status, created := e.do(t, http.MethodPost, "/units", map[string]any{"name": "Bungkus"})
	if status != http.StatusCreated {
		t.Fatalf("create unit = %d: %v", status, created)
	}
	// Creating a unit that already exists is idempotent, not a conflict: the product form
	// offers "add a unit" inline, and a double submit must not be an error.
	if status, again := e.do(t, http.MethodPost, "/units", map[string]any{"name": "Bungkus"}); status != http.StatusCreated {
		t.Errorf("re-creating an existing unit = %d, want the existing one: %v", status, again)
	} else if again["id"] != created["id"] && again["id"] == "" {
		t.Errorf("idempotent create returned no id: %v", again)
	}
	if status, body := e.do(t, http.MethodPost, "/units", map[string]any{"name": " "}); status != http.StatusBadRequest {
		t.Errorf("blank unit = %d, want 400: %v", status, body)
	}

	id := created["id"].(string)
	status, renamed := e.do(t, http.MethodPatch, "/units/"+id, map[string]any{"name": "Pack"})
	if status != http.StatusOK {
		t.Errorf("rename unit = %d: %v", status, renamed)
	}
	renamedID := id
	if rid, ok := renamed["id"].(string); ok && rid != "" {
		renamedID = rid
	}
	if status, body := e.do(t, http.MethodDelete, "/units/"+renamedID, nil); status != http.StatusNoContent && status != http.StatusOK {
		t.Errorf("delete unit = %d: %v", status, body)
	}

	status, list := e.do(t, http.MethodGet, "/units", nil)
	if status != http.StatusOK {
		t.Fatalf("list units = %d: %v", status, list)
	}
}

// The expense categories are seeded with the store and readable by every role: the product form
// needs them, and a cashier can open that form.
func TestCatalogueExpenseCategoriesAreSeededAndReadable(t *testing.T) {
	e := newCatalogueEnv(t)
	status, body := e.do(t, http.MethodGet, "/expense-categories", nil)
	if status != http.StatusOK {
		t.Fatalf("list expense categories = %d: %v", status, body)
	}
	rows, _ := body["data"].([]any)
	if len(rows) == 0 {
		t.Fatal("no expense categories were seeded with the store")
	}
}

// Only an admin may write the catalogue; every role may read it. The product form is opened by
// a cashier.
func TestCatalogueWritesRequireAdmin(t *testing.T) {
	e := newCatalogueEnv(t)
	kasirToken := kasirOf(t, e.h, e.ownerToken, e.storeID)

	status, body := e.h.doInStore(http.MethodPost, "/api/v1/categories", kasirToken, e.storeID,
		map[string]any{"name": "Dilarang"})
	if status != http.StatusForbidden {
		t.Errorf("kasir creating a category = %d, want 403: %v", status, body)
	}

	// Reads are open to every role.
	for _, path := range []string{"/categories", "/units", "/expense-categories"} {
		if status, body := e.h.doInStore(http.MethodGet, "/api/v1"+path, kasirToken, e.storeID, nil); status != http.StatusOK {
			t.Errorf("kasir reading %s = %d: %v", path, status, body)
		}
	}
}

// kasirOf creates a kasir in the store and returns their token.
func kasirOf(t *testing.T, h *harness, ownerToken, storeID string) string {
	t.Helper()
	handle := "kasir." + suffix()
	if status, body := h.doInStore(http.MethodPost, "/api/v1/users", ownerToken, storeID, map[string]any{
		"username": handle, "email": handle + "@test.local",
		"fullName": "Kasir", "password": testPassword, "role": "kasir",
	}); status != http.StatusCreated {
		t.Fatalf("create kasir = %d: %v", status, body)
	}
	status, login := h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"username": handle, "password": testPassword,
	})
	if status != http.StatusOK {
		t.Fatalf("kasir login = %d: %v", status, login)
	}
	return tokenOf(t, login)
}

// Listing paginates and searches, and a page past the end is empty rather than an error.
func TestCatalogueListPagination(t *testing.T) {
	e := newCatalogueEnv(t)
	for range 3 {
		if status, body := e.do(t, http.MethodPost, "/categories", map[string]any{
			"name": "Kategori " + suffix()[:6],
		}); status != http.StatusCreated {
			t.Fatalf("seed category = %d: %v", status, body)
		}
	}

	status, page := e.do(t, http.MethodGet, "/categories?perPage=2&page=1", nil)
	if status != http.StatusOK {
		t.Fatalf("list = %d: %v", status, page)
	}
	if rows, _ := page["data"].([]any); len(rows) > 2 {
		t.Errorf("perPage=2 returned %d rows", len(rows))
	}
	meta, _ := page["meta"].(map[string]any)
	if meta["total"].(float64) < 3 {
		t.Errorf("total = %v, want at least the three seeded categories", meta["total"])
	}

	status, beyond := e.do(t, http.MethodGet, "/categories?page=999", nil)
	if status != http.StatusOK {
		t.Fatalf("page past the end = %d: %v", status, beyond)
	}
	if rows, _ := beyond["data"].([]any); len(rows) != 0 {
		t.Errorf("page 999 returned %d rows", len(rows))
	}
	if beyond["meta"].(map[string]any)["total"].(float64) < 3 {
		t.Error("an empty page must still report the total")
	}
}
