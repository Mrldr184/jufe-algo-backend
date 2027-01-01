package app

// 插件同步会话用例（W3d 切片 B；《数据从哪里来》）。
//
// Create：设备 token -> 授权行 -> 同 auth+platform 的忙/2 分钟无进展替换 -> 幂等会话；
// SubmitPage 在 plugin_sync_page.go；本文件只做 start/status/expire。

import (
	"context"
	"errors"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/tx"
)

// PluginSyncService owns the plugin sync session/runs/pages state machine.
type PluginSyncService struct {
	store  PluginSyncStore
	auth   PluginSyncAuthLookup
	ingest PluginSyncPageIngest
	tx     tx.Runner
	clock  clock.Clock
	ids    ids.Source
}

// NewPluginSyncService builds the service from narrow ports.
func NewPluginSyncService(store PluginSyncStore, auth PluginSyncAuthLookup, ingest PluginSyncPageIngest,
	tx tx.Runner, clock clock.Clock, ids ids.Source) *PluginSyncService {
	return &PluginSyncService{store: store, auth: auth, ingest: ingest, tx: tx, clock: clock, ids: ids}
}

// Create starts or resumes a sync session. Created=false means the same
// (authorization_id, request_id_hash) was replayed: an ACTIVE, unexpired session
// has its token rotated and TTL extended; a terminal or expired session is only
// reported with its status (expired ACTIVE projects to TERMINATED) and an empty
// token, without rotating credentials, renewing the TTL or inserting a run.
func (s *PluginSyncService) Create(ctx context.Context, in CreatePluginSyncSessionInput) (PluginSyncSessionGrant, error) {
	auth, platform, requestIDHash, err := s.validateCreate(ctx, in)
	if err != nil {
		return PluginSyncSessionGrant{}, err
	}
	generation, err := s.bindingGeneration(ctx, auth.UserID, platform)
	if err != nil {
		return PluginSyncSessionGrant{}, err
	}
	account := strings.TrimSpace(in.Account)
	var grant PluginSyncSessionGrant
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if err := s.recordAccount(txCtx, auth, account); err != nil {
			return err
		}
		return s.createSession(txCtx, auth, platform, requestIDHash, in, generation, &grant)
	})
	if err != nil {
		return PluginSyncSessionGrant{}, err
	}
	return grant, nil
}

func (s *PluginSyncService) validateCreate(ctx context.Context, in CreatePluginSyncSessionInput) (PluginAuthorization, string, string, error) {
	token := strings.TrimSpace(in.Token)
	if token == "" {
		return PluginAuthorization{}, "", "", ErrPluginSyncAuthorizationInvalid
	}
	auth, err := s.auth.ByTokenHash(ctx, domain.HashSecret(token))
	if err != nil {
		if errors.Is(err, ErrPluginTokenInvalid) {
			return PluginAuthorization{}, "", "", ErrPluginSyncAuthorizationInvalid
		}
		return PluginAuthorization{}, "", "", err
	}
	platform := strings.ToUpper(strings.TrimSpace(in.Platform))
	if err := domain.ValidatePluginPlatform(platform); err != nil {
		return PluginAuthorization{}, "", "", err
	}
	if !auth.Syncable(s.clock.Now()) || auth.Platform != platform {
		return PluginAuthorization{}, "", "", ErrPluginSyncAuthorizationInvalid
	}
	requestID := strings.TrimSpace(in.RequestID)
	if len(requestID) < 8 || len(requestID) > 64 {
		return PluginAuthorization{}, "", "", problem.ErrInvalid("request_id 长度必须是 8..64。")
	}
	if err := domain.ValidatePerPage(platform, in.PerPage); err != nil {
		return PluginAuthorization{}, "", "", err
	}
	if in.RemoteCount < 0 || in.RemoteCount > domain.PluginSyncMaxRemoteCount {
		return PluginAuthorization{}, "", "", problem.ErrInvalid("remote_count 超出范围。")
	}
	if _, err := domain.NormalizePluginAccount(platform, in.Account); err != nil {
		return PluginAuthorization{}, "", "", err
	}
	if err := s.auth.Touch(ctx, auth.ID); err != nil {
		return PluginAuthorization{}, "", "", err
	}
	return auth, platform, domain.HashSecret(requestID), nil
}

func (s *PluginSyncService) bindingGeneration(ctx context.Context, userID, platform string) (int, error) {
	version, found, err := s.store.BindingVersion(ctx, userID, platform)
	if err != nil {
		return 0, err
	}
	if !found || version < 1 {
		return 1, nil
	}
	return version, nil
}

func (s *PluginSyncService) createSession(ctx context.Context, auth PluginAuthorization, platform, requestIDHash string,
	in CreatePluginSyncSessionInput, generation int, grant *PluginSyncSessionGrant) error {
	existing, err := s.store.GetSessionByAuthorizationAndRequestIDHash(ctx, auth.ID, requestIDHash)
	if err == nil {
		return s.replaySession(ctx, existing, platform, grant)
	}
	if !errors.Is(err, ErrPluginSyncSessionNotFound) {
		return err
	}
	active, err := s.store.GetActiveSession(ctx, auth.ID, platform)
	if err == nil {
		if s.isBusy(active) {
			return ErrPluginSyncSessionBusy
		}
		if err := s.terminateAbandoned(ctx, active); err != nil {
			return err
		}
	} else if !errors.Is(err, ErrPluginSyncSessionNotFound) {
		return err
	}
	session, token, err := s.newSession(auth, platform, requestIDHash, in, generation)
	if err != nil {
		return err
	}
	created, ok, err := s.store.InsertSession(ctx, session)
	if err != nil {
		return err
	}
	if !ok {
		existing, err := s.store.GetSessionByAuthorizationAndRequestIDHash(ctx, auth.ID, requestIDHash)
		if err != nil {
			return err
		}
		return s.replaySession(ctx, existing, platform, grant)
	}
	if _, _, err := s.store.InsertRun(ctx, runFromSession(created, auth.ClientVersion)); err != nil {
		return err
	}
	*grant = PluginSyncSessionGrant{
		Session: created, Token: token, Created: true, Limits: domain.LimitsFor(platform),
		PageDelaySeconds: domain.PluginPageDelaySeconds,
	}
	return nil
}

func (s *PluginSyncService) newSession(auth PluginAuthorization, platform, requestIDHash string,
	in CreatePluginSyncSessionInput, generation int) (PluginSyncSession, string, error) {
	id, err := s.ids.New()
	if err != nil {
		return PluginSyncSession{}, "", err
	}
	token, err := domain.NewPluginSyncToken()
	if err != nil {
		return PluginSyncSession{}, "", err
	}
	hash := domain.HashSecret(token)
	return PluginSyncSession{
		ID: id.String(), AuthorizationID: auth.ID, UserID: auth.UserID, Platform: platform,
		TokenHash: &hash, RequestIDHash: requestIDHash, Generation: generation,
		Status: domain.PluginSyncSessionActive, ExpectedPage: 1, PerPage: in.PerPage,
		RemoteCount: in.RemoteCount, ExpiresAt: s.clock.Now().Add(domain.PluginSessionTTL),
	}, token, nil
}

func (s *PluginSyncService) replaySession(ctx context.Context, session PluginSyncSession, platform string,
	grant *PluginSyncSessionGrant) error {
	now := s.clock.Now()
	if session.Status != domain.PluginSyncSessionActive || !session.ExpiresAt.After(now) {
		return terminalPluginSyncGrant(session, platform, grant)
	}
	token, err := domain.NewPluginSyncToken()
	if err != nil {
		return err
	}
	updated, err := s.store.UpdateSessionToken(ctx, session.ID, domain.HashSecret(token),
		now.Add(domain.PluginSessionTTL))
	if errors.Is(err, ErrPluginSyncSessionNotActive) {
		current, readErr := s.store.GetSessionByID(ctx, session.ID)
		if readErr != nil {
			return readErr
		}
		return terminalPluginSyncGrant(current, platform, grant)
	}
	if err != nil {
		return err
	}
	if updated.Status != domain.PluginSyncSessionActive || !updated.ExpiresAt.After(s.clock.Now()) {
		return terminalPluginSyncGrant(updated, platform, grant)
	}
	if _, _, err := s.store.InsertRun(ctx, runFromSession(updated, nil)); err != nil {
		return err
	}
	*grant = PluginSyncSessionGrant{
		Session: updated, Token: token, Created: false, Limits: domain.LimitsFor(platform),
		PageDelaySeconds: domain.PluginPageDelaySeconds,
	}
	return nil
}

// terminalPluginSyncGrant reports a session that cannot be resumed: no token is
// minted or leaked, and the stored row is left untouched. An ACTIVE row that
// reached this path is expired (or lost the guarded rotation race), so it is
// exposed as TERMINATED without mutating the row.
func terminalPluginSyncGrant(session PluginSyncSession, platform string, grant *PluginSyncSessionGrant) error {
	view := session
	if view.Status == domain.PluginSyncSessionActive {
		view.Status = domain.PluginSyncSessionTerminated
	}
	*grant = PluginSyncSessionGrant{
		Session: view, Token: "", Created: false, Limits: domain.LimitsFor(platform),
		PageDelaySeconds: domain.PluginPageDelaySeconds,
	}
	return nil
}

func (s *PluginSyncService) isBusy(session PluginSyncSession) bool {
	last := session.CreatedAt
	if session.LastProgressAt != nil {
		last = *session.LastProgressAt
	}
	return s.clock.Now().Sub(last) < domain.PluginSyncAbandonedGrace
}

func (s *PluginSyncService) terminateAbandoned(ctx context.Context, session PluginSyncSession) error {
	if _, ok, err := s.store.FinishSession(ctx, session.ID, domain.PluginSyncSessionTerminated); err != nil {
		return err
	} else if !ok {
		return nil
	}
	run, err := s.store.GetRunByID(ctx, session.ID)
	if errors.Is(err, ErrPluginSyncRunNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if run.Status != domain.PluginSyncRunRunning {
		return nil
	}
	return s.finishRunTerminated(ctx, run, pluginSyncReasonAbandoned)
}

// pluginSyncReasonAbandoned is the completion_reason for a superseded session.
const pluginSyncReasonAbandoned = "abandoned"

// finishRunTerminated moves one RUNNING audit row to TERMINATED (CAS; already terminal
// is a no-op, which is what makes the periodic sweep idempotent).
func (s *PluginSyncService) finishRunTerminated(ctx context.Context, run PluginSyncRun, reason string) error {
	_, _, err := s.store.FinishRun(ctx, PluginSyncRunFinish{
		ID: run.ID, Status: domain.PluginSyncRunTerminated,
		RemoteCount: run.RemoteCount, FetchedCount: run.FetchedCount, CompletionReason: &reason,
	})
	return err
}

func runFromSession(session PluginSyncSession, clientVersion *string) PluginSyncRun {
	return PluginSyncRun{
		ID: session.ID, AuthorizationID: session.AuthorizationID, UserID: session.UserID,
		Platform: session.Platform, Status: domain.PluginSyncRunRunning,
		ClientVersion: clientVersion, RemoteCount: session.RemoteCount,
	}
}

func (s *PluginSyncService) authorizeSession(ctx context.Context, token, sessionID string, requireActive bool) (PluginSyncSession, error) {
	if strings.TrimSpace(token) == "" || strings.TrimSpace(sessionID) == "" {
		return PluginSyncSession{}, ErrPluginSyncSessionInvalid
	}
	session, err := s.store.GetSessionByTokenHash(ctx, domain.HashSecret(token))
	if err != nil {
		if errors.Is(err, ErrPluginSyncSessionNotFound) {
			return PluginSyncSession{}, ErrPluginSyncSessionInvalid
		}
		return PluginSyncSession{}, err
	}
	if session.ID != sessionID {
		return PluginSyncSession{}, ErrPluginSyncSessionNotFound
	}
	now := s.clock.Now()
	if !session.ExpiresAt.After(now) {
		return PluginSyncSession{}, ErrPluginSyncSessionInvalid
	}
	if requireActive && session.Status != domain.PluginSyncSessionActive {
		return PluginSyncSession{}, ErrPluginSyncSessionInvalid
	}
	// A session token is only as live as the authorization that minted it: revoking or
	// expiring the authorization must fail closed even before the 30-minute TTL sweep.
	auth, err := s.auth.GetByID(ctx, session.AuthorizationID)
	if err != nil {
		if errors.Is(err, ErrPluginAuthorizationNotFound) {
			return PluginSyncSession{}, ErrPluginSyncSessionInvalid
		}
		return PluginSyncSession{}, err
	}
	if !auth.Syncable(now) {
		return PluginSyncSession{}, ErrPluginSyncSessionInvalid
	}
	return session, nil
}

// GetStatus returns the idempotent status projection (completed sessions readable).
func (s *PluginSyncService) GetStatus(ctx context.Context, sessionID, token string) (PluginSyncStatus, error) {
	session, err := s.authorizeSession(ctx, token, sessionID, false)
	if err != nil {
		return PluginSyncStatus{}, err
	}
	counts, err := s.store.CountPagesAndRecords(ctx, session.ID)
	if err != nil {
		return PluginSyncStatus{}, err
	}
	lastError, err := s.lastError(ctx, session.ID)
	if err != nil {
		return PluginSyncStatus{}, err
	}
	return PluginSyncStatus{
		SessionID: session.ID, Platform: session.Platform, Status: session.Status,
		PagesReceived: counts.Pages, RecordsReceived: counts.Records,
		ExpectedPage: session.ExpectedPage, Completed: session.Status == domain.PluginSyncSessionDone,
		Checkpoint: optionalString(session.Checkpoint), ExpiresAt: session.ExpiresAt, LastError: lastError,
	}, nil
}

func (s *PluginSyncService) lastError(ctx context.Context, runID string) (*string, error) {
	run, err := s.store.GetRunByID(ctx, runID)
	if errors.Is(err, ErrPluginSyncRunNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if run.Status == domain.PluginSyncRunFailed || run.Status == domain.PluginSyncRunTerminated {
		return run.CompletionReason, nil
	}
	return nil, nil
}

// pluginSyncExpireBatch bounds one run-cleanup page; the sweep loops until drained.
const pluginSyncExpireBatch = 500

// ExpireSessions terminates ACTIVE sessions whose TTL passed at now and closes the
// audit rows those sessions left RUNNING (《数据从哪里来》: 30 分钟会话 TTL；运行行保留 30 天，
// 但不允许悬挂在 RUNNING —— 否则 status API 的 last_error 与清理口径都会失真).
//
// The sweep is idempotent and self-healing: sessions are selected by TTL, runs by
// state (RUNNING + expired/terminated session), so a round that fails between the two
// steps is repaired by the next periodic run. Nothing is deleted.
func (s *PluginSyncService) ExpireSessions(ctx context.Context, now time.Time) (int, error) {
	if now.IsZero() {
		now = s.clock.Now()
	}
	expired, err := s.store.ExpireSessions(ctx, now)
	if err != nil {
		return 0, err
	}
	if err := s.closeExpiredRuns(ctx, now); err != nil {
		return len(expired), err
	}
	return len(expired), nil
}

// closeExpiredRuns drains the RUNNING audit rows of expired/terminated sessions.
func (s *PluginSyncService) closeExpiredRuns(ctx context.Context, now time.Time) error {
	for round := 0; round < 10; round++ {
		runs, err := s.store.ListExpiredSessionRuns(ctx, now, pluginSyncExpireBatch)
		if err != nil {
			return err
		}
		for _, run := range runs {
			if err := s.finishRunTerminated(ctx, run, domain.PluginSyncTerminationExpired); err != nil {
				return err
			}
		}
		if len(runs) < pluginSyncExpireBatch {
			return nil
		}
	}
	return nil
}
