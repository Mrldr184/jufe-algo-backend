package api_test

// 用户主页的公开 OJ 账号投影（UserDetail.oj_accounts，P1）：
//   - 任意登录角色（学生/助教/教师/管理员）读他人主页都拿到 platform+username，仅这两项；
//   - 无绑定返回 [] 而非 null；匿名 401、不存在 404；peer 的 student_id 仍为 null；
//   - 换绑/解绑后实时反映（读的是 oj.platform_accounts 的当前值，没有缓存）；
//   - PATCH /api/users/{id} 的 UserDetail 与 GET 同源；/api/oj-accounts 仍只返回本人绑定。
// 真实二进制 + 真实 PostgreSQL（L3）；未设 JUFE_TEST_POSTGRES_DSN 时 skip。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// w7OJAccountsRaw returns the oj_accounts member verbatim so [] and null stay
// distinguishable after decoding.
func w7OJAccountsRaw(t *testing.T, payload []byte) json.RawMessage {
	t.Helper()
	var body map[string]json.RawMessage
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatalf("decode user detail: %v (%s)", err, payload)
	}
	raw, ok := body["oj_accounts"]
	if !ok {
		t.Fatalf("user detail has no oj_accounts member: %s", payload)
	}
	return raw
}

// w7OJAccountsOf decodes oj_accounts and rejects null (无绑定必须是 []).
func w7OJAccountsOf(t *testing.T, payload []byte) []map[string]any {
	t.Helper()
	raw := w7OJAccountsRaw(t, payload)
	if strings.TrimSpace(string(raw)) == "null" {
		t.Fatalf("oj_accounts = null, want [] or a list: %s", payload)
	}
	var accounts []map[string]any
	if err := json.Unmarshal(raw, &accounts); err != nil {
		t.Fatalf("decode oj_accounts: %v (%s)", err, raw)
	}
	return accounts
}

// TestUserDetailOjAccounts covers the public projection from oj.platform_accounts.
func TestUserDetailOjAccounts(t *testing.T) {
	testutil.RequirePostgres(t, "用户主页 oj_accounts 公开投影")
	st, dsn := startServer(t)
	st.unlockAdmin(t)

	targetStudentID := "2202507911"
	targetID := seedLoginUser(t, dsn, "w7oj_target", "主页对象", "STUDENT", "ACTIVE", &targetStudentID)
	peerStudentID := "2202507912"
	_ = seedLoginUser(t, dsn, "w7oj_peer", "同窗学生", "STUDENT", "ACTIVE", &peerStudentID)
	_ = seedLoginUser(t, dsn, "w7oj_teacher", "主页教师", "TEACHER", "ACTIVE", nil)
	_ = seedLoginUser(t, dsn, "w7oj_assistant", "主页助教", "ASSISTANT", "ACTIVE", nil)
	noBindingID := seedLoginUser(t, dsn, "w7oj_nobind", "无绑定学生", "STUDENT", "ACTIVE", nil)

	conn := testutil.Connect(t, dsn)
	cfID, acID := uuid.NewString(), uuid.NewString()
	for _, seed := range []struct{ id, platform, username string }{
		{cfID, "CODEFORCES", "Tourist"},
		{acID, "ATCODER", "chokudai"},
	} {
		if _, err := conn.Exec(context.Background(), `
			INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, 1, now())`,
			seed.id, targetID, seed.platform, seed.username); err != nil {
			t.Fatalf("seed platform account %s: %v", seed.platform, err)
		}
		// 每条绑定都要有对应的同步态；缺行会被本人绑定列表当作绑定不存在。
		// 同步态有 last_error 等运维字段；它们不能出现在主页响应里。
		if _, err := conn.Exec(context.Background(), `
			INSERT INTO oj.sync_states (user_id, platform, mode, status, last_error)
			VALUES ($1::uuid, $2, 'SERVER', 'FAILED', 'do-not-expose')`, targetID, seed.platform); err != nil {
			t.Fatalf("seed sync state %s: %v", seed.platform, err)
		}
	}

	// 公开投影的插件平台账号来自生效的插件授权，不是 platform_accounts 的历史行。
	// ATCODER 的旧绑定行保留给本人列表与旧入口，但对外只认生效授权记录的 account。
	activeAuthID := uuid.NewString()
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, account)
		VALUES ($1::uuid, $2::uuid, 'ATCODER', 'ACTIVE', 'oj.sync', now() + interval '1 day', 'chokudai')`,
		activeAuthID, targetID); err != nil {
		t.Fatalf("seed active plugin authorization: %v", err)
	}
	// 过期、待领取与已撤销的授权即使记了 account 也不能出现在主页。
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, account)
		VALUES
		  ($1::uuid, $4::uuid, 'QOJ', 'ACTIVE', 'oj.sync', now() - interval '1 hour', 'qoj_expired'),
		  ($2::uuid, $4::uuid, 'LUOGU', 'PENDING', 'oj.sync', NULL, 'pending_luogu'),
		  ($3::uuid, $4::uuid, 'LUOGU', 'REVOKED', 'oj.sync', NULL, 'revoked_luogu')`,
		uuid.NewString(), uuid.NewString(), uuid.NewString(), targetID); err != nil {
		t.Fatalf("seed inactive plugin authorizations: %v", err)
	}
	// 只有历史插件绑定的用户：历史行不等于当前有效授权，不公开。
	legacyOnlyID := seedLoginUser(t, dsn, "w7oj_legacy", "历史绑定学生", "STUDENT", "ACTIVE", nil)
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1::uuid, $2::uuid, 'LUOGU', 'legacy_luogu', 1, now())`,
		uuid.NewString(), legacyOnlyID); err != nil {
		t.Fatalf("seed legacy LUOGU platform account: %v", err)
	}

	peerClient, _ := loginInto(t, st, "w7oj_peer")
	teacherClient, _ := loginInto(t, st, "w7oj_teacher")
	assistantClient, _ := loginInto(t, st, "w7oj_assistant")
	targetClient, targetCSRF := loginInto(t, st, "w7oj_target")

	detailPath := "/api/users/" + targetID
	want := []map[string]any{
		{"platform": "ATCODER", "username": "chokudai"},
		{"platform": "CODEFORCES", "username": "Tourist"},
	}
	for _, view := range []struct {
		name   string
		client *stack
	}{
		{"peer student", peerClient},
		{"assistant", assistantClient},
		{"teacher", teacherClient},
		{"admin", st},
	} {
		t.Run("read as "+view.name, func(t *testing.T) {
			resp, payload := view.client.do(t, http.MethodGet, detailPath, nil, "")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s GET user = %d, want 200; body=%s", view.name, resp.StatusCode, payload)
			}
			got := w7OJAccountsOf(t, payload)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s oj_accounts = %v, want %v", view.name, got, want)
			}
			for _, account := range got {
				if len(account) != 2 {
					t.Fatalf("%s oj_accounts element exposes extra fields: %v", view.name, account)
				}
			}
			for _, leaked := range []string{"binding_version", "last_error", "last_success_at", "pending_full_sync", "consecutive_failure", "bound_at", "do-not-expose"} {
				if strings.Contains(string(payload), leaked) {
					t.Fatalf("%s response leaks %q: %s", view.name, leaked, payload)
				}
			}
			if view.name == "peer student" {
				var body map[string]json.RawMessage
				if err := json.Unmarshal(payload, &body); err != nil {
					t.Fatalf("decode peer detail: %v", err)
				}
				if strings.TrimSpace(string(body["student_id"])) != "null" {
					t.Fatalf("peer student_id = %s, want null", body["student_id"])
				}
			}
		})
	}

	// 无绑定 → 明确的 []，不是 null，也不是缺字段。
	resp, payload := peerClient.do(t, http.MethodGet, "/api/users/"+noBindingID, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET no-binding user = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if raw := strings.TrimSpace(string(w7OJAccountsRaw(t, payload))); raw != "[]" {
		t.Fatalf("no-binding oj_accounts = %s, want []", raw)
	}

	// 只有历史插件绑定行的用户也不公开（历史行不是生效授权）。
	resp, payload = peerClient.do(t, http.MethodGet, "/api/users/"+legacyOnlyID, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET legacy-only user = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if raw := strings.TrimSpace(string(w7OJAccountsRaw(t, payload))); raw != "[]" {
		t.Fatalf("legacy-only oj_accounts = %s, want []", raw)
	}

	// /api/oj-accounts 仍是本人绑定列表：对象可读不代表这个接口向他人开放。
	resp, payload = targetClient.do(t, http.MethodGet, "/api/oj-accounts", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("target GET /api/oj-accounts = %d; body=%s", resp.StatusCode, payload)
	}
	if items, _ := decodeBodyMap(t, payload)["items"].([]any); len(items) != 2 {
		t.Fatalf("target own /api/oj-accounts items = %v, want 2", decodeBodyMap(t, payload)["items"])
	}
	resp, payload = peerClient.do(t, http.MethodGet, "/api/oj-accounts", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("peer GET /api/oj-accounts = %d; body=%s", resp.StatusCode, payload)
	}
	if items, _ := decodeBodyMap(t, payload)["items"].([]any); len(items) != 0 {
		t.Fatalf("peer /api/oj-accounts must list only its own bindings, got %v", decodeBodyMap(t, payload)["items"])
	}
	if strings.Contains(string(payload), "Tourist") || strings.Contains(string(payload), "chokudai") {
		t.Fatalf("peer /api/oj-accounts leaks another user's handles: %s", payload)
	}

	// PATCH /api/users/{id} 走同一 userDetail 映射，也带 oj_accounts。
	resp, payload = targetClient.do(t, http.MethodPatch, detailPath, map[string]any{"username": "w7oj_target_renamed"}, targetCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("self PATCH user = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if got := w7OJAccountsOf(t, payload); !reflect.DeepEqual(got, want) {
		t.Fatalf("PATCH user oj_accounts = %v, want %v", got, want)
	}
	// PATCH 之后 GET 立即读到同一份映射。
	resp, payload = peerClient.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after PATCH user = %d; body=%s", resp.StatusCode, payload)
	}
	if got := w7OJAccountsOf(t, payload); !reflect.DeepEqual(got, want) {
		t.Fatalf("GET after PATCH user oj_accounts = %v, want %v", got, want)
	}

	// 换绑：新 handle 立即出现，旧 handle 立即消失（读实时表，无缓存）。
	resp, payload = targetClient.do(t, http.MethodPatch, "/api/oj-accounts/"+cfID,
		map[string]any{"username": "TouristNew"}, targetCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rebind account = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	afterRebind := []map[string]any{
		{"platform": "ATCODER", "username": "chokudai"},
		{"platform": "CODEFORCES", "username": "TouristNew"},
	}
	resp, payload = peerClient.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after rebind = %d; body=%s", resp.StatusCode, payload)
	}
	if got := w7OJAccountsOf(t, payload); !reflect.DeepEqual(got, afterRebind) {
		t.Fatalf("after rebind oj_accounts = %v, want %v", got, afterRebind)
	}
	if strings.Contains(string(payload), `"username":"Tourist"`) {
		t.Fatalf("after rebind response still carries the old handle: %s", payload)
	}

	// 解绑：删除一条只剩另一条；全部解绑后回到 []。
	resp, payload = targetClient.do(t, http.MethodDelete, "/api/oj-accounts/"+acID, nil, targetCSRF)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unbind account = %d, want 204; body=%s", resp.StatusCode, payload)
	}
	resp, payload = peerClient.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after unbind = %d; body=%s", resp.StatusCode, payload)
	}
	onlyCF := []map[string]any{{"platform": "CODEFORCES", "username": "TouristNew"}}
	if got := w7OJAccountsOf(t, payload); !reflect.DeepEqual(got, onlyCF) {
		t.Fatalf("after unbind oj_accounts = %v, want %v", got, onlyCF)
	}
	resp, payload = targetClient.do(t, http.MethodDelete, "/api/oj-accounts/"+cfID, nil, targetCSRF)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unbind last account = %d, want 204; body=%s", resp.StatusCode, payload)
	}
	resp, payload = peerClient.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after unbind all = %d; body=%s", resp.StatusCode, payload)
	}
	if raw := strings.TrimSpace(string(w7OJAccountsRaw(t, payload))); raw != "[]" {
		t.Fatalf("after unbinding all accounts oj_accounts = %s, want []", raw)
	}

	// 匿名仍 401，不存在的用户仍 404（不因新字段改变访问控制）。
	resp, payload = freshClient(t, st).do(t, http.MethodGet, detailPath, nil, "")
	requireProblemCode(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED", "anonymous GET user")
	resp, payload = peerClient.do(t, http.MethodGet, "/api/users/01930000-0000-7000-8000-00000000dead", nil, "")
	requireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND", "GET missing user")
}

// TestUserProfilePluginAccountFromSyncStart 锁住插件上报到公开主页的整条链路：
// 同步 start 的可选 account 记到生效授权上，他人读取主页随即看到 platform+username；
// 同一授权上报不同账号 422 且不改公开值；撤销授权后下一次读取立即消失。
func TestUserProfilePluginAccountFromSyncStart(t *testing.T) {
	testutil.RequirePostgres(t, "用户主页插件授权公开账号链路")
	st, dsn := startServer(t)
	st.unlockAdmin(t)

	targetID := seedLoginUser(t, dsn, "w7oj_flow_target", "同步账号对象", "STUDENT", "ACTIVE", nil)
	_ = seedLoginUser(t, dsn, "w7oj_flow_peer", "同步账号同窗", "STUDENT", "ACTIVE", nil)

	conn := testutil.Connect(t, dsn)
	token := "w7-profile-plugin-token-0001"
	sum := sha256.Sum256([]byte(token))
	authID := uuid.NewString()
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, token_hash, expires_at)
		VALUES ($1::uuid, $2::uuid, 'LUOGU', 'ACTIVE', 'oj.sync', $3, now() + interval '1 day')`,
		authID, targetID, hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("seed active LUOGU authorization: %v", err)
	}

	peerClient, _ := loginInto(t, st, "w7oj_flow_peer")
	targetClient, targetCSRF := loginInto(t, st, "w7oj_flow_target")
	detailPath := "/api/users/" + targetID
	readAccounts := func() []map[string]any {
		t.Helper()
		resp, payload := peerClient.do(t, http.MethodGet, detailPath, nil, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("peer GET user = %d; body=%s", resp.StatusCode, payload)
		}
		return w7OJAccountsOf(t, payload)
	}
	if got := readAccounts(); len(got) != 0 {
		t.Fatalf("before sync start oj_accounts = %v, want none", got)
	}

	headers := map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": token}
	resp, payload := w7ProfilePostJSON(t, st, http.MethodPost, "/api/plugin/sync-sessions", map[string]any{
		"platform": "LUOGU", "request_id": "w7-profile-sync-0001",
		"per_page": 20, "remote_count": 0, "account": " 123456 ",
	}, headers)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST sync-sessions = %d, want 201; body=%s", resp.StatusCode, payload)
	}
	want := []map[string]any{{"platform": "LUOGU", "username": "123456"}}
	if got := readAccounts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after sync start oj_accounts = %v, want %v", got, want)
	}

	// 同一授权上报另一个账号：422，不覆盖已记录的公开 handle。
	resp, payload = w7ProfilePostJSON(t, st, http.MethodPost, "/api/plugin/sync-sessions", map[string]any{
		"platform": "LUOGU", "request_id": "w7-profile-sync-0002",
		"per_page": 20, "remote_count": 0, "account": "654321",
	}, headers)
	requireProblemCode(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE", "different account")
	if got := readAccounts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after conflict oj_accounts = %v, want %v", got, want)
	}

	// 撤销授权后下一次读取立即消失。
	resp, payload = targetClient.do(t, http.MethodDelete, "/api/plugin-authorizations/"+authID, nil, targetCSRF)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke authorization = %d, want 204; body=%s", resp.StatusCode, payload)
	}
	if got := readAccounts(); len(got) != 0 {
		t.Fatalf("after revoke oj_accounts = %v, want none", got)
	}
}

// w7ProfilePostJSON sends a JSON request with plugin headers (no browser cookie dependency).
func w7ProfilePostJSON(t *testing.T, st *stack, method, path string, body any,
	headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal %s %s: %v", method, path, err)
	}
	req, err := http.NewRequest(method, st.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := st.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return resp, payload
}
