package http

import (
	"context"
	"log/slog"
	"net/http"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// Private (session-bound) IAM endpoints: user administration and one-time
// password reset (《用户与登录》). The layer stays thin: decode -> use case
// -> generated types. No SQL, no DTO copies (generated types are the DTOs).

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

// GetUsers lists users for administrators only (ADMIN, 《用户与登录》).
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

// Class references for the user-detail contract (private.yaml#ClassRef).
//
// IAM must not import ORG (ORG already imports IAM's app), so the composition
// root injects a narrow adapter over ORG's Reader. Only id + name are exposed:
// the detail page needs a label and a link, nothing else.

// ClassRef is one class shown on a user profile.
type ClassRef struct {
	ID   string
	Name string
}

// ClassDirectory resolves a user's current classes.
type ClassDirectory interface {
	GetUserClasses(ctx context.Context, userID string) (admin, elective *ClassRef, err error)
}

// Public OJ account references for the user-detail contract (private.yaml#UserOJAccount).
//
// IAM must not import OJI (OJI already imports IAM's app), so the composition root
// injects a narrow adapter over OJI's Reader. Only platform + username cross the
// seam: the profile page builds OJ user-page links from those two values, and sync
// state, binding versions and error details stay inside OJI.

// OJAccountRef is one public OJ account shown on a user profile.
type OJAccountRef struct {
	Platform string
	Username string
}

// OJAccountDirectory resolves a user's bound OJ accounts ordered by platform.
type OJAccountDirectory interface {
	ListUserOJAccounts(ctx context.Context, userID string) ([]OJAccountRef, error)
}

// Account deletion (《用户与登录》, private.yaml#deleteUser): ADMIN only,
// 204 on success, idempotent for an already soft-deleted account.
//
// The use case owns every rule (self/ADMIN guards, one transaction over the eight
// purgers, audit); the adapter only reads the resolved principal and returns the
// generated 204 response.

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

// Forced password change gateway (no DDL).
//
// iam.users.password_changed_at IS NULL means the account still uses a password
// issued by seed or by an administrator. Such a session is locked down: every
// endpoint behind this gateway answers 403 FAILED_PRECONDITION so a shared
// temporary password can never be used to browse the platform.
//
// SCOPE (deliberate, do not "harden" it by adding a whitelist): this gateway wraps
// the PRIVATE mux only. The three things a locked account still needs — read the
// session, change the password, log out — live in the PUBLIC handler (/api/auth/*),
// which the gateway structurally never sees. A path whitelist here would therefore
// be unreachable dead code that falsely suggests auth routes are protected by this
// layer. If the auth routes are ever moved into the private mux, those exceptions
// must be reintroduced (and covered by a test) in the same change.

// ForcePasswordChange wraps the private handler tree with the gateway. It must sit
// inside the platform router's private chain (after the principal is resolved) and
// outside every private domain handler.
func (h *PrivateHandler) ForcePasswordChange(next http.Handler, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mustChange, err := h.MustChangePassword(r.Context())
		if err != nil {
			logger.ErrorContext(r.Context(), "password-change gateway: check failed", "error", err)
			problem.Write(w, r, problem.FromError(problem.ErrUnavailable("会话校验暂不可用，请稍后重试。")))
			return
		}
		if mustChange {
			// Contract: HTTP 403 with code FAILED_PRECONDITION (the code's default status
			// is 409, so the status is overridden explicitly).
			blocked := problem.New(problem.FailedPrecondition,
				"首次登录或密码被重置后必须先修改密码。").WithStatus(http.StatusForbidden)
			problem.Write(w, r, problem.FromError(blocked))
			return
		}
		next.ServeHTTP(w, r)
	})
}
