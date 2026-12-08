package session

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/alexedwards/scs/v2"

	"jufe-algo/internal/platform/problem"
)

// Session policy fixed by ADR-001 / 00 §5.4.
const (
	// IdleTimeout is the inactivity window.
	IdleTimeout = 30 * time.Minute
	// Lifetime is the absolute session lifetime.
	Lifetime = 7 * 24 * time.Hour
)

// Session data keys. They are part of the session payload contract (07 §3.1
// says data holds user_id / session_version / csrf_token).
const (
	keyUserID  = "user_id"
	keyVersion = "session_version"
	keyCSRF    = "csrf_token"
)

// Options configures the manager; zero values fall back to the ADR-001 defaults.
type Options struct {
	CookieName  string
	Secure      bool
	IdleTimeout time.Duration
	Lifetime    time.Duration
	Logger      *slog.Logger
}

// Manager wraps scs.SessionManager so call sites only see the contract helpers.
type Manager struct {
	*scs.SessionManager
}

// NewManager builds the scs manager with the ADR-001 cookie shape:
// HttpOnly + Secure + SameSite=Lax, Path=/, no Domain, session cookie (no MaxAge).
func NewManager(store scs.Store, options Options) *Manager {
	if options.CookieName == "" {
		options.CookieName = DefaultCookieName
	}
	if options.IdleTimeout <= 0 {
		options.IdleTimeout = IdleTimeout
	}
	if options.Lifetime <= 0 {
		options.Lifetime = Lifetime
	}
	manager := scs.New()
	manager.Store = store
	manager.IdleTimeout = options.IdleTimeout
	manager.Lifetime = options.Lifetime
	manager.HashTokenInStore = false // 07 §3.1 要求 hex 哈希，由 Store.TokenHash 负责
	manager.Cookie.Name = options.CookieName
	manager.Cookie.HttpOnly = true
	manager.Cookie.Secure = options.Secure
	manager.Cookie.SameSite = http.SameSiteLaxMode
	manager.Cookie.Path = "/"
	manager.Cookie.Domain = ""
	// scs defaults Cookie.Persist to TRUE (persistent cookie with Max-Age). ADR-001
	// requires a browser-session cookie (Max-Age=0), so this must be set explicitly —
	// relying on the zero value silently violates the contract (found via curl 2026-12-08).
	manager.Cookie.Persist = false
	manager.ErrorFunc = errorFunc(options.Logger)
	return &Manager{SessionManager: manager}
}

// errorFunc turns scs store failures into problem+json instead of text/plain 500.
func errorFunc(logger *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	if logger == nil {
		logger = slog.Default()
	}
	return func(w http.ResponseWriter, r *http.Request, err error) {
		logger.ErrorContext(r.Context(), "session store failure",
			"trace_id", problem.TraceID(r.Context()), "error", err)
		problem.Write(w, r, problem.FromError(problem.ErrInternal("会话服务暂不可用，请稍后重试。")))
	}
}

// UserID returns the authenticated user id, or "" when anonymous.
func (m *Manager) UserID(ctx context.Context) string { return m.GetString(ctx, keyUserID) }

// SessionVersion returns the session_version stamped at login, or 0 when absent.
func (m *Manager) SessionVersion(ctx context.Context) int { return m.GetInt(ctx, keyVersion) }

// CSRFToken returns the double-submit token, or "" when the session has none.
func (m *Manager) CSRFToken(ctx context.Context) string { return m.GetString(ctx, keyCSRF) }

// Login stamps the identity into the session: it rotates the session id (fixation
// defence), resets the payload and issues a fresh CSRF token.
//
// Returns the CSRF token the client must echo in X-CSRF-Token.
func (m *Manager) Login(ctx context.Context, userID string, sessionVersion int) (string, error) {
	if userID == "" {
		return "", problem.ErrInternal("login with empty user id")
	}
	if err := m.RenewToken(ctx); err != nil {
		return "", problem.ErrInternal("rotate session token")
	}
	m.Clear(ctx)
	m.Put(ctx, keyUserID, userID)
	m.Put(ctx, keyVersion, sessionVersion)
	token, err := NewCSRFToken()
	if err != nil {
		return "", problem.ErrInternal("issue csrf token")
	}
	m.Put(ctx, keyCSRF, token)
	return token, nil
}

// SetSessionVersion restamps the CURRENT session with the given version.
//
// It exists for the one flow that legitimately changes the user's session_version
// while keeping its own session: changing your own password. Other devices keep their
// old stamp and are invalidated by the middleware; this session must move to the new
// value in the same request, otherwise the user is logged out by their own change.
func (m *Manager) SetSessionVersion(ctx context.Context, version int) {
	m.Put(ctx, keyVersion, version)
}

// Logout destroys the server-side session (idempotent: anonymous logout is a no-op).
//
// scs's Destroy tolerates a context without a loaded session, so calling it on an
// anonymous request is safe and needs no special case.
func (m *Manager) Logout(ctx context.Context) error {
	if err := m.Destroy(ctx); err != nil {
		return problem.ErrInternal("destroy session")
	}
	return nil
}
