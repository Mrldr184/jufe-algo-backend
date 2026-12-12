package session_test

// ADR-030 behaviour: two session shapes behind one manager.
//
// scs keeps ONE idle window (the remember one here) and derives every expiry as
// min(session deadline, now+IdleTimeout), so these tests drive the clock instead of
// waiting: the fake store mirrors the production SQL predicate (expiry > now()).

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

// clockStore is an scs.Store that expires rows against the injected clock, like
// platform.sessions does with "WHERE expiry > now()".
type clockStore struct {
	mu      sync.Mutex
	clk     *clock.Fixed
	entries map[string]clockEntry
}

type clockEntry struct {
	data   []byte
	expiry time.Time
}

func newClockStore(clk *clock.Fixed) *clockStore {
	return &clockStore{clk: clk, entries: make(map[string]clockEntry)}
}

func (s *clockStore) Delete(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, session.TokenHash(token))
	return nil
}

func (s *clockStore) Find(token string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[session.TokenHash(token)]
	if !ok || !entry.expiry.After(s.clk.Now()) {
		return nil, false, nil
	}
	return entry.data, true, nil
}

func (s *clockStore) Commit(token string, data []byte, expiry time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := make([]byte, len(data))
	copy(stored, data)
	s.entries[session.TokenHash(token)] = clockEntry{data: stored, expiry: expiry}
	return nil
}

// entry reports what the store currently holds for one token.
func (s *clockStore) entry(token string) (clockEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[session.TokenHash(token)]
	return entry, ok
}

// sessionHarness runs the production middleware order over a clocked store.
type sessionHarness struct {
	clk     *clock.Fixed
	store   *clockStore
	manager *session.Manager
	csrf    string
}

func newSessionHarness(t *testing.T) *sessionHarness {
	t.Helper()
	// Start at the real wall clock: scs derives the cookie Max-Age from time.Until(),
	// and the fake store compares against the injected clock.
	clk := clock.NewFixed(time.Now().UTC().Truncate(time.Second))
	store := newClockStore(clk)
	manager := session.NewManager(store, session.Options{
		CookieName: testCookieName,
		Clock:      clk,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return &sessionHarness{clk: clk, store: store, manager: manager}
}

// privateHandler is the minimal private route: 401 without a session, 200 with one.
func (h *sessionHarness) privateHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.manager.UserID(r.Context()) == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

func (h *sessionHarness) chain(next http.Handler) http.Handler {
	return h.manager.LoadAndSave(session.SlideNonRemember(h.manager)(next))
}

// login posts one login (optionally reusing an existing cookie) and returns the
// Set-Cookie the browser would keep.
func (h *sessionHarness) login(t *testing.T, existing *http.Cookie, remember bool) *http.Cookie {
	t.Helper()
	handler := h.chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		csrf, err := h.manager.Login(r.Context(), "user-1", 3, remember)
		if err != nil {
			t.Errorf("login: %v", err)
		}
		h.csrf = csrf
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/login", nil)
	if existing != nil {
		request.AddCookie(existing)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	cookie := findCookie(recorder.Result().Cookies())
	if cookie == nil {
		t.Fatal("login produced no session cookie")
	}
	return cookie
}

// get performs one private request with the given cookie.
func (h *sessionHarness) get(t *testing.T, cookie *http.Cookie) int {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/private", nil)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	h.chain(h.privateHandler()).ServeHTTP(recorder, request)
	return recorder.Code
}

// TestOrdinaryLoginIsSessionCookieWithThirtyMinuteIdle covers the default shape: no
// Max-Age, 30 minute sliding idle, and a 31 minute gap logs the browser out.
func TestOrdinaryLoginIsSessionCookieWithThirtyMinuteIdle(t *testing.T) {
	h := newSessionHarness(t)
	cookie := h.login(t, nil, false)
	if cookie.MaxAge != 0 {
		t.Fatalf("MaxAge = %d, want 0 (session cookie)", cookie.MaxAge)
	}
	if !cookie.Expires.IsZero() {
		t.Fatalf("Expires = %v, want zero (session cookie)", cookie.Expires)
	}
	if status := h.get(t, cookie); status != http.StatusOK {
		t.Fatalf("fresh session status = %d, want 200", status)
	}

	// 29 minutes of silence stay inside the window...
	h.clk.Advance(29 * time.Minute)
	if status := h.get(t, cookie); status != http.StatusOK {
		t.Fatalf("after 29 minutes idle status = %d, want 200", status)
	}
	// ...and 31 minutes of silence expire it.
	h.clk.Advance(31 * time.Minute)
	if status := h.get(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("after 31 minutes idle status = %d, want 401", status)
	}
}

// TestRememberLoginIssuesSevenDayCookie proves the persistent cookie exists and that
// its Max-Age is the remember window, never the 30 day absolute cap.
func TestRememberLoginIssuesSevenDayCookie(t *testing.T) {
	h := newSessionHarness(t)
	cookie := h.login(t, nil, true)
	if cookie.MaxAge <= 0 {
		t.Fatalf("MaxAge = %d, want a persistent cookie", cookie.MaxAge)
	}
	maxAge := time.Duration(cookie.MaxAge) * time.Second
	if maxAge < session.RememberIdle-time.Minute || maxAge > session.RememberIdle+time.Minute {
		t.Fatalf("MaxAge = %v, want about %v (remember idle)", maxAge, session.RememberIdle)
	}
	if maxAge > session.RememberLifetime {
		t.Fatalf("MaxAge = %v, must not exceed the %v absolute cap", maxAge, session.RememberLifetime)
	}
	entry, ok := h.store.entry(cookie.Value)
	if !ok {
		t.Fatal("remember session not stored")
	}
	if limit := h.clk.Now().Add(session.RememberLifetime); entry.expiry.After(limit) {
		t.Fatalf("stored expiry = %v, must not exceed login+30d = %v", entry.expiry, limit)
	}
}

// TestRememberSessionIdleWindowIsSevenDays keeps the long session alive past the
// ordinary 30 minutes and kills it after the 7 day remember window.
func TestRememberSessionIdleWindowIsSevenDays(t *testing.T) {
	h := newSessionHarness(t)
	cookie := h.login(t, nil, true)

	h.clk.Advance(6 * 24 * time.Hour)
	if status := h.get(t, cookie); status != http.StatusOK {
		t.Fatalf("after 6 days idle status = %d, want 200", status)
	}
	h.clk.Advance(2 * 24 * time.Hour)
	if status := h.get(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("after 8 days idle status = %d, want 401", status)
	}
}

// TestRememberSessionUsesTheThirtyDayManagerCap pins the manager-level windows: scs
// derives the absolute cap from Lifetime and the sliding window from IdleTimeout, so
// both must carry the remember values (a 7 day Lifetime would silently cap the
// persistent cookie at one week).
func TestRememberSessionUsesTheThirtyDayManagerCap(t *testing.T) {
	h := newSessionHarness(t)
	if h.manager.Lifetime != session.RememberLifetime {
		t.Fatalf("manager Lifetime = %v, want %v (absolute cap)", h.manager.Lifetime, session.RememberLifetime)
	}
	if h.manager.IdleTimeout != session.RememberIdle {
		t.Fatalf("manager IdleTimeout = %v, want %v (cookie Max-Age window)", h.manager.IdleTimeout, session.RememberIdle)
	}
	cookie := h.login(t, nil, true)
	h.clk.Advance(session.RememberLifetime + time.Minute)
	if status := h.get(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("after 30 days status = %d, want 401", status)
	}
}

// TestOrdinarySlideIsCappedAtSevenDays proves an active ordinary session cannot slide
// forever: the deadline is clamped to login+SessionLifetime.
func TestOrdinarySlideIsCappedAtSevenDays(t *testing.T) {
	h := newSessionHarness(t)
	loginAt := h.clk.Now()
	cookie := h.login(t, nil, false)

	// Click every 20 minutes until just before the cap: from here on now+30min would
	// cross login+7d, so only the clamp can still move the deadline.
	for elapsed := time.Duration(0); elapsed < session.SessionLifetime-20*time.Minute; elapsed += 20 * time.Minute {
		h.clk.Advance(20 * time.Minute)
		if status := h.get(t, cookie); status != http.StatusOK {
			t.Fatalf("active ordinary session at %v after login status = %d, want 200", elapsed, status)
		}
	}
	if status := h.get(t, cookie); status != http.StatusOK {
		t.Fatalf("active ordinary session status = %d, want 200", status)
	}
	entry, ok := h.store.entry(cookie.Value)
	if !ok {
		t.Fatal("ordinary session not stored")
	}
	if limit := loginAt.Add(session.SessionLifetime); entry.expiry.After(limit) {
		t.Fatalf("stored expiry = %v, must not exceed login+7d = %v", entry.expiry, limit)
	}

	// Past the cap the row is dead even though the user kept clicking.
	h.clk.Advance(2 * time.Hour)
	if status := h.get(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("after the 7 day cap status = %d, want 401", status)
	}
}

// TestLoginRotatesTheTokenAndDropsTheOldRow turns the old "rotates" name into a real
// assertion: the pre-login token must disappear from the store (fixation defence).
func TestLoginRotatesTheTokenAndDropsTheOldRow(t *testing.T) {
	h := newSessionHarness(t)
	first := h.login(t, nil, false)
	firstCSRF := h.csrf
	second := h.login(t, first, false)

	if first.Value == second.Value {
		t.Fatal("login must rotate the session token")
	}
	if _, ok := h.store.entry(first.Value); ok {
		t.Fatal("the pre-login token must be deleted from the store")
	}
	if _, ok := h.store.entry(second.Value); !ok {
		t.Fatal("the rotated token must be stored")
	}
	if firstCSRF == h.csrf {
		t.Fatal("login must issue a fresh CSRF token")
	}
	if status := h.get(t, first); status != http.StatusUnauthorized {
		t.Fatalf("old cookie status = %d, want 401", status)
	}
	if status := h.get(t, second); status != http.StatusOK {
		t.Fatalf("rotated cookie status = %d, want 200", status)
	}
}

// TestRememberSessionStillRespectsSessionVersion proves the long-lived cookie is still
// revocable: a bumped session_version (password change / disable / delete) kills it.
func TestRememberSessionStillRespectsSessionVersion(t *testing.T) {
	h := newSessionHarness(t)
	cookie := h.login(t, nil, true)
	reader := fakeVersions{version: 4} // login stamped 3
	chain := h.manager.LoadAndSave(
		session.SlideNonRemember(h.manager)(
			session.RequireCurrentVersion(h.manager, reader, nil)(h.privateHandler())))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/private", nil)
	request.AddCookie(cookie)
	chain.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("stale remember session status = %d, want 401", recorder.Code)
	}
	if _, ok := h.store.entry(cookie.Value); ok {
		t.Fatal("the revoked remember session must be destroyed server-side")
	}
}

// TestReloginWithoutRememberReturnsToSessionCookie proves the flag is per login, not
// per session: a second login without remember must drop __rememberMe again, otherwise
// the browser would keep a persistent cookie the user did not ask for.
func TestReloginWithoutRememberReturnsToSessionCookie(t *testing.T) {
	h := newSessionHarness(t)
	remembered := h.login(t, nil, true)
	if remembered.MaxAge <= 0 {
		t.Fatalf("remember login MaxAge = %d, want a persistent cookie", remembered.MaxAge)
	}
	plain := h.login(t, remembered, false)
	if plain.MaxAge != 0 {
		t.Fatalf("MaxAge = %d, want 0 after logging in without remember", plain.MaxAge)
	}
	if !plain.Expires.IsZero() {
		t.Fatalf("Expires = %v, want zero after logging in without remember", plain.Expires)
	}
	if h.manager.Remembered(contextWithSession(t, h, plain)) {
		t.Fatal("the session must not stay flagged as remember me")
	}
}

// contextWithSession loads one cookie session and returns the request context the
// middleware chain would hand to a handler.
func contextWithSession(t *testing.T, h *sessionHarness, cookie *http.Cookie) context.Context {
	t.Helper()
	var loaded context.Context
	handler := h.manager.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loaded = r.Context()
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/api/private", nil)
	request.AddCookie(cookie)
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if loaded == nil {
		t.Fatal("session was not loaded")
	}
	return loaded
}

// TestLogoutDestroysTheRememberSession covers logout for the long-lived shape.
func TestLogoutDestroysTheRememberSession(t *testing.T) {
	h := newSessionHarness(t)
	cookie := h.login(t, nil, true)
	logout := h.chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := h.manager.Logout(r.Context()); err != nil {
			t.Errorf("logout: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodDelete, "/api/auth/session", nil)
	request.AddCookie(cookie)
	logout.ServeHTTP(httptest.NewRecorder(), request)
	if status := h.get(t, cookie); status != http.StatusUnauthorized {
		t.Fatalf("after logout status = %d, want 401", status)
	}
	if _, ok := h.store.entry(cookie.Value); ok {
		t.Fatal("logout must delete the session row")
	}
}


