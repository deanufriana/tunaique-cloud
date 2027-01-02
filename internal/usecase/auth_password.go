package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/validation"
	"tunaique-cloud/internal/platform/logger"
	"tunaique-cloud/internal/repository"
)

// ForgotPassword sends a password reset link when a mailer is configured.
// Unknown/inactive emails, blank addresses, per-email cooldowns, and send failures
// all return nil (202) to prevent account enumeration.
func (s *authService) ForgotPassword(ctx context.Context, email, locale string, auth AuthInput) error {
	if s.cfg.Mailer == nil {
		return domain.ErrNotImplemented
	}
	user, err := s.repos.User.GetByLogin(ctx, normaliseHandle(email))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	}
	targetEmail := strings.TrimSpace(user.Email)
	if !user.Active() || targetEmail == "" {
		return nil
	}
	if s.forgotLimiter != nil {
		if allowed, _ := s.forgotLimiter.Allow(strings.ToLower(targetEmail)); !allowed {
			return nil
		}
	}
	token, err := s.tokens.IssueResetToken(user.ID, user.PasswordHash)
	if err != nil {
		return err
	}
	lang := "id"
	pathPrefix := ""
	if strings.EqualFold(strings.TrimSpace(locale), "en") {
		lang = "en"
		pathPrefix = "/en"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(s.cfg.AppPublicURL), "/")
	resetURL := fmt.Sprintf("%s%s/reset-password?token=%s", baseURL, pathPrefix, url.QueryEscape(token))
	ttl := s.cfg.ResetTTL
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	if err := s.cfg.Mailer.SendPasswordReset(ctx, targetEmail, user.FullName, resetURL, lang, ttl); err != nil {
		logger.From(ctx).Error("failed to send password reset email",
			slog.String("userId", user.ID.String()),
			slog.Any("err", err))
		return nil
	}
	_ = audit(ctx, s.repos, auth, repository.AuditEntry{
		ActorID: &user.ID, Action: "auth.password_reset_requested",
		EntityType: "user", EntityID: &user.ID,
	})
	return nil
}

// IssueResetLink is for non-production /auth/dev/reset-link only.
func (s *authService) IssueResetLink(ctx context.Context, email string) (string, error) {
	user, err := s.repos.User.GetByLogin(ctx, normaliseHandle(email))
	if err != nil {
		return "", err
	}
	token, err := s.tokens.IssueResetToken(user.ID, user.PasswordHash)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("/reset-password?token=%s", token), nil
}

func (s *authService) ResetPassword(ctx context.Context, token, newPassword string, auth AuthInput) error {
	if err := validation.ValidatePassword(newPassword); err != nil {
		return err
	}
	userID, pwdVersion, err := s.tokens.ParseResetToken(token)
	if err != nil {
		return err
	}
	user, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrUnauthenticated
		}
		return err
	}
	if !user.Active() || pwdVersion != passwordVersion(user.PasswordHash) {
		return domain.ErrUnauthenticated
	}
	hash, err := s.tokens.HashPassword(newPassword)
	if err != nil {
		return err
	}
	if _, err := s.repos.User.Update(ctx, userID, repository.UserPatch{PasswordHash: &hash}); err != nil {
		return err
	}
	if err := s.repos.Token.RevokeOtherRefreshTokens(ctx, userID, nil); err != nil {
		return err
	}
	return audit(ctx, s.repos, auth, repository.AuditEntry{
		ActorID: &userID, Action: "auth.password_reset",
		EntityType: "user", EntityID: &userID,
	})
}

func (s *authService) sendVerificationEmail(ctx context.Context, user domain.User, locale string, auth AuthInput) {
	targetEmail := strings.TrimSpace(user.Email)
	if s.cfg.Mailer == nil || targetEmail == "" {
		return
	}
	if s.verifyLimiter != nil {
		if allowed, _ := s.verifyLimiter.Allow(strings.ToLower(targetEmail)); !allowed {
			return
		}
	}
	token, err := s.tokens.IssueVerifyEmailToken(user.ID, targetEmail)
	if err != nil {
		logger.From(ctx).Error("failed to issue email verification token",
			slog.String("userId", user.ID.String()),
			slog.Any("err", err))
		return
	}
	lang := "id"
	pathPrefix := ""
	if strings.EqualFold(strings.TrimSpace(locale), "en") {
		lang = "en"
		pathPrefix = "/en"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(s.cfg.AppPublicURL), "/")
	verifyURL := fmt.Sprintf("%s%s/verify-email?token=%s", baseURL, pathPrefix, url.QueryEscape(token))
	if err := s.cfg.Mailer.SendEmailVerification(ctx, targetEmail, user.FullName, verifyURL, lang, 24*time.Hour); err != nil {
		logger.From(ctx).Error("failed to send email verification",
			slog.String("userId", user.ID.String()),
			slog.Any("err", err))
		return
	}
	_ = audit(ctx, s.repos, auth, repository.AuditEntry{
		ActorID: &user.ID, Action: "auth.email_verification_sent",
		EntityType: "user", EntityID: &user.ID,
	})
}

func (s *authService) VerifyEmail(ctx context.Context, token string, auth AuthInput) error {
	userID, tokenEmail, err := s.tokens.ParseVerifyEmailToken(token)
	if err != nil {
		return err
	}
	user, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrUnauthenticated
		}
		return err
	}
	if !user.Active() || !strings.EqualFold(strings.TrimSpace(user.Email), tokenEmail) {
		return domain.ErrUnauthenticated
	}
	if user.EmailVerified() {
		return nil
	}
	if err := s.repos.User.MarkEmailVerified(ctx, userID); err != nil {
		return err
	}
	_ = audit(ctx, s.repos, auth, repository.AuditEntry{
		ActorID: &userID, Action: "auth.email_verified",
		EntityType: "user", EntityID: &userID,
	})
	return nil
}

func (s *authService) ResendVerification(ctx context.Context, email, locale string, auth AuthInput) error {
	if s.cfg.Mailer == nil {
		return domain.ErrNotImplemented
	}
	user, err := s.repos.User.GetByLogin(ctx, normaliseHandle(email))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	}
	if !user.Active() || user.EmailVerified() || strings.TrimSpace(user.Email) == "" {
		return nil
	}
	s.sendVerificationEmail(ctx, user, locale, auth)
	return nil
}

func (s *authService) ChangePassword(ctx context.Context, userID uuid.UUID, current, next string, auth AuthInput) error {
	if err := validation.ValidatePassword(next); err != nil {
		return err
	}
	user, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return err
	}
	if !s.tokens.VerifyPassword(user.PasswordHash, current) {
		return domain.ErrInvalidCredentials
	}
	hash, err := s.tokens.HashPassword(next)
	if err != nil {
		return err
	}
	if _, err := s.repos.User.Update(ctx, userID, repository.UserPatch{PasswordHash: &hash}); err != nil {
		return err
	}
	if err := s.repos.Token.RevokeOtherRefreshTokens(ctx, userID, nil); err != nil {
		return err
	}
	return audit(ctx, s.repos, auth, repository.AuditEntry{
		ActorID: &userID, Action: "auth.password_change",
		EntityType: "user", EntityID: &userID,
	})
}
