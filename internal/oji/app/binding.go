package app

// Binding use cases: create / list / rebind / sync-state (08 §2.6).
//
// The rebind follows the spec's data semantics: version bumps, and for platforms the
// server can scrape the sync state is flagged for a full resync. A fresh server-scraped
// binding does the same and enqueues its first full sync (domain.KindBind) in the same
// transaction (W7-R59); plugin-only platforms push their own pages and are not enrolled.

import (
	"context"
	"fmt"
	"strings"

	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// Service is the OJI binding use case.
type Service struct {
	repo     Repo
	tx       TxRunner
	clock    Clock
	ids      IDGenerator
	purger   DataPurger
	bindSync BindSyncEnqueuer
}

// NewService builds the binding service. purger and bindSync may be nil only in unit
// tests that do not exercise the matching side effect; Unbind and Create then fail
// loudly instead of silently skipping the purge or the first full sync.
func NewService(repo Repo, tx TxRunner, clk Clock, ids IDGenerator, purger DataPurger,
	bindSync BindSyncEnqueuer) *Service {
	return &Service{repo: repo, tx: tx, clock: clk, ids: ids, purger: purger, bindSync: bindSync}
}

// Unbind removes one binding (08 §2.6-3): in ONE transaction it purges the OJD
// datasets (submissions / solved / platform stats / daily stats / contest
// participations), deletes the four plugin tables (authorizations / sessions / runs /
// page receipts) and finally the binding with its sync_states row.
//
// Idempotency: a second call finds no binding and answers 404 (ErrAccountNotFound),
// which is also what hides other users' ids (no existence leak).
func (s *Service) Unbind(ctx context.Context, actor authz.Principal, id string) error {
	if err := requireUser(actor); err != nil {
		return err
	}
	account, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if account.UserID != actor.UserID {
		return ErrAccountNotFound
	}
	if s.purger == nil {
		return fmt.Errorf("oji: unbind requires an OJD data purger")
	}
	return s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if err := s.purger.PurgePlatformData(txCtx, account.UserID, account.Platform); err != nil {
			return err
		}
		if err := s.repo.DeletePluginData(txCtx, account.UserID, account.Platform); err != nil {
			return err
		}
		return s.repo.Delete(txCtx, account)
	})
}

// BindingView is one binding with its sync summary.
type BindingView struct {
	Account Account
	State   SyncState
}

// Create binds a platform handle for the caller.
func (s *Service) Create(ctx context.Context, actor authz.Principal, platform, username string) (BindingView, error) {
	if err := requireUser(actor); err != nil {
		return BindingView{}, err
	}
	if actor.Role == authz.RoleTeacher {
		return BindingView{}, ErrTeacherForbidden
	}
	platform = strings.ToUpper(strings.TrimSpace(platform))
	if err := domain.ValidatePlatform(platform); err != nil {
		return BindingView{}, err
	}
	username = strings.TrimSpace(username)
	if err := domain.ValidateUsername(username); err != nil {
		return BindingView{}, err
	}
	if err := s.ensurePlatformFree(ctx, actor.UserID, platform); err != nil {
		return BindingView{}, err
	}
	if err := s.ensureFree(ctx, platform, username, actor.UserID); err != nil {
		return BindingView{}, err
	}
	id, err := s.ids.New()
	if err != nil {
		return BindingView{}, err
	}
	var created Account
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		var inner error
		created, inner = s.repo.Create(txCtx, CreateAccount{
			ID: id.String(), UserID: actor.UserID, Platform: platform,
			Username: username, BoundAt: s.clock.Now(),
		})
		if inner != nil {
			return inner
		}
		if inner = s.repo.EnsureSyncState(txCtx, actor.UserID, platform,
			domain.SyncModeFor(platform)); inner != nil {
			return inner
		}
		return s.enrolFirstSync(txCtx, actor.UserID, platform)
	})
	if err != nil {
		return BindingView{}, err
	}
	state, err := s.repo.GetSyncState(ctx, actor.UserID, platform)
	if err != nil {
		return BindingView{}, err
	}
	return BindingView{Account: created, State: state}, nil
}

// enrolFirstSync flags a fresh server-scraped binding for a full sync and enqueues the
// first BIND job inside the caller's transaction (W7-R59). Plugin-only platforms are
// skipped: the browser plugin pushes their pages, so the server must not enqueue.
//
// (false, nil) from EnqueueBind means an active job already covers this binding; that is
// success, not a failure. Any error rolls the whole Create back.
func (s *Service) enrolFirstSync(ctx context.Context, userID, platform string) error {
	if !domain.ServerSyncEnabled(platform) {
		return nil
	}
	if s.bindSync == nil {
		return fmt.Errorf("oji: binding requires a sync enqueuer")
	}
	if err := s.repo.MarkPendingFullSync(ctx, userID, platform); err != nil {
		return err
	}
	_, err := s.bindSync.EnqueueBind(ctx, userID, platform)
	return err
}

// List returns the caller's bindings with sync summaries.
func (s *Service) List(ctx context.Context, actor authz.Principal) ([]BindingView, error) {
	if err := requireUser(actor); err != nil {
		return nil, err
	}
	accounts, err := s.repo.ListByUser(ctx, actor.UserID)
	if err != nil {
		return nil, err
	}
	views := make([]BindingView, 0, len(accounts))
	for _, account := range accounts {
		state, err := s.repo.GetSyncState(ctx, account.UserID, account.Platform)
		if err != nil {
			return nil, err
		}
		views = append(views, BindingView{Account: account, State: state})
	}
	return views, nil
}

// Rebind changes the handle of one of the caller's bindings.
func (s *Service) Rebind(ctx context.Context, actor authz.Principal, id, username string) (BindingView, error) {
	if err := requireUser(actor); err != nil {
		return BindingView{}, err
	}
	account, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return BindingView{}, err
	}
	if account.UserID != actor.UserID {
		return BindingView{}, ErrAccountNotFound
	}
	username = strings.TrimSpace(username)
	if err := domain.ValidateUsername(username); err != nil {
		return BindingView{}, err
	}
	if err := s.ensureFree(ctx, account.Platform, username, actor.UserID); err != nil {
		return BindingView{}, err
	}
	var updated Account
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		var inner error
		updated, inner = s.repo.UpdateUsername(txCtx, id, username, s.clock.Now())
		if inner != nil {
			return inner
		}
		if domain.ServerSyncEnabled(account.Platform) {
			return s.repo.MarkPendingFullSync(txCtx, account.UserID, account.Platform)
		}
		return nil
	})
	if err != nil {
		return BindingView{}, err
	}
	state, err := s.repo.GetSyncState(ctx, account.UserID, account.Platform)
	if err != nil {
		return BindingView{}, err
	}
	return BindingView{Account: updated, State: state}, nil
}

// SyncState returns the sync summary of one of the caller's bindings.
func (s *Service) SyncState(ctx context.Context, actor authz.Principal, id string) (SyncState, error) {
	if err := requireUser(actor); err != nil {
		return SyncState{}, err
	}
	account, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return SyncState{}, err
	}
	if account.UserID != actor.UserID {
		return SyncState{}, ErrAccountNotFound
	}
	return s.repo.GetSyncState(ctx, account.UserID, account.Platform)
}

// ensurePlatformFree rejects a second binding of the same platform by the caller.
// The unique constraint still guards the concurrent race (its 23505 maps to 409 in the
// repository); this pre-check only turns the serial duplicate into the same answer.
func (s *Service) ensurePlatformFree(ctx context.Context, userID, platform string) error {
	taken, err := s.repo.UserPlatformTaken(ctx, userID, platform)
	if err != nil {
		return err
	}
	if taken {
		return ErrBindingExists
	}
	return nil
}

// ensureFree rejects a handle already bound by another user on that platform.
func (s *Service) ensureFree(ctx context.Context, platform, username, userID string) error {
	taken, err := s.repo.UsernameTaken(ctx, platform, username, userID)
	if err != nil {
		return err
	}
	if taken {
		return ErrUsernameTaken
	}
	return nil
}

// requireUser rejects anonymous callers (the router already enforces a session).
func requireUser(actor authz.Principal) error {
	if actor.UserID == "" {
		return problem.ErrUnauthenticated("请先登录。")
	}
	return nil
}
