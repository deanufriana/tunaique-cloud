package usecase

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

// RegisterDeviceInput describes a POS terminal registering for offline sync (§9.11).
type RegisterDeviceInput struct {
	DeviceID   *uuid.UUID
	Name       string
	Platform   string
	AppVersion string
}

// DeviceRegistration is returned once on registration; only the SHA-256 hash is stored.
type DeviceRegistration struct {
	DeviceID          uuid.UUID
	OfflineCredential string
	OfflineExpiresAt  time.Time
}

// DeviceUsecase manages POS terminal registration and listing (§9.11).
type DeviceUsecase interface {
	Register(ctx context.Context, actor domain.Actor, in RegisterDeviceInput) (DeviceRegistration, error)
	List(ctx context.Context, actor domain.Actor) ([]domain.Device, error)
	ReleaseSeat(ctx context.Context, actor domain.Actor, deviceID uuid.UUID) error
}

type DeviceService struct {
	repos         repository.Repository
	tx            repository.TxManager
	credentialTTL time.Duration
	now           func() time.Time
}

var _ DeviceUsecase = (*DeviceService)(nil)

func NewDeviceService(repos repository.Repository, tx repository.TxManager, credentialTTL time.Duration) *DeviceService {
	if credentialTTL <= 0 {
		credentialTTL = 365 * 24 * time.Hour
	}
	return &DeviceService{
		repos:         repos,
		tx:            tx,
		credentialTTL: credentialTTL,
		now:           time.Now,
	}
}

func (s *DeviceService) Register(ctx context.Context, actor domain.Actor, in RegisterDeviceInput) (DeviceRegistration, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return DeviceRegistration{}, domain.NewValidation("device name is required",
			domain.FieldError{Field: "name", Message: "is required"})
	}
	if len(name) > 100 {
		return DeviceRegistration{}, domain.NewValidation("device name is too long",
			domain.FieldError{Field: "name", Message: "must be at most 100 characters"})
	}

	platform := cmp.Or(strings.ToLower(strings.TrimSpace(in.Platform)), "web")
	switch platform {
	case "web", "android", "ios", "desktop":
	default:
		return DeviceRegistration{}, domain.NewValidation("invalid platform",
			domain.FieldError{Field: "platform", Message: "must be web, android, ios, or desktop"})
	}

	appVersion := strings.TrimSpace(in.AppVersion)
	rawToken, hash, err := NewOpaqueToken()
	if err != nil {
		return DeviceRegistration{}, fmt.Errorf("generate offline credential: %w", err)
	}
	expiresAt := s.now().UTC().Add(s.credentialTTL)

	var dev domain.Device
	if err := s.tx.InTx(ctx, func(ctx context.Context, r repository.Repository) error {
		var err error
		if in.DeviceID != nil && *in.DeviceID != uuid.Nil() {
			_, getErr := r.Device.Get(ctx, actor.StoreID, *in.DeviceID)
			switch {
			case getErr == nil:
				dev, err = r.Device.Update(ctx, actor.StoreID, *in.DeviceID, repository.DevicePatch{
					Name:       &name,
					Platform:   &platform,
					AppVersion: &appVersion,
				})
				if errors.Is(err, domain.ErrDuplicate) {
					dev, err = r.Device.Upsert(ctx, domain.Device{
						ID:         *in.DeviceID,
						StoreID:    actor.StoreID,
						Name:       name,
						Platform:   platform,
						AppVersion: appVersion,
					})
				}
			case errors.Is(getErr, domain.ErrNotFound):
				dev, err = r.Device.Upsert(ctx, domain.Device{
					ID:         *in.DeviceID,
					StoreID:    actor.StoreID,
					Name:       name,
					Platform:   platform,
					AppVersion: appVersion,
				})
			default:
				err = getErr
			}
		} else {
			dev, err = r.Device.Upsert(ctx, domain.Device{
				ID:         uuid.NewV7(),
				StoreID:    actor.StoreID,
				Name:       name,
				Platform:   platform,
				AppVersion: appVersion,
			})
		}
		if err != nil {
			return err
		}

		if err := r.Token.RevokeOfflineCredentialsForDevice(ctx, dev.ID); err != nil {
			return err
		}
		return r.Token.CreateOfflineCredential(ctx, repository.OfflineCredential{
			ID:        uuid.NewV7(),
			StoreID:   actor.StoreID,
			DeviceID:  dev.ID,
			TokenHash: hash,
			ExpiresAt: expiresAt,
		})
	}); err != nil {
		return DeviceRegistration{}, err
	}

	// Best-effort audit log; never fail a completed device registration.
	if after, err := json.Marshal(map[string]string{
		"name":       dev.Name,
		"platform":   dev.Platform,
		"appVersion": dev.AppVersion,
	}); err == nil {
		storeID := actor.StoreID
		actorID := actor.UserID
		entityID := dev.ID
		_ = s.repos.Audit.Create(ctx, repository.AuditEntry{
			StoreID:    &storeID,
			ActorID:    &actorID,
			Action:     "device.register",
			EntityType: "device",
			EntityID:   &entityID,
			After:      after,
		})
	}

	return DeviceRegistration{
		DeviceID:          dev.ID,
		OfflineCredential: rawToken,
		OfflineExpiresAt:  expiresAt,
	}, nil
}

func (s *DeviceService) List(ctx context.Context, actor domain.Actor) ([]domain.Device, error) {
	return s.repos.Device.List(ctx, actor.StoreID)
}

// ReleaseSeat frees a terminal's license seat and revokes its offline credentials without deleting sales.
func (s *DeviceService) ReleaseSeat(ctx context.Context, actor domain.Actor, deviceID uuid.UUID) error {
	var device domain.Device
	apply := func(ctx context.Context, r repository.Repository) error {
		var err error
		device, err = r.Device.Get(ctx, actor.StoreID, deviceID)
		if err != nil {
			return err
		}
		if r.License != nil {
			if err := r.License.ReleaseSeat(ctx, actor.StoreID, deviceID); err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
		if r.Token != nil {
			if err := r.Token.RevokeOfflineCredentialsForDevice(ctx, deviceID); err != nil {
				return err
			}
			if err := r.Token.RevokeRefreshTokensForDevice(ctx, deviceID); err != nil {
				return err
			}
		}
		return nil
	}
	if s.tx != nil {
		if err := s.tx.InTx(ctx, apply); err != nil {
			return err
		}
	} else if err := apply(ctx, s.repos); err != nil {
		return err
	}

	if s.repos.Audit != nil {
		after, err := json.Marshal(map[string]any{
			"device":            device.Name,
			"heldSeat":          false,
			"credentialRevoked": true,
		})
		if err == nil {
			storeID := actor.StoreID
			actorID := actor.UserID
			entityID := deviceID
			_ = s.repos.Audit.Create(ctx, repository.AuditEntry{
				StoreID:    &storeID,
				ActorID:    &actorID,
				Action:     "license.seat.release",
				EntityType: "device",
				EntityID:   &entityID,
				After:      after,
			})
		}
	}
	return nil
}
