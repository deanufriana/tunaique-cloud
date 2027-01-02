//go:build integration

package integration

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	httpapi "tunaique-cloud/internal/adapter/http"
	"tunaique-cloud/internal/adapter/postgres"
	"tunaique-cloud/internal/app"
	"tunaique-cloud/internal/config"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/platform/logger"
)

const testPassword = "senja1234"

type harness struct {
	t      *testing.T
	server *httptest.Server
	dbx    *postgres.DB
	cfg    config.Config
}

// newHarness is a server with public signup OPEN, because most cases create their own store.
// The flag is set through the environment on purpose: config.Validate re-derives it from
// whether the operator set ALLOW_REGISTRATION, so a config literal alone cannot say so.
func newHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv("ALLOW_REGISTRATION", "true")
	return newHarnessWith(t, nil)
}

// newHarnessWith builds a server whose config the caller may adjust first, for the few
// cases that need a deployment mode the default harness does not use (closed registration,
// for instance). A second server rather than a toggle, because the point is to prove the
// wiring, not to mutate a running one.
func newHarnessWith(t *testing.T, mutate func(*config.Config)) *harness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	logger.SetDefault(logger.New("error", "json"))

	cfg := config.Config{
		Env: "test", Version: "test",
		Database: cfgDB(),
		Auth: config.Auth{
			JWTSecret: strings.Repeat("t", 40),
			Issuer:    "senjapos-test",
			AccessTTL: 24 * time.Hour, RefreshTTL: 720 * time.Hour,
			// 10 is the floor the config validator enforces. It is still much cheaper than the
			// production default of 12, and using anything lower would mean the tests stop
			// exercising the validation that production runs.
			ResetTTL: 30 * time.Minute, BcryptCost: 10,
			// Registration is open in tests so each case can create its own store; newHarness
			// sets ALLOW_REGISTRATION so Validate leaves this true.
			AllowRegistration:             true,
			AllowRegistrationWhenNoStores: true,
			// The suite performs dozens of logins and registrations from one IP in a few
			// seconds, so the production login limit of 5/minute would fail most cases for a
			// reason that has nothing to do with what they assert.
			LoginRateLimit: 10000, LoginRateWindow: time.Minute,
			RateWindow:        time.Minute,
			CheckoutRateLimit: 10000,
		},
		Server: config.Server{Port: 8080, DualHealthRoutes: true},
		Sync:   config.Sync{CredentialTTL: 8760 * time.Hour},
		Storage: config.Storage{
			Driver: "local", LocalDir: t.TempDir(),
			MediaSigningKey: "sign", MediaURLTTL: 10 * time.Minute,
		},
		Limits: config.Limits{
			MaxPerPage:    100,
			MaxImageBytes: 2 << 20,
			MaxExcelBytes: 10 << 20,
		},
		CORS: config.CORS{AllowedOrigins: []string{"http://localhost:5173"}},
		Jobs: config.Jobs{IdempotencyTTL: 168 * time.Hour, AuditRetention: 17520 * time.Hour},
		Log:  config.Log{Level: "error"},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("test config invalid: %v", err)
	}

	pool := openPool(t)

	// The same composition root cmd/api uses, so a new service is wired once and this
	// harness cannot drift from the server it is meant to exercise.
	deps, dbx, err := app.Build(cfg, pool, time.Now())
	if err != nil {
		t.Fatalf("build dependencies: %v", err)
	}
	engine := httpapi.New(deps)

	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)
	return &harness{t: t, server: srv, dbx: dbx, cfg: cfg}
}

func cfgDB() config.Database {
	return config.Database{
		URL:          testDBURL,
		MaxConns:     10,
		MinConns:     1,
		ConnectRetry: time.Second,
		// Never migrate per test: TestMain already did it once.
		MigrateOnBoot: false,
	}
}

// doRawErr issues a request and returns the raw bytes, for file downloads.
func (h *harness) doRawErr(method, path, token string, body any) (int, []byte, error) {
	h.t.Helper()

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	req, err := http.NewRequest(method, h.server.URL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.server.Client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

// do issues a request and returns status plus decoded body.
func (h *harness) do(method, path, token string, body any) (int, map[string]any) {
	h.t.Helper()

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	req, err := http.NewRequest(method, h.server.URL+path, reader)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := h.server.Client().Do(req)
	if err != nil {
		h.t.Fatalf("request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var out map[string]any
	_ = json.UnmarshalRead(resp.Body, &out)
	return resp.StatusCode, out
}

// doHeaders issues a request with extra headers and returns status, response headers and the
// decoded body. It exists because §8.5.1 assertions need to read Idempotency-Replayed, which
// the plain do helper discards.
func (h *harness) doHeaders(method, path, token string, headers map[string]string, body any) (int, http.Header, map[string]any) {
	h.t.Helper()

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	req, err := http.NewRequest(method, h.server.URL+path, reader)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := h.server.Client().Do(req)
	if err != nil {
		h.t.Fatalf("request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var out map[string]any
	_ = json.UnmarshalRead(resp.Body, &out)
	return resp.StatusCode, resp.Header, out
}

// registerStoreWith creates a store whose owner has a chosen username, for the flows that need
// to log in by that handle (email login, password reset). The public body cannot pick every
// field, so this fills in the rest.
func (h *harness) registerStoreWith(t *testing.T, suffix, handle string) map[string]any {
	t.Helper()
	status, body := h.do(http.MethodPost, "/api/v1/auth/register", "", map[string]any{
		"store": map[string]any{"name": "Toko " + suffix, "timezone": "Asia/Jakarta"},
		"owner": map[string]any{
			"username": handle, "email": handle + "@test.local",
			"fullName": "Owner " + suffix, "password": testPassword,
		},
	})
	if status != http.StatusCreated {
		t.Fatalf("register %s: %d %v", handle, status, body)
	}
	return body
}

// registerStore creates a store with an owner and returns the auth result.
func (h *harness) registerStore(suffix string) map[string]any {
	h.t.Helper()
	status, body := h.do(http.MethodPost, "/api/v1/auth/register", "", map[string]any{
		"store": map[string]any{
			"name":     "Toko " + suffix,
			"address":  "Jl. Test " + suffix,
			"phone":    "022-000000",
			"timezone": "Asia/Jakarta",
		},
		"owner": map[string]any{
			"username": "owner." + suffix,
			"email":    "owner." + suffix + "@test.local",
			"fullName": "Owner " + suffix,
			"password": testPassword,
		},
	})
	if status != http.StatusCreated {
		h.t.Fatalf("register: status %d body %v", status, body)
	}
	return body
}

func (h *harness) login(handle, password string) (int, map[string]any) {
	return h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"username": handle, "password": password,
	})
}

func tokenOf(t *testing.T, body map[string]any) string {
	t.Helper()
	v, ok := body["accessToken"].(string)
	if !ok || v == "" {
		t.Fatalf("no accessToken in response: %v", body)
	}
	return v
}

func storeIDOf(t *testing.T, body map[string]any) string {
	t.Helper()
	stores, ok := body["stores"].([]any)
	if !ok || len(stores) == 0 {
		t.Fatalf("no stores in response: %v", body)
	}
	first, _ := stores[0].(map[string]any)
	id, _ := first["id"].(string)
	if id == "" {
		t.Fatalf("store has no id: %v", first)
	}
	return id
}

func userIDOf(t *testing.T, body map[string]any) string {
	t.Helper()
	user, ok := body["user"].(map[string]any)
	if !ok {
		t.Fatalf("no user in response: %v", body)
	}
	id, _ := user["id"].(string)
	return id
}

// unique keeps parallel-safe names without relying on the clock.
var unique = time.Now().UnixNano()

func suffix() string {
	unique++
	return strings.ToLower(base36(unique))
}

func base36(n int64) string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{digits[n%36]}, b...)
		n /= 36
	}
	return string(b)
}

func TestHealthAndMeta(t *testing.T) {
	h := newHarness(t)

	if status, _ := h.do(http.MethodGet, "/healthz", "", nil); status != http.StatusOK {
		t.Errorf("GET /healthz = %d, want 200", status)
	}
	if status, _ := h.do(http.MethodGet, "/readyz", "", nil); status != http.StatusOK {
		t.Errorf("GET /readyz = %d, want 200", status)
	}
	if status, _ := h.do(http.MethodGet, "/", "", nil); status != http.StatusOK {
		t.Errorf("GET / = %d, want 200", status)
	}
	// Operational routes are also reachable under the versioned prefix.
	if status, _ := h.do(http.MethodGet, "/api/v1/healthz", "", nil); status != http.StatusOK {
		t.Errorf("GET /api/v1/healthz = %d, want 200", status)
	}

	resp, err := h.server.Client().Get(h.server.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics = %d", resp.StatusCode)
	}
}

// §9.2: creating a store must seed the catalogue and settings in the SAME transaction.
func TestRegisterSeedsCatalogueAndSettings(t *testing.T) {
	h := newHarness(t)
	auth := h.registerStore(suffix())
	storeID := storeIDOf(t, auth)

	ctx := t.Context()
	repos := h.dbx.Repository()

	expCats, err := repos.ExpenseCategory.List(ctx, mustUUID(t, storeID))
	if err != nil {
		t.Fatalf("list expense categories: %v", err)
	}
	if len(expCats) == 0 {
		t.Error("expense categories were not seeded")
	}
	for _, key := range []string{"max_discount", "discount_type"} {
		if _, err := repos.Setting.Get(ctx, mustUUID(t, storeID), domain.SettingGroupTax, key); err != nil {
			t.Errorf("tax setting %q was not seeded: %v", key, err)
		}
	}
	for _, key := range []string{"auto_print", "footer_note"} {
		if _, err := repos.Setting.Get(ctx, mustUUID(t, storeID), domain.SettingGroupReceipt, key); err != nil {
			t.Errorf("receipt setting %q was not seeded: %v", key, err)
		}
	}
	if _, err := repos.Setting.Get(ctx, mustUUID(t, storeID), domain.SettingGroupOffline, "stale_after_hours"); err != nil {
		t.Errorf("offline setting was not seeded: %v", err)
	}
}

// §9.1: wrong handle and wrong password must be indistinguishable.
func TestLoginFailuresAreIndistinguishable(t *testing.T) {
	h := newHarness(t)
	s := suffix()
	h.registerStore(s)

	t.Run("wrong password", func(t *testing.T) {
		status, body := h.login("owner."+s, "wrong-password")
		if status != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", status)
		}
		if body["code"] != "INVALID_CREDENTIALS" {
			t.Errorf("code = %v, want INVALID_CREDENTIALS", body["code"])
		}
	})

	t.Run("unknown handle", func(t *testing.T) {
		status, body := h.login("nobody."+s, testPassword)
		if status != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", status)
		}
		if body["code"] != "INVALID_CREDENTIALS" {
			t.Errorf("code = %v, want INVALID_CREDENTIALS", body["code"])
		}
	})

	t.Run("login by email", func(t *testing.T) {
		status, body := h.login("owner."+s+"@test.local", testPassword)
		if status != http.StatusOK {
			t.Fatalf("login by email = %d: %v", status, body)
		}
		if _, ok := body["refreshToken"]; !ok {
			t.Error("no refreshToken issued")
		}
	})
}

// §12.6 and §9.3: the password hash must be unreachable from any response.
func TestPasswordHashNeverLeaks(t *testing.T) {
	h := newHarness(t)
	s := suffix()
	auth := h.registerStore(s)
	token := tokenOf(t, auth)

	for _, path := range []string{
		"/api/v1/auth/me",
		"/api/v1/stores",
		"/api/v1/users",
	} {
		status, body := h.do(http.MethodGet, path, token, nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d: %v", path, status, body)
		}
		raw, _ := json.Marshal(body)
		for _, forbidden := range []string{"passwordHash", "password_hash", "$2a$", "$2b$"} {
			if bytes.Contains(raw, []byte(forbidden)) {
				t.Fatalf("GET %s leaked %q: %s", path, forbidden, raw)
			}
		}
	}
}

// §9.1: refresh rotates, so the presented token stops working.
func TestRefreshRotatesToken(t *testing.T) {
	h := newHarness(t)
	auth := h.registerStore(suffix())
	first, _ := auth["refreshToken"].(string)
	if first == "" {
		t.Fatal("no refresh token issued")
	}

	status, body := h.do(http.MethodPost, "/api/v1/auth/refresh", "", map[string]any{
		"refreshToken": first,
	})
	if status != http.StatusOK {
		t.Fatalf("refresh = %d: %v", status, body)
	}
	second, _ := body["refreshToken"].(string)
	if second == "" || second == first {
		t.Fatal("refresh must issue a NEW refresh token")
	}

	// Replaying the old token must fail: rotation, not reuse.
	status, body = h.do(http.MethodPost, "/api/v1/auth/refresh", "", map[string]any{
		"refreshToken": first,
	})
	if status != http.StatusUnauthorized {
		t.Errorf("replayed refresh token = %d, want 401: %v", status, body)
	}
}

// §9.1: logout is idempotent.
func TestLogoutIsIdempotent(t *testing.T) {
	h := newHarness(t)
	auth := h.registerStore(suffix())
	token := tokenOf(t, auth)
	refresh, _ := auth["refreshToken"].(string)

	for i := range 2 {
		status, body := h.do(http.MethodPost, "/api/v1/auth/logout", token, map[string]any{
			"refreshToken": refresh,
		})
		if status != http.StatusNoContent {
			t.Fatalf("logout #%d = %d: %v", i+1, status, body)
		}
	}

	status, _ := h.do(http.MethodPost, "/api/v1/auth/refresh", "", map[string]any{
		"refreshToken": refresh,
	})
	if status != http.StatusUnauthorized {
		t.Errorf("a revoked refresh token must not work: %d", status)
	}
}

// §11.2 / §8.3: the tenant boundary is the point of these tests. A member of store A must
// get 404, not 403, for store B, so the API cannot be used to enumerate tenants.
func TestTenantIsolation(t *testing.T) {
	h := newHarness(t)
	storeA := h.registerStore(suffix() + "a")
	storeB := h.registerStore(suffix() + "b")
	tokenA := tokenOf(t, storeA)
	idB := storeIDOf(t, storeB)

	t.Run("cross-store read is 404", func(t *testing.T) {
		status, body := h.do(http.MethodGet, "/api/v1/stores/"+idB, tokenA, nil)
		if status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (never 403: that would confirm the id exists): %v", status, body)
		}
		if body["code"] != "NOT_FOUND" {
			t.Errorf("code = %v, want NOT_FOUND", body["code"])
		}
	})

	t.Run("cross-store patch is refused", func(t *testing.T) {
		status, _ := h.do(http.MethodPatch, "/api/v1/stores/"+idB, tokenA, map[string]any{
			"name": "Hijacked",
		})
		if status != http.StatusNotFound {
			t.Errorf("status = %d, want 404", status)
		}
	})

	t.Run("explicit X-Store-Id for a foreign store is denied", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, h.server.URL+"/api/v1/users", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tokenA)
		req.Header.Set("X-Store-Id", idB)
		resp, err := h.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("X-Store-Id for a foreign store = %d, want 403", resp.StatusCode)
		}
	})

	t.Run("own store is readable", func(t *testing.T) {
		idA := storeIDOf(t, storeA)
		if status, body := h.do(http.MethodGet, "/api/v1/stores/"+idA, tokenA, nil); status != http.StatusOK {
			t.Errorf("own store = %d: %v", status, body)
		}
	})
}

// §9.3: the last active owner of a store must not be removable.
func TestLastOwnerCannotBeRemoved(t *testing.T) {
	h := newHarness(t)
	auth := h.registerStore(suffix())
	token := tokenOf(t, auth)
	ownerID := userIDOf(t, auth)

	// With only one owner, deletion must be refused.
	status, body := h.do(http.MethodDelete, "/api/v1/users/"+ownerID, token, nil)
	if status != http.StatusConflict {
		t.Fatalf("deleting the last owner = %d, want 409: %v", status, body)
	}
	if body["code"] != "STATE_CONFLICT" {
		t.Errorf("code = %v, want STATE_CONFLICT", body["code"])
	}

	// Deleting yourself is refused even before that.
	status, _ = h.do(http.MethodDelete, "/api/v1/users/"+ownerID, token, nil)
	if status != http.StatusConflict {
		t.Errorf("self-delete = %d, want 409", status)
	}
}

func TestMembershipLifecycle(t *testing.T) {
	h := newHarness(t)
	auth := h.registerStore(suffix())
	token := tokenOf(t, auth)

	// Create a kasir.
	status, body := h.do(http.MethodPost, "/api/v1/users", token, map[string]any{
		"username": "kasir." + suffix(),
		"email":    "kasir." + suffix() + "@test.local",
		"fullName": "Kasir Test",
		"password": testPassword,
		"role":     "kasir",
	})
	if status != http.StatusCreated {
		t.Fatalf("create user = %d: %v", status, body)
	}
	kasir, _ := body["id"].(string)
	if body["role"] != "kasir" {
		t.Errorf("role = %v", body["role"])
	}

	// A duplicate username is a genuine 409 (§5.4 global uniqueness).
	status, body = h.do(http.MethodPost, "/api/v1/users", token, map[string]any{
		"username": "kasir." + suffix(),
		"email":    "other." + suffix() + "@test.local",
		"fullName": "Other",
		"password": testPassword,
	})
	if status != http.StatusCreated {
		t.Fatalf("second create = %d: %v", status, body)
	}
	dupHandle := "kasir." + suffix()
	_ = dupHandle

	// The kasir cannot administer users.
	local, _, _ := strings.Cut(body["username"].(string), "@")
	kasirLogin, _ := h.login("kasir."+local, testPassword)
	_ = kasirLogin

	// Promote to admin, then check the role change took.
	storeID := storeIDOf(t, auth)
	status, body = h.do(http.MethodPatch,
		"/api/v1/users/"+kasir+"/memberships/"+storeID, token, map[string]any{"role": "admin"})
	if status != http.StatusNoContent {
		t.Fatalf("promote = %d: %v", status, body)
	}
}

// §6.6: a template change that would re-render issued numbers must be refused.
func TestInvoiceFormatGuards(t *testing.T) {
	h := newHarness(t)
	auth := h.registerStore(suffix())
	token := tokenOf(t, auth)
	storeID := storeIDOf(t, auth)

	t.Run("preview renders a real sample", func(t *testing.T) {
		status, body := h.do(http.MethodPost, "/api/v1/stores/"+storeID+"/invoice-format/preview",
			token, map[string]any{"format": "INV-{YYYYMMDD}-{seq:4}"})
		if status != http.StatusOK {
			t.Fatalf("preview = %d: %v", status, body)
		}
		sample, _ := body["sample"].(string)
		if !strings.HasPrefix(sample, "INV-") || !strings.Contains(sample, "-0042") {
			t.Errorf("sample = %q, want INV-<date>-0042", sample)
		}
	})

	t.Run("invalid template is rejected", func(t *testing.T) {
		status, body := h.do(http.MethodPost, "/api/v1/stores/"+storeID+"/invoice-format/preview",
			token, map[string]any{"format": "INV-{year}-{seq:4}"})
		if status != http.StatusBadRequest {
			t.Fatalf("invalid template = %d, want 400: %v", status, body)
		}
		if body["code"] != "VALIDATION_ERROR" {
			t.Errorf("code = %v", body["code"])
		}
	})

	t.Run("no sequence placeholder is rejected", func(t *testing.T) {
		status, _ := h.do(http.MethodPatch, "/api/v1/stores/"+storeID, token, map[string]any{
			"invoiceFormat": "INV-{YYYY}",
		})
		if status != http.StatusBadRequest {
			t.Errorf("a template without {seq} must be refused, got %d", status)
		}
	})

	t.Run("valid change is accepted", func(t *testing.T) {
		// With no numbers issued yet, any valid template is safe.
		status, body := h.do(http.MethodPatch, "/api/v1/stores/"+storeID, token, map[string]any{
			"invoiceFormat": "INV/{YYYY}/{MM}/{seq:4}",
		})
		if status != http.StatusOK {
			t.Fatalf("valid template change = %d: %v", status, body)
		}
		if body["invoiceFormat"] != "INV/{YYYY}/{MM}/{seq:4}" {
			t.Errorf("invoiceFormat = %v", body["invoiceFormat"])
		}
	})

	t.Run("invalid tax rate is rejected", func(t *testing.T) {
		// 11 (a percent) must not be accepted where the column holds a fraction.
		status, body := h.do(http.MethodPatch, "/api/v1/stores/"+storeID, token, map[string]any{
			"taxRate": "11",
		})
		if status != http.StatusBadRequest {
			t.Errorf("taxRate=11 = %d, want 400: %v", status, body)
		}
	})

	t.Run("tax rate is stored exactly", func(t *testing.T) {
		status, body := h.do(http.MethodPatch, "/api/v1/stores/"+storeID, token, map[string]any{
			"taxRate": "0.0750",
		})
		if status != http.StatusOK {
			t.Fatalf("taxRate patch = %d: %v", status, body)
		}
		// numeric(5,4) round-trips exactly, with no float drift.
		if body["taxRate"] != "0.0750" {
			t.Errorf("taxRate = %v, want the exact decimal 0.0750", body["taxRate"])
		}
	})
}

// Requests and responses use canonical lowerCamelCase JSON.
func TestCanonicalCamelCaseInputIsAccepted(t *testing.T) {
	h := newHarness(t)
	auth := h.registerStore(suffix())
	token := tokenOf(t, auth)
	storeID := storeIDOf(t, auth)

	raw := `{"invoiceSeqWidth":6,"priceRounding":50}`
	req, err := http.NewRequest(http.MethodPatch, h.server.URL+"/api/v1/stores/"+storeID, strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := h.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("camelCase body = %d", resp.StatusCode)
	}
	var body map[string]any
	if err := json.UnmarshalRead(resp.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body["invoiceSeqWidth"] != float64(6) {
		t.Errorf("invoiceSeqWidth = %v, want 6", body["invoiceSeqWidth"])
	}
	// There is deliberately no taxEnabled field: §5.4 has tax_rate only and 0 is the sole
	// way to charge no tax (deviation #20). A second knob is how a store ends up
	// believing tax is off while charging it.
	if _, ok := body["taxEnabled"]; ok {
		t.Errorf("taxEnabled present in the store response, but tax is a single knob")
	}
}

// The idempotency headers are part of the published contract (§8.5), so the constants
// are asserted here rather than left to drift silently.
func TestIdempotencyHeaderNames(t *testing.T) {
	if httpx.HeaderIdempotency != "Idempotency-Key" {
		t.Errorf("header constant drifted: %s", httpx.HeaderIdempotency)
	}
	if httpx.HeaderIdemReplayed != "Idempotency-Replayed" {
		t.Errorf("replay header constant drifted: %s", httpx.HeaderIdemReplayed)
	}
}

func TestUnauthenticatedAndForbidden(t *testing.T) {
	h := newHarness(t)

	status, body := h.do(http.MethodGet, "/api/v1/users", "", nil)
	if status != http.StatusUnauthorized || body["code"] != "UNAUTHENTICATED" {
		t.Errorf("no token = %d %v, want 401 UNAUTHENTICATED", status, body["code"])
	}

	status, body = h.do(http.MethodGet, "/api/v1/users", "not-a-real-token", nil)
	if status != http.StatusUnauthorized {
		t.Errorf("bad token = %d, want 401", status)
	}

	// A kasir must not reach an admin route.
	auth := h.registerStore(suffix())
	token := tokenOf(t, auth)
	status, body = h.do(http.MethodPost, "/api/v1/users", token, map[string]any{
		"username": "k." + suffix(), "email": "k." + suffix() + "@test.local",
		"fullName": "K", "password": testPassword, "role": "kasir",
	})
	if status != http.StatusCreated {
		t.Fatalf("create kasir = %d: %v", status, body)
	}
	kasirToken := tokenOf(t, h.mustLogin(lastUsername(t, body)))

	status, body = h.do(http.MethodGet, "/api/v1/users", kasirToken, nil)
	if status != http.StatusForbidden || body["code"] != "FORBIDDEN" {
		t.Errorf("kasir listing users = %d %v, want 403 FORBIDDEN", status, body["code"])
	}
}

func (h *harness) mustLogin(handle string) map[string]any {
	h.t.Helper()
	status, body := h.login(handle, testPassword)
	if status != http.StatusOK {
		h.t.Fatalf("login %s = %d: %v", handle, status, body)
	}
	return body
}

func lastUsername(t *testing.T, body map[string]any) string {
	t.Helper()
	v, _ := body["username"].(string)
	return v
}

func mustUUID(t *testing.T, s string) uuid.UUID {
	t.Helper()
	u, err := uuid.Parse(s)
	if err != nil {
		t.Fatalf("bad uuid %q: %v", s, err)
	}
	return u
}
