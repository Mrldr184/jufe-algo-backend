//go:build integration

package app_test

// 插件同步分页终止态的持久化（真 PostgreSQL）：
// restart 超限（409）与 limits 超限（422）必须先提交 TERMINATED + completion_reason，
// 再返回错误；触发页本身（ingest/回执/进度）仍整体回滚。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/repo"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/problem"
)

// l3PageIngest never runs on termination paths; it fails loudly if it does.
type l3PageIngest struct{}

func (l3PageIngest) IngestPluginPage(context.Context, app.PluginSyncPageIngestInput) (app.PluginSyncPageIngestResult, error) {
	panic("termination path must not ingest")
}

// seedPageSession inserts one ACTIVE session + RUNNING run and returns id/token.
func seedPageSession(t *testing.T, env *w3bEnv, expectedPage int32, remoteCount int64) (string, string) {
	t.Helper()
	userID, authID, sessionID := uuid.New(), uuid.New(), uuid.New()
	token := "l3-session-" + uuid.NewString()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := env.pool.Exec(env.ctx, query, args...); err != nil {
			t.Fatalf("seed SQL failed: %v", err)
		}
	}
	exec(`INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at)
		VALUES ($1, $2, 'LUOGU', 'ACTIVE', 'oj.sync', now() + interval '90 days')`, authID, userID)
	exec(`INSERT INTO oj.plugin_sync_sessions
		(id, authorization_id, user_id, platform, token_hash, request_id_hash, status, expected_page, per_page, remote_count, expires_at, last_progress_at)
		VALUES ($1, $2, $3, 'LUOGU', $4, $5, 'ACTIVE', $6, 20, $7, now() + interval '30 minutes', now())`,
		sessionID, authID, userID, domain.HashSecret(token), "l3-request-"+sessionID.String(), expectedPage, remoteCount)
	exec(`INSERT INTO oj.plugin_sync_runs (id, authorization_id, user_id, platform, status, remote_count)
		VALUES ($1, $2, $3, 'LUOGU', 'RUNNING', $4)`, sessionID, authID, userID, remoteCount)
	return sessionID.String(), token
}

func newL3PageService(t *testing.T, env *w3bEnv) *app.PluginSyncService {
	t.Helper()
	database, err := db.New(env.ctx, db.Config{URL: env.pool.Config().ConnConfig.ConnString()},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(database.Close)
	syncRepo := repo.NewPluginSyncRepo(database.Pool())
	return app.NewPluginSyncService(syncRepo, syncRepo, l3PageIngest{}, database, env.clock, &w3bIDs{})
}

// assertTerminated proves the terminal state survived although SubmitPage returned 4xx.
func assertTerminated(t *testing.T, env *w3bEnv, sessionID, wantReason string, wantPages int) {
	t.Helper()
	var sessionStatus string
	if err := env.pool.QueryRow(env.ctx,
		`SELECT status FROM oj.plugin_sync_sessions WHERE id = $1`,
		uuid.MustParse(sessionID)).Scan(&sessionStatus); err != nil {
		t.Fatalf("read session: %v", err)
	}
	if sessionStatus != domain.PluginSyncSessionTerminated {
		t.Fatalf("session status = %q，want TERMINATED（终止态必须提交，不能被错误回滚）", sessionStatus)
	}

	var runStatus string
	var reason *string
	if err := env.pool.QueryRow(env.ctx,
		`SELECT status, completion_reason FROM oj.plugin_sync_runs WHERE id = $1`,
		uuid.MustParse(sessionID)).Scan(&runStatus, &reason); err != nil {
		t.Fatalf("read run: %v", err)
	}
	if runStatus != domain.PluginSyncRunTerminated {
		t.Fatalf("run status = %q，want TERMINATED", runStatus)
	}
	if reason == nil || *reason != wantReason {
		t.Fatalf("completion_reason = %v，want %q", reason, wantReason)
	}

	var pages int
	if err := env.pool.QueryRow(env.ctx,
		`SELECT count(*) FROM oj.plugin_sync_pages WHERE run_id = $1`,
		uuid.MustParse(sessionID)).Scan(&pages); err != nil {
		t.Fatalf("count pages: %v", err)
	}
	if pages != wantPages {
		t.Fatalf("page receipts = %d，want %d（触发页不得落回执）", pages, wantPages)
	}
}

// TestIntegrationSubmitPageRestartExceededPersists：restart 超过 3 → 409，会话/运行终态落库。
func TestIntegrationSubmitPageRestartExceededPersists(t *testing.T) {
	env := w3bOpen(t)
	sessionID, token := seedPageSession(t, env, 2, 100)
	if _, err := env.pool.Exec(env.ctx,
		`INSERT INTO oj.plugin_sync_pages (run_id, restart, page, digest, records_count)
		 VALUES ($1, 3, 1, 'old-digest', 1)`,
		uuid.MustParse(sessionID)); err != nil {
		t.Fatalf("seed receipt: %v", err)
	}

	service := newL3PageService(t, env)
	_, err := service.SubmitPage(env.ctx, app.SubmitPluginSyncPageInput{
		SessionID: sessionID, Token: token, Page: 1,
		Digest: domain.PluginSyncPageDigest(nil), HasNext: true,
	})
	if !errors.Is(err, app.ErrPluginSyncRestartExceeded) {
		t.Fatalf("SubmitPage error = %v，want ErrPluginSyncRestartExceeded", err)
	}
	if payload := problem.FromError(err); payload.Status != 409 {
		t.Fatalf("restart exceeded maps to %d，want 409", payload.Status)
	}
	assertTerminated(t, env, sessionID, domain.PluginSyncTerminationRestartExceeded, 1)
}

// TestIntegrationSubmitPageLimitExceededPersists：页数超限 → 422，会话/运行终态落库。
func TestIntegrationSubmitPageLimitExceededPersists(t *testing.T) {
	env := w3bOpen(t)
	// 洛谷上限 500 页；expected_page=501 时第 501 页直接越限。
	sessionID, token := seedPageSession(t, env, 501, 100)

	service := newL3PageService(t, env)
	_, err := service.SubmitPage(env.ctx, app.SubmitPluginSyncPageInput{
		SessionID: sessionID, Token: token, Page: 501,
		Digest: domain.PluginSyncPageDigest(nil), HasNext: true,
	})
	if !errors.Is(err, app.ErrPluginSyncLimitExceeded) {
		t.Fatalf("SubmitPage error = %v，want ErrPluginSyncLimitExceeded", err)
	}
	if payload := problem.FromError(err); payload.Status != 422 {
		t.Fatalf("limit exceeded maps to %d，want 422", payload.Status)
	}
	assertTerminated(t, env, sessionID, domain.PluginSyncTerminationPageLimit, 0)
}
