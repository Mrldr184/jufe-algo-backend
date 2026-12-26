package api_test

// 用户主页公开 OJ 账号：六平台完整性（服务端 3 + 生效插件授权 3）与非法 id 行为。
// 真实二进制 + 真实 PostgreSQL；未设 JUFE_TEST_POSTGRES_DSN 时 skip。

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// TestUserDetailOjAccountsFullSixPlatformProjection：服务端三平台 + 生效插件授权三平台
// 在同一公开投影里按 platform 升序完整出现；插件平台取授权记录的 account，而非
// platform_accounts 里的历史插件行；每项只含 platform+username；非法 user id 为 400。
func TestUserDetailOjAccountsFullSixPlatformProjection(t *testing.T) {
	testutil.RequirePostgres(t, "用户主页六平台 oj_accounts 公开投影")
	st, dsn := startServer(t)
	st.unlockAdmin(t)

	targetID := seedLoginUser(t, dsn, "w7oj_six_target", "六平台对象", "STUDENT", "ACTIVE", nil)
	_ = seedLoginUser(t, dsn, "w7oj_six_peer", "六平台同窗", "STUDENT", "ACTIVE", nil)

	conn := testutil.Connect(t, dsn)
	// 三条服务端绑定是公开来源；三条插件平台历史行只是可追溯记录，不能盖过生效授权。
	for _, seed := range []struct{ platform, username string }{
		{"CODEFORCES", "Tourist"},
		{"NOWCODER", "12345678"},
		{"LEETCODE", "lee_code-1"},
		{"ATCODER", "legacy_at"},
		{"LUOGU", "legacy_luogu"},
		{"QOJ", "legacy_qoj"},
	} {
		if _, err := conn.Exec(context.Background(), `
			INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, 1, now())`,
			uuid.NewString(), targetID, seed.platform, seed.username); err != nil {
			t.Fatalf("seed platform account %s: %v", seed.platform, err)
		}
	}
	for _, seed := range []struct{ platform, account string }{
		{"ATCODER", "chokudai"},
		{"LUOGU", "123456"},
		{"QOJ", "qoj_user"},
	} {
		if _, err := conn.Exec(context.Background(), `
			INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, account)
			VALUES ($1::uuid, $2::uuid, $3, 'ACTIVE', 'oj.sync', now() + interval '1 day', $4)`,
			uuid.NewString(), targetID, seed.platform, seed.account); err != nil {
			t.Fatalf("seed active %s authorization: %v", seed.platform, err)
		}
	}

	peerClient, _ := loginInto(t, st, "w7oj_six_peer")
	resp, payload := peerClient.do(t, http.MethodGet, "/api/users/"+targetID, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("peer GET six-platform profile = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	want := []map[string]any{
		{"platform": "ATCODER", "username": "chokudai"},
		{"platform": "CODEFORCES", "username": "Tourist"},
		{"platform": "LEETCODE", "username": "lee_code-1"},
		{"platform": "LUOGU", "username": "123456"},
		{"platform": "NOWCODER", "username": "12345678"},
		{"platform": "QOJ", "username": "qoj_user"},
	}
	got := w7OJAccountsOf(t, payload)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("six-platform oj_accounts = %v, want %v (server bindings + active plugin accounts, sorted)", got, want)
	}
	for _, account := range got {
		if len(account) != 2 {
			t.Fatalf("six-platform oj_accounts item exposes extra fields: %v", account)
		}
	}
	for _, leaked := range []string{"legacy_at", "legacy_luogu", "legacy_qoj", "binding_version", "expires_at", "token_hash"} {
		if strings.Contains(string(payload), leaked) {
			t.Fatalf("six-platform response leaks %q: %s", leaked, payload)
		}
	}

	// 非法 user id 在生成层就是 400 INVALID_ARGUMENT（problem+json），不进入业务层。
	for _, path := range []string{"/api/users/not-a-uuid", "/api/users/%20"} {
		resp, payload = peerClient.do(t, http.MethodGet, path, nil, "")
		requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "GET malformed user id "+path)
	}
}
