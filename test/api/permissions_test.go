package api_test

// 权限与限流边界用例。
//
// 覆盖：
//   A-01 登录失败统一 401（不区分"用户不存在/密码错"，08:105）
//   H-01 权限矩阵最小集：匿名 401 / 学生访问 staff 接口 403 / 管理员 200
//
// 入口 IP 限流已删除（ADR-027）；「入口不再 429」的回归在 entry_no_rate_limit_test.go。
//
// 复用 must_change_password_test.go 里的 startServer/login 脚手架。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/alexedwards/argon2id"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/test/testutil"
)

// computeArgonHash hashes a password exactly like production (ADR-017 parameters),
// so the fixture student can log in through the real login path.
func computeArgonHash(t *testing.T, password string) string {
	t.Helper()
	hasher := iamapp.Argon2idHasher{}
	hash, err := hasher.Hash(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	return hash
}

// fixturePHC caches one low-cost Argon2id PHC per throwaway fixture password.
// Fixture suites perform hundreds of real login verifications (permission matrix:
// nine roles per fixture), where production m=64MiB,t=3,p=2 dominates runtime.
// Verification still runs the real Argon2id path with parameters parsed from the PHC;
// production ADR-017 parameters are asserted by test/seed against the real seed command.
type fixturePHC struct {
	once sync.Once
	hash string
	err  error
}

var fixturePHCs sync.Map // password -> *fixturePHC

func cheapFixtureHash(t *testing.T, password string) string {
	t.Helper()
	actual, _ := fixturePHCs.LoadOrStore(password, &fixturePHC{})
	entry := actual.(*fixturePHC)
	entry.once.Do(func() {
		entry.hash, entry.err = argon2id.CreateHash(password, &argon2id.Params{
			Memory: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
		})
	})
	if entry.err != nil {
		t.Fatalf("hash fixture password: %v", entry.err)
	}
	return entry.hash
}

// loginStatus performs a login and returns the status code (no assertions).
func (s *stack) loginStatus(t *testing.T, username, password string) (int, []byte) {
	t.Helper()
	resp, payload := s.do(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": username, "password": password,
	}, "")
	return resp.StatusCode, payload
}

// TestLoginFailuresAreUniform401 covers 08:105: unknown user and wrong password
// must be indistinguishable（同一 401 + 同一 code，不泄露账号是否存在）。
func TestLoginFailuresAreUniform401(t *testing.T) {
	testutil.RequirePostgres(t, "登录失败一致性")
	st, _ := startServer(t)

	wrongPassword, body1 := st.loginStatus(t, adminUsername, "definitely-wrong-password")
	unknownUser, body2 := st.loginStatus(t, "no_such_user_at_all", "definitely-wrong-password")

	if wrongPassword != http.StatusUnauthorized || unknownUser != http.StatusUnauthorized {
		t.Fatalf("status = %d/%d, want 401/401", wrongPassword, unknownUser)
	}
	var p1, p2 struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body1, &p1); err != nil {
		t.Fatalf("decode problem 1: %v (%s)", err, body1)
	}
	if err := json.Unmarshal(body2, &p2); err != nil {
		t.Fatalf("decode problem 2: %v (%s)", err, body2)
	}
	// 代码相同，且不出现「用户不存在」这类可枚举文案。
	if p1.Code != "UNAUTHENTICATED" || p2.Code != "UNAUTHENTICATED" {
		t.Fatalf("codes = %q/%q, want UNAUTHENTICATED (不区分原因)", p1.Code, p2.Code)
	}
	// F13：登录失败保留统一原文案；未登录 GET 的 detail 修复不得误伤 POST。
	if p1.Detail != "用户名或密码错误。" || p2.Detail != "用户名或密码错误。" {
		t.Fatalf("login failure details = %q/%q, want 用户名或密码错误。", p1.Detail, p2.Detail)
	}
	for _, body := range [][]byte{body1, body2} {
		text := string(body)
		for _, leak := range []string{"不存在", "未知用户", "no such user"} {
			if containsFold(text, leak) {
				t.Fatalf("login failure leaks account existence (%q): %s", leak, text)
			}
		}
	}
}

func containsFold(haystack, needle string) bool {
	return len(needle) > 0 && strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

// TestBasicPermissionMatrix covers 08 `0.1 最小矩阵：匿名 401、非 staff 403、staff 200。
func TestBasicPermissionMatrix(t *testing.T) {
	testutil.RequirePostgres(t, "权限矩阵")
	st, dsn := startServer(t)

	// 匿名：私有接口必须 401（problem+json）。
	resp, payload := st.do(t, http.MethodGet, "/api/users", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous GET /api/users = %d, want 401; body=%s", resp.StatusCode, payload)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}

	// 管理员解除强制改密后（unlockAdmin 会在改密后重建会话）应 200。
	csrf := st.unlockAdmin(t)
	if r, p := st.do(t, http.MethodGet, "/api/users", nil, csrf); r.StatusCode != http.StatusOK {
		t.Fatalf("admin GET /api/users = %d, want 200; body=%s", r.StatusCode, p)
	}

	// 学生：先造一个已认领学生（直接 SQL，避免依赖 ORG 路由），登录后访问 staff 接口 → 403。
	conn := testutil.Connect(t, dsn)
	studentHash := computeArgonHash(t, "student-password-2026")
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash)
		VALUES (gen_random_uuid(), 'student_perm', '学生甲', 'STUDENT', 'ACTIVE', '2202508888', $1)`, studentHash); err != nil {
		t.Fatalf("insert student: %v", err)
	}
	st.resetCookies(t)
	if status, body := st.loginStatus(t, "student_perm", "student-password-2026"); status != http.StatusOK {
		t.Fatalf("student login = %d: %s", status, body)
	}
	// 学生无强制改密标记，直接用会话访问 staff 接口。
	if r, p := st.do(t, http.MethodGet, "/api/users", nil, ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("student GET /api/users = %d, want 403; body=%s", r.StatusCode, p)
	}
}
