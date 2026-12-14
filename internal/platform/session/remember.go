package session

// Ordinary sessions vs "remember me" sessions (ADR-030).
//
// scs derives one expiry per manager: expiry = min(session deadline, now + manager
// IdleTimeout), and it only emits a cookie Max-Age when Cookie.Persist is set or the
// internal __rememberMe flag is true. A remember-me session therefore needs BOTH the
// manager-level window widened (RememberIdle) and the flag; an ordinary session needs
// the opposite: the flag stays unset (no Max-Age) and the deadline is pulled back to
// the short window on every request, because the manager-level window is the long one.

import (
	"context"
	"net/http"
	"time"
)

// Remembered reports whether the current session was started with remember me.
// It reads our own key, never the scs-internal __rememberMe one.
func (m *Manager) Remembered(ctx context.Context) bool { return m.GetBool(ctx, keyRemember) }

// SlideNonRemember refreshes the short idle window of ordinary sessions.
//
// It must run INSIDE LoadAndSave (the session has to be loaded) and before the
// handlers that read the session. Remember-me sessions are left alone: their slide
// is the manager-level RememberIdle, capped by the login deadline.
func SlideNonRemember(manager *Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			manager.slideNonRemember(r.Context())
			next.ServeHTTP(w, r)
		})
	}
}

// slideNonRemember pushes the deadline of an ordinary session back to now + idle,
// never beyond the absolute cap measured from the login stamp.
func (m *Manager) slideNonRemember(ctx context.Context) {
	if m.UserID(ctx) == "" || m.Remembered(ctx) {
		return
	}
	now := m.now()
	m.SetDeadline(ctx, ordinaryDeadline(now, m.loginAt(ctx), m.idle, m.absolute))
}

// ordinaryDeadline is min(now+idle, loginAt+absolute): the idle window slides, the
// absolute cap does not (ADR-001 keeps 7 days for ordinary sessions).
func ordinaryDeadline(now, loginAt time.Time, idle, absolute time.Duration) time.Time {
	deadline := now.Add(idle)
	if limit := loginAt.Add(absolute); limit.Before(deadline) {
		return limit
	}
	return deadline
}

// loginAt returns the login stamp carried by the session payload. A session created
// before the stamp existed (rolling deploy) starts its cap now instead of failing.
func (m *Manager) loginAt(ctx context.Context) time.Time {
	if unix := m.GetInt64(ctx, keyLoginAt); unix > 0 {
		return time.Unix(unix, 0).UTC()
	}
	return m.now()
}

// now reads the injectable clock (《代码怎么组织》 #9: production code never calls time.Now);
// NewManager always installs one (clock.System by default), tests install clock.Fixed.
func (m *Manager) now() time.Time { return m.clock.Now().UTC() }
