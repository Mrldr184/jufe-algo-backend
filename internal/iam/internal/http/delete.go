package http

// Account deletion (06 W2-07, 《用户与登录》, private.yaml#deleteUser): ADMIN only,
// 204 on success, idempotent for an already soft-deleted account.
//
// The use case owns every rule (self/ADMIN guards, one transaction over the eight
// purgers, audit); the adapter only reads the resolved principal and returns the
// generated 204 response.

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
)

// UserDeleter is the account-deletion use case (《用户与登录》).
type UserDeleter interface {
	DeleteUser(ctx context.Context, actor authz.Principal, targetID string) error
}

// DeleteUser soft-deletes one account and purges its domain data.
//
// Problems follow the shared problem encoder: 403 for a non-ADMIN actor, self or
// another ADMIN; 404 only when the id never existed. A repeated DELETE of an
// already soft-deleted account is still 204 (idempotent, no data change).
func (h *PrivateHandler) DeleteUser(ctx context.Context, request privateapi.DeleteUserRequestObject) (privateapi.DeleteUserResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.deletion.DeleteUser(ctx, actor, request.Id.String()); err != nil {
		return nil, err
	}
	return privateapi.DeleteUser204Response{}, nil
}
