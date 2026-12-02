package auth

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/transport"
	jwt5 "github.com/golang-jwt/jwt/v5"
)

// 仅单测使用的低熵占位密钥（32 字符），不是真实密钥；
// 故意不做成高熵字面量，避免被 CI 的 gitleaks 判成 generic-api-key。
var testJWTSecret = strings.Repeat("test", 8)

// testHeader 让 net/http 的 Header 满足 transport.Header 接口（补 Keys）。
type testHeader http.Header

func (h testHeader) Get(key string) string      { return http.Header(h).Get(key) }
func (h testHeader) Set(key, value string)      { http.Header(h).Set(key, value) }
func (h testHeader) Add(key, value string)      { http.Header(h).Add(key, value) }
func (h testHeader) Values(key string) []string { return http.Header(h).Values(key) }
func (h testHeader) Keys() []string {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	return keys
}

// testTransport 模拟 Kratos HTTP 服务端 transport，供 parsePayload 读取 Authorization。
type testTransport struct {
	header testHeader
}

func (t *testTransport) Kind() transport.Kind            { return transport.KindHTTP }
func (t *testTransport) Endpoint() string                { return "http://127.0.0.1:0" }
func (t *testTransport) Operation() string               { return "/test" }
func (t *testTransport) RequestHeader() transport.Header { return t.header }
func (t *testTransport) ReplyHeader() transport.Header   { return t.header }

func contextWithBearer(token string) context.Context {
	header := testHeader{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	return transport.NewServerContext(context.Background(), &testTransport{header: header})
}

func signHS256(t *testing.T, secret string, claims jwt5.MapClaims) string {
	t.Helper()
	signed, err := jwt5.NewWithClaims(jwt5.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign HS256 token: %v", err)
	}
	return signed
}

func validClaims() jwt5.MapClaims {
	now := time.Now()
	return jwt5.MapClaims{
		"userId":   uint(42),
		"username": "alice",
		"name":     "Alice",
		"email":    "alice@example.com",
		"roleId":   1,
		"exp":      now.Add(time.Hour).Unix(),
		"nbf":      now.Add(-time.Minute).Unix(),
	}
}

func resetJWTSecret(t *testing.T) {
	t.Helper()
	InitJWTSecret(nil)
	t.Cleanup(func() { InitJWTSecret(nil) })
}

// 未初始化密钥时，即使 token 本身合法也必须返回 nil。
func TestParsePayloadWithoutInit(t *testing.T) {
	resetJWTSecret(t)
	token := signHS256(t, testJWTSecret, validClaims())
	ctx := contextWithBearer(token)
	if got := parsePayload(ctx); got != nil {
		t.Fatalf("未初始化密钥时 parsePayload = %+v, want nil", got)
	}
	if got := GetCurrentUser(ctx); got != nil {
		t.Fatalf("未初始化密钥时 GetCurrentUser = %+v, want nil", got)
	}
	if got := GetCurrentUserId(ctx); got != 0 {
		t.Fatalf("未初始化密钥时 GetCurrentUserId = %d, want 0", got)
	}
}

// InitJWTSecret(nil) 必须能重置密钥。
func TestInitJWTSecretReset(t *testing.T) {
	resetJWTSecret(t)
	InitJWTSecret([]byte(testJWTSecret))
	token := signHS256(t, testJWTSecret, validClaims())
	if got := parsePayload(contextWithBearer(token)); got == nil {
		t.Fatal("初始化密钥后合法 token 应解析成功，实际为 nil")
	}
	InitJWTSecret(nil)
	if got := parsePayload(contextWithBearer(token)); got != nil {
		t.Fatalf("重置密钥后 parsePayload = %+v, want nil", got)
	}
}

// 伪造 / 错误签名 / 被篡改的 token 必须返回 nil。
func TestParsePayloadRejectsForgedSignature(t *testing.T) {
	resetJWTSecret(t)
	InitJWTSecret([]byte(testJWTSecret))

	// 用错误密钥签名
	wrongSecretToken := signHS256(t, strings.Repeat("b", 32), validClaims())
	// 篡改 payload 段（保留原签名）
	valid := signHS256(t, testJWTSecret, validClaims())
	parts := strings.Split(valid, ".")
	if len(parts) != 3 {
		t.Fatalf("token 段数异常: %q", valid)
	}
	tampered := parts[0] + "." + parts[1] + "x." + parts[2]
	// 无签名（签名段为空）
	unsigned := parts[0] + "." + parts[1] + "."

	cases := map[string]string{
		"错误密钥签名":      wrongSecretToken,
		"payload 被篡改": tampered,
		"无签名":         unsigned,
	}
	for name, token := range cases {
		if got := parsePayload(contextWithBearer(token)); got != nil {
			t.Fatalf("%s: parsePayload = %+v, want nil", name, got)
		}
	}
}

// 合法 HS256 token 解析成功且字段完整。
func TestParsePayloadAcceptsValidHS256(t *testing.T) {
	resetJWTSecret(t)
	InitJWTSecret([]byte(testJWTSecret))
	ctx := contextWithBearer(signHS256(t, testJWTSecret, validClaims()))

	pd := parsePayload(ctx)
	if pd == nil {
		t.Fatal("合法 token 应解析成功，实际为 nil")
	}
	if pd.UserID != 42 || pd.Username != "alice" || pd.Name != "Alice" || pd.Email != "alice@example.com" || pd.RoleID != 1 {
		t.Fatalf("解析字段不符: %+v", pd)
	}
	if pd.ExpiresAt == nil || pd.NotBefore == nil {
		t.Fatalf("exp/nbf 未解析: %+v", pd.RegisteredClaims)
	}
	if !VerifyAdmin(ctx) || GetCurrentUserId(ctx) != 42 {
		t.Fatal("合法 token 应通过 VerifyAdmin / GetCurrentUserId")
	}
}

// 过期 token 返回 nil。
func TestParsePayloadRejectsExpired(t *testing.T) {
	resetJWTSecret(t)
	InitJWTSecret([]byte(testJWTSecret))
	claims := validClaims()
	claims["exp"] = time.Now().Add(-time.Hour).Unix()
	claims["nbf"] = time.Now().Add(-2 * time.Hour).Unix()
	if got := parsePayload(contextWithBearer(signHS256(t, testJWTSecret, claims))); got != nil {
		t.Fatalf("过期 token parsePayload = %+v, want nil", got)
	}
}

// 尚未生效（nbf 在未来）的 token 返回 nil。
func TestParsePayloadRejectsNotYetValid(t *testing.T) {
	resetJWTSecret(t)
	InitJWTSecret([]byte(testJWTSecret))
	claims := validClaims()
	claims["nbf"] = time.Now().Add(time.Hour).Unix()
	if got := parsePayload(contextWithBearer(signHS256(t, testJWTSecret, claims))); got != nil {
		t.Fatalf("nbf 未生效 token parsePayload = %+v, want nil", got)
	}
}

// alg=none 的 token 返回 nil（防算法降级）。
func TestParsePayloadRejectsAlgNone(t *testing.T) {
	resetJWTSecret(t)
	InitJWTSecret([]byte(testJWTSecret))
	noneToken, err := jwt5.NewWithClaims(jwt5.SigningMethodNone, validClaims()).
		SignedString(jwt5.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("构造 alg=none token 失败: %v", err)
	}
	if got := parsePayload(contextWithBearer(noneToken)); got != nil {
		t.Fatalf("alg=none token parsePayload = %+v, want nil", got)
	}
}

// 缺少 transport 上下文时不 panic，直接返回 nil。
func TestParsePayloadWithoutTransport(t *testing.T) {
	resetJWTSecret(t)
	InitJWTSecret([]byte(testJWTSecret))
	if got := parsePayload(context.Background()); got != nil {
		t.Fatalf("无 transport 上下文 parsePayload = %+v, want nil", got)
	}
}

// 并发读取 / 重置密钥不应触发 data race（配合 go test -race 验证）。
func TestJWTSecretConcurrentAccess(t *testing.T) {
	resetJWTSecret(t)
	InitJWTSecret([]byte(testJWTSecret))
	token := signHS256(t, testJWTSecret, validClaims())

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				InitJWTSecret([]byte(testJWTSecret))
				InitJWTSecret(nil)
			}
		}
	}()
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				// 密钥可能被并发清空，只要求不 panic、不产生竞态。
				_ = parsePayload(contextWithBearer(token))
				_ = GetCurrentUserId(contextWithBearer(token))
			}
		}()
	}
	close(stop)
	wg.Wait()
}
