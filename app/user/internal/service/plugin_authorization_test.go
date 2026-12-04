package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"golang.org/x/time/rate"
)

// fakePluginCodeStore 是授权码存储的内存实现（无 Redis 依赖），用于“只能消费一次”单测。
type fakePluginCodeStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newFakePluginCodeStore() *fakePluginCodeStore {
	return &fakePluginCodeStore{data: make(map[string][]byte)}
}

func (f *fakePluginCodeStore) Put(_ context.Context, key string, value []byte, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[key] = append([]byte(nil), value...)
	return nil
}

func (f *fakePluginCodeStore) Consume(_ context.Context, key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	value, ok := f.data[key]
	if !ok {
		return nil, errPluginAuthorizationCodeNotFound
	}
	delete(f.data, key)
	return value, nil
}

// testPluginService 构造一个只依赖假存储/假时钟的服务实例（不触 DB）。
func testPluginService() *PluginAuthorizationService {
	return &PluginAuthorizationService{
		now:          func() time.Time { return time.Unix(1_800_000_000, 0).UTC() },
		codeStore:    newFakePluginCodeStore(),
		tokenLimiter: rate.NewLimiter(rate.Inf, 1),
	}
}

func testVerifier(t *testing.T) (verifier, challenge string) {
	t.Helper()
	verifier = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	if len(verifier) != 43 {
		t.Fatalf("verifier length = %d, want 43", len(verifier))
	}
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func validAuthorizeRequest(t *testing.T) *AuthorizeCodeRequest {
	t.Helper()
	_, challenge := testVerifier(t)
	return &AuthorizeCodeRequest{
		Platform:            "LuoGu",
		OjUID:               "1904399",
		ClientKind:          PluginClientKind,
		ClientVersion:       "1.0.0",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
		State:               strings.Repeat("s", 32),
		RiskAccepted:        true,
		RiskVersion:         PluginRiskVersion,
		Scope:               PluginScope,
	}
}

func pluginStudentCtx() context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: 3, RoleID: permission.RoleUser})
}

func pluginCoachCtx() context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: 4, RoleID: permission.RoleCoach})
}

func wantPluginError(t *testing.T, err error, code int, reason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %d/%s, got nil", code, reason)
	}
	if got := kerrors.Code(err); int(got) != code {
		t.Fatalf("code = %d, want %d (err=%v)", got, code, err)
	}
	if got := kerrors.Reason(err); got != reason {
		t.Fatalf("reason = %q, want %q (err=%v)", got, reason, err)
	}
}

// TestPluginPKCE 覆盖 PKCE S256 校验正反例（challenge 格式 + verifier 派生结果）。
func TestPluginPKCE(t *testing.T) {
	verifier, challenge := testVerifier(t)
	if err := validatePluginPKCEChallenge("S256", challenge); err != nil {
		t.Fatalf("合法 challenge 被拒绝: %v", err)
	}
	if err := verifyPluginPKCE(verifier, challenge); err != nil {
		t.Fatalf("合法 verifier 被拒绝: %v", err)
	}

	cases := []struct {
		name      string
		method    string
		challenge string
	}{
		{name: "方法不是 S256", method: "plain", challenge: challenge},
		{name: "challenge 长度不足", method: "S256", challenge: "short"},
		{name: "challenge 含非法字符", method: "S256", challenge: strings.Repeat("+", 43)},
		{name: "challenge 解码后不是 32 字节", method: "S256", challenge: base64.RawURLEncoding.EncodeToString([]byte("too-short"))},
	}
	for _, tc := range cases {
		if err := validatePluginPKCEChallenge(tc.method, tc.challenge); err == nil {
			t.Fatalf("%s: 应该拒绝", tc.name)
		}
	}

	// verifier 语义错误：太短 / 字符集非法 / 与 challenge 不匹配。
	for _, badVerifier := range []string{"short", strings.Repeat("a", 42), strings.Repeat(" ", 50)} {
		if err := verifyPluginPKCE(badVerifier, challenge); err == nil {
			t.Fatalf("非法 verifier %q 应该拒绝", badVerifier)
		}
	}
	if err := verifyPluginPKCE(verifier, challenge[:len(challenge)-1]+"A"); err == nil {
		t.Fatal("verifier 与 challenge 不匹配时必须拒绝")
	}
}

// TestValidatePluginAuthorizeRequest 覆盖授权码入参校验正反例。
func TestValidatePluginAuthorizeRequest(t *testing.T) {
	if err := validatePluginAuthorizeRequest(validAuthorizeRequest(t)); err != nil {
		t.Fatalf("合法请求被拒绝: %v", err)
	}

	tests := []struct {
		name   string
		reason string
		mutate func(*AuthorizeCodeRequest)
	}{
		{"未确认风险", "RISK_ACCEPTANCE_REQUIRED", func(r *AuthorizeCodeRequest) { r.RiskAccepted = false }},
		{"风险版本不一致", "RISK_VERSION_MISMATCH", func(r *AuthorizeCodeRequest) { r.RiskVersion = "old" }},
		{"scope 无效", "INVALID_SCOPE", func(r *AuthorizeCodeRequest) { r.Scope = "luogu.sync" }},
		{"平台无效", "INVALID_PLATFORM", func(r *AuthorizeCodeRequest) { r.Platform = "CodeForces" }},
		{"洛谷 UID 无效", "INVALID_OJ_UID", func(r *AuthorizeCodeRequest) { r.OjUID = "abc" }},
		{"QOJ 用户名无效", "INVALID_OJ_UID", func(r *AuthorizeCodeRequest) { r.Platform = "QOJ"; r.OjUID = "bad-name!" }},
		{"客户端类型无效", "INVALID_CLIENT_KIND", func(r *AuthorizeCodeRequest) { r.ClientKind = "chrome" }},
		{"客户端版本为空", "INVALID_CLIENT_VERSION", func(r *AuthorizeCodeRequest) { r.ClientVersion = " " }},
		{"challenge 无效", "INVALID_PKCE_CHALLENGE", func(r *AuthorizeCodeRequest) { r.CodeChallenge = "bad" }},
		{"state 过短", "INVALID_STATE", func(r *AuthorizeCodeRequest) { r.State = "short" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := validAuthorizeRequest(t)
			tc.mutate(req)
			wantPluginError(t, validatePluginAuthorizeRequest(req), 400, tc.reason)
		})
	}
}

// TestPluginAuthorizationCodeOneTime 验证授权码只能成功消费一次（第二次返回 not found）。
func TestPluginAuthorizationCodeOneTime(t *testing.T) {
	s := testPluginService()
	ctx := pluginStudentCtx()
	reply, err := s.AuthorizeCode(ctx, validAuthorizeRequest(t))
	if err != nil {
		t.Fatalf("AuthorizeCode: %v", err)
	}
	if len(reply.Code) != 43 || reply.Scope != PluginScope || reply.State == "" {
		t.Fatalf("授权码响应异常: %+v", reply)
	}
	first, err := s.consumeAuthorizationCode(ctx, reply.Code)
	if err != nil || first.UserID != 3 {
		t.Fatalf("第一次消费失败: grant=%+v err=%v", first, err)
	}
	if _, err := s.consumeAuthorizationCode(ctx, reply.Code); err == nil {
		t.Fatal("第二次消费同一个授权码必须失败（一次性）")
	}
}

// TestPluginTokenRateLimit 验证 token 端点进程内兜底限流（Nginx 之外的第二层）。
func TestPluginTokenRateLimit(t *testing.T) {
	s := testPluginService()
	s.tokenLimiter = rate.NewLimiter(0, 0)
	_, err := s.Token(context.Background(), &TokenRequest{Code: "x", Scope: PluginScope})
	wantPluginError(t, err, 429, "TOKEN_RATE_LIMITED")
}

// TestPluginServicePermissionGates 验证 Cookie 接口的登录/角色/参数校验顺序（不触 DB）。
func TestPluginServicePermissionGates(t *testing.T) {
	s := testPluginService()
	_, err := s.AuthorizeCode(context.Background(), validAuthorizeRequest(t))
	wantPluginError(t, err, 401, "UNAUTHENTICATED")

	_, err = s.AuthorizeCode(pluginStudentCtx(), &AuthorizeCodeRequest{})
	wantPluginError(t, err, 400, "RISK_ACCEPTANCE_REQUIRED")

	_, err = s.ListAuthorizations(context.Background())
	wantPluginError(t, err, 401, "UNAUTHENTICATED")

	_, err = s.AdminListAuthorizations(pluginStudentCtx(), &AdminListAuthorizationsRequest{})
	wantPluginError(t, err, 403, "PLUGIN_AUTHORIZATION_PERMISSION_DENIED")

	_, err = s.Revoke(context.Background(), &RevokeRequest{All: true})
	wantPluginError(t, err, 401, "UNAUTHENTICATED")

	_, err = s.Revoke(pluginStudentCtx(), &RevokeRequest{})
	wantPluginError(t, err, 400, "INVALID_REQUEST")

	_, err = s.Revoke(pluginStudentCtx(), &RevokeRequest{All: true, AuthorizationID: 9})
	wantPluginError(t, err, 400, "INVALID_REQUEST")
}

// TestPluginHashAndPlatform 验证 token 哈希格式与平台/提供方映射。
func TestPluginHashAndPlatform(t *testing.T) {
	hash := HashPluginToken("abc")
	if !strings.HasPrefix(hash, "sha256:") || len(hash) != len("sha256:")+64 {
		t.Fatalf("token hash 格式异常: %q", hash)
	}
	cases := map[string]string{"luogu": "LuoGu", "qoj": "QOJ", "": "LuoGu"}
	for provider, want := range cases {
		if got := PluginPlatform(provider); got != want {
			t.Fatalf("PluginPlatform(%q) = %q, want %q", provider, got, want)
		}
	}
	if _, err := normalizePluginPlatform("AtCoder"); err == nil {
		t.Fatal("非法平台应被拒绝")
	}
	if platform, err := normalizePluginPlatform(""); err != nil || platform != "LuoGu" {
		t.Fatalf("空平台应按洛谷处理, got=%q err=%v", platform, err)
	}
	_ = pluginCoachCtx() // 保留给后续后台接口测试使用
}

// fakeClientSyncRevoker 记录撤销授权后终止同步会话的调用（验证 P1-1 桥接）。
type fakeClientSyncRevoker struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (f *fakeClientSyncRevoker) RevokeClientSyncSessions(_ context.Context, userID int64, platform string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, platform)
	return f.err
}

// TestRevokeClientSyncSessionsBestEffort 验证撤销授权后按 user+platform 去重终止在途同步会话（P1-1）。
func TestRevokeClientSyncSessionsBestEffort(t *testing.T) {
	revoker := &fakeClientSyncRevoker{}
	rows := []model.PluginAuthorization{
		{UserID: 3, Platform: "LuoGu"},
		{UserID: 3, Platform: "LuoGu"}, // 同用户同平台去重
		{UserID: 3, Platform: "QOJ"},
	}
	revokeClientSyncSessionsBestEffort(context.Background(), revoker, rows)
	if len(revoker.calls) != 2 || revoker.calls[0] != "LuoGu" || revoker.calls[1] != "QOJ" {
		t.Fatalf("终止会话调用 = %v, want [LuoGu QOJ]", revoker.calls)
	}
	// nil revoker / 空行不得 panic。
	revokeClientSyncSessionsBestEffort(context.Background(), nil, rows)
	revokeClientSyncSessionsBestEffort(context.Background(), revoker, nil)
}
