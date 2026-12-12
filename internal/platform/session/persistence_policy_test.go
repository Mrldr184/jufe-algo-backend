package session_test

// 独立验证（t14）· 登录态持久化（ADR-001 + ADR-030 契约口径）。
//
// 期望来源（只读契约，不 import 实现细节）：
//   - api/openapi/components/security.yaml：普通会话 Cookie 无 Max-Age、空闲 30min 滑动 /
//     绝对 7d；remember=true 持久 Cookie（Max-Age ≈ 7d）、空闲 7d 滑动 / 绝对 30d；
//     两种形态都受 session_version 撤销（改密/停用/删号 → 旧 Cookie 立即失效）。
//   - public.yaml#LoginRequest.remember：可选，缺省 false。
//
// 这里只用公开构造器（session.NewManager/Options/Login/SlideNonRemember/
// RequireCurrentVersion）与 HTTP 状态观察行为；不测私有函数，也不把“调用了某个函数”
// 当断言。时间由注入 clock 驱动（scs 的 Cookie Max-Age/IdleTimeout 仍取墙钟，需要真实
// 墙钟的那条滑动上限用例单独用毫秒级窗口）。
//
// 真 PostgreSQL 的清理用例见 cleanup_integration_test.go（无 DSN 时 skip，skip≠通过）。

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/session"
)

// 契约常量（security.yaml / public.yaml），刻意不引用 session 包的导出版本：
// 测试要独立于实现，改了常量而契约没改时这里必须红。
const (
	policyOrdinaryIdle     = 30 * time.Minute
	policyOrdinaryLifetime = 7 * 24 * time.Hour
	policyRememberIdle     = 7 * 24 * time.Hour
	policyRememberLifetime = 30 * 24 * time.Hour
)

// policyRow is one stored session row.
type policyRow struct {
	data   []byte
	expiry time.Time
}

// policyStore is an scs.Store keyed by session.TokenHash; it expires rows against
// the injected "now" function, mirroring platform.sessions' "expiry > now()" read.
type policyStore struct {
	mu   sync.Mutex
	now  func() time.Time
	rows map[string]policyRow
}

func newPolicyStore(now func() time.Time) *policyStore {
	return &policyStore{now: now, rows: make(map[string]policyRow)}
}

func (s *policyStore) Delete(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows, session.TokenHash(token))
	return nil
}

func (s *policyStore) Find(token string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[session.TokenHash(token)]
	if !ok || !row.expiry.After(s.now()) {
		return nil, false, nil
	}
	return append([]byte(nil), row.data...), true, nil
}

func (s *policyStore) Commit(token string, data []byte, expiry time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[session.TokenHash(token)] = policyRow{data: append([]byte(nil), data...), expiry: expiry}
	return nil
}

// has reports whether the row still exists (any expiry).
func (s *policyStore) has(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.rows[session.TokenHash(token)]
	return ok
}

// policyHarness runs the production private middleware shape over one manager:
// LoadAndSave(SlideNonRemember(...)) with an authenticated-only terminal route.
type policyHarness struct {
	clk      *clock.Fixed
	store    *policyStore
	manager  *session.Manager
	csrf     string
	deadline time.Time // scs absolute deadline captured during the last login
}

func policyTestLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// newPolicyHarness builds a manager whose policy windows are driven by a fake clock.
func newPolicyHarness(t *testing.T) *policyHarness {
	t.Helper()
	clk := clock.NewFixed(time.Now().UTC().Truncate(time.Second))
	store := newPolicyStore(clk.Now)
	manager := session.NewManager(store, session.Options{
		CookieName: "jufe_sid", Secure: true, Clock: clk, Logger: policyTestLogger(),
	})
	return &policyHarness{clk: clk, store: store, manager: manager}
}

// newWallClockHarness builds a manager with short remember windows measured by the
// real wall clock: scs derives the cookie Max-Age and IdleTimeout from time.Now(),
// so only a real-time run can show that the idle slide stops at the absolute cap.
func newWallClockHarness(t *testing.T, idle, lifetime time.Duration) *policyHarness {
	t.Helper()
	store := newPolicyStore(time.Now)
	manager := session.NewManager(store, session.Options{
		CookieName: "jufe_sid", Clock: clock.System{},
		RememberIdle: idle, RememberLifetime: lifetime,
		Logger: policyTestLogger(),
	})
	return &policyHarness{store: store, manager: manager}
}

func (h *policyHarness) chain(next http.Handler) http.Handler {
	return h.manager.LoadAndSave(session.SlideNonRemember(h.manager)(next))
}

// authenticated is the terminal private route: 200 with a session, 401 without.
func (h *policyHarness) authenticated(w http.ResponseWriter, r *http.Request) {
	if h.manager.UserID(r.Context()) == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// login posts one login (reusing an existing cookie) and returns the Set-Cookie a
// browser would keep.
func (h *policyHarness) login(t *testing.T, existing *http.Cookie, remember bool) *http.Cookie {
	t.Helper()
	handler := h.chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		csrf, err := h.manager.Login(r.Context(), "user-1", 3, remember)
		if err != nil {
			t.Errorf("Login: %v", err)
		}
		h.csrf = csrf
		h.deadline = h.manager.Deadline(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/api/auth/session", nil)
	if existing != nil {
		request.AddCookie(existing)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == "jufe_sid" && cookie.Value != "" {
			return cookie
		}
	}
	t.Fatal("login did not set the session cookie")
	return nil
}

// status performs one authenticated request and returns its HTTP status.
func (h *policyHarness) status(t *testing.T, cookie *http.Cookie) int {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/private/probe", nil)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	h.chain(http.HandlerFunc(h.authenticated)).ServeHTTP(recorder, request)
	return recorder.Code
}

// statusWithVersionCheck runs the production revocation stage in front of the route.
func (h *policyHarness) statusWithVersionCheck(t *testing.T, cookie *http.Cookie, reader session.VersionReader) int {
	t.Helper()
	chain := h.manager.LoadAndSave(
		session.SlideNonRemember(h.manager)(
			session.RequireCurrentVersion(h.manager, reader, policyTestLogger())(http.HandlerFunc(h.authenticated))))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/private/probe", nil)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	chain.ServeHTTP(recorder, request)
	return recorder.Code
}

// logout runs one logout request through the middleware chain.
func (h *policyHarness) logout(t *testing.T, cookie *http.Cookie) {
	t.Helper()
	handler := h.chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := h.manager.Logout(r.Context()); err != nil {
			t.Errorf("Logout: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodDelete, "/api/auth/session", nil)
	request.AddCookie(cookie)
	handler.ServeHTTP(httptest.NewRecorder(), request)
}

// policyVersions is a controllable session.VersionReader.
type policyVersions struct {
	version int
	err     error
}

func (v policyVersions) SessionVersion(context.Context, string) (int, error) {
	return v.version, v.err
}

// ── 普通会话（不勾选 remember）───────────────────────────────────────────────

// TestPolicyOrdinaryCookieShape pins the ADR-001/contract cookie: browser-session
// cookie (no Max-Age, no Expires) with HttpOnly/Secure/SameSite=Lax/Path=/.
func TestPolicyOrdinaryCookieShape(t *testing.T) {
	h := newPolicyHarness(t)
	cookie := h.login(t, nil, false)

	if cookie.Name != "jufe_sid" || cookie.Value == "" {
		t.Fatalf("cookie = %s=%q, want a non-empty jufe_sid", cookie.Name, cookie.Value)
	}
	if cookie.MaxAge != 0 {
		t.Fatalf("MaxAge = %d, want 0 (browser-session cookie)", cookie.MaxAge)
	}
	if !cookie.Expires.IsZero() {
		t.Fatalf("Expires = %v, want zero", cookie.Expires)
	}
	if !cookie.HttpOnly {
		t.Error("cookie must be HttpOnly")
	}
	if !cookie.Secure {
		t.Error("cookie must be Secure (Options.Secure=true)")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite = %v, want Lax", cookie.SameSite)
	}
	if cookie.Path != "/" || cookie.Domain != "" {
		t.Errorf("cookie scope = path %q domain %q, want / and no Domain", cookie.Path, cookie.Domain)
	}
}

// TestPolicyOrdinaryIdleIsThirtyMinutesSliding covers「空闲 30 分钟滑动」.
func TestPolicyOrdinaryIdleIsThirtyMinutesSliding(t *testing.T) {
	h := newPolicyHarness(t)
	cookie := h.login(t, nil, false)
	if status := h.status(t, cookie); status != http.StatusOK {
		t.Fatalf("fresh session = %d, want 200", status)
	}

	// 20 分钟一次心跳：连续 40 分钟都活着，说明截止时间在滑动（单次窗口只有 30 分钟）。
	for i := 0; i < 2; i++ {
		h.clk.Advance(20 * time.Minute)
		if status := h.status(t, cookie); status != http.StatusOK {
			t.Fatalf("active session after %d minutes = %d, want 200", (i+1)*20, status)
		}
	}
	// 最后一次心跳后静默 31 分钟 > 30 分钟空闲窗口 → 401。
	h.clk.Advance(31 * time.Minute)
	if status := h.status(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("idle 31 minutes after the last request = %d, want 401", status)
	}
}

// TestPolicyOrdinaryAbsoluteExpiryAfterSevenDays covers「绝对 7 天」: activity every
// hour keeps the idle window alive but the login+7d cap still kills the session.
func TestPolicyOrdinaryAbsoluteExpiryAfterSevenDays(t *testing.T) {
	h := newPolicyHarness(t)
	cookie := h.login(t, nil, false)

	// 每 20 分钟一次心跳（小于 30 分钟空闲窗口），一直活跃到 6d23h40m。
	for elapsed := 20 * time.Minute; elapsed <= 6*24*time.Hour+23*time.Hour+40*time.Minute; elapsed += 20 * time.Minute {
		h.clk.Advance(20 * time.Minute)
		if status := h.status(t, cookie); status != http.StatusOK {
			t.Fatalf("active session at %v = %d, want 200", elapsed, status)
		}
	}
	// 6d23h59m：now+30min 会越过 7 天，截止时间应被夹到 login+7d。
	h.clk.Advance(19 * time.Minute)
	if status := h.status(t, cookie); status != http.StatusOK {
		t.Fatalf("session at 6d23h59m = %d, want 200", status)
	}
	// 7d+1m：空闲窗口（若未夹紧会是 7d+29m）还没到，绝对上限已过 → 401。
	h.clk.Advance(2 * time.Minute)
	if status := h.status(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("session after the 7 day cap = %d, want 401", status)
	}
}

// ── remember me 会话 ────────────────────────────────────────────────────────

// TestPolicyRememberCookieIsPersistentForSevenDays covers「持久 Cookie，Max-Age ≈ 7 天
// 且不超过 30 天绝对上限」.
func TestPolicyRememberCookieIsPersistentForSevenDays(t *testing.T) {
	h := newPolicyHarness(t)
	cookie := h.login(t, nil, true)

	if cookie.MaxAge <= 0 {
		t.Fatalf("MaxAge = %d, want a persistent cookie (remember me)", cookie.MaxAge)
	}
	maxAge := time.Duration(cookie.MaxAge) * time.Second
	if maxAge < policyRememberIdle-2*time.Minute || maxAge > policyRememberIdle+2*time.Minute {
		t.Fatalf("MaxAge = %v, want about %v", maxAge, policyRememberIdle)
	}
	if maxAge > policyRememberLifetime {
		t.Fatalf("MaxAge = %v, must not exceed the %v absolute cap", maxAge, policyRememberLifetime)
	}
	if cookie.Expires.IsZero() {
		t.Fatal("a persistent cookie must carry Expires")
	}
	// 绝对截止必须是 login+30d：只断言 Max-Age≈7d 无法发现「Lifetime 被误设成 7d」
	// 这类回归（Cookie 会看起来完全正常，但记住我永远撑不到 30 天）。
	if want := h.clk.Now().Add(policyRememberLifetime); h.deadline.Before(want.Add(-2*time.Minute)) || h.deadline.After(want.Add(2*time.Minute)) {
		t.Fatalf("absolute session deadline = %v, want about %v (login+30d)", h.deadline, want)
	}
	if drift := time.Until(cookie.Expires) - maxAge; drift > 5*time.Minute || drift < -5*time.Minute {
		t.Fatalf("Expires-MaxAge drift = %v, want within 5 minutes", drift)
	}
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Fatalf("persistent cookie lost the contract attributes: %+v", cookie)
	}
}

// TestPolicyRememberIdleIsSevenDays covers「空闲 7 天内 200，超过 7 天 401」.
func TestPolicyRememberIdleIsSevenDays(t *testing.T) {
	h := newPolicyHarness(t)
	cookie := h.login(t, nil, true)

	h.clk.Advance(6*24*time.Hour + 23*time.Hour)
	if status := h.status(t, cookie); status != http.StatusOK {
		t.Fatalf("remember session after 6d23h idle = %d, want 200", status)
	}
	h.clk.Advance(2 * time.Hour) // 已超过登录后 7 天
	if status := h.status(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("remember session after 7d1h = %d, want 401", status)
	}
}

// TestPolicyRememberAbsoluteExpiryIsThirtyDays covers「绝对 30 天到期 401」.
func TestPolicyRememberAbsoluteExpiryIsThirtyDays(t *testing.T) {
	h := newPolicyHarness(t)
	cookie := h.login(t, nil, true)
	h.clk.Advance(policyRememberLifetime + time.Minute)
	if status := h.status(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("remember session after 30d1m = %d, want 401 (absolute cap)", status)
	}
}

// TestPolicyRememberSlideStopsAtAbsoluteCap uses millisecond windows: scs takes the
// idle window and the absolute deadline from the wall clock, so a fake clock cannot
// show that the slide stops at the cap. Here each request must extend the session
// (proving the 7-day slide) yet the absolute deadline still ends it.
func TestPolicyRememberSlideStopsAtAbsoluteCap(t *testing.T) {
	const (
		idle     = 1200 * time.Millisecond
		lifetime = 3200 * time.Millisecond
		step     = 800 * time.Millisecond
	)
	h := newWallClockHarness(t, idle, lifetime)
	cookie := h.login(t, nil, true)

	// t≈0.8s：单次窗口 1.2s 内，200；随后滑到 2.0s。
	time.Sleep(step)
	if status := h.status(t, cookie); status != http.StatusOK {
		t.Fatalf("status at ~800ms = %d, want 200", status)
	}
	// t≈1.6s：已超过 1.2s 空闲窗口，仍 200 → 截止时间确实在滑动。
	time.Sleep(step)
	if status := h.status(t, cookie); status != http.StatusOK {
		t.Fatalf("status at ~1600ms = %d, want 200 (idle slide)", status)
	}
	// t≈2.4s：继续滑动，但离 3.2s 绝对上限越来越近。
	time.Sleep(step)
	if status := h.status(t, cookie); status != http.StatusOK {
		t.Fatalf("status at ~2400ms = %d, want 200", status)
	}
	// t≈3.3s：无上限时滑动会把截止推到 3.6s（仍 200）；有 3.2s 绝对上限则 401。
	time.Sleep(step + 100*time.Millisecond)
	if status := h.status(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("status at ~3300ms = %d, want 401 (absolute cap 3200ms)", status)
	}
}

// TestPolicyReloginWithoutRememberReturnsToSessionCookie proves remember is a
// per-login choice, not sticky: logging in again without it drops the persistent
// cookie again (a shared computer must not keep a browser-session-only login).
func TestPolicyReloginWithoutRememberReturnsToSessionCookie(t *testing.T) {
	h := newPolicyHarness(t)
	remembered := h.login(t, nil, true)
	if remembered.MaxAge <= 0 {
		t.Fatalf("remember login MaxAge = %d, want a persistent cookie", remembered.MaxAge)
	}

	plain := h.login(t, remembered, false)
	if plain.MaxAge != 0 || !plain.Expires.IsZero() {
		t.Fatalf("relogin cookie = MaxAge %d Expires %v, want a session cookie", plain.MaxAge, plain.Expires)
	}
	if status := h.status(t, plain); status != http.StatusOK {
		t.Fatalf("relogin session = %d, want 200", status)
	}
}

// ── 撤销：轮换 / 登出 / 改密·停用·删号 ─────────────────────────────────────

// TestPolicyLoginRotatesSessionToken covers「登录成功轮换 session id（旧 token 失效）」.
func TestPolicyLoginRotatesSessionToken(t *testing.T) {
	h := newPolicyHarness(t)
	first := h.login(t, nil, false)
	firstCSRF := h.csrf
	second := h.login(t, first, false)

	if first.Value == second.Value {
		t.Fatal("login must rotate the session token")
	}
	if firstCSRF == "" || h.csrf == "" || firstCSRF == h.csrf {
		t.Fatalf("login must issue a fresh CSRF token (before=%q after=%q)", firstCSRF, h.csrf)
	}
	if status := h.status(t, first); status != http.StatusUnauthorized {
		t.Fatalf("pre-login cookie = %d, want 401 (rotated away)", status)
	}
	if status := h.status(t, second); status != http.StatusOK {
		t.Fatalf("rotated cookie = %d, want 200", status)
	}
}

// TestPolicyLogoutInvalidatesCookie covers「登出后旧 Cookie 401」（两种形态同样生效）.
func TestPolicyLogoutInvalidatesCookie(t *testing.T) {
	for _, remember := range []bool{false, true} {
		name := "ordinary"
		if remember {
			name = "remember"
		}
		t.Run(name, func(t *testing.T) {
			h := newPolicyHarness(t)
			cookie := h.login(t, nil, remember)
			if status := h.status(t, cookie); status != http.StatusOK {
				t.Fatalf("before logout = %d, want 200", status)
			}
			h.logout(t, cookie)
			if status := h.status(t, cookie); status != http.StatusUnauthorized {
				t.Fatalf("after logout = %d, want 401", status)
			}
			if h.store.has(cookie.Value) {
				t.Fatal("logout must destroy the server-side session row")
			}
		})
	}
}

// TestPolicyVersionBumpInvalidatesBothShapes covers「改密/停用/删号后旧 Cookie 401」:
// the two login shapes are revoked by the same session_version check.
func TestPolicyVersionBumpInvalidatesBothShapes(t *testing.T) {
	shapes := []struct {
		name     string
		remember bool
	}{
		{"ordinary", false},
		{"remember", true},
	}
	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			h := newPolicyHarness(t)
			cookie := h.login(t, nil, shape.remember)

			if status := h.statusWithVersionCheck(t, cookie, policyVersions{version: 3}); status != http.StatusOK {
				t.Fatalf("current session_version = %d, want 200", status)
			}
			// 改密/停用/删号都会把 iam.users.session_version 加一。
			if status := h.statusWithVersionCheck(t, cookie, policyVersions{version: 4}); status != http.StatusUnauthorized {
				t.Fatalf("bumped session_version = %d, want 401", status)
			}
			// 被撤销的会话在服务端销毁，重复使用旧 Cookie 仍然 401。
			if status := h.statusWithVersionCheck(t, cookie, policyVersions{version: 4}); status != http.StatusUnauthorized {
				t.Fatalf("replayed revoked cookie = %d, want 401", status)
			}
		})
	}
}

// TestPolicyDeletedUserInvalidatesRememberSession covers the hard-deleted account
// branch (iam reports ErrSessionUserGone) for the long-lived session.
func TestPolicyDeletedUserInvalidatesRememberSession(t *testing.T) {
	h := newPolicyHarness(t)
	cookie := h.login(t, nil, true)
	if status := h.statusWithVersionCheck(t, cookie, policyVersions{err: session.ErrSessionUserGone}); status != http.StatusUnauthorized {
		t.Fatalf("session of a deleted user = %d, want 401", status)
	}
	// 会话被销毁后，下一跳不会再命中用户表（匿名放行由路由决定，这里仍 401）。
	if status := h.statusWithVersionCheck(t, cookie, policyVersions{version: 3}); status != http.StatusUnauthorized {
		t.Fatalf("replayed cookie of a deleted user = %d, want 401", status)
	}
}
