package app

// Administrator user management (06 W2-06, 《用户与登录》).
//
// Protected rules implemented here (not only in the HTTP layer):
//   - cannot modify own role/status                 -> 403
//   - cannot modify another ADMIN                   -> 403
//   - student_id is immutable                       -> 422 (domain guard)
//   - every write emits an audit row (ADR-009, best effort)

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"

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
	tx     tx.Runner
	hasher PasswordHasher
	clock  clock.Clock
	audit  audit.Writer
	logger *slog.Logger
}

// NewAdminUserService builds the admin user management use case.
func NewAdminUserService(users UserLookup, lister UserLister, writer UserWriter, tx tx.Runner,
	hasher PasswordHasher, clk clock.Clock, auditWriter audit.Writer, logger *slog.Logger) *AdminUserService {
	if logger == nil {
		logger = slog.Default()
	}
	return &AdminUserService{users: users, lister: lister, writer: writer, tx: tx,
		hasher: hasher, clock: clk, audit: auditWriter, logger: logger}
}

// List returns one keyset page for administrators (staff read is W2-16+; the
// admin surface is ADMIN-only per 《权限与可见性》 "admin.roster/classes/users/teams").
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
	// One extra row distinguishes "exactly this page" from "there is a next page":
	// a full page at the boundary must not advertise a trailing empty page.
	filter.Limit = limit + 1
	rows, err := s.lister.List(ctx, filter)
	if err != nil {
		return UserPage{}, fmt.Errorf("list users: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	page := UserPage{Items: rows}
	if hasMore && len(rows) > 0 {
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
	// Record what changed (role/status enums only) so the audit row is useful
	// without a second lookup after the fact.
	s.recordAudit(ctx, actor, "iam.user.update_role_status", targetID, map[string]any{
		"fromRole": target.Role, "toRole": role,
		"fromStatus": target.Status, "toStatus": status,
	})
	return s.users.FindByID(ctx, targetID)
}

// ResetPassword issues a one-time temporary password and invalidates sessions.
//
// The temporary password is returned exactly once (《用户与登录》 #1); the stored row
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
	// No detail: the temporary password and its hash must never reach the audit
	// table (《用户与登录》).
	s.recordAudit(ctx, actor, "iam.password.reset", targetID, nil)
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

// recordAudit writes one best-effort audit row with the real actor snapshot.
//
// 《数据长什么样》 requires actor_name to be a display-name snapshot and request_id to
// carry the request trace. The principal only carries id/role, so the name is
// loaded best-effort (an IAM hiccup must not fail the business write) and the
// request id comes from the trace middleware via problem.TraceID.
func (s *AdminUserService) recordAudit(ctx context.Context, actor authz.Principal, action, targetID string, detail map[string]any) {
	uid := actor.UserID
	var actorUUID *uuid.UUID
	if parsed, err := uuid.Parse(uid); err == nil {
		actorUUID = &parsed
	}
	actorName := ""
	if uid != "" {
		if user, err := s.users.FindByID(ctx, uid); err == nil {
			actorName = user.Name
			if actorName == "" {
				actorName = user.Username
			}
		}
	}
	var raw json.RawMessage
	if detail != nil {
		if encoded, err := json.Marshal(detail); err == nil {
			raw = encoded
		}
	}
	audit.BestEffort(ctx, s.logger, s.audit, audit.Entry{
		ActorID: actorUUID, ActorRole: string(actor.Role), ActorName: actorName,
		Action: action, TargetType: "user", TargetID: targetID, Detail: raw,
		RequestID: problem.TraceID(ctx),
	})
}
