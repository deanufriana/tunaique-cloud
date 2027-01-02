package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/invoice"
	"tunaique-cloud/internal/pkg/money"
	"tunaique-cloud/internal/pkg/validation"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/repository"
)

// Password management lives in auth_password.go; token/seeding/audit helpers live in auth_helpers.go.

type AuthInput struct {
	Actor     domain.Actor
	RequestID string
	IP        netip.Addr
	UserAgent string
}

type RegisterInput struct {
	Store RegisterStoreInput
	Owner RegisterOwnerInput
}

type RegisterStoreInput struct {
	Name     string
	Address  string
	Phone    string
	NPWP     string
	Whatsapp string
	City     string
	Province string
	Timezone string
}

type RegisterOwnerInput struct {
	Username string
	Email    string
	FullName string
	Password string
}

type LoginInput struct {
	Handle   string // username OR email
	Password string
	DeviceID *uuid.UUID
}

type AuthResult struct {
	AccessToken  string      `json:"accessToken"`
	RefreshToken string      `json:"refreshToken"`
	ExpiresIn    int         `json:"expiresIn"`
	RefreshTTL   int         `json:"refreshExpiresIn"`
	User         AuthUser    `json:"user"`
	Stores       []AuthStore `json:"stores"`
	NextStep     string      `json:"nextStep"` // BR-001.5
}

const (
	NextStepSelectStore = "select_store"
	NextStepOpenConsole = "open_console"
)

// AuthUser excludes passwordHash by construction (§9.3).
type AuthUser struct {
	ID           uuid.UUID  `json:"id"`
	Username     string     `json:"username"`
	Email        string     `json:"email"`
	FullName     string     `json:"fullName"`
	Phone        string     `json:"phone"`
	AvatarURL    string     `json:"avatarUrl,omitempty"`
	IsSuperAdmin bool       `json:"isSuperAdmin"`
	GoogleLinked bool       `json:"googleLinked"`
	Status       string     `json:"status"`
	LastLoginAt  *time.Time `json:"lastLoginAt,omitempty"`
}

type AuthStore struct {
	ID       uuid.UUID   `json:"id"`
	Name     string      `json:"name"`
	Role     domain.Role `json:"role"`
	Timezone string      `json:"timezone"`
	Currency string      `json:"currency"`
}

type MeResult struct {
	User        AuthUser        `json:"user"`
	Memberships []MembershipDTO `json:"memberships"`
}

type MembershipDTO struct {
	StoreID       uuid.UUID   `json:"storeId"`
	StoreName     string      `json:"storeName"`
	Role          domain.Role `json:"role"`
	Status        string      `json:"status"`
	Timezone      string      `json:"timezone"`
	Currency      string      `json:"currency"`
	TaxEnabled    bool        `json:"taxEnabled"`
	TaxRate       string      `json:"taxRate"` // exact decimal string ("0.1100")
	PriceRounding int64       `json:"priceRounding"`
	InvoiceFormat string      `json:"invoiceFormat"`
}

// Mailer sends transactional emails (implemented by internal/platform/email).
type Mailer interface {
	SendPasswordReset(ctx context.Context, to, fullName, resetURL, locale string, ttl time.Duration) error
	SendEmailVerification(ctx context.Context, to, fullName, verifyURL, locale string, ttl time.Duration) error
}

type AuthConfig struct {
	AllowRegistration     bool
	AllowWhenNoStores     bool
	RefreshTTL            time.Duration
	ResetTTL              time.Duration
	CredentialTTL         time.Duration
	AppPublicURL          string
	Mailer                Mailer
	GoogleClientID        string
	GoogleDesktopClientID string
	GoogleAndroidClientID string
	GoogleVerifier        GoogleVerifier
}

type AuthUsecase interface {
	Register(ctx context.Context, in RegisterInput, auth AuthInput) (*AuthResult, error)
	Login(ctx context.Context, in LoginInput, auth AuthInput) (*AuthResult, error)
	GoogleLogin(ctx context.Context, in GoogleLoginInput, auth AuthInput) (*AuthResult, error)
	LinkGoogle(ctx context.Context, userID uuid.UUID, idToken string, auth AuthInput) (*AuthUser, error)
	GoogleClientID() string
	GoogleDesktopClientID() string
	GoogleAndroidClientID() string
	Refresh(ctx context.Context, refreshToken string, auth AuthInput) (*AuthResult, error)
	Logout(ctx context.Context, refreshToken string, auth AuthInput) error
	Me(ctx context.Context, userID uuid.UUID) (*MeResult, error)
	ForgotPassword(ctx context.Context, email, locale string, auth AuthInput) error
	ResetPassword(ctx context.Context, token, newPassword string, auth AuthInput) error
	VerifyEmail(ctx context.Context, token string, auth AuthInput) error
	ResendVerification(ctx context.Context, email, locale string, auth AuthInput) error
	ChangePassword(ctx context.Context, userID uuid.UUID, current, next string, auth AuthInput) error
	Authenticate(ctx context.Context, accessToken string) (*Claims, error)
	IssueResetLink(ctx context.Context, email string) (string, error)
}

type authService struct {
	repos         repository.Repository
	txm           repository.TxManager
	tokens        *TokenIssuer
	cfg           AuthConfig
	forgotLimiter *httpx.RateLimiter
	verifyLimiter *httpx.RateLimiter
}

func NewAuthService(repos repository.Repository, txm repository.TxManager, tokens *TokenIssuer, cfg AuthConfig) *authService {
	return &authService{
		repos:         repos,
		txm:           txm,
		tokens:        tokens,
		cfg:           cfg,
		forgotLimiter: httpx.NewRateLimiter(1, time.Minute),
		verifyLimiter: httpx.NewRateLimiter(1, time.Minute),
	}
}

func validateRegister(in RegisterInput) error {
	var fields []domain.FieldError

	if strings.TrimSpace(in.Owner.FullName) == "" {
		fields = append(fields, domain.FieldError{Field: "owner.fullName", Message: "is required"})
	}
	if err := validation.ValidateUsername(in.Owner.Username); err != nil {
		fields = append(fields, domain.FieldError{Field: "owner.username", Message: err.Error()})
	}
	if err := validation.ValidateEmail(in.Owner.Email); err != nil {
		fields = append(fields, domain.FieldError{Field: "owner.email", Message: err.Error()})
	}
	if err := validation.ValidatePassword(in.Owner.Password); err != nil {
		fields = append(fields, domain.FieldError{Field: "owner.password", Message: err.Error()})
	}
	if len(fields) > 0 {
		return domain.NewValidation("invalid registration", fields...)
	}
	return nil
}

// Register creates store, owner, membership, defaults, and trial license in one tx (§9.1, §9.2).
func (s *authService) Register(ctx context.Context, in RegisterInput, auth AuthInput) (*AuthResult, error) {
	if err := validateRegister(in); err != nil {
		return nil, err
	}
	storeID := uuid.NewV7()
	userID := uuid.NewV7()
	hash, err := s.tokens.HashPassword(in.Owner.Password)
	if err != nil {
		return nil, err
	}
	tz := cmp.Or(in.Store.Timezone, "Asia/Jakarta")

	store := domain.Store{
		ID:              storeID,
		Name:            strings.TrimSpace(in.Store.Name),
		Address:         strings.TrimSpace(in.Store.Address),
		Phone:           strings.TrimSpace(in.Store.Phone),
		Whatsapp:        strings.TrimSpace(in.Store.Whatsapp),
		NPWP:            strings.TrimSpace(in.Store.NPWP),
		City:            strings.TrimSpace(in.Store.City),
		Province:        strings.TrimSpace(in.Store.Province),
		Timezone:        tz,
		Currency:        "IDR",
		TaxRateBP:       1100, // 0.1100, §5.4 default
		PriceRounding:   0,
		InvoiceFormat:   invoice.DefaultFormat,
		InvoiceSeqWidth: invoice.DefaultSeqWidth,
		IsActive:        true,
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return nil, domain.NewValidation("unknown timezone", domain.FieldError{Field: "store.timezone", Message: tz})
	}

	owner := domain.User{
		ID:           userID,
		Username:     strings.ToLower(strings.TrimSpace(in.Owner.Username)),
		Email:        strings.ToLower(strings.TrimSpace(in.Owner.Email)),
		FullName:     strings.TrimSpace(in.Owner.FullName),
		PasswordHash: hash,
		Status:       "active",
	}
	if s.cfg.Mailer == nil {
		now := time.Now().UTC()
		owner.EmailVerifiedAt = &now
	}
	if err := s.provisionStoreAndOwner(ctx, store, owner, auth); err != nil {
		return nil, err
	}
	if s.cfg.Mailer != nil {
		s.sendVerificationEmail(ctx, owner, "id", auth)
		return &AuthResult{
			User: authUserFrom(owner),
			Stores: []AuthStore{{
				ID: store.ID, Name: store.Name, Role: domain.RoleOwner,
				Timezone: store.Timezone, Currency: store.Currency,
			}},
			NextStep: NextStepOpenConsole,
		}, nil
	}

	return s.issue(ctx, userID, auth)
}

// provisionStoreAndOwner creates a store, its owner user, membership, defaults, trial license,
// and audit rows in a single transaction while enforcing the AllowRegistration bootstrap gate.
func (s *authService) provisionStoreAndOwner(ctx context.Context, store domain.Store, owner domain.User, auth AuthInput) error {
	return s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		// BR-001.1: when AllowRegistration is false, allow bootstrap only when count == 0 && AllowWhenNoStores.
		if !s.cfg.AllowRegistration {
			if err := repos.Store.LockBootstrap(ctx); err != nil {
				return err
			}
			count, err := repos.Store.Count(ctx)
			if err != nil {
				return err
			}
			if count != 0 || !s.cfg.AllowWhenNoStores {
				return domain.NewValidation("registration is closed")
			}
		}
		if _, err := repos.Store.Create(ctx, store); err != nil {
			return err
		}
		if _, err := repos.User.Create(ctx, owner); err != nil {
			return err
		}
		if owner.GoogleSub != "" {
			if err := repos.User.LinkGoogleSub(ctx, owner.ID, owner.GoogleSub); err != nil {
				return err
			}
		}
		if _, err := repos.Member.Create(ctx, domain.StoreMember{
			ID: uuid.NewV7(), StoreID: store.ID, UserID: owner.ID,
			Role: domain.RoleOwner, Status: "active",
		}); err != nil {
			return err
		}
		if err := seedStore(ctx, repos, store.ID); err != nil {
			return err
		}
		trial := domain.NewTrialLicense(store.ID, time.Now().UTC())
		if _, err := repos.License.Create(ctx, trial); err != nil {
			return fmt.Errorf("create trial licence: %w", err)
		}
		if err := audit(ctx, repos, auth, repository.AuditEntry{
			StoreID: &store.ID, ActorID: &owner.ID,
			Action: "store.create", EntityType: "store", EntityID: &store.ID,
			After: jsonRaw(map[string]any{"name": store.Name, "owner": owner.Username}),
		}); err != nil {
			return err
		}
		return audit(ctx, repos, auth, repository.AuditEntry{
			StoreID: &store.ID, ActorID: &owner.ID,
			Action: "license.grant", EntityType: "license", EntityID: &trial.ID,
			After: jsonRaw(map[string]any{
				"plan": string(trial.Plan), "mode": string(trial.Mode),
				"deviceSeats": trial.DeviceSeats, "perpetual": false, "tier": "trial",
			}),
		})
	})
}

func (s *authService) Login(ctx context.Context, in LoginInput, auth AuthInput) (*AuthResult, error) {
	handle := normaliseHandle(in.Handle)
	if handle == "" {
		return nil, domain.ErrInvalidCredentials
	}
	user, err := s.repos.User.GetByLogin(ctx, handle)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		s.tokens.DummyVerify() // avoid timing-based account enumeration (§9.1)
		_ = audit(ctx, s.repos, auth, repository.AuditEntry{
			Action:     "auth.login_failed",
			EntityType: "user", After: jsonRaw(map[string]any{"handle": handle}),
		})
		return nil, domain.ErrInvalidCredentials
	}
	if !s.tokens.VerifyPassword(user.PasswordHash, in.Password) {
		_ = audit(ctx, s.repos, auth, repository.AuditEntry{
			Action:     "auth.login_failed",
			EntityType: "user", EntityID: &user.ID,
			After: jsonRaw(map[string]any{"handle": handle}),
		})
		return nil, domain.ErrInvalidCredentials
	}
	if !user.Active() {
		return nil, domain.ErrInvalidCredentials
	}
	if s.cfg.Mailer != nil && strings.TrimSpace(user.Email) != "" && !user.EmailVerified() {
		s.sendVerificationEmail(ctx, user, "id", auth)
		return nil, domain.ErrEmailNotVerified
	}

	if in.DeviceID != nil {
		if err := s.ensureDeviceForUser(ctx, user.ID, *in.DeviceID, auth); err != nil {
			return nil, err
		}
		auth.Actor.DeviceID = in.DeviceID
	}
	_ = s.repos.User.TouchLastLogin(ctx, user.ID)
	_ = audit(ctx, s.repos, auth, repository.AuditEntry{
		ActorID: &user.ID, Action: "auth.login",
		EntityType: "user", EntityID: &user.ID,
	})
	return s.issue(ctx, user.ID, auth)
}

func (s *authService) Refresh(ctx context.Context, refreshToken string, auth AuthInput) (*AuthResult, error) {
	hash := HashToken(refreshToken)
	var stored repository.RefreshToken
	err := s.txm.InTx(ctx, func(ctx context.Context, repos repository.Repository) error {
		var err error
		stored, err = repos.Token.GetRefreshTokenByHash(ctx, hash)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrUnauthenticated
			}
			return err
		}
		if stored.RevokedAt != nil || stored.ExpiresAt.Before(time.Now().UTC()) {
			return domain.ErrUnauthenticated
		}
		user, err := repos.User.Get(ctx, stored.UserID)
		if err != nil {
			return err
		}
		if !user.Active() {
			return domain.ErrUnauthenticated
		}
		if s.cfg.Mailer != nil && strings.TrimSpace(user.Email) != "" && !user.EmailVerified() {
			return domain.ErrEmailNotVerified
		}
		if err := repos.Token.RevokeRefreshToken(ctx, stored.ID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrUnauthenticated
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if auth.Actor.DeviceID == nil && stored.DeviceID != nil {
		auth.Actor.DeviceID = stored.DeviceID
	}
	return s.issue(ctx, stored.UserID, auth)
}

func (s *authService) Logout(ctx context.Context, refreshToken string, _ AuthInput) error {
	if strings.TrimSpace(refreshToken) == "" {
		return nil
	}
	stored, err := s.repos.Token.GetRefreshTokenByHash(ctx, HashToken(refreshToken))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	}
	if err := s.repos.Token.RevokeRefreshToken(ctx, stored.ID); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	return nil
}

func (s *authService) Me(ctx context.Context, userID uuid.UUID) (*MeResult, error) {
	user, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	memberships, err := s.repos.Member.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]MembershipDTO, 0, len(memberships))
	for _, m := range memberships {
		out = append(out, MembershipDTO{
			StoreID:       m.StoreID,
			StoreName:     m.StoreName,
			Role:          m.Role,
			Status:        m.Status,
			Timezone:      m.Timezone,
			Currency:      m.Currency,
			TaxEnabled:    m.TaxRateBP > 0,
			TaxRate:       money.FormatRateBP(m.TaxRateBP),
			PriceRounding: m.PriceRounding,
			InvoiceFormat: m.InvoiceFmt,
		})
	}
	return &MeResult{User: authUserFrom(user), Memberships: out}, nil
}

func (s *authService) Authenticate(ctx context.Context, accessToken string) (*Claims, error) {
	claims, err := s.tokens.ParseAccessToken(accessToken)
	if err != nil {
		return nil, err
	}
	userID, err := uuid.Parse(claims.Subject)
	if err != nil {
		return nil, domain.ErrUnauthenticated
	}
	user, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, domain.ErrUnauthenticated
		}
		return nil, err
	}
	if !user.Active() || claims.PasswordVersion != passwordVersion(user.PasswordHash) {
		return nil, domain.ErrUnauthenticated
	}
	// Revoking super-admin takes effect immediately; granting it still requires a new login.
	claims.SuperAdmin = claims.SuperAdmin && user.IsSuperAdmin
	if claims.StoreID != "" {
		storeID, err := uuid.Parse(claims.StoreID)
		if err != nil {
			return nil, domain.ErrUnauthenticated
		}
		member, err := s.repos.Member.GetActive(ctx, storeID, userID)
		if err != nil {
			// A super-admin must still be able to reactivate a tenant after its store is
			// deactivated, even though their token is pinned to that store.
			if errors.Is(err, domain.ErrNotFound) && !claims.SuperAdmin {
				return nil, domain.ErrUnauthenticated
			}
			if !errors.Is(err, domain.ErrNotFound) {
				return nil, err
			}
		} else {
			claims.Role = member.Role
		}
	}
	return claims, nil
}
