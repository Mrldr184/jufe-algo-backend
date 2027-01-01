package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// PrincipalSource loads the caller behind a session user id (implemented by IAM's
// reader). Role and display name come from the account row, never from the client.
type PrincipalSource interface {
	Principal(ctx context.Context, userID string) (authz.Principal, error)
}

// ResolvePrincipal loads the authenticated caller once per private request and
// stores it in the context, so domain handlers learn who is calling through
// authz.FromContext instead of each holding their own session + IAM plumbing.
//
// Anonymous requests pass through untouched: RequireUser, mounted inside this
// stage, owns the login gate. A problem error from the source is rendered as is (a
// session whose user row is gone is simply unauthenticated); anything else means
// the account lookup itself failed and answers 503, like the session_version stage
// does for its own lookup.
func ResolvePrincipal(sessions *session.Manager, source PrincipalSource, logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			userID := sessions.UserID(ctx)
			if userID == "" {
				next.ServeHTTP(w, r)
				return
			}
			principal, err := source.Principal(ctx, userID)
			if err != nil {
				if boundary := problem.AsError(err); boundary != nil {
					problem.Write(w, r, problem.FromError(err))
					return
				}
				logger.ErrorContext(ctx, "principal lookup failed",
					"trace_id", problem.TraceID(ctx), "user_id", userID, "error", err)
				problem.Write(w, r, problem.FromError(problem.ErrUnavailable("会话校验服务暂不可用，请稍后重试。")))
				return
			}
			next.ServeHTTP(w, r.WithContext(authz.WithPrincipal(ctx, principal)))
		})
	}
}
