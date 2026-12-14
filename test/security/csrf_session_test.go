package security_test

// A4(a/b) — CSRF and session_version, written from the spec instead of from the
// implementation's own tests (task-29 A4; I-99 records that W1 platform tests are
// implementer-written, so these are the independent second pair of eyes).
//
// Spec: 《接口怎么走》（双提交 token；GET/HEAD 安全方法不需 token；插件 POST 用 Header Token
// 豁免 CSRF，且豁免**按方法**限定）、《用户与登录》 #4（session_version 变化 → 旧会话失效）、
// 《数据长什么样》（改密/停用/删号 +1 → 旧会话 401）、ADR-001。
//
// No database is needed: an in-memory scs.Store stands in for platform.sessions, so
// this suite runs in the PR tier.

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/session"
)

// memStore is an in-memory scs.Store (Find/Commit/Delete) for session tests.
type memStore struct {
	mu   sync.Mutex
	data map[string]memEntry
}

type memEntry struct {
	body    []byte
	expires time.Time
}

func newMemStore() *memStore { return &memStore{data: map[string]memEntry{}} }

func (m *memStore) Find(token string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.data[token]
	if !ok {
		return nil, false, nil
	}
	if !entry.expires.IsZero() && time.Now().After(entry.expires) {
		delete(m.data, token)
		return nil, false, nil
	}
	return entry.body, true, nil
}

func (m *memStore) Commit(token string, body []byte, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[token] = memEntry{body: body, expires: expires}
	return nil
}

func (m *memStore) Delete(token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, token)
	return nil
}

func (m *memStore) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.data)
}

// fakeVersions is a VersionReader whose answer the test controls.
type fakeVersions struct {
	mu      sync.Mutex
	version int
	err     error
}

func (f *fakeVersions) SessionVersion(ctx context.Context, userID string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return 0, f.err
	}
	return f.version, nil
}

func (f *fakeVersions) set(version int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.version = version
}

// stack wires LoadAndSave -> version -> CSRF exactly like the platform router, plus a
// test-only /login endpoint that establishes a real session.
type stack struct {
	server   *httptest.Server
	store    *memStore
	manager  *session.Manager
	versions *fakeVersions
	cookies  []*http.Cookie
	reached  bool // whether the protected handler ran
}

func newStack(t *testing.T) *stack {
	t.Helper()
	store := newMemStore()
	manager := session.NewManager(store, session.Options{
		CookieName: "jufe_sid",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	versions := &fakeVersions{version: 1}
	st := &stack{store: store, manager: manager, versions: versions}

	// The protected stub mirrors a real private route: it refuses anonymous requests
	// (otherwise "the session was destroyed" would look like success, because an
	// anonymous request legitimately passes the version middleware).
	protected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.reached = true
		if manager.UserID(r.Context()) == "" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"UNAUTHENTICATED"}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	})
	chain := session.RequireCurrentVersion(manager, versions, slog.New(slog.NewTextHandler(io.Discard, nil)))(
		httpapi.CSRF(httpapi.CSRFConfig{
			Sessions: manager,
			Origin:   httpapi.NewOriginProtection(),
			Exempt:   httpapi.PluginExempt,
			Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		})(protected))

	loginHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, err := manager.Login(r.Context(), "user-1", 1, false)
		if err != nil {
			t.Errorf("login: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, token)
	})
	logoutHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := manager.Logout(r.Context()); err != nil {
			t.Errorf("logout: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Each route gets exactly one LoadAndSave: scs panics if a route reads the session
	// without the middleware and double-wrapping would write the cookie twice.
	root := http.NewServeMux()
	root.Handle("/login", manager.LoadAndSave(loginHandler))
	root.Handle("/logout", manager.LoadAndSave(logoutHandler))
	root.Handle("/", manager.LoadAndSave(chain))
	st.server = httptest.NewServer(root)
	t.Cleanup(st.server.Close)
	return st
}

// login establishes a session and returns the CSRF token plus the session cookie.
func (s *stack) login(t *testing.T) (token string, cookie *http.Cookie) {
	t.Helper()
	client := &http.Client{}
	req, err := http.NewRequest(http.MethodPost, s.server.URL+"/login", nil)
	if err != nil {
		t.Fatalf("build login request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	for _, c := range resp.Cookies() {
		if c.Name == "jufe_sid" && c.Value != "" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatalf("login did not set jufe_sid; headers=%v", resp.Header)
	}
	return string(body), cookie
}

// do issues a request with the session cookie and optional CSRF header.
func (s *stack) do(t *testing.T, method, path string, cookie *http.Cookie, csrf string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, s.server.URL+path, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set(httpapi.CSRFHeaderName, csrf)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// requireCSRFRejected asserts the 403 problem contract.
func requireCSRFRejected(t *testing.T, resp *http.Response) {
	t.Helper()
	if resp.StatusCode != http.StatusForbidden {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 403 (body=%s)", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "CSRF_FAILED") {
		t.Fatalf("403 problem must carry code CSRF_FAILED (《接口怎么走》), got %s", body)
	}
}

// TestCSRFMissingTokenIs403 covers 《接口怎么走》: unsafe methods need the double-submit token.
func TestCSRFMissingTokenIs403(t *testing.T) {
	st := newStack(t)
	_, cookie := st.login(t)

	st.reached = false
	resp := st.do(t, http.MethodPost, "/api/auth/session", cookie, "")
	requireCSRFRejected(t, resp)
	if st.reached {
		t.Fatalf("protected handler ran despite a missing CSRF token")
	}
}

// TestCSRFWrongTokenIs403 covers 《接口怎么走》: a token that does not match the session fails.
func TestCSRFWrongTokenIs403(t *testing.T) {
	st := newStack(t)
	_, cookie := st.login(t)

	resp := st.do(t, http.MethodPost, "/api/auth/session", cookie, "not-the-right-token")
	requireCSRFRejected(t, resp)
}

// TestCSRFCorrectTokenPasses covers the positive path: the session's own token works.
func TestCSRFCorrectTokenPasses(t *testing.T) {
	st := newStack(t)
	token, cookie := st.login(t)
	if token == "" {
		t.Fatalf("login returned an empty CSRF token")
	}

	resp := st.do(t, http.MethodPost, "/api/auth/session", cookie, token)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d with a correct CSRF token, want 200 (body=%s)", resp.StatusCode, body)
	}
}

// TestCSRFSafeMethodsNeedNoToken covers 《接口怎么走》: GET/HEAD/OPTIONS/TRACE are safe and
// must not require the token (otherwise plain navigation would break).
func TestCSRFSafeMethodsNeedNoToken(t *testing.T) {
	st := newStack(t)
	_, cookie := st.login(t)

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		resp := st.do(t, method, "/api/auth/session", cookie, "")
		if resp.StatusCode == http.StatusForbidden {
			t.Fatalf("%s must not require a CSRF token (safe method), got 403", method)
		}
	}
}

// TestCSRFPluginPostExemptAndMethodScoped covers 《接口怎么走》 + ADR: the plugin endpoints
// carry their own Header Token, so POST /api/plugin/* skips CSRF — but the exemption is
// **method-scoped**: PUT/DELETE on a plugin path are NOT exempt, and a non-plugin POST
// is not either.
func TestCSRFPluginPostExemptAndMethodScoped(t *testing.T) {
	st := newStack(t)
	_, cookie := st.login(t)

	// Exempt: POST /api/plugin/... without a CSRF token still reaches the handler.
	resp := st.do(t, http.MethodPost, "/api/plugin/claim", cookie, "")
	if resp.StatusCode == http.StatusForbidden {
		t.Fatalf("POST /api/plugin/claim must be CSRF-exempt (plugin carries its own token), got 403")
	}

	// Not exempt: the same path with an unsafe non-POST method still needs the token.
	resp = st.do(t, http.MethodPut, "/api/plugin/claim", cookie, "")
	requireCSRFRejected(t, resp)

	// Not exempt: a normal API POST still needs the token.
	resp = st.do(t, http.MethodPost, "/api/auth/session", cookie, "")
	requireCSRFRejected(t, resp)

	// The predicate itself must stay method-scoped (guards a future refactor).
	pluginPost, _ := http.NewRequest(http.MethodPost, "/api/plugin/claim", nil)
	if !httpapi.PluginExempt(pluginPost) {
		t.Fatalf("PluginExempt must accept POST /api/plugin/*")
	}
	pluginPut, _ := http.NewRequest(http.MethodPut, "/api/plugin/claim", nil)
	if httpapi.PluginExempt(pluginPut) {
		t.Fatalf("PluginExempt must be method-scoped; PUT /api/plugin/* must not be exempt")
	}
	normalPost, _ := http.NewRequest(http.MethodPost, "/api/auth/session", nil)
	if httpapi.PluginExempt(normalPost) {
		t.Fatalf("PluginExempt must not exempt non-plugin paths")
	}
}

// TestSessionVersionMismatchInvalidatesSession covers 《用户与登录》 #4 / 《数据长什么样》: after the
// stored session_version is bumped, the next request is 401 **and the session is
// destroyed** (not merely rejected once).
func TestSessionVersionMismatchInvalidatesSession(t *testing.T) {
	st := newStack(t)
	_, cookie := st.login(t)

	// Sanity: the session works while versions agree.
	resp := st.do(t, http.MethodGet, "/api/private/thing", cookie, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d before the version bump, want 200", resp.StatusCode)
	}

	// Password change / disable / delete bumps session_version (《用户与登录》 #4).
	st.versions.set(2)

	resp = st.do(t, http.MethodGet, "/api/private/thing", cookie, "")
	if resp.StatusCode != http.StatusUnauthorized {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d after the session_version bump, want 401 (body=%s)", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "UNAUTHENTICATED") {
		t.Fatalf("401 must carry code UNAUTHENTICATED, got %s", body)
	}

	// "会话被销毁": the server-side record is gone, so replaying the old cookie must not
	// resurrect the session (it must be anonymous, not merely version-rejected).
	if count := st.store.count(); count != 0 {
		t.Fatalf("session store still holds %d record(s) after invalidation; the session must be destroyed", count)
	}
	resp = st.do(t, http.MethodGet, "/api/private/thing", cookie, "")
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("destroyed session still authorised a request; it must be anonymous and rejected")
	}
}

// TestSessionUserGoneInvalidatesSession covers the deleted-user branch: a session whose
// user row disappeared must be destroyed with 401, not 500.
func TestSessionUserGoneInvalidatesSession(t *testing.T) {
	st := newStack(t)
	_, cookie := st.login(t)

	st.versions.mu.Lock()
	st.versions.err = session.ErrSessionUserGone
	st.versions.mu.Unlock()

	resp := st.do(t, http.MethodGet, "/api/private/thing", cookie, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d for a gone user, want 401", resp.StatusCode)
	}
	if count := st.store.count(); count != 0 {
		t.Fatalf("session store still holds %d record(s) after the user was removed", count)
	}
}

// TestLogoutDestroysSession covers 08:103: logout removes the server-side session.
func TestLogoutDestroysSession(t *testing.T) {
	st := newStack(t)
	_, cookie := st.login(t)
	if st.store.count() == 0 {
		t.Fatalf("login did not persist a session")
	}
	resp := st.do(t, http.MethodPost, "/logout", cookie, "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", resp.StatusCode)
	}
	if count := st.store.count(); count != 0 {
		t.Fatalf("session store still holds %d record(s) after logout", count)
	}
}

// TestCSRFOriginHeaderDoesNotBreakSameOrigin covers I-33 boundary: the same-origin
// request (no Origin header, as with a same-site form) must pass when the token matches.
func TestCSRFOriginHeaderDoesNotBreakSameOrigin(t *testing.T) {
	st := newStack(t)
	token, cookie := st.login(t)

	u, err := url.Parse(st.server.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, st.server.URL+"/api/auth/session", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.AddCookie(cookie)
	req.Header.Set(httpapi.CSRFHeaderName, token)
	req.Header.Set("Origin", u.Scheme+"://"+u.Host)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("same-origin POST with a correct token = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
}
