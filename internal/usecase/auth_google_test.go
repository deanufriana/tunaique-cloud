package usecase

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"math/big"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/golang-jwt/jwt/v5"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type stubTxManager struct {
	repos repository.Repository
}

func (m *stubTxManager) InTx(ctx context.Context, fn func(context.Context, repository.Repository) error) error {
	return fn(ctx, m.repos)
}

type stubGoogleStoreRepo struct {
	repository.StoreRepo
	stores    map[uuid.UUID]domain.Store
	count     int64
	locked    bool
	lastStore domain.Store
}

func (r *stubGoogleStoreRepo) LockBootstrap(_ context.Context) error {
	r.locked = true
	return nil
}

func (r *stubGoogleStoreRepo) Count(_ context.Context) (int64, error) {
	return r.count, nil
}

func (r *stubGoogleStoreRepo) Create(_ context.Context, s domain.Store) (domain.Store, error) {
	if r.stores == nil {
		r.stores = map[uuid.UUID]domain.Store{}
	}
	r.stores[s.ID] = s
	r.lastStore = s
	r.count++
	return s, nil
}

type stubGoogleUserRepo struct {
	repository.UserRepo
	byID        map[uuid.UUID]domain.User
	byLogin     map[string]domain.User
	bySub       map[string]domain.User
	linkedCalls map[uuid.UUID]string
}

func newStubGoogleUserRepo() *stubGoogleUserRepo {
	return &stubGoogleUserRepo{
		byID:        map[uuid.UUID]domain.User{},
		byLogin:     map[string]domain.User{},
		bySub:       map[string]domain.User{},
		linkedCalls: map[uuid.UUID]string{},
	}
}

func (r *stubGoogleUserRepo) MarkEmailVerified(_ context.Context, _ uuid.UUID) error {
	return nil
}

func (r *stubGoogleUserRepo) Create(_ context.Context, u domain.User) (domain.User, error) {
	// Mirror Postgres CreateUser: google_sub is NOT inserted by Create; it requires LinkGoogleSub.
	stored := u
	stored.GoogleSub = ""
	r.byID[stored.ID] = stored
	r.byLogin[stored.Email] = stored
	r.byLogin[stored.Username] = stored
	return stored, nil
}

func (r *stubGoogleUserRepo) Get(_ context.Context, id uuid.UUID) (domain.User, error) {
	u, ok := r.byID[id]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return u, nil
}

func (r *stubGoogleUserRepo) GetByLogin(_ context.Context, handle string) (domain.User, error) {
	u, ok := r.byLogin[handle]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return u, nil
}

func (r *stubGoogleUserRepo) GetByGoogleSub(_ context.Context, sub string) (domain.User, error) {
	u, ok := r.bySub[sub]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return u, nil
}

func (r *stubGoogleUserRepo) LinkGoogleSub(_ context.Context, id uuid.UUID, sub string) error {
	u, ok := r.byID[id]
	if !ok {
		return domain.ErrNotFound
	}
	u.GoogleSub = sub
	r.byID[id] = u
	r.byLogin[u.Email] = u
	r.bySub[sub] = u
	r.linkedCalls[id] = sub
	return nil
}

func (r *stubGoogleUserRepo) Update(_ context.Context, id uuid.UUID, p repository.UserPatch) (domain.User, error) {
	u := r.byID[id]
	if p.AvatarURL != nil {
		u.AvatarURL = *p.AvatarURL
	}
	r.byID[id] = u
	return u, nil
}

func (r *stubGoogleUserRepo) TouchLastLogin(_ context.Context, _ uuid.UUID) error { return nil }

type stubGoogleMemberRepo struct {
	repository.MemberRepo
	stores      *stubGoogleStoreRepo
	memberships map[uuid.UUID][]domain.Membership
}

func (r *stubGoogleMemberRepo) Create(_ context.Context, m domain.StoreMember) (domain.StoreMember, error) {
	if r.memberships == nil {
		r.memberships = map[uuid.UUID][]domain.Membership{}
	}
	st := r.stores.stores[m.StoreID]
	r.memberships[m.UserID] = append(r.memberships[m.UserID], domain.Membership{
		StoreID: m.StoreID, StoreName: st.Name, Role: m.Role,
		Status: m.Status, Timezone: st.Timezone, Currency: st.Currency,
	})
	return m, nil
}

func (r *stubGoogleMemberRepo) ListByUser(_ context.Context, userID uuid.UUID) ([]domain.Membership, error) {
	return r.memberships[userID], nil
}

type stubNoopCatalogRepo struct{ repository.CatalogueRepo }

func (stubNoopCatalogRepo) CreateCategory(context.Context, uuid.UUID, string, string) error {
	return nil
}
func (stubNoopCatalogRepo) CreateUnit(context.Context, uuid.UUID, string) error {
	return nil
}
func (stubNoopCatalogRepo) CreateExpenseCategory(context.Context, uuid.UUID, string, string) error {
	return nil
}

type stubNoopSettingRepo struct{ repository.SettingRepo }

func (stubNoopSettingRepo) UpsertMany(context.Context, uuid.UUID, []repository.SettingRow) error {
	return nil
}

type stubNoopLicenseRepo struct {
	repository.LicenseRepo
	created int
}

func (r *stubNoopLicenseRepo) Create(_ context.Context, l domain.License) (domain.License, error) {
	r.created++
	return l, nil
}

type stubNoopAuditRepo struct{ repository.AuditRepo }

func (stubNoopAuditRepo) Create(context.Context, repository.AuditEntry) error { return nil }

type stubNoopTokenRepo struct{ repository.TokenRepo }

func (stubNoopTokenRepo) CreateRefreshToken(context.Context, repository.RefreshToken) error {
	return nil
}

type stubVerifier struct {
	ident GoogleIdentity
	err   error
}

func (v stubVerifier) Verify(_ context.Context, _ string) (GoogleIdentity, error) {
	return v.ident, v.err
}

func newTestAuthService(t *testing.T, allowReg bool, verifier GoogleVerifier) (*authService, *stubGoogleStoreRepo, *stubGoogleUserRepo, *stubNoopLicenseRepo) {
	t.Helper()
	stores := &stubGoogleStoreRepo{stores: map[uuid.UUID]domain.Store{}}
	users := newStubGoogleUserRepo()
	members := &stubGoogleMemberRepo{stores: stores}
	licenses := &stubNoopLicenseRepo{}

	repos := repository.Repository{
		Store:   stores,
		User:    users,
		Member:  members,
		Catalog: stubNoopCatalogRepo{},
		Setting: stubNoopSettingRepo{},
		License: licenses,
		Audit:   stubNoopAuditRepo{},
		Token:   stubNoopTokenRepo{},
	}
	tokens := NewTokenIssuer("test-secret-key-at-least-32-bytes-long", "tunaique", time.Hour, 24*time.Hour, 4)
	svc := NewAuthService(repos, &stubTxManager{repos: repos}, tokens, AuthConfig{
		RefreshTTL:        24 * time.Hour,
		AllowRegistration: allowReg,
		AllowWhenNoStores: true,
		GoogleClientID:    "test-client-id",
		GoogleVerifier:    verifier,
	})
	return svc, stores, users, licenses
}

func TestRegister_AllowsEmptyStoreName(t *testing.T) {
	svc, stores, _, licenses := newTestAuthService(t, true, nil)

	res, err := svc.Register(t.Context(), RegisterInput{
		Store: RegisterStoreInput{Name: ""},
		Owner: RegisterOwnerInput{
			FullName: "Budi Santoso",
			Username: "budisantoso",
			Email:    "budi@toko.id",
			Password: "password123",
		},
	}, AuthInput{})
	if err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	if stores.lastStore.Name != "" {
		t.Errorf("store.Name = %q, want empty", stores.lastStore.Name)
	}
	if licenses.created != 1 {
		t.Errorf("licenses.created = %d, want 1", licenses.created)
	}
	if len(res.Stores) != 1 || res.Stores[0].Name != "" {
		t.Errorf("res.Stores = %+v, want 1 unnamed store", res.Stores)
	}
}

func TestGoogleLogin_AutoRegistersAndLinksSub(t *testing.T) {
	ident := GoogleIdentity{
		Sub:           "google-sub-123",
		Email:         "ani@gmail.com",
		EmailVerified: true,
		FullName:      "Ani Wijaya",
		AvatarURL:     "https://example.com/ani.png",
	}
	svc, stores, users, licenses := newTestAuthService(t, true, stubVerifier{ident: ident})

	res, err := svc.GoogleLogin(t.Context(), GoogleLoginInput{IDToken: "tok"}, AuthInput{})
	if err != nil {
		t.Fatalf("GoogleLogin returned error: %v", err)
	}
	if res.User.Email != "ani@gmail.com" {
		t.Errorf("email = %q, want ani@gmail.com", res.User.Email)
	}
	if stores.lastStore.Name != "" {
		t.Errorf("store.Name = %q, want empty", stores.lastStore.Name)
	}
	if licenses.created != 1 {
		t.Errorf("licenses.created = %d, want 1", licenses.created)
	}
	if got := users.linkedCalls[res.User.ID]; got != "google-sub-123" {
		t.Fatalf("LinkGoogleSub = %q, want %q", got, "google-sub-123")
	}
	if _, err := users.GetByGoogleSub(t.Context(), "google-sub-123"); err != nil {
		t.Fatalf("user not retrievable by google_sub after auto-register: %v", err)
	}
}

func TestGoogleLogin_ClosedRegistrationRejectsNewUser(t *testing.T) {
	ident := GoogleIdentity{
		Sub:           "google-sub-999",
		Email:         "new@gmail.com",
		EmailVerified: true,
		FullName:      "New User",
	}
	svc, stores, users, _ := newTestAuthService(t, false, stubVerifier{ident: ident})
	stores.count = 1 // bootstrap already complete

	_, err := svc.GoogleLogin(t.Context(), GoogleLoginInput{IDToken: "tok"}, AuthInput{})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation (registration closed)", err)
	}
	if len(users.byID) != 0 {
		t.Errorf("expected no user created, got %d", len(users.byID))
	}
}

func TestGoogleLogin_ExistingEmailLinksSubWithoutCreatingStore(t *testing.T) {
	ident := GoogleIdentity{
		Sub:           "google-sub-existing",
		Email:         "owner@toko.id",
		EmailVerified: true,
		FullName:      "Existing Owner",
	}
	svc, stores, users, _ := newTestAuthService(t, false, stubVerifier{ident: ident})
	stores.count = 1
	existingID := uuid.NewV7()
	existing := domain.User{
		ID: existingID, Username: "owner", Email: "owner@toko.id",
		FullName: "Existing Owner", PasswordHash: "hash", Status: "active",
	}
	users.byID[existingID] = existing
	users.byLogin[existing.Email] = existing

	res, err := svc.GoogleLogin(t.Context(), GoogleLoginInput{IDToken: "tok"}, AuthInput{})
	if err != nil {
		t.Fatalf("GoogleLogin returned error: %v", err)
	}
	if res.User.ID != existingID {
		t.Errorf("user ID = %s, want %s", res.User.ID, existingID)
	}
	if got := users.linkedCalls[existingID]; got != "google-sub-existing" {
		t.Errorf("LinkGoogleSub = %q, want google-sub-existing", got)
	}
	if stores.count != 1 {
		t.Errorf("stores.count = %d, want 1 (no new store created)", stores.count)
	}
}

func TestGoogleIDTokenVerifier_VerifyAndCooldown(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	var fetches atomic.Int32
	n := base64.RawURLEncoding.EncodeToString(priv.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes())
	jwksBody, _ := json.Marshal(map[string]any{
		"keys": []map[string]any{
			{"kty": "RSA", "kid": "kid-1", "use": "sig", "alg": "RS256", "n": n, "e": e},
		},
	})

	verifier := NewGoogleIDTokenVerifier("client-123", "desktop-456", "android-789")
	verifier.jwksURL = "https://jwks.test/certs"
	verifier.http = &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			fetches.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(jwksBody)),
			}, nil
		}),
	}

	sign := func(kid, aud string, verified bool) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, googleClaims{
			Issuer:        "https://accounts.google.com",
			Subject:       "sub-42",
			Audience:      jwt.ClaimStrings{aud},
			ExpiresAt:     jwt.NewNumericDate(time.Now().Add(time.Hour)),
			Email:         "user@gmail.com",
			EmailVerified: verified,
			Name:          "Test User",
		})
		tok.Header["kid"] = kid
		s, err := tok.SignedString(priv)
		if err != nil {
			t.Fatalf("sign jwt: %v", err)
		}
		return s
	}

	got, err := verifier.Verify(t.Context(), sign("kid-1", "client-123", true))
	if err != nil {
		t.Fatalf("Verify valid token failed: %v", err)
	}
	if got.Sub != "sub-42" || got.Email != "user@gmail.com" {
		t.Errorf("unexpected identity: %+v", got)
	}
	if _, err := verifier.Verify(t.Context(), sign("kid-1", "desktop-456", true)); err != nil {
		t.Errorf("Verify desktop audience token failed: %v", err)
	}
	if _, err := verifier.Verify(t.Context(), sign("kid-1", "android-789", true)); err != nil {
		t.Errorf("Verify android audience token failed: %v", err)
	}
	if _, err := verifier.Verify(t.Context(), sign("kid-1", "wrong-aud", true)); err == nil {
		t.Error("expected error for wrong audience")
	}
	if _, err := verifier.Verify(t.Context(), sign("kid-1", "client-123", false)); err == nil {
		t.Error("expected error for unverified email")
	}

	// Unknown kid within 30s cooldown must NOT trigger extra JWKS fetches.
	for _, kid := range []string{"unknown-1", "unknown-2", "unknown-3"} {
		if _, err := verifier.Verify(t.Context(), sign(kid, "client-123", true)); err == nil {
			t.Errorf("expected error for unknown kid %s", kid)
		}
	}
	if gotFetches := fetches.Load(); gotFetches != 1 {
		t.Errorf("JWKS fetches = %d, want 1 (cooldown should suppress unknown-kid bursts)", gotFetches)
	}
}
