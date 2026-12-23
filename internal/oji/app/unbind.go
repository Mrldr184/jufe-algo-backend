package app

// Unified platform-scoped unbind command (《用户与登录》).
//
// Both entry points (legacy DELETE /api/oj-accounts/{id} and the platform-scoped
// DELETE /api/oj/bindings/{platform}) run this one transaction helper: lock the
// (user, platform) slot, purge OJD facts through the existing DataPurger port, delete
// the four plugin tables through DeletePluginData, remove sync_states and the account
// row, and only after COMMIT write the audit row (ADR-009: a rollback must never leave
// an audit trail claiming rows were deleted).

import (
	"context"
	"errors"
	"fmt"

	"jufe-algo/internal/platform/authz"
)

// authorizeBindingActor authenticates the caller and applies the OJ binding policy:
// self-only for students/staff, teachers are denied (403).
func authorizeBindingActor(actor authz.Principal) error {
	if err := requireUser(actor); err != nil {
		return err
	}
	return authz.Authorize(actor, authz.OJAccountBindSync, authz.Attrs{OwnerID: actor.UserID})
}

// unbindResult carries the facts the post-commit audit row needs.
type unbindResult struct {
	Account               *Account
	PurgedSubmissions     int64
	DeletedAuthorizations int64
}

// unbindPlatform runs the unified helper in one transaction, then audits on success.
// expectAccountID is non-nil only for the legacy id-based entry point.
func (s *Service) unbindPlatform(ctx context.Context, actor authz.Principal,
	platform string, expectAccountID *string) (unbindResult, error) {
	if s.purger == nil {
		return unbindResult{}, fmt.Errorf("oji: unbind requires an OJD data purger")
	}
	var result unbindResult
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		var inner error
		result, inner = s.unbindPlatformTx(txCtx, actor, platform, expectAccountID)
		return inner
	})
	if err != nil {
		return unbindResult{}, err
	}
	s.auditUnbind(ctx, actor, platform, result)
	return result, nil
}

// unbindPlatformTx is the only implementation of binding removal. Steps are ordered so
// the OJD purge runs first and the most authoritative check (account lookup) happens
// under the shared advisory lock.
func (s *Service) unbindPlatformTx(txCtx context.Context, actor authz.Principal,
	platform string, expectAccountID *string) (unbindResult, error) {
	if err := s.repo.LockPlatformSlot(txCtx, actor.UserID, platform); err != nil {
		return unbindResult{}, err
	}
	account, err := s.unbindAccount(txCtx, actor, platform, expectAccountID)
	if err != nil {
		return unbindResult{}, err
	}
	authCount, err := s.repo.CountPluginAuthorizations(txCtx, actor.UserID, platform)
	if err != nil {
		return unbindResult{}, err
	}
	if account == nil && authCount == 0 {
		if err := s.requireOrphanState(txCtx, actor.UserID, platform); err != nil {
			return unbindResult{}, err
		}
	}
	purged, err := s.purger.PurgePlatformData(txCtx, actor.UserID, platform)
	if err != nil {
		return unbindResult{}, err
	}
	authorizations, err := s.repo.DeletePluginData(txCtx, actor.UserID, platform)
	if err != nil {
		return unbindResult{}, err
	}
	if err := s.repo.DeleteByUserPlatform(txCtx, actor.UserID, platform); err != nil {
		return unbindResult{}, err
	}
	return unbindResult{Account: account, PurgedSubmissions: purged, DeletedAuthorizations: authorizations}, nil
}

// unbindAccount resolves the account row the legacy or platform entry point targets.
func (s *Service) unbindAccount(txCtx context.Context, actor authz.Principal,
	platform string, expectAccountID *string) (*Account, error) {
	if expectAccountID != nil {
		got, err := s.repo.GetByID(txCtx, *expectAccountID)
		if err != nil {
			return nil, err
		}
		if got.UserID != actor.UserID {
			return nil, ErrAccountNotFound
		}
		return &got, nil
	}
	got, err := s.repo.GetByUserPlatform(txCtx, actor.UserID, platform)
	switch {
	case err == nil:
		return &got, nil
	case errors.Is(err, ErrAccountNotFound):
		return nil, nil
	default:
		return nil, err
	}
}

// requireOrphanState allows removing a stray sync_states row even when the account and
// authorizations are already gone; otherwise the platform command answers 404.
func (s *Service) requireOrphanState(txCtx context.Context, userID, platform string) error {
	hasState, err := s.repo.HasSyncState(txCtx, userID, platform)
	if err != nil {
		return err
	}
	if !hasState {
		return ErrPlatformBindingNotFound
	}
	return nil
}

// auditUnbind writes the single post-commit audit row for both entry points.
func (s *Service) auditUnbind(ctx context.Context, actor authz.Principal, platform string, result unbindResult) {
	detail := map[string]any{
		"platform":                      platform,
		"deleted_submissions":           result.PurgedSubmissions,
		"deleted_plugin_authorizations": result.DeletedAuthorizations,
		"deleted_account":               result.Account != nil,
	}
	targetType, targetID := "oj_platform_binding", actor.UserID
	if result.Account != nil {
		targetType, targetID = "oj_account", result.Account.ID
		detail["handle"] = result.Account.Username
	}
	writeAudit(ctx, s.logger, s.audit, actor, "oj.binding.unbind", targetType, targetID, detail)
}
