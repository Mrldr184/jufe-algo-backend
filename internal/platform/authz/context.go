package authz

import (
	"context"

	"jufe-algo/internal/platform/problem"
)

// principalKey is unexported so only this package can store or read the caller.
type principalKey struct{}

// WithPrincipal returns a context carrying the authenticated caller.
func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, principal)
}

// FromContext returns the authenticated caller, or the contract 401 when the
// request never went through the private login gate.
func FromContext(ctx context.Context) (Principal, error) {
	principal, ok := ctx.Value(principalKey{}).(Principal)
	if !ok || principal.UserID == "" {
		return Principal{}, problem.ErrUnauthenticated("请先登录。")
	}
	return principal, nil
}
