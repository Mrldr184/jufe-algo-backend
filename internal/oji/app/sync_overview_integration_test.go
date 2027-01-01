//go:build integration

package app_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

type overviewTestCounter map[string]int64

func (c overviewTestCounter) PlatformSubmissionCounts(context.Context, string) (map[string]int64, error) {
	return map[string]int64(c), nil
}

// TestIntegrationSyncOverviewFromRealRows: bulk SQL repository 投影出与 domain 相同的行/动作。
func TestIntegrationSyncOverviewFromRealRows(t *testing.T) {
	env := w3bOpen(t)
	now, uid := w3bT0, uuid.MustParse(w3bUserA)
	w3bExec(t, env, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, 'CODEFORCES', 'ov_cf', 1, $3)`, uuid.New(), uid, now.Add(-72*time.Hour))
	w3bExec(t, env, `INSERT INTO oj.sync_states (user_id, platform, mode, status, pending_full_sync, last_success_at)
		VALUES ($1, 'CODEFORCES', 'SERVER', 'IDLE', true, $2)`, uid, now.Add(-time.Hour))
	luoguAuth := uuid.New()
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, created_at, account)
		VALUES ($1, $2, 'LUOGU', 'ACTIVE', 'oj.sync', $3, $4, '123456')`,
		luoguAuth, uid, now.Add(24*time.Hour), now.Add(-48*time.Hour))
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_runs
		(id, authorization_id, user_id, platform, status, completion_reason, started_at, finished_at)
		VALUES ($1, $2, $3, 'LUOGU', 'SUCCEEDED', 'remote_end', $4, $5)`,
		uuid.New(), luoguAuth, uid, now.Add(-90*time.Minute), now.Add(-time.Hour))
	w3bExec(t, env, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, 'ATCODER', 'ov_at', 1, $3)`, uuid.New(), uid, now.Add(-72*time.Hour))
	w3bExec(t, env, `INSERT INTO oj.sync_states (user_id, platform, mode, status)
		VALUES ($1, 'ATCODER', 'PLUGIN', 'IDLE')`, uid)
	qojAuth, qojSession := uuid.New(), uuid.New()
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, revoked_at, created_at)
		VALUES ($1, $2, 'QOJ', 'REVOKED', 'oj.sync', $3, $4, $5)`,
		qojAuth, uid, now.Add(24*time.Hour), now.Add(-time.Hour), now.Add(-48*time.Hour))
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_sessions
		(id, authorization_id, user_id, platform, token_hash, request_id_hash, status, expected_page, per_page, expires_at)
		VALUES ($1, $2, $3, 'QOJ', $4, $5, 'ACTIVE', 1, 100, $6)`,
		qojSession, qojAuth, uid, domain.HashSecret("ov-session-token"), "ov-request-"+qojSession.String(), now.Add(30*time.Minute))
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_runs (id, authorization_id, user_id, platform, status, started_at)
		VALUES ($1, $2, $3, 'QOJ', 'RUNNING', $4)`, qojSession, qojAuth, uid, now.Add(-5*time.Minute))

	service := app.NewSyncOverviewService(repo.NewOverviewRepo(env.pool),
		overviewTestCounter{"CODEFORCES": 5, "LUOGU": 2}, env.clock)
	view, err := service.Overview(env.ctx, w3bStudent(w3bUserA))
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if len(view.Items) != 6 || view.BoundCount != 2 || view.TotalCount != 6 {
		t.Fatalf("items/bound/total = %d/%d/%d, want 6/2/6", len(view.Items), view.BoundCount, view.TotalCount)
	}
	wantOrder := []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE"}
	rows := make(map[string]domain.OverviewRow, len(view.Items))
	for index, row := range view.Items {
		if row.Platform != wantOrder[index] {
			t.Fatalf("items[%d] = %s, want %s", index, row.Platform, wantOrder[index])
		}
		rows[row.Platform] = row
	}
	cf := rows["CODEFORCES"]
	if !cf.Bound || cf.BindingState != "BOUND" || cf.Sync.Status != "SUCCEEDED" ||
		cf.Sync.LastSuccessAt == nil || !cf.Sync.LastSuccessAt.Equal(now.Add(-time.Hour)) ||
		!cf.Sync.PendingFullSync || cf.SubmissionCount != 5 || cf.Account == nil || cf.Account.Username != "ov_cf" ||
		cf.PublicAccount == nil || *cf.PublicAccount != "ov_cf" {
		t.Fatalf("CODEFORCES row = %+v", cf)
	}
	luogu := rows["LUOGU"]
	if !luogu.Bound || luogu.BindingState != "BOUND" || luogu.Account != nil || luogu.Authorization == nil ||
		luogu.PublicAccount == nil || *luogu.PublicAccount != "123456" ||
		luogu.Sync.Status != "SUCCEEDED" || luogu.Sync.LastSuccessAt == nil ||
		!luogu.Sync.LastSuccessAt.Equal(now.Add(-time.Hour)) || luogu.SubmissionCount != 2 {
		t.Fatalf("LUOGU row = %+v", luogu)
	}
	atcoder := rows["ATCODER"]
	if atcoder.Bound || atcoder.BindingState != "LEGACY_ACCOUNT" || atcoder.Account == nil ||
		atcoder.Authorization != nil || atcoder.PublicAccount != nil {
		t.Fatalf("ATCODER row = %+v", atcoder)
	}
	qoj := rows["QOJ"]
	if qoj.Bound || qoj.BindingState != "AUTH_REVOKED" || qoj.Sync.Status != "FAILED" ||
		qoj.FailureCode == nil || *qoj.FailureCode != "revoked" {
		t.Fatalf("QOJ row = %+v", qoj)
	}
	if rows["NOWCODER"].BindingState != "UNBOUND" || rows["LEETCODE"].BindingState != "UNBOUND" {
		t.Fatalf("unbound rows = %+v/%+v", rows["NOWCODER"], rows["LEETCODE"])
	}
	accounts := repo.NewAccountRepoWithClock(func(ctx context.Context) ojirepodb.DBTX {
		return env.database.Querier(ctx)
	}, clock.NewFixed(now))
	bound, err := accounts.ListBoundPlatforms(env.ctx, w3bUserA)
	if err != nil || !slices.Equal(bound, []string{"CODEFORCES", "LUOGU"}) {
		t.Fatalf("ListBoundPlatforms = %v err=%v, want [CODEFORCES LUOGU]", bound, err)
	}
}

func TestIntegrationUnbindPlatformPurePluginAndServer(t *testing.T) {
	env := w3bOpen(t)
	service := w3uService(t, env, &w3uPurger{pool: env.pool})
	actorA := w3bStudent(w3bUserA)
	w3uSeedPlugin(t, env, w3bUserA, "LUOGU")
	w3uSeedOJD(t, env, w3bUserA, "LUOGU", w3uSeedContest(t, env, "LUOGU"))
	w3uSeedPlugin(t, env, w3bUserA, "QOJ")
	if err := service.UnbindPlatform(env.ctx, actorA, "LUOGU"); err != nil {
		t.Fatalf("UnbindPlatform(pure plugin): %v", err)
	}
	w3uWantCounts(t, "ojdata", w3bUserA, "LUOGU", w3uOJDCounts(t, env, w3bUserA, "LUOGU"), 0)
	w3uWantCounts(t, "plugin", w3bUserA, "LUOGU", w3uPluginCounts(t, env, w3bUserA, "LUOGU"), 0)
	w3uWantCounts(t, "untouched QOJ plugin", w3bUserA, "QOJ", w3uPluginCounts(t, env, w3bUserA, "QOJ"), 1)
	if err := service.UnbindPlatform(env.ctx, actorA, "LUOGU"); !errors.Is(err, app.ErrPlatformBindingNotFound) {
		t.Fatalf("second UnbindPlatform error = %v, want ErrPlatformBindingNotFound", err)
	}
	if payload := problem.FromError(app.ErrPlatformBindingNotFound); payload.Status != 404 {
		t.Fatalf("404 mapping = %+v", payload)
	}

	cf := w3bCreate(t, env, actorA, "CODEFORCES", "ov_unbind_cf")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", w3uSeedContest(t, env, "CODEFORCES"))
	if err := service.UnbindPlatform(env.ctx, actorA, "CODEFORCES"); err != nil {
		t.Fatalf("UnbindPlatform(server): %v", err)
	}
	if w3bCountAccount(t, env, w3bUserA, "CODEFORCES") != 0 || w3bCountState(t, env, w3bUserA, "CODEFORCES") != 0 {
		t.Fatalf("CODEFORCES account/state not cleared (id %s)", cf.Account.ID)
	}
	w3uWantCounts(t, "server ojdata", w3bUserA, "CODEFORCES", w3uOJDCounts(t, env, w3bUserA, "CODEFORCES"), 0)
}

// TestIntegrationRevokeClosesInFlightSessionAndRun: 撤销原子关闭会话与运行并让旧 token fail-closed。
func TestIntegrationRevokeClosesInFlightSessionAndRun(t *testing.T) {
	env := w3bOpen(t)
	uid, authID, sessionID, now := uuid.MustParse(w3bUserA), uuid.New(), uuid.New(), w3bT0
	const token = "ov-revoke-session-token"
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, created_at)
		VALUES ($1, $2, 'LUOGU', 'ACTIVE', 'oj.sync', $3, $4)`, authID, uid, now.Add(24*time.Hour), now.Add(-time.Hour))
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_sessions
		(id, authorization_id, user_id, platform, token_hash, request_id_hash, status, expected_page, per_page, expires_at)
		VALUES ($1, $2, $3, 'LUOGU', $4, $5, 'ACTIVE', 1, 20, $6)`,
		sessionID, authID, uid, domain.HashSecret(token), "ov-revoke-"+sessionID.String(), now.Add(30*time.Minute))
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_runs (id, authorization_id, user_id, platform, status, remote_count)
		VALUES ($1, $2, $3, 'LUOGU', 'RUNNING', 100)`, sessionID, authID, uid)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	authSvc := app.NewPluginAuthService(repo.NewPluginRepo(env.pool), env.database, env.clock, &w3bIDs{}, &recordingAuditWriter{}, logger)
	if err := authSvc.Revoke(env.ctx, w3bStudent(w3bUserA), authID.String()); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	var status, sessionStatus, runStatus, reason string
	var revokedAt, finishedAt *time.Time
	if err := env.pool.QueryRow(env.ctx, `SELECT status, revoked_at FROM oj.plugin_authorizations WHERE id = $1`, authID).Scan(&status, &revokedAt); err != nil {
		t.Fatalf("read authorization: %v", err)
	}
	if err := env.pool.QueryRow(env.ctx, `SELECT status FROM oj.plugin_sync_sessions WHERE id = $1`, sessionID).Scan(&sessionStatus); err != nil {
		t.Fatalf("read session: %v", err)
	}
	if err := env.pool.QueryRow(env.ctx, `SELECT status, completion_reason, finished_at FROM oj.plugin_sync_runs WHERE id = $1`, sessionID).Scan(&runStatus, &reason, &finishedAt); err != nil {
		t.Fatalf("read run: %v", err)
	}
	if status != "REVOKED" || revokedAt == nil || sessionStatus != domain.PluginSyncSessionTerminated ||
		runStatus != domain.PluginSyncRunTerminated || reason != "revoked" || finishedAt == nil {
		t.Fatalf("after revoke = %s/%v %s %s/%s/%v", status, revokedAt, sessionStatus, runStatus, reason, finishedAt)
	}
	firstRevoked := *revokedAt
	if err := authSvc.Revoke(env.ctx, w3bStudent(w3bUserA), authID.String()); err != nil {
		t.Fatalf("idempotent Revoke: %v", err)
	}
	if err := env.pool.QueryRow(env.ctx, `SELECT revoked_at FROM oj.plugin_authorizations WHERE id = $1`, authID).Scan(&revokedAt); err != nil ||
		revokedAt == nil || !revokedAt.Equal(firstRevoked) {
		t.Fatalf("revoked_at changed on replay: %v -> %v (err=%v)", firstRevoked, revokedAt, err)
	}
	syncRepo := repo.NewPluginSyncRepo(env.pool)
	syncSvc := app.NewPluginSyncService(syncRepo, syncRepo, nil, env.database, env.clock, &w3bIDs{})
	_, err := syncSvc.SubmitPage(env.ctx, app.SubmitPluginSyncPageInput{
		SessionID: sessionID.String(), Token: token, Page: 1,
		Digest: domain.PluginSyncPageDigest(nil), HasNext: true,
	})
	if !errors.Is(err, app.ErrPluginSyncSessionInvalid) {
		t.Fatalf("SubmitPage after revoke error = %v, want ErrPluginSyncSessionInvalid", err)
	}
	if _, err := syncSvc.GetStatus(env.ctx, sessionID.String(), token); !errors.Is(err, app.ErrPluginSyncSessionInvalid) {
		t.Fatalf("GetStatus after revoke error = %v, want ErrPluginSyncSessionInvalid", err)
	}
}

// TestIntegrationSyncOverviewStaleRunOwnerDoesNotLookRunning locks F-3 through real SQL.
func TestIntegrationSyncOverviewStaleRunOwnerDoesNotLookRunning(t *testing.T) {
	env := w3bOpen(t)
	now, uid := w3bT0, uuid.MustParse(w3bUserA)
	oldAuth, newAuth, sessionID := uuid.New(), uuid.New(), uuid.New()
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations
		(id, user_id, platform, status, scope, expires_at, revoked_at, created_at)
		VALUES ($1, $2, 'LUOGU', 'REVOKED', 'oj.sync', $3, $4, $5)`,
		oldAuth, uid, now.Add(24*time.Hour), now.Add(-time.Hour), now.Add(-72*time.Hour))
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations
		(id, user_id, platform, status, scope, expires_at, created_at)
		VALUES ($1, $2, 'LUOGU', 'ACTIVE', 'oj.sync', $3, $4)`,
		newAuth, uid, now.Add(24*time.Hour), now.Add(-time.Hour))
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_sessions
		(id, authorization_id, user_id, platform, token_hash, request_id_hash, status, expected_page, per_page, expires_at)
		VALUES ($1, $2, $3, 'LUOGU', $4, $5, 'ACTIVE', 1, 20, $6)`,
		sessionID, oldAuth, uid, domain.HashSecret("stale-owner-token"), "stale-owner-"+sessionID.String(), now.Add(30*time.Minute))
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_runs (id, authorization_id, user_id, platform, status, started_at)
		VALUES ($1, $2, $3, 'LUOGU', 'RUNNING', $4)`, sessionID, oldAuth, uid, now.Add(-2*time.Minute))
	service := app.NewSyncOverviewService(repo.NewOverviewRepo(env.pool), overviewTestCounter{}, env.clock)
	view, err := service.Overview(env.ctx, w3bStudent(w3bUserA))
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	luogu := view.Items[3]
	if luogu.Platform != "LUOGU" || !luogu.Bound || luogu.BindingState != "BOUND" ||
		luogu.Authorization == nil || luogu.Authorization.ID != newAuth.String() ||
		luogu.Sync.Status != "FAILED" || luogu.FailureCode == nil || *luogu.FailureCode != "revoked" {
		t.Fatalf("LUOGU row = %+v, want BOUND by newAuth and FAILED/revoked", luogu)
	}
}
