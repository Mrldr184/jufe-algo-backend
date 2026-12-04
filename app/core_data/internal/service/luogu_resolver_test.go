package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func TestResolveNumericLuoguUIDPassthrough(t *testing.T) {
	u, ok := resolveNumericLuoguUID("123456")
	if !ok || u.UID != "123456" || u.Username != "123456" {
		t.Fatalf("resolveNumericLuoguUID(123456) = (%+v,%v), want UID=123456", u, ok)
	}
	if _, ok := resolveNumericLuoguUID("0"); ok {
		t.Fatal("0 should not be a valid Luogu UID")
	}
	if _, ok := resolveNumericLuoguUID("kkksc03"); ok {
		t.Fatal("username should not match numeric passthrough")
	}
}

// TestParseLuoguSearchBodyRequiresExactMatch 锁死 B12 修复：
// 只接受大小写不敏感精确匹配，搜索只返回 1 个近似结果时绝不模糊兜底（搜 abc 不能绑成 abcdef）。
func TestParseLuoguSearchBodyRequiresExactMatch(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		query string
		want  string // 期望 UID，空表示应解析失败
	}{
		{name: "大小写不敏感精确匹配", body: `{"users":[{"uid":1,"name":"KkkSc03"}]}`, query: "kkksc03", want: "1"},
		{name: "多条结果只取精确匹配", body: `{"users":[{"uid":2,"name":"kkksc03_fan"},{"uid":1,"name":"kkksc03"}]}`, query: "kkksc03", want: "1"},
		{name: "单结果近似不兜底", body: `{"users":[{"uid":7,"name":"abcdef"}]}`, query: "abc", want: ""},
		{name: "首尾空格归一后比较", body: `{"users":[{"uid":9,"name":" tourist "}]}`, query: "tourist", want: "9"},
		{name: "空结果", body: `{"users":[]}`, query: "abc", want: ""},
		{name: "非法 JSON", body: `{`, query: "abc", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseLuoguSearchBody([]byte(tc.body), tc.query)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("parseLuoguSearchBody(%s, %s) = %+v, want error", tc.body, tc.query, got)
				}
				return
			}
			if err != nil || got.UID != tc.want {
				t.Fatalf("parseLuoguSearchBody(%s, %s) = (%+v,%v), want UID %s", tc.body, tc.query, got, err, tc.want)
			}
		})
	}
}

func TestResolveLuoguIdentityViaSearchAndCache(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		switch r.URL.Query().Get("keyword") {
		case "kkksc03":
			_, _ = w.Write([]byte(`{"users":[{"uid":1,"name":"kkksc03"},{"uid":2,"name":"kkksc03_fan"}]}`))
		case "abc":
			// 单结果近似：修复前会被模糊兜底成 abcdef，修复后必须报 not found。
			_, _ = w.Write([]byte(`{"users":[{"uid":7,"name":"abcdef"}]}`))
		case "ghost":
			_, _ = w.Write([]byte(`{"users":[]}`))
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()

	oldURL := luoguSearchURLFormat
	luoguSearchURLFormat = srv.URL + "/api/user/search?keyword=%s"
	luoguResolverCache.reset()
	t.Cleanup(func() {
		luoguSearchURLFormat = oldURL
		luoguResolverCache.reset()
	})

	svc := &SpiderService{}
	first, err := svc.resolveLuoguIdentity(context.Background(), 101, "kkksc03")
	if err != nil {
		t.Fatalf("resolveLuoguIdentity(kkksc03) failed: %v", err)
	}
	if first.UID != "1" || first.Username != "kkksc03" {
		t.Fatalf("got %+v, want UID=1", first)
	}

	// 第二次应命中内存缓存，不再请求上游（大小写不敏感命中同一 key）
	second, err := svc.resolveLuoguIdentity(context.Background(), 101, "KKKSC03")
	if err != nil || second.UID != "1" {
		t.Fatalf("cached lookup = (%+v,%v), want UID=1", second, err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("upstream hits = %d, want 1 (cached)", got)
	}

	// 单结果近似不能再被模糊绑定
	if _, err := svc.resolveLuoguIdentity(context.Background(), 104, "abc"); err == nil {
		t.Fatal("单结果近似用户名不应被模糊绑定（B12）")
	}
	// 不存在用户返回 404
	if _, err := svc.resolveLuoguIdentity(context.Background(), 102, "ghost"); err == nil {
		t.Fatal("expected error for unknown Luogu username")
	}
	// 非法字符直接返回 400
	if _, err := svc.resolveLuoguIdentity(context.Background(), 103, "bad user!"); err == nil {
		t.Fatal("expected error for invalid characters")
	}
}

// TestLuoguResolverCacheCapacityAndEviction 验证缓存超过 500 条时淘汰最老写入项（B12）。
func TestLuoguResolverCacheCapacityAndEviction(t *testing.T) {
	cache := &luoguResolverCacheStore{entries: make(map[string]luoguResolverCacheEntry)}
	now := time.Now()
	for i := 0; i < luoguResolverCacheMax; i++ {
		key := fmt.Sprintf("user-%03d", i)
		cache.store(key, luoguResolvedUser{UID: fmt.Sprintf("%d", i), Username: key}, now)
	}
	if got := cache.len(); got != luoguResolverCacheMax {
		t.Fatalf("cache len = %d, want %d", got, luoguResolverCacheMax)
	}
	cache.store("overflow", luoguResolvedUser{UID: "999", Username: "overflow"}, now)
	if got := cache.len(); got != luoguResolverCacheMax {
		t.Fatalf("cache len after overflow = %d, want %d（不得超过上限）", got, luoguResolverCacheMax)
	}
	if _, ok := cache.load("user-000", now); ok {
		t.Fatal("最老写入项应被淘汰")
	}
	if _, ok := cache.load("user-001", now); !ok {
		t.Fatal("非最老写入项不应被淘汰")
	}
	if _, ok := cache.load("overflow", now); !ok {
		t.Fatal("最新写入项必须保留")
	}
}

// TestLuoguResolverCachePrunesExpiredOnStore 验证写入时顺带清理过期项（B12）。
func TestLuoguResolverCachePrunesExpiredOnStore(t *testing.T) {
	cache := &luoguResolverCacheStore{entries: make(map[string]luoguResolverCacheEntry)}
	now := time.Now()
	cache.store("expired", luoguResolvedUser{UID: "1"}, now.Add(-2*luoguResolverCacheTTL))
	cache.store("fresh", luoguResolvedUser{UID: "2"}, now)
	if got := cache.len(); got != 1 {
		t.Fatalf("cache len = %d, want 1（写入时应清理过期项）", got)
	}
	if _, ok := cache.load("expired", now); ok {
		t.Fatal("过期项不应命中")
	}
	if _, ok := cache.load("fresh", now); !ok {
		t.Fatal("有效项应命中")
	}
}

// TestLuoguResolverCacheExpiry 验证 TTL 到期后缓存失效。
func TestLuoguResolverCacheExpiry(t *testing.T) {
	cache := &luoguResolverCacheStore{entries: make(map[string]luoguResolverCacheEntry)}
	now := time.Now()
	cache.store("kkksc03", luoguResolvedUser{UID: "1"}, now)
	if _, ok := cache.load("kkksc03", now.Add(luoguResolverCacheTTL-time.Second)); !ok {
		t.Fatal("TTL 内应命中")
	}
	if _, ok := cache.load("kkksc03", now.Add(luoguResolverCacheTTL)); ok {
		t.Fatal("TTL 到期后不应命中")
	}
}

// TestFetchLuoguUserBySearchUsesIsolatedCookieJar 验证每次搜索新建独立 CookieJar（B12）：
// 第二次请求绝不能携带第一次响应种下的洛谷会话 Cookie。
func TestFetchLuoguUserBySearchUsesIsolatedCookieJar(t *testing.T) {
	var mu sync.Mutex
	var cookieHeaders []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cookieHeaders = append(cookieHeaders, r.Header.Get("Cookie"))
		mu.Unlock()
		query := r.URL.Query().Get("keyword")
		http.SetCookie(w, &http.Cookie{Name: "luogu_session", Value: "server-side-" + query, Path: "/"})
		_, _ = w.Write([]byte(fmt.Sprintf(`{"users":[{"uid":1,"name":%q}]}`, query)))
	}))
	defer srv.Close()

	oldURL := luoguSearchURLFormat
	luoguSearchURLFormat = srv.URL + "/api/user/search?keyword=%s"
	t.Cleanup(func() { luoguSearchURLFormat = oldURL })

	for _, query := range []string{"userone", "usertwo"} {
		if _, err := fetchLuoguUserBySearch(context.Background(), query); err != nil {
			t.Fatalf("fetchLuoguUserBySearch(%s) failed: %v", query, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(cookieHeaders) != 2 {
		t.Fatalf("upstream hits = %d, want 2", len(cookieHeaders))
	}
	if cookieHeaders[1] != "" {
		t.Fatalf("第二次搜索复用了 CookieJar（Cookie=%q），必须每次新建独立 CookieJar", cookieHeaders[1])
	}
}

// TestLuoguResolverSwitchDisabled 验证显式开关关闭时解析接口返回明确错误（不发起网络请求）。
func TestLuoguResolverSwitchDisabled(t *testing.T) {
	t.Setenv(luoguResolverEnabledEnv, "false")
	if luoguResolverEnabled() {
		t.Fatal("LUOGU_RESOLVE_USER_ENABLED=false 时 luoguResolverEnabled() 必须为 false")
	}
	s := &SpiderService{}
	_, err := s.resolveLuoguIdentity(context.Background(), 1, "alice")
	if err == nil {
		t.Fatal("关闭开关后解析必须返回错误")
	}
	if reason := kerrors.Reason(err); reason != "LUOGU_RESOLVER_DISABLED" {
		t.Fatalf("reason = %q, want LUOGU_RESOLVER_DISABLED", reason)
	}
	if code := int(kerrors.Code(err)); code != 503 {
		t.Fatalf("code = %d, want 503", code)
	}
	// 默认（未配置）必须开启，避免误关。
	t.Setenv(luoguResolverEnabledEnv, "")
	if !luoguResolverEnabled() {
		t.Fatal("开关未配置时默认必须开启")
	}
}
