package app

// Self-service profile and password use cases (06 W2-05, 08 §2.1, ADR-017).

import (
	"context"
	"fmt"
	"log/slog"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/iam/internal/domain"
)

// ProfileUpdate is the editable self-service profile (email/student_id excluded).
type ProfileUpdate struct {
	Name      string
	AvatarURL string
}

// ProfileService owns "my profile" and "change my password".
type ProfileService struct {
	users  UserLookup
	writer UserWriter
	verify PasswordVerifier
	hasher PasswordHasher
	tx     TxRunner
	clock  Clock
	audit  audit.Writer
	logger *slog.Logger
}

// NewProfileService builds the profile use case. verify nil means Argon2id
// comparison (tests inject a cheap fake).
func NewProfileService(users UserLookup, writer UserWriter, verify PasswordVerifier,
	hasher PasswordHasher, tx TxRunner, clk Clock, auditWriter audit.Writer, logger *slog.Logger) *ProfileService {
	if verify == nil {
		verify = Argon2idVerifier
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &ProfileService{users: users, writer: writer, verify: verify, hasher: hasher,
		tx: tx, clock: clk, audit: auditWriter, logger: logger}
}

// Get returns the current user row (08 §2.1: rename must show immediately).
func (s *ProfileService) Get(ctx context.Context, userID string) (User, error) {
	return s.users.FindByID(ctx, userID)
}

// UpdateProfile changes name/avatar only. Role, status, email and student_id are
// deliberately absent from the input type (08 §2.19: student_id is immutable).
func (s *ProfileService) UpdateProfile(ctx context.Context, userID string, input ProfileUpdate) (User, error) {
	name := domain.NormalizeName(input.Name)
	if err := domain.ValidateName(name); err != nil {
		return User{}, err
	}
	if err := domain.ValidateAvatarURL(input.AvatarURL); err != nil {
		return User{}, err
	}
	var updated User
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		var err error
		updated, err = s.writer.UpdateProfile(txCtx, userID, name, input.AvatarURL)
		return err
	})
	if err != nil {
		return User{}, err
	}
	s.recordAudit(ctx, "iam.profile.update", userID)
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
	s.recordAudit(ctx, "iam.password.change", userID)
	return nil
}

// recordAudit writes one best-effort audit row (ADR-009).
func (s *ProfileService) recordAudit(ctx context.Context, action, targetID string) {
	audit.BestEffort(ctx, s.logger, s.audit, audit.Entry{
		Action: action, TargetType: "user", TargetID: targetID,
	})
}
