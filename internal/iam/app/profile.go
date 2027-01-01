package app

// Self-service profile and password use cases (06 W2-05, 《用户与登录》, ADR-017).

import (
	"context"
	"fmt"
	"log/slog"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"

	"jufe-algo/internal/iam/internal/domain"
)

// SessionVersionStamper refreshes the current session's stamped version.
//
// Implemented by platform/session.Manager. Optional: tests and future call sites that
// do not run inside a session may pass nil.
type SessionVersionStamper interface {
	SetSessionVersion(ctx context.Context, version int)
}

// ProfileService owns "my profile" and "change my password".
type ProfileService struct {
	users  UserLookup
	writer UserWriter
	verify PasswordVerifier
	hasher PasswordHasher
	tx     tx.Runner
	clock  clock.Clock
	audit  audit.Writer
	logger *slog.Logger
	// stamp keeps THIS session valid across a password change (nil disables).
	stamp SessionVersionStamper
}

// NewProfileService builds the profile use case. verify nil means Argon2id
// comparison (tests inject a cheap fake).
func NewProfileService(users UserLookup, writer UserWriter, verify PasswordVerifier,
	hasher PasswordHasher, tx tx.Runner, clk clock.Clock, auditWriter audit.Writer,
	stamp SessionVersionStamper, logger *slog.Logger) *ProfileService {
	if verify == nil {
		verify = Argon2idVerifier
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &ProfileService{users: users, writer: writer, verify: verify, hasher: hasher,
		tx: tx, clock: clk, audit: auditWriter, logger: logger, stamp: stamp}
}

// Get returns the current user row (《用户与登录》: rename must show immediately).
func (s *ProfileService) Get(ctx context.Context, userID string) (User, error) {
	return s.users.FindByID(ctx, userID)
}

// UpdateUsername changes the caller's own username (《用户与登录》).
//
// Only the user may change their own username; the HTTP layer enforces "self".
// Uniqueness is case-insensitive and enforced by the partial unique index on
// lower(username); a conflict maps to 409 ALREADY_EXISTS. Sessions are bound to
// the user id, so the current session keeps working and the old name is released
// for reuse right away.
func (s *ProfileService) UpdateUsername(ctx context.Context, userID, raw string) (User, error) {
	username := domain.NormalizeUsername(raw)
	if err := domain.ValidateUsername(username); err != nil {
		// 《接口怎么走》: 用户名非法是 422（与同一接口的 student_id 拒改同码），400 留给请求结构错误。
		return User{}, problem.ErrUnprocessable("用户名必须为 3..32 位字母、数字或下划线。")
	}
	var updated User
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		var err error
		updated, err = s.writer.UpdateUsername(txCtx, userID, username)
		return err
	})
	if err != nil {
		return User{}, err
	}
	s.recordAudit(ctx, "iam.username.update", userID)
	return updated, nil
}

// ChangePassword verifies the old password, applies the policy, stores the new
// hash and bumps session_version so every other session is invalidated
// (ADR-017: 改密/停用/删号递增 session_version).
//
// A successful change also clears the "must change password" marker by setting
// password_changed_at = now() and increments password_change_count (成就 #48).
func (s *ProfileService) ChangePassword(ctx context.Context, userID, oldPassword, newPassword string) error {
	user, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	match, err := s.verify(oldPassword, user.PasswordHash)
	if err != nil || !match {
		return problem.ErrUnauthenticated("原密码不正确。")
	}
	if err := domain.ValidatePasswordPolicy(newPassword); err != nil {
		return err
	}
	hash, err := s.hasher.Hash(newPassword)
	if err != nil {
		return fmt.Errorf("hash new password: %w", err)
	}
	changedAt := s.clock.Now()
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.writer.UpdatePassword(txCtx, PasswordUpdate{
			UserID:             userID,
			PasswordHash:       hash,
			PasswordChangedAt:  &changedAt,
			BumpChangeCount:    true,
			BumpSessionVersion: true,
		})
	})
	if err != nil {
		return err
	}
	s.restampSession(ctx, userID)
	s.recordAudit(ctx, "iam.password.change", userID)
	return nil
}

// restampSession moves the current session to the new version after a password change.
//
// Contract (public.yaml#patchAuthPassword): other devices are invalidated, THIS session
// survives. The version is re-read instead of assumed (version+1) so the stamp always
// matches what the middleware will compare against. A read failure is logged and does
// not fail the request: the password is already changed, and the worst case is that the
// user has to log in again.
func (s *ProfileService) restampSession(ctx context.Context, userID string) {
	if s.stamp == nil {
		return
	}
	updated, err := s.users.FindByID(ctx, userID)
	if err != nil {
		s.logger.WarnContext(ctx, "password changed but session version re-read failed",
			"user_id", userID, "error", err)
		return
	}
	s.stamp.SetSessionVersion(ctx, updated.SessionVersion)
}

// recordAudit writes one best-effort audit row (ADR-009).
func (s *ProfileService) recordAudit(ctx context.Context, action, targetID string) {
	audit.BestEffort(ctx, s.logger, s.audit, audit.Entry{
		Action: action, TargetType: "user", TargetID: targetID,
	})
}
