package session

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/alexedwards/scs/v2"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

// Session policy. ADR-001 fixed one shape (30 min idle / 7 day absolute, browser
// session cookie); the "remember me" option (ADR-030) keeps that shape as the
// default and adds a longer-lived variant on explicit opt-in.
//
// Two windows exist because scs derives one expiry per manager:
//
//	expiry = min(session deadline, now + manager IdleTimeout)
//
// so the manager-level IdleTimeout must be the LONGER (remember) window, and the
// short window is enforced per request by SlideNonRemember (SetDeadline).
const (
	// IdleTimeout is the inactivity window of an ordinary session.
	IdleTimeout = 30 * time.Minute
	// SessionLifetime is the absolute cap of an ordinary session.
	SessionLifetime = 7 * 24 * time.Hour
	// RememberIdle is the inactivity window of a "remember me" session.
	RememberIdle = 7 * 24 * time.Hour
	// RememberLifetime is the absolute cap of a "remember me" session; it is also
	// the scs manager Lifetime, i.e. the deadline every login starts with.
	RememberLifetime = 30 * 24 * time.Hour
)

// Session data keys. They are part of the session payload contract (《数据长什么样》
// says data holds user_id / session_version / csrf_token; remember / login_at
// were added with ADR-030).
const (
	keyUserID   = "user_id"
	keyVersion  = "session_version"
	keyCSRF     = "csrf_token"
	keyRemember = "remember"
	keyLoginAt  = "login_at"
)

// Options configures the manager; zero values fall back to the policy defaults
// (ordinary 30 min / 7 days, remember me 7 days / 30 days).
type Options struct {
	CookieName string
	Secure     bool
	// IdleTimeout is the ordinary session inactivity window (SlideNonRemember).
	IdleTimeout time.Duration
	// Lifetime is the ordinary session absolute cap (SlideNonRemember).
	Lifetime time.Duration
	// RememberIdle is both the remember-me inactivity window and the manager-level
	// scs IdleTimeout (scs keeps one idle window and we need the longer one).
	RememberIdle time.Duration
	// RememberLifetime is the manager-level scs Lifetime (absolute deadline that
	// RenewToken installs at login, i.e. the hard cap for every session).
	RememberLifetime time.Duration
	Clock            clock.Clock
	Logger           *slog.Logger
}

// Manager wraps scs.SessionManager so call sites only see the contract helpers.
//
// It also owns the two policy windows the ordinary (non-remember) slide needs:
// scs itself only knows the manager-level (remember) window.
type Manager struct {
	*scs.SessionManager
	clock    clock.Clock
	idle     time.Duration
	absolute time.Duration
}

// NewManager builds the scs manager with the ADR-001 cookie shape:
// HttpOnly + Secure + SameSite=Lax, Path=/, no Domain, and Cookie.Persist=false so an
// ordinary session stays a browser-session cookie (no Max-Age). Only Login(remember)
// opts into a persistent cookie, via scs's per-session __rememberMe flag.
func NewManager(store scs.Store, options Options) *Manager {
	if options.CookieName == "" {
		options.CookieName = DefaultCookieName
	}
	if options.IdleTimeout <= 0 {
		options.IdleTimeout = IdleTimeout
	}
	if options.Lifetime <= 0 {
		options.Lifetime = SessionLifetime
	}
	if options.RememberIdle <= 0 {
		options.RememberIdle = RememberIdle
	}
	if options.RememberLifetime <= 0 {
		options.RememberLifetime = RememberLifetime
	}
	if options.Clock == nil {
		options.Clock = clock.System{}
	}
	manager := scs.New()
	manager.Store = store
	// scs keeps ONE idle window: use the longer (remember) one, and let
	// SlideNonRemember shorten ordinary sessions back to options.IdleTimeout.
	manager.IdleTimeout = options.RememberIdle
	manager.Lifetime = options.RememberLifetime
	manager.HashTokenInStore = false // 《数据长什么样》 要求 hex 哈希，由 Store.TokenHash 负责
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
	return &Manager{SessionManager: manager, clock: options.Clock,
		idle: options.IdleTimeout, absolute: options.Lifetime}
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
// remember=false keeps ADR-001's shape: browser-session cookie (no Max-Age) and a
// 30 minute idle window that SlideNonRemember refreshes on every request.
// remember=true writes scs's __rememberMe flag (persistent cookie) and leaves the
// manager-level window in charge: 7 day idle slide, 30 day absolute deadline.
//
// Returns the CSRF token the client must echo in X-CSRF-Token.
func (m *Manager) Login(ctx context.Context, userID string, sessionVersion int, remember bool) (string, error) {
	if userID == "" {
		return "", problem.ErrInternal("会话操作失败，请重新登录。")
	}
	if err := m.RenewToken(ctx); err != nil {
		return "", problem.ErrInternal("会话操作失败，请重新登录。")
	}
	m.Clear(ctx)
	now := m.now()
	m.Put(ctx, keyUserID, userID)
	m.Put(ctx, keyVersion, sessionVersion)
	m.Put(ctx, keyLoginAt, now.Unix())
	m.Put(ctx, keyRemember, remember)
	if remember {
		// Cookie Max-Age comes from min(deadline, now+manager IdleTimeout), i.e. the
		// remember window; Clear above dropped any stale flag from a previous login.
		m.RememberMe(ctx, true)
	} else {
		m.SetDeadline(ctx, ordinaryDeadline(now, now, m.idle, m.absolute))
	}
	token, err := NewCSRFToken()
	if err != nil {
		return "", problem.ErrInternal("会话操作失败，请重新登录。")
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
		return problem.ErrInternal("会话操作失败，请重新登录。")
	}
	return nil
}
