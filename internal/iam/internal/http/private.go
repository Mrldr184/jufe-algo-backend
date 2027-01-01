package http

// Private (session-bound) IAM endpoints: user administration and one-time
// password reset (06 W2-06, 《用户与登录》). The layer stays thin: decode -> use case
// -> generated types. No SQL, no DTO copies (generated types are the DTOs).

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// UserReader loads single users for authorization and rendering.
type UserReader interface {
	FindByID(ctx context.Context, userID string) (app.User, error)
}

// ProfileUseCase is the self-service profile surface used by PatchUser.
type ProfileUseCase interface {
	UpdateUsername(ctx context.Context, userID, username string) (app.User, error)
}

// AdminUseCase is the administrator user-management surface (《用户与登录》).
type AdminUseCase interface {
	List(ctx context.Context, actor authz.Principal, filter app.ListFilter) (app.UserPage, error)
	UpdateRoleStatus(ctx context.Context, actor authz.Principal, targetID, role, status string) (app.User, error)
	ResetPassword(ctx context.Context, actor authz.Principal, targetID string) (app.ResetResult, error)
}

// PrivateHandler implements the private StrictServerInterface user operations.
// It intentionally declares only the five IAM methods: cmd/server embeds it next
// to the ORG handler so the composite satisfies the generated interface
// (《本地跑起来》 嵌入式复合), instead of filling unowned operations with stubs.
//
// The caller is read from the request context (authz.FromContext): the platform
// router resolves the session principal once per private request, so this handler
// holds no session seam of its own.
type PrivateHandler struct {
	users      UserReader
	profile    ProfileUseCase
	admin      AdminUseCase
	deletion   UserDeleter
	classes    ClassDirectory
	ojAccounts OJAccountDirectory
	clock      clock.Clock
}

// NewPrivateHandler builds the handler from narrow ports.
func NewPrivateHandler(users UserReader, profile ProfileUseCase,
	admin AdminUseCase, deletion UserDeleter, classes ClassDirectory, ojAccounts OJAccountDirectory,
	clk clock.Clock) *PrivateHandler {
	return &PrivateHandler{users: users, profile: profile, admin: admin,
		deletion: deletion, classes: classes, ojAccounts: ojAccounts, clock: clk}
}

// GetUsers lists users for staff (《用户与登录》).
func (h *PrivateHandler) GetUsers(ctx context.Context, request privateapi.GetUsersRequestObject) (privateapi.GetUsersResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	filter, limit, err := h.listFilter(request.Params)
	if err != nil {
		return nil, err
	}
	page, err := h.admin.List(ctx, actor, filter)
	if err != nil {
		return nil, err
	}
	items := make([]privateapi.User, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, visibleUser(actor, row))
	}
	return privateapi.GetUsers200JSONResponse(h.usersPage(request.Params, limit, filter, items, page.NextCursor)), nil
}

// GetUser returns one user; self always, others need staff read (《权限与可见性》).
func (h *PrivateHandler) GetUser(ctx context.Context, request privateapi.GetUserRequestObject) (privateapi.GetUserResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	targetID := request.Id.String()
	if targetID != actor.UserID {
		if err := authz.Authorize(actor, authz.UsersRead, authz.Attrs{}); err != nil {
			return nil, err
		}
	}
	target, err := h.findUser(ctx, targetID)
	if err != nil {
		return nil, err
	}
	detail, err := h.userDetail(ctx, actor, target)
	if err != nil {
		return nil, err
	}
	return privateapi.GetUser200JSONResponse(detail), nil
}

// PatchUser applies self profile edits or administrator role/status changes.
//
// Rules (《用户与登录》): student_id is immutable (422), nobody may change their own
// role/status (403), and non-admin callers may only edit themselves (403).
func (h *PrivateHandler) PatchUser(ctx context.Context, request privateapi.PatchUserRequestObject) (privateapi.PatchUserResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	targetID := request.Id.String()
	target, err := h.findUser(ctx, targetID)
	if err != nil {
		return nil, err
	}
	if err := domain.CheckStudentIDUnchanged(target.StudentID, request.Body.StudentId); err != nil {
		return nil, err
	}
	updated, err := h.applyPatch(ctx, actor, target, *request.Body)
	if err != nil {
		return nil, err
	}
	detail, err := h.userDetail(ctx, actor, updated)
	if err != nil {
		return nil, err
	}
	return privateapi.PatchUser200JSONResponse(detail), nil
}

// applyPatch routes the patch to the owning use case.
//
// Rules (《用户与登录》): username is self-service only (ADMIN cannot rename others);
// role/status are ADMIN-only and never self-editable; name/email are not part of
// the request anymore (the strict boundary rejects them with 400 INVALID_ARGUMENT).
func (h *PrivateHandler) applyPatch(ctx context.Context, actor authz.Principal, target app.User, body privateapi.UserPatchRequest) (app.User, error) {
	isSelf := target.ID == actor.UserID
	role, status := roleStatus(body)
	if (body.Role != nil || body.Status != nil) && isSelf {
		return app.User{}, problem.ErrForbidden("不能修改自己的角色或状态。")
	}
	if body.Username != nil {
		if !isSelf {
			return app.User{}, problem.ErrForbidden("只能修改自己的用户名。")
		}
		return h.profile.UpdateUsername(ctx, actor.UserID, *body.Username)
	}
	if role != "" || status != "" {
		return h.admin.UpdateRoleStatus(ctx, actor, target.ID, role, status)
	}
	return target, nil
}

// PostUserPasswordReset issues a one-time temporary password (《用户与登录》).
func (h *PrivateHandler) PostUserPasswordReset(ctx context.Context, request privateapi.PostUserPasswordResetRequestObject) (privateapi.PostUserPasswordResetResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.admin.ResetPassword(ctx, actor, request.Id.String())
	if err != nil {
		return nil, err
	}
	noStore := "no-store"
	return privateapi.PostUserPasswordReset200JSONResponse{
		Body:    privateapi.PasswordResetResponse{TemporaryPassword: result.TemporaryPassword},
		Headers: privateapi.PostUserPasswordReset200ResponseHeaders{CacheControl: &noStore},
	}, nil
}
