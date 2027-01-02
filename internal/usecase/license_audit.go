package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json/v2"
	"strings"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

func newActivationKey() (raw, hash string, err error) {
	buf := make([]byte, 10)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
	raw = encoded[0:4] + "-" + encoded[4:8] + "-" + encoded[8:12] + "-" + encoded[12:16]
	return raw, hashActivationKey(raw), nil
}

func hashActivationKey(raw string) string {
	normalised := strings.ToUpper(
		strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""), " ", ""),
	)
	sum := sha256.Sum256([]byte(normalised))
	return hex.EncodeToString(sum[:])
}

func (s *licenseService) auditLicenseChange(
	ctx context.Context, actor domain.Actor, action string, entityID uuid.UUID,
	before, after string,
) error {
	return auditWith(ctx, s.repos, actor, action, entityID, before, after)
}

func auditWith(
	ctx context.Context, repos repository.Repository, actor domain.Actor, action string,
	entityID uuid.UUID, before, after string,
) error {
	storeID := actor.StoreID
	entry := repository.AuditEntry{
		StoreID:    &storeID,
		Action:     action,
		EntityType: "license",
		EntityID:   &entityID,
		Before:     []byte(before),
		After:      []byte(after),
	}
	if actor.UserID != uuid.Nil() {
		actorID := actor.UserID
		entry.ActorID = &actorID
	}
	return repos.Audit.Create(ctx, entry)
}

func licenseAuditState(l domain.License) string {
	if l.ID == uuid.Nil() {
		return "{}"
	}
	state, _ := json.Marshal(map[string]any{
		"plan":        string(l.Plan),
		"deviceSeats": l.DeviceSeats,
		"expiresAt":   l.ExpiresAt,
		"revokedAt":   l.RevokedAt,
	})
	return string(state)
}
