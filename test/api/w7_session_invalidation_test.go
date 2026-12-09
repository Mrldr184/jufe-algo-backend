package api_test

// 会话失效一致性（F13 后续）：Cookie 里的会话还在，但用户已删/已停用时，
// GET /api/auth/session 必须与「未登录」同样返回 401 UNAUTHENTICATED +
// detail「请先登录。」（errors.yaml Unauthenticated），并销毁服务端会话，
// 不能让客户端拿旧 Cookie 反复触发 iam.users 查询。
//
// 真实二进制 + 真实 PostgreSQL（L3）；未设 JUFE_TEST_POSTGRES_DSN 时 skip。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"jufe-algo/internal/platform/session"
	"jufe-algo/test/testutil"
)

// requireSessionInvalid asserts the contract 401 for an invalidated session and
// that the server-side session row is gone (so a replay cannot hit iam.users again).
func requireSessionInvalid(t *testing.T, dsn string, cookie *http.Cookie, status int, body string) {
	t.Helper()
	if status != http.StatusUnauthorized {
		t.Fatalf("GET /api/auth/session after session invalidation = %d, want 401; body=%s", status, body)
	}
	var payload struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("invalid-session body is not JSON: %v (%s)", err, body)
	}
	if payload.Status != http.StatusUnauthorized || payload.Code != "UNAUTHENTICATED" {
		t.Fatalf("problem = %d/%s, want 401/UNAUTHENTICATED; body=%s", payload.Status, payload.Code, body)
	}
	if payload.Detail != "请先登录。" {
		t.Fatalf("detail = %q, want 请先登录。 (errors.yaml Unauthenticated)", payload.Detail)
	}
	if cookie == nil || cookie.Value == "" {
		t.Fatal("test needs the dead session cookie to verify server-side cleanup")
	}
	conn := testutil.Connect(t, dsn)
	var remaining int
	if err := conn.QueryRow(context.Background(),
		`SELECT count(*) FROM platform.sessions WHERE token_hash = $1`,
		session.TokenHash(cookie.Value)).Scan(&remaining); err != nil {
		t.Fatalf("count session rows: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("server-side session row still present (%d): the next request would hit iam.users again", remaining)
	}
}

// TestAuthSessionInvalidAfterUserDeleted covers "user deleted while the cookie
// session still exists". users.delete has no HTTP route yet (audit S3), so the
// soft delete is applied with SQL exactly like iam/app/delete.go would.
func TestAuthSessionInvalidAfterUserDeleted(t *testing.T) {
	testutil.RequirePostgres(t, "删号后旧会话 GET /api/auth/session")
	st, dsn := startServer(t)

	targetID := seedLoginUser(t, dsn, "w7_session_deleted", "删号学生", "STUDENT", "ACTIVE", nil, nil)
	client, _ := loginInto(t, st, "w7_session_deleted")
	cookie := client.sessionCookie(t)

	conn := testutil.Connect(t, dsn)
	if _, err := conn.Exec(context.Background(), `
		UPDATE iam.users SET deleted_at = now(), session_version = session_version + 1
		WHERE id = $1`, targetID); err != nil {
		t.Fatalf("soft delete user: %v", err)
	}

	status, body := client.requestWithCookieBody(t, cookie, http.MethodGet, "/api/auth/session")
	requireSessionInvalid(t, dsn, cookie, status, body)

	// A replayed dead cookie answers the same 401 (the row is gone), and the login
	// path still keeps the uniform credentials wording (anti-enumeration).
	status, body = client.requestWithCookieBody(t, cookie, http.MethodGet, "/api/auth/session")
	requireSessionInvalid(t, dsn, cookie, status, body)
	loginClient := freshClient(t, st)
	loginStatus, loginBody := loginClient.loginStatus(t, "w7_session_deleted", w7t2Password)
	if loginStatus != http.StatusUnauthorized {
		t.Fatalf("deleted-account login = %d, want 401; body=%s", loginStatus, loginBody)
	}
	var loginProblem struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(loginBody, &loginProblem); err != nil || loginProblem.Detail != "用户名或密码错误。" {
		t.Fatalf("deleted-account login detail = %q, want 用户名或密码错误。 (err=%v)", loginProblem.Detail, err)
	}
}
