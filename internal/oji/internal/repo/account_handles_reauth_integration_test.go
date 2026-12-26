//go:build integration

package repo_test

// 真实 PG：插件授权重新授权后公开新账号、失效后立即隐藏；schema CHECK 拒绝超长账号。

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/test/testutil"
)

func TestIntegrationListAccountHandlesReauthorization(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI plugin account reauthorization")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	accounts := repo.NewAccountRepo(func(context.Context) ojirepo.DBTX { return pool })

	user := uuid.NewString()
	future := time.Now().UTC().Add(24 * time.Hour)
	insertAuth := func(platform, status, account string, expiresAt *time.Time, revokedAt *time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, revoked_at, account)
			VALUES ($1::uuid, $2::uuid, $3, $4, 'oj.sync', $5, $6, $7)`,
			uuid.NewString(), user, platform, status, expiresAt, revokedAt, account); err != nil {
			t.Fatalf("insert plugin authorization %s/%s: %v", platform, status, err)
		}
	}

	// 旧授权已撤销但保留旧 handle；重新授权后的新 ACTIVE 行记录新 handle。
	revokedAt := time.Now().UTC().Add(-time.Hour)
	insertAuth("LUOGU", "REVOKED", "111111", &future, &revokedAt)
	insertAuth("LUOGU", "ACTIVE", "222222", &future, nil)
	insertAuth("ATCODER", "PENDING", "pending_at", nil, nil)
	got, err := accounts.ListAccountHandles(ctx, user)
	if err != nil || !slices.Equal(got, []app.AccountHandle{{Platform: "LUOGU", Username: "222222"}}) {
		t.Fatalf("after re-authorization = (%v, %v), want only new LUOGU 222222", got, err)
	}

	// 新授权到期后下一次读取立即消失，旧 REVOKED 行里的旧 handle 不得回填。
	if _, err := pool.Exec(ctx, `UPDATE oj.plugin_authorizations SET expires_at = now() - interval '1 second'
		WHERE user_id = $1::uuid AND platform = 'LUOGU' AND status = 'ACTIVE'`, user); err != nil {
		t.Fatalf("expire active authorization: %v", err)
	}
	if got, err = accounts.ListAccountHandles(ctx, user); err != nil || len(got) != 0 {
		t.Fatalf("after expiry = (%v, %v), want none", got, err)
	}

	// 迁移的 CHECK 在数据库层拒绝超过 64 字符的 account（应用层之外的最后一道约束）。
	if _, err := pool.Exec(ctx, `
		INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, account)
		VALUES ($1::uuid, $2::uuid, 'QOJ', 'ACTIVE', 'oj.sync', $3, $4)`,
		uuid.NewString(), uuid.NewString(), future, strings.Repeat("a", 65)); err == nil {
		t.Fatal("plugin_authorizations.account accepted 65 characters, want CHECK violation")
	}
}
