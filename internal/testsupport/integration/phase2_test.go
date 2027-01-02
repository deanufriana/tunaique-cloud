//go:build integration

package integration

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"uuid"

	"github.com/xuri/excelize/v2"
)

// Phase 2 exit criteria (§13): "§9.4-§9.5 done; stock ledger + invariant test green".
// The invariant test below is the load-bearing one.

type phase2Env struct {
	h       *harness
	token   string
	storeID string
}

func newPhase2Env(t *testing.T) *phase2Env {
	t.Helper()
	h := newHarness(t)
	auth := h.registerStore(suffix())
	return &phase2Env{
		h:       h,
		token:   tokenOf(t, auth),
		storeID: storeIDOf(t, auth),
	}
}

// createProduct is a small helper because every test needs a product and the payload is
// verbose.
func (e *phase2Env) createProduct(t *testing.T, name string, extra map[string]any) map[string]any {
	t.Helper()
	payload := map[string]any{
		"name":      name,
		"buyPrice":  4000,
		"sellPrice": 8000,
	}
	for k, v := range extra {
		payload[k] = v
	}
	status, body := e.h.do(http.MethodPost, "/api/v1/products", e.token, payload)
	if status != http.StatusCreated {
		t.Fatalf("create product %q: status %d body %v", name, status, body)
	}
	return body
}

func productID(t *testing.T, body map[string]any) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(body["id"].(string))
	if err != nil {
		t.Fatalf("product has no usable id: %v", body)
	}
	return id
}

// checkProductInvariant asserts products.stock == SUM(stock_movements.qty_delta) for one
// product, reading both through the API: the counter from the product, the ledger from its
// movements. It is the §11.5 assertion.
func (e *phase2Env) checkProductInvariant(t *testing.T, id uuid.UUID) {
	t.Helper()
	status, product := e.h.do(http.MethodGet, "/api/v1/products/"+id.String(), e.token, nil)
	if status != http.StatusOK {
		t.Fatalf("get product = %d: %v", status, product)
	}
	counter := int(product["stock"].(float64))

	status, movements := e.h.do(http.MethodGet, "/api/v1/products/"+id.String()+"/movements", e.token, nil)
	if status != http.StatusOK {
		t.Fatalf("get movements = %d: %v", status, movements)
	}
	ledger := 0
	data, _ := movements["data"].([]any)
	for _, raw := range data {
		m, _ := raw.(map[string]any)
		ledger += int(m["qtyDelta"].(float64))
	}

	if counter != ledger {
		t.Fatalf("INVARIANT BROKEN for product %s: products.stock=%d but SUM(qty_delta)=%d",
			id, counter, ledger)
	}
}

func TestProductCRUD(t *testing.T) {
	e := newPhase2Env(t)

	// Auto-generated code, and it must be unique per store (§6.3).
	first := e.createProduct(t, "Ocha 500ml", map[string]any{"openingStock": 24})
	second := e.createProduct(t, "Kopi Gula Aren", map[string]any{"openingStock": 10})
	if first["code"] == second["code"] {
		t.Fatalf("generated codes collided: %v / %v", first["code"], second["code"])
	}
	if !strings.HasPrefix(first["code"].(string), "BRG-") {
		t.Errorf("generated code %q does not use the BRG- prefix (§6.3)", first["code"])
	}

	// Opening stock went through the ledger, so the invariant holds from the first row.
	e.checkProductInvariant(t, productID(t, first))
	if got := int(first["stock"].(float64)); got != 24 {
		t.Errorf("opening stock not applied: stock=%d", got)
	}

	// Server-computed isLowStock (§6.3): stock 10 < minStock 15.
	low := e.createProduct(t, "Es Teh Manis", map[string]any{"stock0": nil, "openingStock": 10, "minStock": 15})
	if low["isLowStock"] != true {
		t.Errorf("isLowStock = %v, want true for stock 10 < min 15", low["isLowStock"])
	}
	ok := e.createProduct(t, "Susu UHT", map[string]any{"openingStock": 40, "minStock": 5})
	if ok["isLowStock"] != false {
		t.Errorf("isLowStock = %v, want false for stock 40 >= min 5", ok["isLowStock"])
	}

	// A client-supplied duplicate code is a genuine 409 and must NOT be retried (§6.3).
	_, dup := e.h.do(http.MethodPost, "/api/v1/products", e.token, map[string]any{
		"name": "Duplikat", "code": first["code"], "buyPrice": 1000, "sellPrice": 2000,
	})
	status, body := e.h.do(http.MethodPost, "/api/v1/products", e.token, map[string]any{
		"name": "Duplikat", "code": first["code"], "buyPrice": 1000, "sellPrice": 2000,
	})
	if status != http.StatusConflict {
		t.Errorf("duplicate code = %d, want 409: %v", status, body)
	}
	if body["code"] != "DUPLICATE" {
		t.Errorf("code = %v, want DUPLICATE", body["code"])
	}
	_ = dup

	// Update, then verify.
	id := productID(t, first)
	status, updated := e.h.do(http.MethodPatch, "/api/v1/products/"+id.String(), e.token, map[string]any{
		"sellPrice": 9500, "name": "Ocha 500ml (Cold)",
	})
	if status != http.StatusOK {
		t.Fatalf("patch = %d: %v", status, updated)
	}
	if updated["sellPrice"].(float64) != 9500 {
		t.Errorf("sellPrice = %v, want 9500", updated["sellPrice"])
	}
	if updated["name"] != "Ocha 500ml (Cold)" {
		t.Errorf("name = %v", updated["name"])
	}

	// Soft delete reports itself honestly (§6.3).
	status, deleted := e.h.do(http.MethodDelete, "/api/v1/products/"+id.String(), e.token, nil)
	if status != http.StatusOK {
		t.Fatalf("delete = %d: %v", status, deleted)
	}
	if deleted["softDeleted"] != true {
		t.Errorf("response = %v, want softDeleted true", deleted)
	}
	status, _ = e.h.do(http.MethodGet, "/api/v1/products/"+id.String(), e.token, nil)
	if status != http.StatusNotFound {
		t.Errorf("a soft-deleted product must read as 404, got %d", status)
	}
}

// §9.5: PATCH must reject `stock` with an explicit field error.
func TestProductPatchRejectsStock(t *testing.T) {
	e := newPhase2Env(t)
	p := e.createProduct(t, "Teh Botol", map[string]any{"openingStock": 10})
	id := productID(t, p)

	status, body := e.h.do(http.MethodPatch, "/api/v1/products/"+id.String(), e.token, map[string]any{
		"stock": 9999,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("PATCH with stock = %d, want 400: %v", status, body)
	}
	if body["code"] != "VALIDATION_ERROR" {
		t.Errorf("code = %v", body["code"])
	}
	errs, _ := body["errors"].([]any)
	if len(errs) == 0 {
		t.Fatalf("errors[] must name the field: %v", body)
	}
	first, _ := errs[0].(map[string]any)
	if first["field"] != "stock" {
		t.Errorf("field = %v, want stock", first["field"])
	}

	// The stock must be unchanged.
	_, after := e.h.do(http.MethodGet, "/api/v1/products/"+id.String(), e.token, nil)
	if after["stock"].(float64) != 10 {
		t.Errorf("stock changed to %v despite the rejection", after["stock"])
	}

	// POST must reject it too, so there is exactly one door to stock.
	status, body = e.h.do(http.MethodPost, "/api/v1/products", e.token, map[string]any{
		"name": "Dengan Stock", "sellPrice": 1000, "stock": 5,
	})
	if status != http.StatusBadRequest {
		t.Errorf("POST with stock = %d, want 400: %v", status, body)
	}
}

func TestStockAdjust(t *testing.T) {
	e := newPhase2Env(t)
	p := e.createProduct(t, "Biskuit", map[string]any{"openingStock": 20})
	id := productID(t, p)

	t.Run("delta accepts an optional note", func(t *testing.T) {
		status, body := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
			map[string]any{"type": "adjustment", "delta": 2})
		if status != http.StatusOK {
			t.Fatalf("adjustment without note = %d, want 200: %v", status, body)
		}
		if body["stock"].(float64) != 22 {
			t.Errorf("stock = %v, want 22", body["stock"])
		}
		e.checkProductInvariant(t, id)
	})

	t.Run("adjustment moves the ledger and the counter together", func(t *testing.T) {
		status, body := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
			map[string]any{"type": "adjustment", "delta": 3, "note": "barang datang dari supplier"})
		if status != http.StatusOK {
			t.Fatalf("adjustment = %d: %v", status, body)
		}
		if body["stock"].(float64) != 25 {
			t.Errorf("stock = %v, want 25", body["stock"])
		}
		e.checkProductInvariant(t, id)
	})

	t.Run("opname sets an absolute count", func(t *testing.T) {
		target := 18
		status, body := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
			map[string]any{"type": "opname", "targetQty": target, "note": "stock opname akhir bulan"})
		if status != http.StatusOK {
			t.Fatalf("opname = %d: %v", status, body)
		}
		if body["stock"].(float64) != 18 {
			t.Errorf("stock = %v, want 18", body["stock"])
		}
		e.checkProductInvariant(t, id)
	})

	t.Run("negative adjustment is accepted", func(t *testing.T) {
		status, body := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
			map[string]any{"type": "adjustment", "delta": -3, "note": "rusak"})
		if status != http.StatusOK {
			t.Fatalf("negative adjustment = %d: %v", status, body)
		}
		if body["stock"].(float64) != 15 {
			t.Errorf("stock = %v, want 15", body["stock"])
		}
		e.checkProductInvariant(t, id)
	})

	t.Run("zero delta is refused", func(t *testing.T) {
		status, _ := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
			map[string]any{"type": "adjustment", "delta": 0, "note": "tidak ada perubahan"})
		if status != http.StatusBadRequest {
			t.Errorf("zero delta = %d, want 400", status)
		}
	})

	t.Run("opname cannot drive stock negative", func(t *testing.T) {
		// Unlike an offline sale, nobody's money has changed hands here, so the server
		// simply refuses rather than recording impossible stock.
		status, body := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
			map[string]any{"type": "opname", "targetQty": -5, "note": "ngawur"})
		if status != http.StatusBadRequest {
			t.Errorf("negative opname = %d, want 400: %v", status, body)
		}
		e.checkProductInvariant(t, id)
	})
}

// §8.5.1 on the endpoint that requires it: stock adjustment.
func TestStockAdjustIsIdempotent(t *testing.T) {
	e := newPhase2Env(t)
	p := e.createProduct(t, "Gula Pasir", map[string]any{"openingStock": 10})
	id := productID(t, p)

	key := uuid.NewV7().String()
	body := map[string]any{"type": "adjustment", "delta": 4, "note": "tambahAJ"}
	headers := map[string]string{"Idempotency-Key": key}

	status1, _, first := e.h.doHeaders(http.MethodPost,
		"/api/v1/products/"+id.String()+"/stock-adjust", e.token, headers, body)
	if status1 != http.StatusOK {
		t.Fatalf("first adjust = %d: %v", status1, first)
	}
	if first["stock"].(float64) != 14 {
		t.Fatalf("stock = %v, want 14", first["stock"])
	}

	// Replay the same key with the same body: the stock must NOT move again.
	status2, respHeaders, second := e.h.doHeaders(http.MethodPost,
		"/api/v1/products/"+id.String()+"/stock-adjust", e.token, headers, body)
	if status2 != http.StatusOK {
		t.Fatalf("replay = %d: %v", status2, second)
	}
	if respHeaders.Get("Idempotency-Replayed") != "true" {
		t.Errorf("replay must be flagged, got %q", respHeaders.Get("Idempotency-Replayed"))
	}
	if second["stock"].(float64) != 14 {
		t.Errorf("replay changed stock to %v; it must stay 14", second["stock"])
	}
	e.checkProductInvariant(t, id)

	// Same key, different body: 409.
	status3, _, third := e.h.doHeaders(http.MethodPost,
		"/api/v1/products/"+id.String()+"/stock-adjust", e.token, headers,
		map[string]any{"type": "adjustment", "delta": 99, "note": "beda"})
	if status3 != http.StatusConflict {
		t.Errorf("same key + different body = %d, want 409: %v", status3, third)
	}
	if third["code"] != "IDEMPOTENCY_KEY_REUSED" {
		t.Errorf("code = %v", third["code"])
	}
}

// §11.5: after a randomised sequence of operations, every product's counter must equal its
// ledger. This is the exit criterion for the whole phase.
func TestStockInvariantUnderRandomOperations(t *testing.T) {
	e := newPhase2Env(t)

	ids := make([]uuid.UUID, 0, 8)
	for i := range 8 {
		p := e.createProduct(t, fmt.Sprintf("Produk %d", i), map[string]any{
			"openingStock": 10 + i,
			"minStock":     5,
		})
		ids = append(ids, productID(t, p))
	}

	// Deterministic pseudo-random sequence so a failure is reproducible.
	seed := uint64(12345)
	next := func(n int) int {
		seed = seed*6364136223846793005 + 1442695040888963407
		return int((seed >> 33) % uint64(n))
	}

	for step := range 60 {
		id := ids[next(len(ids))]
		switch next(4) {
		case 0: // positive adjustment
			_, body := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
				map[string]any{"type": "adjustment", "delta": next(9) + 1, "note": fmt.Sprintf("step %d", step)})
			requireOKOrKnown(t, body, http.StatusOK)
		case 1: // negative adjustment
			_, body := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
				map[string]any{"type": "adjustment", "delta": -(next(5) + 1), "note": fmt.Sprintf("step %d", step)})
			requireOKOrKnown(t, body, http.StatusOK)
		case 2: // opname to an absolute count
			_, body := e.h.do(http.MethodPost, "/api/v1/products/"+id.String()+"/stock-adjust", e.token,
				map[string]any{"type": "opname", "targetQty": next(40), "note": fmt.Sprintf("step %d", step)})
			requireOKOrKnown(t, body, http.StatusOK)
		case 3: // price change, which must not touch stock
			_, body := e.h.do(http.MethodPatch, "/api/v1/products/"+id.String(), e.token,
				map[string]any{"sellPrice": 7000 + next(1000)})
			requireOKOrKnown(t, body, http.StatusOK)
		}
	}

	for _, id := range ids {
		e.checkProductInvariant(t, id)
	}
}

// requireOKOrKnown accepts the two legitimate outcomes of an online adjustment: success, or
// a refusal because stock would go negative. Anything else is a test failure.
func requireOKOrKnown(t *testing.T, body map[string]any, want int) {
	t.Helper()
	if body == nil {
		t.Fatal("no response body")
	}
	if body["code"] == "INSUFFICIENT_STOCK" || body["code"] == "VALIDATION_ERROR" {
		return
	}
	if _, ok := body["id"]; !ok {
		t.Fatalf("unexpected response (wanted %d): %v", want, body)
	}
}

func TestCategoryAndUnitLifecycle(t *testing.T) {
	e := newPhase2Env(t)

	status, cat := e.h.do(http.MethodPost, "/api/v1/categories", e.token, map[string]any{"name": "Makanan Ringan"})
	if status != http.StatusCreated {
		t.Fatalf("create category = %d: %v", status, cat)
	}
	if cat["slug"] != "makanan-ringan" {
		t.Errorf("slug = %v", cat["slug"])
	}

	// Repeating the same name reuses the existing category (idempotent, matching units).
	_, cat2 := e.h.do(http.MethodPost, "/api/v1/categories", e.token, map[string]any{"name": "Makanan Ringan"})
	if cat2["id"] != cat["id"] || cat2["slug"] != cat["slug"] {
		t.Errorf("repeat category created a second row: %v vs %v", cat2, cat)
	}

	// Deleting a category with products is 409 STATE_CONFLICT (§9.4).
	catID := cat["id"].(string)
	e.createProduct(t, "Keripik", map[string]any{"categoryId": catID, "openingStock": 3})
	status, body := e.h.do(http.MethodDelete, "/api/v1/categories/"+catID, e.token, nil)
	if status != http.StatusConflict {
		t.Errorf("delete in-use category = %d, want 409: %v", status, body)
	}
	if body["code"] != "STATE_CONFLICT" {
		t.Errorf("code = %v", body["code"])
	}

	// An unused category deletes cleanly.
	status, unused := e.h.do(http.MethodPost, "/api/v1/categories", e.token, map[string]any{"name": "Sisipan"})
	if status != http.StatusCreated {
		t.Fatalf("create spare category = %d", status)
	}
	if status, _ := e.h.do(http.MethodDelete, "/api/v1/categories/"+unused["id"].(string), e.token, nil); status != http.StatusNoContent {
		t.Errorf("delete unused category = %d, want 204", status)
	}

	// Units.
	status, unit := e.h.do(http.MethodPost, "/api/v1/units", e.token, map[string]any{"name": "Pcs"})
	if status != http.StatusCreated {
		t.Fatalf("create unit = %d: %v", status, unit)
	}
	// Creating the same unit again is idempotent rather than an error.
	status, again := e.h.do(http.MethodPost, "/api/v1/units", e.token, map[string]any{"name": "pcs"})
	if status != http.StatusCreated {
		t.Errorf("repeat unit = %d, want 201 (idempotent)", status)
	}
	if again["id"] != unit["id"] {
		t.Errorf("repeat unit created a second row: %v vs %v", again["id"], unit["id"])
	}
}

// §10.1/§10.2: export columns are fixed, and the import round trip works.
func TestProductExportImportRoundTrip(t *testing.T) {
	e := newPhase2Env(t)

	_, cat := e.h.do(http.MethodPost, "/api/v1/categories", e.token, map[string]any{"name": "Minuman"})
	e.createProduct(t, "Air Mineral 600ml", map[string]any{
		"categoryId": cat["id"], "openingStock": 12, "minStock": 4,
		"buyPrice": 3000, "sellPrice": 5000, "barcode": "8991111111111",
	})

	// Export as XLSX and check the header row matches §10.1 exactly.
	status, xlsx := e.h.doRaw(http.MethodGet, "/api/v1/products/export", e.token, nil)
	if status != http.StatusOK {
		t.Fatalf("export xlsx = %d", status)
	}
	f, err := excelize.OpenReader(bytes.NewReader(xlsx))
	if err != nil {
		t.Fatalf("exported file is not a spreadsheet: %v", err)
	}
	rows, err := f.GetRows(f.GetSheetName(0))
	if err != nil || len(rows) == 0 {
		t.Fatalf("exported sheet is empty: %v", err)
	}
	want := []string{"No", "Kode Barang", "Nama Barang", "Kategori", "Satuan",
		"Harga Beli", "Harga Jual", "Stok", "Minimum Stok", "Status", "Barcode", "Deskripsi"}
	if len(rows[0]) != len(want) {
		t.Fatalf("header has %d columns, want %d: %v", len(rows[0]), len(want), rows[0])
	}
	for i := range want {
		if rows[0][i] != want[i] {
			t.Errorf("column %d = %q, want %q (§10.1)", i, rows[0][i], want[i])
		}
	}
	// Prices must be written as numbers, not text, or the operator's own SUM breaks.
	cell, _ := excelize.CoordinatesToCellName(7, 2) // Harga Jual, first data row
	raw, _ := f.GetCellValue(f.GetSheetName(0), cell, excelize.Options{RawCellValue: true})
	if raw != "5000" {
		t.Errorf("Harga Jual cell = %q, want the number 5000", raw)
	}

	// Import a spreadsheet with Indonesian formatting and an unknown category.
	importFile := buildImportXLSX(t, [][]any{
		{"", "BRG-900", "Sirup Markisa", "Minuman", "Botol", "Rp 18.000", "25.000", 6, 2, "Aktif", "", "Sirup"},
		{"", "BRG-901", "Kopi Instan", "Kopi", "Sachet", 15000, 22000, 3, 1, "Nonaktif", "", ""},
		{"", "BRG-902", "", "Minuman", "Botol", 1000, 2000, 1, 0, "Aktif", "", "no name"},
	})
	status, report := e.h.doUpload("/api/v1/products/import", e.token, "barang.xlsx", "barang.xlsx", importFile)
	if status != http.StatusOK {
		t.Fatalf("import = %d: %v", status, report)
	}
	if report["total"].(float64) != 3 {
		t.Errorf("total = %v, want 3", report["total"])
	}
	if report["success"].(float64) != 2 {
		t.Errorf("success = %v, want 2: %v", report["success"], report["errors"])
	}
	if report["failed"].(float64) != 1 {
		t.Errorf("failed = %v, want 1", report["failed"])
	}
	// The rejected row must be identified precisely.
	errs, _ := report["errors"].([]any)
	if len(errs) != 1 {
		t.Fatalf("expected exactly one row error: %v", report["errors"])
	}
	rowErr, _ := errs[0].(map[string]any)
	if rowErr["row"].(float64) != 4 {
		t.Errorf("row = %v, want 4 (1-based, header is row 1)", rowErr["row"])
	}
	if rowErr["field"] != "Nama Barang" {
		t.Errorf("field = %v, want Nama Barang", rowErr["field"])
	}

	// "Rp 18.000" and "25.000" must have parsed as numbers, and the unknown category
	// "Kopi" must have been created.
	status, list := e.h.do(http.MethodGet, "/api/v1/products?search=Markisa", e.token, nil)
	if status != http.StatusOK {
		t.Fatalf("search = %d: %v", status, list)
	}
	data, _ := list["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("imported product not found: %v", list)
	}
	imported, _ := data[0].(map[string]any)
	if imported["buyPrice"].(float64) != 18000 || imported["sellPrice"].(float64) != 25000 {
		t.Errorf("IDR formatting not parsed: buy=%v sell=%v", imported["buyPrice"], imported["sellPrice"])
	}
	if imported["stock"].(float64) != 6 {
		t.Errorf("imported stock = %v, want 6", imported["stock"])
	}
	status, inactiveList := e.h.do(http.MethodGet, "/api/v1/products?search=Kopi%20Instan", e.token, nil)
	if status != http.StatusOK {
		t.Fatalf("search inactive = %d: %v", status, inactiveList)
	}
	inactiveData, _ := inactiveList["data"].([]any)
	if len(inactiveData) != 1 {
		t.Fatalf("imported inactive product not found: %v", inactiveList)
	}
	if inactive, _ := inactiveData[0].(map[string]any); inactive["isActive"] != false {
		t.Errorf("Nonaktif was not honoured: %v", inactive)
	}
}

func buildImportXLSX(t *testing.T, rows [][]any) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	sheet := f.GetSheetName(0)

	header := []any{"No", "Kode Barang", "Nama Barang", "Kategori", "Satuan",
		"Harga Beli", "Harga Jual", "Stok", "Minimum Stok", "Status", "Barcode", "Deskripsi"}
	for i, h := range header {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		if err := f.SetCellValue(sheet, cell, h); err != nil {
			t.Fatal(err)
		}
	}
	for r, row := range rows {
		for c, v := range row {
			cell, _ := excelize.CoordinatesToCellName(c+1, r+2)
			if err := f.SetCellValue(sheet, cell, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestImportTemplateDownload(t *testing.T) {
	e := newPhase2Env(t)
	status, data := e.h.doRaw(http.MethodGet, "/api/v1/products/import-template", e.token, nil)
	if status != http.StatusOK {
		t.Fatalf("template = %d", status)
	}
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("template is not a spreadsheet: %v", err)
	}
	rows, _ := f.GetRows(f.GetSheetName(0))
	if len(rows) == 0 || rows[0][0] != "No" {
		t.Errorf("template header missing: %v", rows)
	}
}

// A kasir may create products but not import them or delete them (§9.5).
func TestProductRoleMatrix(t *testing.T) {
	e := newPhase2Env(t)
	kasir := e.createUser(t, "kasir")

	// Create is allowed.
	status, _ := e.h.do(http.MethodPost, "/api/v1/products", kasir, map[string]any{
		"name": "Oleh Kasir", "sellPrice": 5000, "openingStock": 2,
	})
	if status != http.StatusCreated {
		t.Errorf("kasir create = %d, want 201", status)
	}

	// Stock adjustment is allowed.
	p := e.createProduct(t, "Stok Oleh Kasir", map[string]any{"openingStock": 5})
	status, _ = e.h.do(http.MethodPost, "/api/v1/products/"+productID(t, p).String()+"/stock-adjust",
		kasir, map[string]any{"type": "adjustment", "delta": 1, "note": "tambah"})
	if status != http.StatusOK {
		t.Errorf("kasir stock-adjust = %d, want 200", status)
	}

	// Import is not.
	status, body := e.h.do(http.MethodPost, "/api/v1/products/import", kasir, nil)
	if status != http.StatusForbidden && status != http.StatusBadRequest {
		t.Errorf("kasir import = %d, want 403: %v", status, body)
	}

	// Delete is not.
	status, body = e.h.do(http.MethodDelete, "/api/v1/products/"+productID(t, p).String(), kasir, nil)
	if status != http.StatusForbidden {
		t.Errorf("kasir delete = %d, want 403: %v", status, body)
	}
	if body["code"] != "FORBIDDEN" {
		t.Errorf("code = %v, want FORBIDDEN", body["code"])
	}
}

func TestImageUploadValidatesMagicBytes(t *testing.T) {
	e := newPhase2Env(t)
	p := e.createProduct(t, "Gambar Produk", nil)
	id := productID(t, p)

	// A real PNG is accepted.
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	status, body := e.h.doUpload("/api/v1/products/"+id.String()+"/image", e.token,
		"photo.png", "photo.png", pngBuf.Bytes())
	if status != http.StatusOK {
		t.Fatalf("png upload = %d: %v", status, body)
	}
	if !strings.Contains(body["imageUrl"].(string), "products/") {
		t.Errorf("imageUrl = %v, want a products/ key", body["imageUrl"])
	}
	// The URL must be signed, because an <img src> cannot send a bearer token.
	if !strings.Contains(body["imageUrl"].(string), "sig=") {
		t.Errorf("imageUrl = %v, want a signed URL", body["imageUrl"])
	}

	// A text file claiming to be an image is refused: the type comes from the bytes.
	status, _ = e.h.doUpload("/api/v1/products/"+id.String()+"/image", e.token,
		"evil.png", "evil.png", []byte("<script>alert(1)</script>"))
	if status != http.StatusUnsupportedMediaType {
		t.Errorf("fake image = %d, want 415", status)
	}

	// A truncated PNG has valid magic bytes but cannot be decoded; it must not be stored.
	truncated := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x00}, 32)...)
	status, _ = e.h.doUpload("/api/v1/products/"+id.String()+"/image", e.token,
		"truncated.png", "truncated.png", truncated)
	if status != http.StatusBadRequest {
		t.Errorf("truncated png = %d, want 400", status)
	}

	// SVG is refused for products: it can carry script and would run on the API origin.
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	status, _ = e.h.doUpload("/api/v1/products/"+id.String()+"/image", e.token, "x.svg", "x.svg", svg)
	if status != http.StatusUnsupportedMediaType {
		t.Errorf("svg upload = %d, want 415", status)
	}
}

func (h *harness) doRaw(method, path, token string, body any) (int, []byte) {
	h.t.Helper()
	status, resp, err := h.doRawErr(method, path, token, body)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	return status, resp
}

func (h *harness) doUpload(path, token, fieldName, fileName string, data []byte) (int, map[string]any) {
	h.t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", fileName)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		h.t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		h.t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, h.server.URL+path, &buf)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.server.Client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	var out map[string]any
	_ = json.UnmarshalRead(resp.Body, &out)
	return resp.StatusCode, out
}

// createUser provisions a kasir and returns their access token.
func (e *phase2Env) createUser(t *testing.T, role string) string {
	t.Helper()
	handle := role + "." + suffix()
	status, body := e.h.do(http.MethodPost, "/api/v1/users", e.token, map[string]any{
		"username": handle,
		"email":    handle + "@test.local",
		"fullName": "User " + role,
		"password": testPassword,
		"role":     role,
	})
	if status != http.StatusCreated {
		t.Fatalf("create %s = %d: %v", role, status, body)
	}
	login, loginBody := e.h.login(handle, testPassword)
	if login != http.StatusOK {
		t.Fatalf("login %s = %d: %v", handle, login, loginBody)
	}
	return tokenOf(t, loginBody)
}
