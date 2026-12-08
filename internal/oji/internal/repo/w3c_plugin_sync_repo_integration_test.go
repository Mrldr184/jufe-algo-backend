//go:build integration

package repo_test

// W3 独立测试（第二段）· 插件同步仓储的真 PG 语义（07 §3.5；08 §2.9）。
//
// 覆盖 app 层 fake 测不到的两件事：
//   · InsertSession 的 (authorization_id, request_id_hash) 幂等：第二次插入回 false，
//     且不得覆盖既有 token_hash/进度（start 重放必须在应用层回读同一行）；
//   · ExpireSessions 只终止 ACTIVE 且 expires_at<=now() 的会话，不碰未过期/终态。
//
// 复用同包 sync_jobs_integration_test.go 的 integrationPool/testLogger（只新增文件）。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
)

func w3cSHA256(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// seedAuthorization 写一条 ACTIVE 插件授权并返回 id。
func seedAuthorization(t *testing.T, pool *pgxpool.Pool, userID, platform, token string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := pool.Exec(context.Background(),
		"INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, token_hash, scope, expires_at) "+
			"VALUES ($1, $2, $3, 'ACTIVE', $4, 'oj.sync', now() + interval '90 days')",
		uuid.MustParse(id), uuid.MustParse(userID), platform, w3cSHA256(token)); err != nil {
		t.Fatalf("seed authorization: %v", err)
	}
	return id
}

func w3cStringPtr(value string) *string { return &value }

// TestW3CIntegrationInsertSessionIsIdempotent（08 §2.9-1；07 uq_plugin_sync_sessions_authorization_request）
//
// 同一 authorization+request_id_hash 的第二次 InsertSession 必须 inserted=false 且不覆盖
// 既有 token_hash/expected_page；否则 start 重放会换掉进行中会话的凭证或进度。
func TestW3CIntegrationInsertSessionIsIdempotent(t *testing.T) {
	pool, _ := integrationPool(t)
	ctx := context.Background()
	userID := uuid.NewString()
	authID := seedAuthorization(t, pool, userID, "LUOGU", "device-token-repo")
	store := repo.NewPluginSyncRepo(pool)

	first := app.PluginSyncSession{
		ID: uuid.NewString(), AuthorizationID: authID, UserID: userID, Platform: "LUOGU",
		TokenHash: w3cStringPtr(w3cSHA256("session-token-1")), RequestIDHash: "request-hash-1",
		Generation: 1, Status: "ACTIVE", ExpectedPage: 1, PerPage: 20, RemoteCount: 10,
		ExpiresAt: time.Now().Add(30 * time.Minute),
	}
	created, ok, err := store.InsertSession(ctx, first)
	if err != nil || !ok {
		t.Fatalf("首次 InsertSession = (%+v, %v, %v)，want inserted", created, ok, err)
	}
	if created.ExpectedPage != 1 || created.TokenHash == nil || *created.TokenHash != *first.TokenHash {
		t.Fatalf("首次插入行 = %+v，want expected_page=1 且保存 token hash", created)
	}

	// 同唯一键的第二次插入（模拟并发 start 的输家）：不得覆盖第一行。
	second := first
	second.ID = uuid.NewString()
	second.TokenHash = w3cStringPtr(w3cSHA256("session-token-2"))
	second.ExpectedPage = 7
	second.RemoteCount = 999
	inserted, ok, err := store.InsertSession(ctx, second)
	if err != nil {
		t.Fatalf("第二次 InsertSession: %v", err)
	}
	if ok || inserted.ID != "" {
		t.Fatalf("第二次 InsertSession = (%+v, %v)，want inserted=false", inserted, ok)
	}
	loaded, err := store.GetSessionByAuthorizationAndRequestIDHash(ctx, authID, "request-hash-1")
	if err != nil {
		t.Fatalf("回读会话: %v", err)
	}
	if loaded.ID != first.ID || loaded.ExpectedPage != 1 || loaded.RemoteCount != 10 {
		t.Fatalf("幂等插入覆盖了既有进度: %+v，want id=%s expected_page=1 remote_count=10", loaded, first.ID)
	}
	if loaded.TokenHash == nil || *loaded.TokenHash != *first.TokenHash {
		t.Fatalf("幂等插入覆盖了 token_hash: %+v", loaded.TokenHash)
	}
}

// TestW3CIntegrationExpireSessionsOnlyExpiresActivePast（08 §2.9-1：30min TTL 清理）
//
// 过期清理只把 ACTIVE 且 expires_at<=now() 的会话改成 TERMINATED；未过期 ACTIVE 与
// 已是 DONE 的行不能被动。删掉 expires_at 条件会让未过期会话被误杀，此例变红。
func TestW3CIntegrationExpireSessionsOnlyExpiresActivePast(t *testing.T) {
	pool, _ := integrationPool(t)
	ctx := context.Background()
	userID := uuid.NewString()
	authID := seedAuthorization(t, pool, userID, "QOJ", "device-token-expire")
	store := repo.NewPluginSyncRepo(pool)
	uid := uuid.MustParse(userID)

	insert := func(status string, expiresAt time.Time) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := pool.Exec(ctx,
			"INSERT INTO oj.plugin_sync_sessions (id, authorization_id, user_id, platform, request_id_hash, "+
				"generation, status, expected_page, per_page, remote_count, expires_at) "+
				"VALUES ($1, $2, $3, 'QOJ', $4, 1, $5, 1, 100, 0, $6)",
			uuid.MustParse(id), uuid.MustParse(authID), uid, "hash-"+id, status, expiresAt); err != nil {
			t.Fatalf("insert session: %v", err)
		}
		return id
	}
	expiredActive := insert("ACTIVE", time.Now().Add(-time.Minute))
	futureActive := insert("ACTIVE", time.Now().Add(10*time.Minute))
	expiredDone := insert("DONE", time.Now().Add(-time.Minute))

	expired, err := store.ExpireSessions(ctx, time.Now())
	if err != nil {
		t.Fatalf("ExpireSessions: %v", err)
	}
	if len(expired) != 1 || expired[0].ID != expiredActive {
		t.Fatalf("expired = %+v，want 仅 %s", expired, expiredActive)
	}
	statusOf := func(id string) string {
		t.Helper()
		var status string
		if err := pool.QueryRow(ctx, "SELECT status FROM oj.plugin_sync_sessions WHERE id = $1",
			uuid.MustParse(id)).Scan(&status); err != nil {
			t.Fatalf("read status: %v", err)
		}
		return status
	}
	if got := statusOf(expiredActive); got != "TERMINATED" {
		t.Fatalf("过期 ACTIVE = %s，want TERMINATED", got)
	}
	if got := statusOf(futureActive); got != "ACTIVE" {
		t.Fatalf("未过期 ACTIVE = %s，want ACTIVE", got)
	}
	if got := statusOf(expiredDone); got != "DONE" {
		t.Fatalf("过期 DONE = %s，want DONE（清理不得改写终态）", got)
	}
}
