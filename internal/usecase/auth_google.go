package usecase

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/golang-jwt/jwt/v5"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/repository"
)

const defaultGoogleJWKSURL = "https://www.googleapis.com/oauth2/v3/certs"

// GoogleIdentity is the verified identity extracted from a Google OIDC ID token.
type GoogleIdentity struct {
	Sub           string
	Email         string
	EmailVerified bool
	FullName      string
	AvatarURL     string
}

// GoogleVerifier verifies a Google OIDC ID token and returns its identity claims.
type GoogleVerifier interface {
	Verify(ctx context.Context, idToken string) (GoogleIdentity, error)
}

type GoogleLoginInput struct {
	IDToken  string
	DeviceID *uuid.UUID
}

// GoogleClientID returns the configured Google OAuth Web Client ID, or "" when disabled.
func (s *authService) GoogleClientID() string {
	return strings.TrimSpace(s.cfg.GoogleClientID)
}

// GoogleDesktopClientID returns the configured Google OAuth Desktop Client ID, or "" when disabled.
func (s *authService) GoogleDesktopClientID() string {
	return strings.TrimSpace(s.cfg.GoogleDesktopClientID)
}

// GoogleAndroidClientID returns the configured Google OAuth Android Client ID, or "" when disabled.
func (s *authService) GoogleAndroidClientID() string {
	return strings.TrimSpace(s.cfg.GoogleAndroidClientID)
}

// GoogleLogin authenticates an existing active user via a verified Google ID token,
// or creates a new owner account and unnamed store with a trial license when registration is open.
// First login by a matching verified email links the Google subject to that user.
func (s *authService) GoogleLogin(ctx context.Context, in GoogleLoginInput, auth AuthInput) (*AuthResult, error) {
	if s.cfg.GoogleVerifier == nil || (s.GoogleClientID() == "" && s.GoogleDesktopClientID() == "" && s.GoogleAndroidClientID() == "") {
		return nil, domain.NewValidation("Google Sign-In is not configured")
	}
	idToken := strings.TrimSpace(in.IDToken)
	if idToken == "" {
		return nil, domain.NewValidation("idToken is required",
			domain.FieldError{Field: "idToken", Message: "is required"})
	}

	ident, err := s.cfg.GoogleVerifier.Verify(ctx, idToken)
	if err != nil {
		_ = audit(ctx, s.repos, auth, repository.AuditEntry{
			Action:     "auth.google_login_failed",
			EntityType: "user", After: jsonRaw(map[string]any{"reason": "invalid_token"}),
		})
		return nil, domain.ErrInvalidCredentials
	}
	if !ident.EmailVerified || ident.Sub == "" || ident.Email == "" {
		return nil, domain.ErrInvalidCredentials
	}

	email := strings.ToLower(strings.TrimSpace(ident.Email))
	isNew := false
	user, err := s.repos.User.GetByGoogleSub(ctx, ident.Sub)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		// Not linked yet — try matching an existing user by verified email.
		user, err = s.repos.User.GetByLogin(ctx, email)
		if err != nil {
			if !errors.Is(err, domain.ErrNotFound) {
				return nil, err
			}
			// No matching account — auto-provision owner + store with empty name (subject to AllowRegistration).
			created, createErr := s.provisionGoogleUser(ctx, ident, email, auth)
			if createErr != nil {
				return nil, createErr
			}
			user = created
			isNew = true
		} else {
			if !user.Active() {
				return nil, domain.ErrInvalidCredentials
			}
			if err := s.repos.User.LinkGoogleSub(ctx, user.ID, ident.Sub); err != nil {
				return nil, err
			}
			user.GoogleSub = ident.Sub
			if !user.EmailVerified() {
				_ = s.repos.User.MarkEmailVerified(ctx, user.ID)
			}
			// Populate avatar only if user has none set.
			if user.AvatarURL == "" && ident.AvatarURL != "" {
				_, _ = s.repos.User.Update(ctx, user.ID, repository.UserPatch{AvatarURL: &ident.AvatarURL})
			}
		}
	}

	if !user.Active() {
		return nil, domain.ErrInvalidCredentials
	}

	if in.DeviceID != nil {
		if err := s.ensureDeviceForUser(ctx, user.ID, *in.DeviceID, auth); err != nil {
			return nil, err
		}
		auth.Actor.DeviceID = in.DeviceID
	}
	_ = s.repos.User.TouchLastLogin(ctx, user.ID)
	action := "auth.google_login"
	if isNew {
		action = "auth.google_register"
	}
	_ = audit(ctx, s.repos, auth, repository.AuditEntry{
		ActorID: &user.ID, Action: action,
		EntityType: "user", EntityID: &user.ID,
	})
	return s.issue(ctx, user.ID, auth)
}

// LinkGoogle binds a verified Google identity to the currently authenticated user.
func (s *authService) LinkGoogle(ctx context.Context, userID uuid.UUID, idToken string, auth AuthInput) (*AuthUser, error) {
	if s.cfg.GoogleVerifier == nil || (s.GoogleClientID() == "" && s.GoogleDesktopClientID() == "" && s.GoogleAndroidClientID() == "") {
		return nil, domain.NewValidation("Google Sign-In is not configured")
	}
	idToken = strings.TrimSpace(idToken)
	if idToken == "" {
		return nil, domain.NewValidation("idToken is required",
			domain.FieldError{Field: "idToken", Message: "is required"})
	}

	ident, err := s.cfg.GoogleVerifier.Verify(ctx, idToken)
	if err != nil {
		return nil, domain.ErrInvalidCredentials
	}
	if !ident.EmailVerified || ident.Sub == "" {
		return nil, domain.ErrInvalidCredentials
	}

	// Refuse if this Google account is already linked to a different user.
	if existing, err := s.repos.User.GetByGoogleSub(ctx, ident.Sub); err == nil {
		if existing.ID != userID {
			return nil, &domain.StateConflictError{Message: "this Google account is already linked to another user"}
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}

	user, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !user.Active() {
		return nil, domain.ErrUnauthenticated
	}

	if err := s.repos.User.LinkGoogleSub(ctx, userID, ident.Sub); err != nil {
		return nil, err
	}
	user.GoogleSub = ident.Sub
	if user.AvatarURL == "" && ident.AvatarURL != "" {
		if updated, err := s.repos.User.Update(ctx, userID, repository.UserPatch{AvatarURL: &ident.AvatarURL}); err == nil {
			user = updated
		}
	}

	_ = audit(ctx, s.repos, auth, repository.AuditEntry{
		ActorID: &userID, Action: "auth.google_link",
		EntityType: "user", EntityID: &userID,
		After: jsonRaw(map[string]any{"email": strings.ToLower(strings.TrimSpace(ident.Email))}),
	})
	return new(authUserFrom(user)), nil
}

func (s *authService) provisionGoogleUser(ctx context.Context, ident GoogleIdentity, email string, auth AuthInput) (domain.User, error) {
	var pwBuf [32]byte
	if _, err := rand.Read(pwBuf[:]); err != nil {
		return domain.User{}, err
	}
	hash, err := s.tokens.HashPassword(hex.EncodeToString(pwBuf[:]))
	if err != nil {
		return domain.User{}, err
	}

	localPart, _, _ := strings.Cut(email, "@")
	username := deriveGoogleUsername(localPart)
	fullName := cmp.Or(strings.TrimSpace(ident.FullName), localPart)

	store := domain.Store{
		ID:              uuid.NewV7(),
		Name:            "", // Owner sets store name in dashboard setup flow.
		Timezone:        "Asia/Jakarta",
		Currency:        "IDR",
		TaxRateBP:       1100, // 0.1100, §5.4 default
		PriceRounding:   0,
		InvoiceFormat:   invoice.DefaultFormat,
		InvoiceSeqWidth: invoice.DefaultSeqWidth,
		IsActive:        true,
	}
	now := time.Now().UTC()
	owner := domain.User{
		ID:              uuid.NewV7(),
		Username:        username,
		Email:           email,
		FullName:        fullName,
		PasswordHash:    hash,
		AvatarURL:       strings.TrimSpace(ident.AvatarURL),
		GoogleSub:       ident.Sub,
		Status:          "active",
		EmailVerifiedAt: &now,
	}
	if err := s.provisionStoreAndOwner(ctx, store, owner, auth); err != nil {
		return domain.User{}, err
	}
	return owner, nil
}

func deriveGoogleUsername(localPart string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(localPart) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			b.WriteRune(r)
		}
		if b.Len() >= 20 {
			break
		}
	}
	base := cmp.Or(strings.Trim(b.String(), "._-"), "owner")
	var suffix [3]byte
	_, _ = rand.Read(suffix[:])
	return fmt.Sprintf("%s_%s", base, hex.EncodeToString(suffix[:]))
}

// GoogleIDTokenVerifier verifies RS256 Google ID tokens against Google's JWKS endpoint
// with in-memory key caching and automatic refresh on unknown kid.
type GoogleIDTokenVerifier struct {
	clientIDs []string
	jwksURL   string
	http      *http.Client

	refreshMu   sync.Mutex
	mu          sync.RWMutex
	keys        map[string]*rsa.PublicKey
	expiresAt   time.Time
	lastRefresh time.Time
}

func NewGoogleIDTokenVerifier(clientIDs ...string) *GoogleIDTokenVerifier {
	allowed := make([]string, 0, len(clientIDs))
	for _, id := range clientIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" && !slices.Contains(allowed, trimmed) {
			allowed = append(allowed, trimmed)
		}
	}
	return &GoogleIDTokenVerifier{
		clientIDs: allowed,
		jwksURL:   defaultGoogleJWKSURL,
		http:      &http.Client{Timeout: 5 * time.Second},
		keys:      make(map[string]*rsa.PublicKey),
	}
}

type googleClaims struct {
	jwt.RegisteredClaims
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
}

func (v *GoogleIDTokenVerifier) Verify(ctx context.Context, idToken string) (GoogleIdentity, error) {
	if len(v.clientIDs) == 0 {
		return GoogleIdentity{}, errors.New("google client id not configured")
	}

	var claims googleClaims
	tok, err := jwt.ParseWithClaims(idToken, &claims, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() != jwt.SigningMethodRS256.Alg() {
			return nil, fmt.Errorf("unexpected signing method: %s", t.Method.Alg())
		}
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("missing kid header")
		}
		return v.publicKey(ctx, kid)
	}, jwt.WithExpirationRequired())
	if err != nil || !tok.Valid {
		return GoogleIdentity{}, fmt.Errorf("invalid google id token: %w", err)
	}
	if !slices.ContainsFunc(claims.Audience, func(aud string) bool {
		return slices.Contains(v.clientIDs, aud)
	}) {
		return GoogleIdentity{}, errors.New("unexpected audience")
	}
	if claims.Issuer != "https://accounts.google.com" && claims.Issuer != "accounts.google.com" {
		return GoogleIdentity{}, fmt.Errorf("unexpected issuer: %q", claims.Issuer)
	}
	if !claims.EmailVerified {
		return GoogleIdentity{}, errors.New("google email is not verified")
	}
	if claims.Subject == "" || claims.Email == "" {
		return GoogleIdentity{}, errors.New("missing sub or email claim")
	}
	return GoogleIdentity{
		Sub:           claims.Subject,
		Email:         claims.Email,
		EmailVerified: claims.EmailVerified,
		FullName:      claims.Name,
		AvatarURL:     claims.Picture,
	}, nil
}

func (v *GoogleIDTokenVerifier) publicKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.RLock()
	if time.Now().Before(v.expiresAt) {
		if key, ok := v.keys[kid]; ok {
			v.mu.RUnlock()
			return key, nil
		}
	}
	v.mu.RUnlock()

	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()

	// Re-check after acquiring the refresh lock; skip fetching again within 30s cooldown.
	v.mu.RLock()
	now := time.Now()
	if now.Before(v.expiresAt) {
		if key, ok := v.keys[kid]; ok {
			v.mu.RUnlock()
			return key, nil
		}
		if now.Sub(v.lastRefresh) < 30*time.Second {
			v.mu.RUnlock()
			return nil, fmt.Errorf("unknown google signing key id: %s", kid)
		}
	}
	v.mu.RUnlock()

	if err := v.refreshKeys(ctx); err != nil {
		return nil, err
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	key, ok := v.keys[kid]
	if !ok {
		return nil, fmt.Errorf("unknown google signing key id: %s", kid)
	}
	return key, nil
}

type jwksResponse struct {
	Keys []struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		Use string `json:"use"`
		Alg string `json:"alg"`
		N   string `json:"n"`
		E   string `json:"e"`
	} `json:"keys"`
}

func (v *GoogleIDTokenVerifier) refreshKeys(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return err
	}
	resp, err := v.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("google jwks status %d", resp.StatusCode)
	}
	var body jwksResponse
	if err := json.UnmarshalRead(resp.Body, &body); err != nil {
		return err
	}
	parsed := make(map[string]*rsa.PublicKey, len(body.Keys))
	for _, k := range body.Keys {
		if k.Kty != "RSA" || k.Kid == "" || k.N == "" || k.E == "" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		eInt := 0
		for _, b := range eBytes {
			eInt = eInt<<8 + int(b)
		}
		if eInt <= 0 {
			continue
		}
		parsed[k.Kid] = &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: eInt,
		}
	}
	if len(parsed) == 0 {
		return errors.New("no valid RSA keys in google jwks")
	}

	v.mu.Lock()
	v.keys = parsed
	now := time.Now()
	v.lastRefresh = now
	v.expiresAt = now.Add(time.Hour)
	v.mu.Unlock()
	return nil
}
