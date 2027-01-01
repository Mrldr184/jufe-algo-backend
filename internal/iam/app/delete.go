package app

// Account deletion orchestration (06 W2-07, 《用户与登录》).
//
// IAM owns the users row; each business domain owns its data and exposes a
// DB-only, idempotent Purger. cmd/server constructs every Purger first and
// injects the set here (no package-level registry, 《代码怎么组织》).
//
// Transaction contract: soft-delete + all Purger calls run in ONE transaction.
// Non-transactional side effects (export file removal) are registered with
// AfterCommit and must never perform file IO inside the tx.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/tx"

	"jufe-algo/internal/iam/internal/domain"
)

// Purger deletes one user's rows in its owning domain. Implementations must be
// idempotent (deleting nothing is a no-op) and must only touch their own schema.
type Purger interface {
	DeleteUserData(ctx context.Context, userID string) error
}

// FilePurger removes a user's non-DB files after commit (EXP export archives).
type FilePurger interface {
	DeleteUserFiles(ctx context.Context, userID string) error
}

// UserExistence answers "did this id ever exist?", soft-deleted rows included.
// FindByID filters deleted_at IS NULL, so a repeated DELETE of a soft-deleted
// account must be told apart from an id that never existed (《用户与登录》).
type UserExistence interface {
	UserExistsIncludingDeleted(ctx context.Context, userID string) (bool, error)
}

// Purgers is the explicitly injected set of the eight business domains
// (《用户与登录》 #1: ORG/TEAM/OJI/OJD/CUL/CNT/EXP/TASK).
type Purgers struct {
	Org     Purger
	Team    Purger
	OJI     Purger
	OJD     Purger
	Culture Purger
	Content Purger
	Export  Purger
	Task    Purger
}

// all returns the named purgers in the documented order.
func (p Purgers) all() []Purger {
	return []Purger{
		p.Org, p.Team, p.OJI, p.OJD, p.Culture, p.Content, p.Export, p.Task,
	}
}

// DeleteService performs the admin account deletion.
type DeleteService struct {
	users       UserLookup
	existence   UserExistence
	writer      UserWriter
	tx          tx.Runner
	purgers     Purgers
	exportFiles FilePurger
	clock       clock.Clock
	audit       audit.Writer
	logger      *slog.Logger
}

// NewDeleteService builds the deletion orchestrator.
func NewDeleteService(users UserLookup, existence UserExistence, writer UserWriter, tx tx.Runner,
	purgers Purgers, exportFiles FilePurger, clk clock.Clock, auditWriter audit.Writer,
	logger *slog.Logger) *DeleteService {
	if logger == nil {
		logger = slog.Default()
	}
	return &DeleteService{users: users, existence: existence, writer: writer, tx: tx,
		purgers: purgers, exportFiles: exportFiles, clock: clk, audit: auditWriter, logger: logger}
}

// DeleteUser soft-deletes the account and purges its domain data atomically.
//
// 《用户与登录》: users.deleted_at + session_version+1 in the same tx as the DB-only
// Purger calls; files go through AfterCommit.
func (s *DeleteService) DeleteUser(ctx context.Context, actor authz.Principal, targetID string) error {
	if err := authz.Authorize(actor, authz.UsersDelete, authz.Attrs{}); err != nil {
		return err
	}
	target, err := s.users.FindByID(ctx, targetID)
	if err != nil {
		return s.resolveDeletedTarget(ctx, actor, targetID, err)
	}
	if err := checkDeletable(actor, target); err != nil {
		return err
	}
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if err := s.writer.SoftDelete(txCtx, targetID, s.clock.Now()); err != nil {
			return err
		}
		for _, purger := range s.purgers.all() {
			if purger == nil {
				continue // defensive: nil slots exist only in partial test wiring; production wires all eight
			}
			if err := purger.DeleteUserData(txCtx, targetID); err != nil {
				return fmt.Errorf("purge user data: %w", err)
			}
		}
		s.registerFileCleanup(txCtx, targetID)
		return nil
	})
	if err != nil {
		return err
	}
	s.recordAudit(ctx, actor, targetID)
	return nil
}

// resolveDeletedTarget distinguishes a repeated DELETE of an already soft-deleted
// account (idempotent 204 + one audit row, no Purger re-run) from an id that never
// existed (404). FindByID cannot see soft-deleted rows, which is exactly why the
// existence port is consulted here.
func (s *DeleteService) resolveDeletedTarget(ctx context.Context, actor authz.Principal,
	targetID string, findErr error) error {
	if !errors.Is(findErr, domain.ErrUserNotFound) {
		return findErr
	}
	exists, err := s.existence.UserExistsIncludingDeleted(ctx, targetID)
	if err != nil {
		return fmt.Errorf("check deleted user %s: %w", targetID, err)
	}
	if !exists {
		return findErr
	}
	s.recordAudit(ctx, actor, targetID)
	return nil
}

// checkDeletable enforces 《权限与可见性》 users.delete scope: no self-delete, no ADMIN.
func checkDeletable(actor authz.Principal, target User) error {
	if actor.UserID == target.ID {
		return domain.ErrCannotDeleteSelf
	}
	if target.Role == domain.RoleAdmin {
		return domain.ErrCannotDeleteAdmin
	}
	return nil
}

// registerFileCleanup schedules post-commit file removal (never inside the tx).
func (s *DeleteService) registerFileCleanup(ctx context.Context, userID string) {
	if s.exportFiles == nil {
		return
	}
	err := tx.AfterCommit(ctx, tx.Hook(func(hookCtx context.Context) error {
		if err := s.exportFiles.DeleteUserFiles(hookCtx, userID); err != nil {
			s.logger.Warn("delete user: file cleanup failed", "user_id", userID, "error", err)
		}
		return nil
	}))
	if err != nil {
		s.logger.Warn("delete user: cannot register file cleanup", "user_id", userID, "error", err)
	}
}

// recordAudit writes one best-effort audit row (ADR-009).
func (s *DeleteService) recordAudit(ctx context.Context, actor authz.Principal, targetID string) {
	audit.BestEffort(ctx, s.logger, s.audit, audit.Entry{
		ActorRole: string(actor.Role), Action: "iam.user.delete",
		TargetType: "user", TargetID: targetID,
	})
}
