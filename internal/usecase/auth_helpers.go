package usecase

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/netip"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

func (s *authService) issue(ctx context.Context, userID uuid.UUID, auth AuthInput) (*AuthResult, error) {
	user, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	memberships, err := s.repos.Member.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}

	var storeID uuid.UUID
	var role domain.Role
	for _, m := range memberships {
		if m.Status == "active" {
			storeID, role = m.StoreID, m.Role
			break
		}
	}

	access, exp, err := s.tokens.IssueAccessToken(
		userID, storeID, role, user.IsSuperAdmin, user.PasswordHash)
	if err != nil {
		return nil, err
	}
	rawRefresh, refreshHash, err := NewOpaqueToken()
	if err != nil {
		return nil, err
	}
	rt := repository.RefreshToken{
		ID: uuid.NewV7(), UserID: userID, TokenHash: refreshHash,
		ExpiresAt: time.Now().UTC().Add(s.cfg.RefreshTTL),
	}
	if storeID != uuid.Nil() {
		rt.StoreID = &storeID
	}
	if auth.Actor.DeviceID != nil {
		rt.DeviceID = auth.Actor.DeviceID
	}
	if err := s.repos.Token.CreateRefreshToken(ctx, rt); err != nil {
		return nil, err
	}

	stores := make([]AuthStore, 0, len(memberships))
	for _, m := range memberships {
		stores = append(stores, AuthStore{
			ID: m.StoreID, Name: m.StoreName, Role: m.Role,
			Timezone: m.Timezone, Currency: m.Currency,
		})
	}

	next := NextStepOpenConsole
	if activeStores(memberships) > 1 {
		next = NextStepSelectStore
	}

	return &AuthResult{
		AccessToken:  access,
		RefreshToken: rawRefresh,
		ExpiresIn:    int(time.Until(exp).Seconds()),
		RefreshTTL:   int(s.cfg.RefreshTTL.Seconds()),
		User:         authUserFrom(user),
		Stores:       stores,
		NextStep:     next,
	}, nil
}

func activeStores(memberships []domain.Membership) int {
	n := 0
	for _, m := range memberships {
		if m.Status == "active" {
			n++
		}
	}
	return n
}

func (s *authService) ensureDeviceForUser(ctx context.Context, userID, deviceID uuid.UUID, auth AuthInput) error {
	memberships, err := s.repos.Member.ListByUser(ctx, userID)
	if err != nil {
		return err
	}
	var activeStoreIDs []uuid.UUID
	for _, m := range memberships {
		if m.Status != "active" {
			continue
		}
		activeStoreIDs = append(activeStoreIDs, m.StoreID)
		if _, err := s.repos.Device.Get(ctx, m.StoreID, deviceID); err == nil {
			// Single-store users claim the seat immediately to avoid login races; multi-store checks without claiming.
			claimSeat := len(activeStoreIDs) == 1 && !hasMoreActiveMemberships(memberships, m.StoreID)
			return s.checkOrClaimDeviceSeat(ctx, m.StoreID, deviceID, claimSeat)
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	if len(activeStoreIDs) == 0 {
		return domain.ErrStoreAccessDenied
	}

	// Pick the first active store with a free seat so a full branch never blocks access to an open one.
	claimSeat := len(activeStoreIDs) == 1
	var targetStoreID uuid.UUID
	for _, storeID := range activeStoreIDs {
		err := s.checkOrClaimDeviceSeat(ctx, storeID, deviceID, claimSeat)
		if err == nil {
			targetStoreID = storeID
			break
		}
		if errors.Is(err, domain.ErrSeatExhausted) {
			continue
		}
		return err
	}
	if targetStoreID == uuid.Nil() {
		return domain.ErrSeatExhausted
	}

	dev := domain.Device{
		ID:       deviceID,
		StoreID:  targetStoreID,
		Name:     "Device " + deviceID.String()[:8],
		Platform: "web",
	}
	if _, err := s.repos.Device.Create(ctx, dev); err != nil {
		if errors.Is(err, domain.ErrDuplicate) {
			// Concurrent login race on the same store: re-check before denying.
			if _, getErr := s.repos.Device.Get(ctx, targetStoreID, deviceID); getErr == nil {
				return nil
			}
			// Device ID belongs to another store or was soft-deleted.
			return domain.ErrStoreAccessDenied
		}
		return err
	}
	if s.repos.Audit != nil {
		_ = audit(ctx, s.repos, auth, repository.AuditEntry{
			StoreID:    &targetStoreID,
			ActorID:    &userID,
			Action:     "device.register",
			EntityType: "device",
			EntityID:   &deviceID,
			After:      jsonRaw(map[string]string{"name": dev.Name, "platform": dev.Platform, "source": "login"}),
		})
	}
	return nil
}

func hasMoreActiveMemberships(memberships []domain.Membership, currentStoreID uuid.UUID) bool {
	seenCurrent := false
	for _, m := range memberships {
		if m.Status != "active" {
			continue
		}
		if m.StoreID == currentStoreID && !seenCurrent {
			seenCurrent = true
			continue
		}
		if seenCurrent {
			return true
		}
	}
	return false
}

// checkOrClaimDeviceSeat blocks login on a new or unseated terminal once the store's license seats are full.
// When claim is true (single-store login), it locks the license row and claims the seat atomically to prevent races.
// Web console logins omit deviceId and bypass this check so owners can still manage seats and billing.
func (s *authService) checkOrClaimDeviceSeat(ctx context.Context, storeID, deviceID uuid.UUID, claim bool) error {
	if s.repos.License == nil {
		return nil
	}
	run := func(ctx context.Context, repos repository.Repository) error {
		var (
			lic domain.License
			err error
		)
		if claim && s.txm != nil {
			lic, err = repos.License.GetLiveForUpdate(ctx, storeID)
		} else {
			lic, err = repos.License.GetLive(ctx, storeID)
		}
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return nil
			}
			return err
		}
		if _, err := repos.License.GetSeat(ctx, lic.ID, deviceID); err == nil {
			return nil
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		activeSeats, err := repos.License.CountSeats(ctx, lic.ID)
		if err != nil {
			return err
		}
		if lic.DeviceSeatsExhausted(activeSeats, deviceID, false) {
			return domain.ErrSeatExhausted
		}
		if claim {
			if _, err := repos.License.UpsertSeat(ctx, lic.ID, storeID, deviceID); err != nil {
				return err
			}
		}
		return nil
	}
	if claim && s.txm != nil {
		return s.txm.InTx(ctx, run)
	}
	return run(ctx, s.repos)
}

func authUserFrom(u domain.User) AuthUser {
	return AuthUser{
		ID: u.ID, Username: u.Username, Email: u.Email, FullName: u.FullName,
		Phone: u.Phone, AvatarURL: u.AvatarURL, IsSuperAdmin: u.IsSuperAdmin,
		GoogleLinked: u.GoogleSub != "",
		Status:       u.Status, LastLoginAt: u.LastLoginAt,
	}
}

func seedStore(ctx context.Context, repos repository.Repository, storeID uuid.UUID) error {
	for _, e := range domain.SeedExpenseCategories {
		if err := repos.Catalog.CreateExpenseCategory(ctx, storeID, e.Name, e.Slug); err != nil {
			return fmt.Errorf("seed expense category %s: %w", e.Slug, err)
		}
	}
	rows := make([]repository.SettingRow, 0, len(domain.SettingDefaults))
	for _, d := range domain.SettingDefaults {
		rows = append(rows, repository.SettingRow{
			StoreID:   storeID,
			GroupName: d.Group, Key: d.Key, Value: []byte(d.Default),
		})
	}
	return repos.Setting.UpsertMany(ctx, storeID, rows)
}

func audit(ctx context.Context, repos repository.Repository, auth AuthInput, e repository.AuditEntry) error {
	e.IPAddress = ipString(auth.IP)
	e.UserAgent = auth.UserAgent
	if e.StoreID == nil && auth.Actor.StoreID != uuid.Nil() {
		e.StoreID = new(auth.Actor.StoreID)
	}
	if e.ActorID == nil && auth.Actor.UserID != uuid.Nil() {
		e.ActorID = new(auth.Actor.UserID)
	}
	return repos.Audit.Create(ctx, e)
}

func ipString(ip netip.Addr) *string {
	if !ip.IsValid() {
		return nil
	}
	return new(ip.String())
}

func jsonRaw(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
