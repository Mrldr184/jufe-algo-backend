package session

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"jufe-algo/internal/platform/problem"
)

// VersionReader reads the authoritative users.session_version for a user.
//
// IAM implements it (its repo owns iam.users); platform/session only defines the
// narrow port so the middleware does not import a business domain.
type VersionReader interface {
	SessionVersion(ctx context.Context, userID string) (int, error)
}

// RequireCurrentVersion enforces 《数据长什么样》 / 《用户与登录》 #4: every private request
// compares the session's stamped session_version with the current DB value.
//
// A mismatch means the password changed, the account was disabled or the user was
// deleted; the stale session is destroyed and the request fails with 401 so the
// client cannot keep using it (fail-closed).
func RequireCurrentVersion(manager *Manager, reader VersionReader, logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			userID := manager.UserID(ctx)
			if userID == "" {
				// No session: let the route decide (401 for private routes).
				next.ServeHTTP(w, r)
				return
			}
			current, err := reader.SessionVersion(ctx, userID)
			if err != nil {
				if errors.Is(err, ErrSessionUserGone) {
					invalidate(w, r, manager, logger, "user gone", userID)
					return
				}
				logger.ErrorContext(ctx, "session version lookup failed",
					"trace_id", problem.TraceID(ctx), "user_id", userID, "error", err)
				problem.Write(w, r, problem.FromError(problem.ErrUnavailable("会话校验服务暂不可用，请稍后重试。")))
				return
			}
			if current != manager.SessionVersion(ctx) {
				invalidate(w, r, manager, logger, "session_version mismatch", userID)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ErrSessionUserGone signals the user row is gone (deleted or hard-removed).
var ErrSessionUserGone = errors.New("session user no longer exists")

// invalidate destroys the stale session and returns 401 with the contract problem.
func invalidate(w http.ResponseWriter, r *http.Request, manager *Manager, logger *slog.Logger, reason, userID string) {
	logger.InfoContext(r.Context(), "invalidating stale session",
		"trace_id", problem.TraceID(r.Context()), "user_id", userID, "reason", reason)
	if err := manager.Logout(r.Context()); err != nil {
		logger.WarnContext(r.Context(), "destroy stale session failed", "error", err)
	}
	// Same detail as an absent session and IAM's getAuthSession (errors.yaml
	// Unauthenticated example 「请先登录。」): to the client a revoked session is
	// simply "not logged in". The destroy above is what keeps a replay cheap.
	problem.Write(w, r, problem.FromError(problem.ErrUnauthenticated("请先登录。")))
}
