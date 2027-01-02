// Package handler holds gin HTTP handlers (§4.1): decode DTO, call one usecase, encode response.
package handler

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"

	"tunaique-cloud/internal/adapter/http/dto"
	"tunaique-cloud/internal/adapter/http/middleware"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/platform/httpx"
	"tunaique-cloud/internal/usecase"
)

const (
	CookieRefreshToken = "tunaique_refresh"
	CookieCSRFToken    = "tunaique_csrf"
	HeaderCSRFToken    = "X-CSRF-Token"
)

// AuthHandler serves §9.1.
type AuthHandler struct {
	auth         usecase.AuthUsecase
	idem         *usecase.IdempotencyGuard
	refreshTTL   time.Duration
	secureCookie bool
}

func NewAuthHandler(auth usecase.AuthUsecase, idem *usecase.IdempotencyGuard, refreshTTL time.Duration, secureCookie bool) *AuthHandler {
	return &AuthHandler{
		auth:         auth,
		idem:         idem,
		refreshTTL:   refreshTTL,
		secureCookie: secureCookie,
	}
}

func (h *AuthHandler) setAuthCookies(c *gin.Context, refreshToken string) {
	if refreshToken == "" {
		return
	}
	maxAge := int(h.refreshTTL.Seconds())
	if maxAge <= 0 {
		maxAge = 30 * 24 * 3600
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     CookieRefreshToken,
		Value:    refreshToken,
		Path:     "/api/v1/auth",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.secureCookie,
		SameSite: http.SameSiteLaxMode,
	})
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err == nil {
		http.SetCookie(c.Writer, &http.Cookie{
			Name:     CookieCSRFToken,
			Value:    hex.EncodeToString(buf[:]),
			Path:     "/",
			MaxAge:   maxAge,
			HttpOnly: false,
			Secure:   h.secureCookie,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func (h *AuthHandler) clearAuthCookies(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     CookieRefreshToken,
		Value:    "",
		Path:     "/api/v1/auth",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.secureCookie,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     CookieCSRFToken,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: false,
		Secure:   h.secureCookie,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *AuthHandler) validCSRF(c *gin.Context) bool {
	cookieVal, err := c.Cookie(CookieCSRFToken)
	headerVal := c.GetHeader(HeaderCSRFToken)
	if err != nil || cookieVal == "" || len(cookieVal) != len(headerVal) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookieVal), []byte(headerVal)) == 1
}

func (h *AuthHandler) Register(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.RegisterRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}

	body := usecase.RegisterInput{
		Store: usecase.RegisterStoreInput{
			Name: in.Store.Name, Address: in.Store.Address, Phone: in.Store.Phone,
			Whatsapp: in.Store.Whatsapp, NPWP: in.Store.NPWP,
			City: in.Store.City, Province: in.Store.Province, Timezone: in.Store.Timezone,
		},
		Owner: usecase.RegisterOwnerInput{
			Username: in.Owner.Username, Email: in.Owner.Email,
			FullName: in.Owner.FullName, Password: in.Owner.Password,
		},
	}

	// StoreID stays zero because the tenant does not exist yet.
	var createdRes *usecase.AuthResult
	outcome, err := h.idem.Do(ctx, usecase.Request{
		Endpoint: "POST /auth/register",
		Key:      c.GetHeader(httpx.HeaderIdempotency),
		Body:     body,
	}, func(ctx context.Context) (int, any, error) {
		res, err := h.auth.Register(ctx, body, authInput(c))
		if err != nil {
			return 0, nil, err
		}
		createdRes = res
		// Redact bearer/refresh tokens so plaintext credentials are never stored in idempotency_keys.
		redacted := *res
		redacted.AccessToken = ""
		redacted.RefreshToken = ""
		return http.StatusCreated, &redacted, nil
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	if outcome.Replayed {
		c.Header(httpx.HeaderIdemReplayed, "true")
		c.Data(outcome.Status, "application/json; charset=utf-8", outcome.Body)
		return
	}
	h.setAuthCookies(c, createdRes.RefreshToken)
	c.JSON(outcome.Status, createdRes)
}

func (h *AuthHandler) Login(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.LoginRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	handle := cmp.Or(in.Username, in.Email)

	res, err := h.auth.Login(ctx, usecase.LoginInput{
		Handle:   handle,
		Password: in.Password,
		DeviceID: in.DeviceID,
	}, authInput(c))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.setAuthCookies(c, res.RefreshToken)
	httpx.OK(c, res)
}

func (h *AuthHandler) Config(c *gin.Context) {
	httpx.OK(c, dto.AuthConfigResponse{
		GoogleClientID:        h.auth.GoogleClientID(),
		GoogleDesktopClientID: h.auth.GoogleDesktopClientID(),
		GoogleAndroidClientID: h.auth.GoogleAndroidClientID(),
	})
}

func (h *AuthHandler) GoogleLogin(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.GoogleLoginRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}

	res, err := h.auth.GoogleLogin(ctx, usecase.GoogleLoginInput{
		IDToken:  in.IDToken,
		DeviceID: in.DeviceID,
	}, authInput(c))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.setAuthCookies(c, res.RefreshToken)
	httpx.OK(c, res)
}

func (h *AuthHandler) LinkGoogle(c *gin.Context) {
	ctx := c.Request.Context()
	actor := middleware.MustActor(c)

	var in dto.GoogleLoginRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}

	user, err := h.auth.LinkGoogle(ctx, actor.UserID, in.IDToken, authInput(c))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, user)
}

func (h *AuthHandler) Refresh(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.RefreshRequest
	if err := c.ShouldBindJSON(&in); err != nil && !errors.Is(err, io.EOF) {
		httpx.Fail(c, bindError(err))
		return
	}

	token := in.RefreshToken
	fromCookie := token == ""
	if fromCookie {
		if !h.validCSRF(c) {
			httpx.Fail(c, domain.ErrForbidden)
			return
		}
		cookieTok, err := c.Cookie(CookieRefreshToken)
		if err != nil || cookieTok == "" {
			httpx.Fail(c, domain.ErrUnauthenticated)
			return
		}
		token = cookieTok
	}

	res, err := h.auth.Refresh(ctx, token, authInput(c))
	if err != nil {
		if fromCookie {
			h.clearAuthCookies(c)
		}
		httpx.Fail(c, err)
		return
	}
	h.setAuthCookies(c, res.RefreshToken)
	httpx.OK(c, res)
}

func (h *AuthHandler) Logout(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.LogoutRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		in = dto.LogoutRequest{}
	}
	token := in.RefreshToken
	if token == "" {
		if cookieTok, err := c.Cookie(CookieRefreshToken); err == nil {
			token = cookieTok
		}
	}
	if err := h.auth.Logout(ctx, token, authInput(c)); err != nil {
		h.clearAuthCookies(c)
		httpx.Fail(c, err)
		return
	}
	h.clearAuthCookies(c)
	c.Status(204)
}

func (h *AuthHandler) Me(c *gin.Context) {
	ctx := c.Request.Context()

	actor := middleware.MustActor(c)
	res, err := h.auth.Me(ctx, actor.UserID)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, res)
}

// ForgotPassword sends a password reset email when Resend is configured, or returns 501 otherwise.
func (h *AuthHandler) ForgotPassword(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.ForgotPasswordRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	if err := h.auth.ForgotPassword(ctx, in.Email, in.Locale, authInput(c)); err != nil {
		httpx.Fail(c, err)
		return
	}
	msg := "Jika email terdaftar, tautan reset telah dikirim."
	if strings.EqualFold(strings.TrimSpace(in.Locale), "en") {
		msg = "If the email is registered, a reset link has been sent."
	}
	c.JSON(http.StatusAccepted, gin.H{"message": msg})
}

func (h *AuthHandler) ResetPassword(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.ResetPasswordRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	if err := h.auth.ResetPassword(ctx, in.Token, in.NewPassword, authInput(c)); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, gin.H{"message": "Password berhasil diperbarui."})
}

func (h *AuthHandler) VerifyEmail(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.VerifyEmailRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	if err := h.auth.VerifyEmail(ctx, in.Token, authInput(c)); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, gin.H{"message": "Email berhasil diverifikasi."})
}

func (h *AuthHandler) ResendVerification(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.ResendVerificationRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	if err := h.auth.ResendVerification(ctx, in.Email, in.Locale, authInput(c)); err != nil {
		httpx.Fail(c, err)
		return
	}
	msg := "Jika email terdaftar dan belum diverifikasi, tautan verifikasi telah dikirim."
	if strings.EqualFold(strings.TrimSpace(in.Locale), "en") {
		msg = "If the email is registered and unverified, a verification link has been sent."
	}
	c.JSON(http.StatusAccepted, gin.H{"message": msg})
}

func (h *AuthHandler) ChangePassword(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.ChangePasswordRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	actor := middleware.MustActor(c)
	if err := h.auth.ChangePassword(ctx, actor.UserID, in.CurrentPassword, in.NewPassword, authInput(c)); err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, gin.H{"message": "Password berhasil diperbarui."})
}

// IssueResetLink is registered only when DEV_RESET_TOKEN_LOGGING is enabled.
func (h *AuthHandler) IssueResetLink(c *gin.Context) {
	ctx := c.Request.Context()

	var in dto.ForgotPasswordRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		httpx.Fail(c, bindError(err))
		return
	}
	link, err := h.auth.IssueResetLink(ctx, in.Email)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, gin.H{"resetLink": link})
}

func authInput(c *gin.Context) usecase.AuthInput {
	in := usecase.AuthInput{
		RequestID: httpx.RequestID(c),
		UserAgent: c.Request.UserAgent(),
	}
	if addr, err := netip.ParseAddr(c.ClientIP()); err == nil {
		in.IP = addr.Unmap()
	}
	if actor, ok := middleware.Actor(c); ok {
		in.Actor = actor
		if actor.IP.IsValid() {
			in.IP = actor.IP
		}
	}
	return in
}

func bindError(err error) error {
	if verrs, ok := errors.AsType[validator.ValidationErrors](err); ok && len(verrs) > 0 {
		fields := make([]domain.FieldError, 0, len(verrs))
		for _, fe := range verrs {
			msg := fe.Error()
			// Strip the validator's noisy prefix; the field name is already separate.
			if _, after, ok := strings.Cut(msg, ": "); ok {
				msg = after
			}
			fields = append(fields, domain.FieldError{
				Field:   lowerFirst(fe.Field()),
				Message: msg,
			})
		}
		return domain.NewValidation("invalid request body", fields...)
	}
	return domain.NewValidation("invalid request body",
		domain.FieldError{Field: "body", Message: err.Error()})
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	b := []byte(s)
	if b[0] >= 'A' && b[0] <= 'Z' {
		b[0] += 'a' - 'A'
	}
	return string(b)
}

func pathUUID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		httpx.Fail(c, domain.NewValidation("invalid identifier",
			domain.FieldError{Field: name, Message: "must be a uuid"}))
		return uuid.Nil(), false
	}
	return id, true
}

func pathInt32(c *gin.Context, name string) (int32, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(c.Param(name)), 10, 32)
	if err != nil || v <= 0 {
		httpx.Fail(c, domain.NewValidation("invalid identifier",
			domain.FieldError{Field: name, Message: "must be a positive integer"}))
		return 0, false
	}
	return int32(v), true
}

func parseOptionalInt32(field string, raw *string) (*int32, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	v, err := strconv.ParseInt(strings.TrimSpace(*raw), 10, 32)
	if err != nil || v <= 0 {
		return nil, domain.NewValidation(field+" must be a positive integer",
			domain.FieldError{Field: field, Message: "must be a positive integer"})
	}
	id := int32(v)
	return &id, nil
}

func rolePtr(s *string) *domain.Role {
	if s == nil || *s == "" {
		return nil
	}
	return new(domain.Role(*s))
}
