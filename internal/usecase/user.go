package usecase

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"
	"uuid"

	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/validation"
	"tunaique-cloud/internal/repository"
)

// UserUsecase covers §9.3: users, their profiles and their store memberships.
type UserUsecase interface {
	List(ctx context.Context, actor domain.Actor, f ListUsersFilter) (domain.Page[domain.MemberUser], error)
	Get(ctx context.Context, actor domain.Actor, userID uuid.UUID) (domain.User, error)
	Create(ctx context.Context, actor domain.Actor, in CreateUserInput) (domain.MemberUser, error)
	Update(ctx context.Context, actor domain.Actor, userID uuid.UUID, in UpdateUserInput) (domain.User, error)
	Delete(ctx context.Context, actor domain.Actor, userID uuid.UUID) error
	ResetPassword(ctx context.Context, actor domain.Actor, userID uuid.UUID, newPassword string) error
	AddMembership(ctx context.Context, actor domain.Actor, userID uuid.UUID, in MembershipInput) error
	UpdateMembership(ctx context.Context, actor domain.Actor, userID uuid.UUID, storeID uuid.UUID, in MembershipInput) error
	RemoveMembership(ctx context.Context, actor domain.Actor, userID uuid.UUID, storeID uuid.UUID) error
}

// ListUsersFilter is the offset-paginated member list query (§8.4).
type ListUsersFilter struct {
	Role    *domain.Role
	Status  *string
	Search  *string
	Page    int
	PerPage int
}

// CreateUserInput creates a global identity plus its first membership.
type CreateUserInput struct {
	Username string
	Email    string
	FullName string
	Password string
	Phone    string
	Role     domain.Role
	Status   *string
}

// UpdateUserInput is a partial profile update.
type UpdateUserInput struct {
	Username *string
	Email    *string
	FullName *string
	Phone    *string
	Status   *string
	// Password is set only by the admin reset endpoint, never by a profile update.
	Password *string
}

// MembershipInput adds or updates a membership.
type MembershipInput struct {
	Role   *domain.Role
	Status *string
}

type userService struct {
	repos  repository.Repository
	tokens *TokenIssuer
}

func NewUserService(repos repository.Repository, tokens *TokenIssuer) *userService {
	return &userService{repos: repos, tokens: tokens}
}

// List returns the members of the actor's store.
func (s *userService) List(ctx context.Context, actor domain.Actor, f ListUsersFilter) (domain.Page[domain.MemberUser], error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.Page[domain.MemberUser]{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.Page[domain.MemberUser]{}, domain.ErrForbidden
	}
	if f.Role != nil && !f.Role.Valid() {
		return domain.Page[domain.MemberUser]{}, domain.NewValidation("invalid role",
			domain.FieldError{Field: "role", Message: string(*f.Role)})
	}
	if f.Status != nil && *f.Status != "active" && *f.Status != "inactive" {
		return domain.Page[domain.MemberUser]{}, domain.NewValidation("invalid status",
			domain.FieldError{Field: "status", Message: *f.Status})
	}
	return s.repos.Member.ListByStore(ctx, actor.StoreID, repository.MemberFilter{
		Role: f.Role, Status: f.Status, Search: f.Search, Page: f.Page, PerPage: f.PerPage,
	})
}

// Get returns a user. A user outside the actor's stores is reported as 404 so the
// endpoint cannot enumerate accounts (§8.3).
func (s *userService) Get(ctx context.Context, actor domain.Actor, userID uuid.UUID) (domain.User, error) {
	if err := s.assertCanSee(ctx, actor, userID); err != nil {
		return domain.User{}, err
	}
	return s.repos.User.Get(ctx, userID)
}

// Create provisions a user and makes them a member of the actor's store. Username
// uniqueness is global (§5.4), which is why a collision is a genuine 409 the caller must
// resolve rather than something to retry.
func (s *userService) Create(ctx context.Context, actor domain.Actor, in CreateUserInput) (domain.MemberUser, error) {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return domain.MemberUser{}, err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.MemberUser{}, domain.ErrForbidden
	}

	var fields []domain.FieldError
	if err := validation.ValidateUsername(in.Username); err != nil {
		fields = append(fields, domain.FieldError{Field: "username", Message: err.Error()})
	}
	if strings.TrimSpace(in.Email) != "" {
		if err := validation.ValidateEmail(in.Email); err != nil {
			fields = append(fields, domain.FieldError{Field: "email", Message: err.Error()})
		}
	}
	if strings.TrimSpace(in.FullName) == "" {
		fields = append(fields, domain.FieldError{Field: "fullName", Message: "is required"})
	}
	if err := validation.ValidatePassword(in.Password); err != nil {
		fields = append(fields, domain.FieldError{Field: "password", Message: err.Error()})
	}
	role := cmp.Or(in.Role, domain.RoleKasir)
	if !role.Valid() {
		fields = append(fields, domain.FieldError{Field: "role", Message: string(in.Role)})
	}
	// Checked only once the role is known to be valid, so a typo stays a 400 and a real
	// escalation attempt is a 403.
	if len(fields) == 0 {
		if err := assertCanAssignRole(actor, role); err != nil {
			return domain.MemberUser{}, err
		}
	}
	status := "active"
	if in.Status != nil {
		status = *in.Status
		if status != "active" && status != "inactive" {
			fields = append(fields, domain.FieldError{Field: "status", Message: status})
		}
	}
	if len(fields) > 0 {
		return domain.MemberUser{}, domain.NewValidation("invalid user", fields...)
	}

	hash, err := s.tokens.HashPassword(in.Password)
	if err != nil {
		return domain.MemberUser{}, err
	}

	now := time.Now().UTC()
	user, err := s.repos.User.Create(ctx, domain.User{
		ID:              uuid.NewV7(),
		Username:        strings.ToLower(strings.TrimSpace(in.Username)),
		Email:           strings.ToLower(strings.TrimSpace(in.Email)),
		FullName:        strings.TrimSpace(in.FullName),
		PasswordHash:    hash,
		Phone:           strings.TrimSpace(in.Phone),
		Status:          status,
		EmailVerifiedAt: &now,
	})
	if err != nil {
		return domain.MemberUser{}, err
	}
	if _, err := s.repos.Member.Create(ctx, domain.StoreMember{
		ID: uuid.NewV7(), StoreID: actor.StoreID, UserID: user.ID,
		Role: role, Status: "active",
	}); err != nil {
		return domain.MemberUser{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "user.create", EntityType: "user", EntityID: &user.ID,
		After: jsonRaw(map[string]any{"username": user.Username, "role": string(role)}),
	})

	return domain.MemberUser{
		UserID: user.ID, Username: user.Username, Email: user.Email, FullName: user.FullName,
		Phone: user.Phone, AvatarURL: user.AvatarURL, UserStatus: user.Status,
		LastLoginAt: user.LastLoginAt, CreatedAt: user.CreatedAt, Role: role,
		MemberStatus: "active",
	}, nil
}

// Update patches a profile. Self-service may change only name/email/phone; anything else
// requires owner or admin (§9.3).
func (s *userService) Update(ctx context.Context, actor domain.Actor, userID uuid.UUID, in UpdateUserInput) (domain.User, error) {
	if err := s.assertCanSee(ctx, actor, userID); err != nil {
		return domain.User{}, err
	}
	isSelf := actor.UserID == userID
	isAdmin := actor.Role.AtLeast(domain.RoleAdmin) || actor.IsSuperAdmin
	if !isSelf {
		if _, err := s.assertCanManageUser(ctx, actor, userID); err != nil {
			return domain.User{}, err
		}
		if !actor.IsSuperAdmin {
			if err := s.assertNotInOtherStores(ctx, actor.StoreID, userID); err != nil {
				return domain.User{}, err
			}
		}
	}

	if in.Username != nil {
		if !isAdmin {
			return domain.User{}, domain.ErrForbidden
		}
		if err := validation.ValidateUsername(*in.Username); err != nil {
			return domain.User{}, domain.NewValidation("invalid username",
				domain.FieldError{Field: "username", Message: err.Error()})
		}
	}
	if in.Email != nil {
		if err := validation.ValidateEmail(*in.Email); err != nil {
			return domain.User{}, domain.NewValidation("invalid email",
				domain.FieldError{Field: "email", Message: err.Error()})
		}
	}
	if in.Status != nil {
		if !isAdmin {
			return domain.User{}, domain.ErrForbidden
		}
		if *in.Status != "active" && *in.Status != "inactive" {
			return domain.User{}, domain.NewValidation("invalid status",
				domain.FieldError{Field: "status", Message: *in.Status})
		}
	}
	if in.Password != nil {
		// Never a silent password change: this is the reset endpoint's job, and it
		// revokes sessions.
		return domain.User{}, domain.NewValidation("use the reset-password endpoint",
			domain.FieldError{Field: "password", Message: "not accepted here"})
	}

	patch := repository.UserPatch{
		Username: in.Username, Email: in.Email, FullName: in.FullName, Phone: in.Phone,
		Status: in.Status,
	}
	if in.Username != nil {
		lower := strings.ToLower(strings.TrimSpace(*in.Username))
		patch.Username = &lower
	}
	if in.Email != nil {
		lower := strings.ToLower(strings.TrimSpace(*in.Email))
		patch.Email = &lower
	}
	if in.FullName != nil {
		name := strings.TrimSpace(*in.FullName)
		if name == "" {
			return domain.User{}, domain.NewValidation("invalid full name",
				domain.FieldError{Field: "fullName", Message: "is required"})
		}
		patch.FullName = &name
	}
	if in.Phone != nil {
		phone := strings.TrimSpace(*in.Phone)
		patch.Phone = &phone
	}

	updated, err := s.repos.User.Update(ctx, userID, patch)
	if err != nil {
		return domain.User{}, err
	}
	_ = audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "user.update", EntityType: "user", EntityID: &userID,
		After: jsonRaw(nonNilFields(in.Username, in.Email, in.FullName, in.Phone, in.Status)),
	})
	return updated, nil
}

// Delete soft-deletes a user, refusing to remove the last active owner of the store
// (§9.3). Removing that owner would leave the store unadministrable.
func (s *userService) Delete(ctx context.Context, actor domain.Actor, userID uuid.UUID) error {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	if actor.UserID == userID {
		return &domain.StateConflictError{Message: "you cannot delete your own account"}
	}
	target, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return err
	}
	if target.IsSuperAdmin && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	member, err := s.repos.Member.Get(ctx, actor.StoreID, userID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrNotFound
		}
		return err
	}
	if err := assertCanManageMember(actor, member.Role); err != nil {
		return err
	}
	if member.Role == domain.RoleOwner && member.Status == "active" {
		owners, err := s.repos.Member.CountActiveOwners(ctx, actor.StoreID)
		if err != nil {
			return err
		}
		if owners <= 1 {
			return &domain.StateConflictError{
				Message: "cannot remove the last active owner of this store",
				Current: "owner",
			}
		}
	}
	if err := s.repos.Member.SoftDelete(ctx, actor.StoreID, userID); err != nil {
		return err
	}
	// The identity is NOT deleted. One user may be a member of several stores (BR-004.3), so
	// deleting the global row here would remove them from every other shop as well — the exact
	// mistake BR-004.4 calls out. Removing them from their last store leaves an identity with no
	// memberships, which is harmless and recoverable; deleting the identity is a separate
	// account action that this API does not offer.
	return audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "user.delete", EntityType: "user", EntityID: &userID,
	})
}

// ResetPassword sets a new password for a user and revokes their sessions (§9.3).
func (s *userService) ResetPassword(ctx context.Context, actor domain.Actor, userID uuid.UUID, newPassword string) error {
	if err := s.assertCanSee(ctx, actor, userID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	if actor.UserID != userID {
		if _, err := s.assertCanManageUser(ctx, actor, userID); err != nil {
			return err
		}
		if !actor.IsSuperAdmin {
			if err := s.assertNotInOtherStores(ctx, actor.StoreID, userID); err != nil {
				return err
			}
		}
	}
	if err := validation.ValidatePassword(newPassword); err != nil {
		return err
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
	return audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "user.reset_password", EntityType: "user", EntityID: &userID,
	})
}

// AddMembership grants a user access to the actor's store.
func (s *userService) AddMembership(ctx context.Context, actor domain.Actor, userID uuid.UUID, in MembershipInput) error {
	if err := requireStoreAccess(ctx, s.repos, actor, actor.StoreID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	role := domain.RoleKasir
	if in.Role != nil {
		role = *in.Role
	}
	if !role.Valid() {
		msg := ""
		if in.Role != nil {
			msg = string(*in.Role)
		}
		return domain.NewValidation("invalid role", domain.FieldError{Field: "role", Message: msg})
	}
	if err := assertCanAssignRole(actor, role); err != nil {
		return err
	}
	target, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return err
	}
	if target.IsSuperAdmin && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	if !actor.IsSuperAdmin {
		if err := s.assertCanAttachUser(ctx, actor, userID); err != nil {
			return err
		}
	}
	if _, err := s.repos.Member.Create(ctx, domain.StoreMember{
		ID: uuid.NewV7(), StoreID: actor.StoreID, UserID: userID,
		Role: role, Status: "active",
	}); err != nil {
		return err
	}
	return audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &actor.StoreID, ActorID: &actor.UserID,
		Action: "member.create", EntityType: "store_member", EntityID: &userID,
		After: jsonRaw(map[string]any{"storeId": actor.StoreID, "role": role}),
	})
}

// UpdateMembership changes a role or activates/deactivates a member.
func (s *userService) UpdateMembership(ctx context.Context, actor domain.Actor, userID, storeID uuid.UUID, in MembershipInput) error {
	if !actor.IsSuperAdmin && storeID != actor.StoreID {
		return domain.ErrNotFound
	}
	if err := requireStoreAccess(ctx, s.repos, actor, storeID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	if in.Role != nil && !in.Role.Valid() {
		return domain.NewValidation("invalid role", domain.FieldError{Field: "role", Message: string(*in.Role)})
	}
	if in.Status != nil && *in.Status != "active" && *in.Status != "inactive" {
		return domain.NewValidation("invalid status", domain.FieldError{Field: "status", Message: *in.Status})
	}

	target, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return err
	}
	if target.IsSuperAdmin && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	before, err := s.repos.Member.Get(ctx, storeID, userID)
	if err != nil {
		return err
	}
	if err := assertCanManageMember(actor, before.Role); err != nil {
		return err
	}
	if in.Role != nil {
		if err := assertCanAssignRole(actor, *in.Role); err != nil {
			return err
		}
	}

	// Demoting or deactivating the last active owner would lock the store out.
	losingOwner := before.Role == domain.RoleOwner && before.Status == "active" &&
		((in.Role != nil && *in.Role != domain.RoleOwner) || (in.Status != nil && *in.Status != "active"))
	if losingOwner {
		owners, err := s.repos.Member.CountActiveOwners(ctx, storeID)
		if err != nil {
			return err
		}
		if owners <= 1 {
			return &domain.StateConflictError{
				Message: "cannot demote or deactivate the last active owner",
				Current: string(before.Role),
			}
		}
	}

	if _, err := s.repos.Member.Update(ctx, storeID, userID, repository.MemberPatch{
		Role: in.Role, Status: in.Status,
	}); err != nil {
		return err
	}
	return audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &storeID, ActorID: &actor.UserID,
		Action: "member.role_change", EntityType: "store_member", EntityID: &userID,
		Before: jsonRaw(map[string]any{"role": string(before.Role), "status": before.Status}),
		After:  jsonRaw(map[string]any{"role": in.Role, "status": in.Status}),
	})
}

// RemoveMembership revokes a user's access to one store.
func (s *userService) RemoveMembership(ctx context.Context, actor domain.Actor, userID, storeID uuid.UUID) error {
	if !actor.IsSuperAdmin && storeID != actor.StoreID {
		return domain.ErrNotFound
	}
	if err := requireStoreAccess(ctx, s.repos, actor, storeID); err != nil {
		return err
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	target, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return err
	}
	if target.IsSuperAdmin && !actor.IsSuperAdmin {
		return domain.ErrForbidden
	}
	member, err := s.repos.Member.Get(ctx, storeID, userID)
	if err != nil {
		return err
	}
	if err := assertCanManageMember(actor, member.Role); err != nil {
		return err
	}
	if member.Role == domain.RoleOwner && member.Status == "active" {
		owners, err := s.repos.Member.CountActiveOwners(ctx, storeID)
		if err != nil {
			return err
		}
		if owners <= 1 {
			return &domain.StateConflictError{Message: "cannot remove the last active owner"}
		}
	}
	if err := s.repos.Member.SoftDelete(ctx, storeID, userID); err != nil {
		return err
	}
	return audit(ctx, s.repos, AuthInput{Actor: actor}, repository.AuditEntry{
		StoreID: &storeID, ActorID: &actor.UserID,
		Action: "member.remove", EntityType: "store_member", EntityID: &userID,
		Before: jsonRaw(map[string]any{"role": string(member.Role)}),
	})
}

// assertCanAssignRole is BR-004.2: an owner may appoint anyone, an admin may appoint only a
// kasir. A role that can create its own peers is a role that can become one.
func assertCanAssignRole(actor domain.Actor, role domain.Role) error {
	if actor.IsSuperAdmin || actor.Role.AtLeast(domain.RoleOwner) {
		return nil
	}
	if role == domain.RoleKasir {
		return nil
	}
	return domain.ErrForbidden
}

// assertCanManageMember is the same ceiling seen from the other side: an admin may not modify
// a member whose current role is above kasir, even to demote them. Otherwise an admin can
// remove the shop's other admins and end up the only one.
func assertCanManageMember(actor domain.Actor, current domain.Role) error {
	if actor.IsSuperAdmin || actor.Role.AtLeast(domain.RoleOwner) {
		return nil
	}
	if current == domain.RoleKasir {
		return nil
	}
	return domain.ErrForbidden
}

// assertCanManageUser enforces the role ceiling for operations on another identity:
// only a super admin may touch a super admin, and a store admin may only manage kasir.
func (s *userService) assertCanManageUser(ctx context.Context, actor domain.Actor, userID uuid.UUID) (domain.User, error) {
	target, err := s.repos.User.Get(ctx, userID)
	if err != nil {
		return domain.User{}, err
	}
	if actor.IsSuperAdmin || actor.UserID == userID {
		return target, nil
	}
	if target.IsSuperAdmin {
		return domain.User{}, domain.ErrForbidden
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) {
		return domain.User{}, domain.ErrForbidden
	}
	member, err := s.repos.Member.Get(ctx, actor.StoreID, userID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.User{}, domain.ErrNotFound
		}
		return domain.User{}, err
	}
	if err := assertCanManageMember(actor, member.Role); err != nil {
		return domain.User{}, err
	}
	return target, nil
}

// assertCanSee allows self-access, super admins, and admins of a store the target user
// belongs to (including inactive members so admins can view and re-activate them).
func (s *userService) assertCanSee(ctx context.Context, actor domain.Actor, userID uuid.UUID) error {
	if actor.UserID == userID || actor.IsSuperAdmin {
		return nil
	}
	if !actor.Role.AtLeast(domain.RoleAdmin) {
		return domain.ErrForbidden
	}
	if _, err := s.repos.Member.Get(ctx, actor.StoreID, userID); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrNotFound
		}
		return err
	}
	return nil
}

// assertCanAttachUser prevents a store admin/owner from attaching an unassociated user
// or a user who belongs to another store unless the actor is an active owner/admin of every
// store that user belongs to.
func (s *userService) assertCanAttachUser(ctx context.Context, actor domain.Actor, userID uuid.UUID) error {
	storeIDs, err := s.repos.Member.ListStoreIDsByUser(ctx, userID)
	if err != nil {
		return err
	}
	if len(storeIDs) == 0 {
		return domain.ErrForbidden
	}
	for _, storeID := range storeIDs {
		if storeID == actor.StoreID {
			continue
		}
		actorMember, err := s.repos.Member.GetActive(ctx, storeID, actor.UserID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrForbidden
			}
			return err
		}
		if !actorMember.Role.AtLeast(domain.RoleAdmin) {
			return domain.ErrForbidden
		}
	}
	return nil
}

// assertNotInOtherStores prevents a store admin/owner from modifying the global
// identity (email, username, status, password) of a user who belongs to another store.
func (s *userService) assertNotInOtherStores(ctx context.Context, storeID, userID uuid.UUID) error {
	storeIDs, err := s.repos.Member.ListStoreIDsByUser(ctx, userID)
	if err != nil {
		return err
	}
	for _, id := range storeIDs {
		if id != storeID {
			return domain.ErrForbidden
		}
	}
	return nil
}

func nonNilFields(vals ...*string) map[string]any {
	out := map[string]any{}
	names := []string{"username", "email", "fullName", "phone", "status"}
	for i, v := range vals {
		if v == nil {
			continue
		}
		if i < len(names) {
			out[names[i]] = *v
		}
	}
	return out
}
