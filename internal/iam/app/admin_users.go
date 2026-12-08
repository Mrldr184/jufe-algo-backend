package app

// Administrator user management (06 W2-06, 08 §2.19).
//
// Protected rules implemented here (not only in the HTTP layer):
//   - cannot modify own role/status                 -> 403
//   - cannot modify another ADMIN                   -> 403
//   - student_id is immutable                       -> 422 (domain guard)
//   - every write emits an audit row (ADR-009, best effort)

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/iam/internal/domain"
)

// UserPage is one keyset page of admin user rows.
type UserPage struct {
	Items      []User
	NextCursor *ListCursor
}

// ResetResult carries the one-time temporary password back to the administrator.
// It is never persisted in plaintext and never logged.
type ResetResult struct {
	UserID            string
	TemporaryPassword string
}

// AdminUserService is the admin-only user management use case.
type AdminUserService struct {
	users  UserLookup
	lister UserLister
	writer UserWriter
	tx     TxRunner
	hasher PasswordHasher
	clock  Clock
	audit  audit.Writer
	logger *slog.Logger
}

// NewAdminUserService builds the admin user management use case.
func NewAdminUserService(users UserLookup, lister UserLister, writer UserWriter, tx TxRunner,
	hasher PasswordHasher, clk Clock, auditWriter audit.Writer, logger *slog.Logger) *AdminUserService {
	if logger == nil {
		logger = slog.Default()
	}
	return &AdminUserService{users: users, lister: lister, writer: writer, tx: tx,
		hasher: hasher, clock: clk, audit: auditWriter, logger: logger}
}

// List returns one keyset page for administrators (staff read is W2-16+; the
// admin surface is ADMIN-only per 08 §0.1 "admin.roster/classes/users/teams").
func (s *AdminUserService) List(ctx context.Context, actor authz.Principal, filter ListFilter) (UserPage, error) {
	if err := authz.Authorize(actor, authz.AdminRosterClassesUser, authz.Attrs{}); err != nil {
		return UserPage{}, err
	}
	if filter.Role != "" && !domain.ValidRole(filter.Role) {
		return UserPage{}, domain.ValidateRoleInput(filter.Role)
	}
	if filter.Status != "" && !domain.ValidStatus(filter.Status) {
		return UserPage{}, domain.ValidateStatusInput(filter.Status)
	}
	limit, err := resolveListLimit(filter.Limit)
	if err != nil {
		return UserPage{}, err
	}
	filter.Limit = limit
	rows, err := s.lister.List(ctx, filter)
	if err != nil {
		return UserPage{}, fmt.Errorf("list users: %w", err)
	}
	page := UserPage{Items: rows}
	if len(rows) == limit {
		last := rows[len(rows)-1]
		page.NextCursor = &ListCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

// UpdateRoleStatus changes a target account's role and/or status.
func (s *AdminUserService) UpdateRoleStatus(ctx context.Context, actor authz.Principal,
	targetID, role, status string) (User, error) {
	if err := authz.Authorize(actor, authz.UsersRoleStatus, authz.Attrs{}); err != nil {
		return User{}, err
	}
	if role != "" {
		if err := domain.EnsureAssignableRole(role); err != nil {
			return User{}, err
		}
	}
	if status != "" {
		if err := domain.ValidateStatusInput(status); err != nil {
			return User{}, err
		}
	}
	target, err := s.users.FindByID(ctx, targetID)
	if err != nil {
		return User{}, err
	}
	if err := domain.CheckAdminTargetRules(actor.UserID, string(actor.Role), target.ID, target.Role); err != nil {
		return User{}, err
	}
	if role == "" {
		role = target.Role
	}
	if status == "" {
		status = target.Status
	}
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.writer.UpdateRoleStatus(txCtx, targetID, role, status)
	})
	if err != nil {
		return User{}, err
	}
	s.recordAudit(ctx, actor, "iam.user.update_role_status", targetID)
	return s.users.FindByID(ctx, targetID)
}

// ResetPassword issues a one-time temporary password and invalidates sessions.
//
// The temporary password is returned exactly once (08 §2.19 #1); the stored row
// keeps password_changed_at = NULL so the account must change it on first use.
func (s *AdminUserService) ResetPassword(ctx context.Context, actor authz.Principal, targetID string) (ResetResult, error) {
	if err := authz.Authorize(actor, authz.AdminRosterClassesUser, authz.Attrs{}); err != nil {
		return ResetResult{}, err
	}
	target, err := s.users.FindByID(ctx, targetID)
	if err != nil {
		return ResetResult{}, err
	}
	if err := domain.CheckAdminTargetRules(actor.UserID, string(actor.Role), target.ID, target.Role); err != nil {
		return ResetResult{}, err
	}
	tempPassword, err := GenerateTemporaryPassword()
	if err != nil {
		return ResetResult{}, err
	}
	hash, err := s.hasher.Hash(tempPassword)
	if err != nil {
		return ResetResult{}, fmt.Errorf("hash temporary password: %w", err)
	}
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.writer.UpdatePassword(txCtx, PasswordUpdate{
			UserID:             targetID,
			PasswordHash:       hash,
			PasswordChangedAt:  nil, // machine-issued: must change on first use
			BumpChangeCount:    false,
			BumpSessionVersion: true,
		})
	})
	if err != nil {
		return ResetResult{}, err
	}
	s.recordAudit(ctx, actor, "iam.password.reset", targetID)
	return ResetResult{UserID: targetID, TemporaryPassword: tempPassword}, nil
}

// resolveListLimit clamps the admin list page size (default 20, max 100).
func resolveListLimit(requested int) (int, error) {
	const (
		defaultLimit = 20
		maxLimit     = 100
	)
	if requested <= 0 {
		return defaultLimit, nil
	}
	if requested > maxLimit {
		return 0, problem.ErrInvalid("limit 最大 100。")
	}
	return requested, nil
}

// recordAudit writes one best-effort audit row with the actor snapshot.
func (s *AdminUserService) recordAudit(ctx context.Context, actor authz.Principal, action, targetID string) {
	uid := actor.UserID
	var actorUUID *uuid.UUID
	if parsed, err := uuid.Parse(uid); err == nil {
		actorUUID = &parsed
	}
	audit.BestEffort(ctx, s.logger, s.audit, audit.Entry{
		ActorID: actorUUID, ActorRole: string(actor.Role), ActorName: "",
		Action: action, TargetType: "user", TargetID: targetID,
	})
}
