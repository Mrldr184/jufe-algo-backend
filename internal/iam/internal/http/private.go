package http

// Private (session-bound) IAM endpoints: user administration and one-time
// password reset (06 W2-06, 08 §2.19). The layer stays thin: decode -> use case
// -> generated types. No SQL, no DTO copies (generated types are the DTOs).

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// SessionReader is the narrow session seam (implemented by platform/session.Manager).
type SessionReader interface {
	UserID(ctx context.Context) string
}

// UserReader loads single users for authorization and rendering.
type UserReader interface {
	FindByID(ctx context.Context, userID string) (app.User, error)
}

// ProfileUseCase is the self-service profile surface used by PatchUser.
type ProfileUseCase interface {
	UpdateProfile(ctx context.Context, userID string, input app.ProfileUpdate) (app.User, error)
}

// AdminUseCase is the administrator user-management surface (08 §2.19).
type AdminUseCase interface {
	List(ctx context.Context, actor authz.Principal, filter app.ListFilter) (app.UserPage, error)
	UpdateRoleStatus(ctx context.Context, actor authz.Principal, targetID, role, status string) (app.User, error)
	ResetPassword(ctx context.Context, actor authz.Principal, targetID string) (app.ResetResult, error)
}

// PrivateHandler implements the private StrictServerInterface user operations.
// It intentionally declares only the five IAM methods: cmd/server embeds it next
// to the ORG handler so the composite satisfies the generated interface
// (附录 H §4-3 嵌入式复合), instead of filling unowned operations with stubs.
type PrivateHandler struct {
	sessions SessionReader
	users    UserReader
	profile  ProfileUseCase
	admin    AdminUseCase
	deletion UserDeleter
	clock    app.Clock
}

// NewPrivateHandler builds the handler from narrow ports.
func NewPrivateHandler(sessions SessionReader, users UserReader, profile ProfileUseCase,
	admin AdminUseCase, deletion UserDeleter, clk app.Clock) *PrivateHandler {
	return &PrivateHandler{sessions: sessions, users: users, profile: profile, admin: admin,
		deletion: deletion, clock: clk}
}

// GetUsers lists users for staff (08 §2.19).
func (h *PrivateHandler) GetUsers(ctx context.Context, request privateapi.GetUsersRequestObject) (privateapi.GetUsersResponseObject, error) {
	actor, err := h.actor(ctx)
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

// GetUser returns one user; self always, others need staff read (08 §0.1).
func (h *PrivateHandler) GetUser(ctx context.Context, request privateapi.GetUserRequestObject) (privateapi.GetUserResponseObject, error) {
	actor, actorUser, err := h.actorAndUser(ctx)
	if err != nil {
		return nil, err
	}
	targetID := request.Id.String()
	if targetID != actorUser.ID {
		if err := authz.Authorize(actor, authz.UsersRead, authz.Attrs{}); err != nil {
			return nil, err
		}
	}
	target, err := h.findUser(ctx, targetID)
	if err != nil {
		return nil, err
	}
	return privateapi.GetUser200JSONResponse(visibleUser(actor, target)), nil
}

// PatchUser applies self profile edits or administrator role/status changes.
//
// Rules (08 §2.19): student_id is immutable (422), nobody may change their own
// role/status (403), and non-admin callers may only edit themselves (403).
func (h *PrivateHandler) PatchUser(ctx context.Context, request privateapi.PatchUserRequestObject) (privateapi.PatchUserResponseObject, error) {
	actor, actorUser, err := h.actorAndUser(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	targetID := request.Id.String()
	target, err := h.findUser(ctx, targetID)
	if err != nil {
		return nil, err
	}
	if err := domain.CheckStudentIDUnchanged(target.StudentID, request.Body.StudentId); err != nil {
		return nil, err
	}
	updated, err := h.applyPatch(ctx, actor, actorUser, target, *request.Body)
	if err != nil {
		return nil, err
	}
	return privateapi.PatchUser200JSONResponse(visibleUser(actor, updated)), nil
}

// applyPatch routes the patch to the owning use case.
func (h *PrivateHandler) applyPatch(ctx context.Context, actor authz.Principal, actorUser, target app.User, body privateapi.UserPatchRequest) (app.User, error) {
	isSelf := target.ID == actorUser.ID
	role, status := roleStatus(body)
	if (body.Role != nil || body.Status != nil) && isSelf {
		return app.User{}, problem.ErrForbidden("不能修改自己的角色或状态。")
	}
	if !isSelf && (body.Name != nil || body.Email != nil) {
		return app.User{}, problem.ErrForbidden("只能修改自己的资料。")
	}
	if role != "" || status != "" {
		return h.admin.UpdateRoleStatus(ctx, actor, target.ID, role, status)
	}
	if body.Email != nil {
		return app.User{}, problem.ErrUnprocessable("邮箱修改暂未开放，请使用管理员重置流程。")
	}
	if body.Name != nil {
		return h.profile.UpdateProfile(ctx, actorUser.ID, app.ProfileUpdate{Name: *body.Name, AvatarURL: actorUser.AvatarURL})
	}
	return target, nil
}

// PostUserPasswordReset issues a one-time temporary password (08 §2.19).
func (h *PrivateHandler) PostUserPasswordReset(ctx context.Context, request privateapi.PostUserPasswordResetRequestObject) (privateapi.PostUserPasswordResetResponseObject, error) {
	actor, err := h.actor(ctx)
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

// --- helpers ---------------------------------------------------------------

// MustChangePassword reports whether the current session's account still uses a
// machine-issued password. cmd/server uses it for the forced-change gateway.
func (h *PrivateHandler) MustChangePassword(ctx context.Context) (bool, error) {
	userID := h.sessions.UserID(ctx)
	if userID == "" {
		return false, nil
	}
	user, err := h.users.FindByID(ctx, userID)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidCredentials) {
			return false, nil
		}
		return false, fmt.Errorf("load session user: %w", err)
	}
	return user.MustChangePassword(), nil
}

// actor resolves the session principal (401 when anonymous or deleted).
func (h *PrivateHandler) actor(ctx context.Context) (authz.Principal, error) {
	principal, _, err := h.actorAndUser(ctx)
	return principal, err
}

// actorAndUser resolves both the principal and its user row in one load.
func (h *PrivateHandler) actorAndUser(ctx context.Context) (authz.Principal, app.User, error) {
	userID := h.sessions.UserID(ctx)
	if userID == "" {
		return authz.Principal{}, app.User{}, problem.ErrUnauthenticated("请先登录。")
	}
	user, err := h.findUser(ctx, userID)
	if err != nil {
		return authz.Principal{}, app.User{}, err
	}
	return authz.Principal{UserID: user.ID, Role: authz.Role(user.Role)}, user, nil
}

// findUser maps a missing row to 404 (private surface never leaks 401 for ids).
func (h *PrivateHandler) findUser(ctx context.Context, userID string) (app.User, error) {
	user, err := h.users.FindByID(ctx, userID)
	if err == nil {
		return user, nil
	}
	if errors.Is(err, domain.ErrInvalidCredentials) || errors.Is(err, domain.ErrUserNotFound) {
		return app.User{}, problem.ErrNotFound("用户不存在。")
	}
	if _, parseErr := uuid.Parse(userID); parseErr != nil {
		return app.User{}, problem.ErrNotFound("用户不存在。")
	}
	return app.User{}, err
}

// visibleUser applies the 08 §0.1 field visibility rules.
func visibleUser(actor authz.Principal, user app.User) privateapi.User {
	visibility := visibilityFor(actor, user)
	result := privateapi.User{
		Id:        openapi_types.UUID(mustUUID(user.ID)),
		Username:  user.Username,
		Name:      user.Name,
		Role:      privateapi.UserRole(user.Role),
		Status:    privateapi.UserStatus(user.Status),
		StudentId: visibility.studentID,
		Email:     visibility.email,
		AvatarUrl: &user.AvatarURL,
	}
	if !user.CreatedAt.IsZero() {
		created := user.CreatedAt
		result.CreatedAt = &created
	}
	return result
}

// fieldVisibility decides which protected fields this caller may see.
type fieldVisibility struct {
	studentID *string
	email     *string
}

// visibilityFor implements 08 §0.1: student_id for self/staff, email for ADMIN.
func visibilityFor(actor authz.Principal, user app.User) fieldVisibility {
	var visibility fieldVisibility
	if actor.UserID == user.ID || isStaff(actor.Role) {
		visibility.studentID = user.StudentID
	}
	if actor.Role == authz.RoleAdmin {
		visibility.email = user.Email
	}
	return visibility
}

// isStaff reports whether the role reads student ids (08 §0.1 staff surface).
func isStaff(role authz.Role) bool {
	switch role {
	case authz.RoleAdmin, authz.RoleAssistant, authz.RoleTeacher:
		return true
	default:
		return false
	}
}

// roleStatus extracts the requested role/status as plain strings.
func roleStatus(body privateapi.UserPatchRequest) (string, string) {
	var role, status string
	if body.Role != nil {
		role = string(*body.Role)
	}
	if body.Status != nil {
		status = string(*body.Status)
	}
	return role, status
}

// listFilter adapts generated query params to the app filter and resolves limit.
func (h *PrivateHandler) listFilter(params privateapi.GetUsersParams) (app.ListFilter, int, error) {
	limit, err := httpkit.DefaultLimits().Resolve(intOrZero(params.Limit))
	if err != nil {
		return app.ListFilter{}, 0, err
	}
	filter := app.ListFilter{Limit: limit}
	if params.Role != nil {
		filter.Role = string(*params.Role)
	}
	if params.Status != nil {
		filter.Status = string(*params.Status)
	}
	if params.ClassId != nil {
		filter.ClassID = params.ClassId.String()
	}
	if params.Keyword != nil {
		filter.Keyword = strings.TrimSpace(*params.Keyword)
	}
	if params.Cursor != nil && *params.Cursor != "" {
		cursor, err := httpkit.DecodeCursor(*params.Cursor, h.clock.Now())
		if err != nil {
			return app.ListFilter{}, 0, err
		}
		decoded, err := decodeListCursor(cursor.Key)
		if err != nil {
			return app.ListFilter{}, 0, err
		}
		filter.After = decoded
	}
	return filter, limit, nil
}

// decodeListCursor parses "<RFC3339Nano>|<uuid>" into the app keyset cursor.
func decodeListCursor(key string) (*app.ListCursor, error) {
	stamp, id, ok := strings.Cut(key, "|")
	if !ok {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return &app.ListCursor{CreatedAt: createdAt, ID: id}, nil
}

// encodeListCursor is the inverse of decodeListCursor.
func (h *PrivateHandler) encodeListCursor(cursor *app.ListCursor) string {
	if cursor == nil {
		return ""
	}
	key := cursor.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + cursor.ID
	encoded, err := httpkit.EncodeCursor(key, h.clock.Now().Add(httpkit.DefaultCursorTTL))
	if err != nil {
		return ""
	}
	return encoded
}

// usersPage renders the page envelope with its six links (00 §5.1 #5).
func (h *PrivateHandler) usersPage(params privateapi.GetUsersParams, limit int,
	filter app.ListFilter, items []privateapi.User, next *app.ListCursor) privateapi.UsersPage {
	base := usersBaseURL(filter)
	cursors := httpkit.PageCursors{Current: stringOrEmpty(params.Cursor), Next: h.encodeListCursor(next)}
	links := httpkit.BuildLinks(base, limit, cursors)
	return privateapi.UsersPage{Items: items, Self: links.Self, First: links.First, Last: links.Last}
}

// usersBaseURL rebuilds the filter query so page links keep the caller's scope.
func usersBaseURL(filter app.ListFilter) *url.URL {
	query := url.Values{}
	if filter.Role != "" {
		query.Set("role", filter.Role)
	}
	if filter.Status != "" {
		query.Set("status", filter.Status)
	}
	if filter.ClassID != "" {
		query.Set("class_id", filter.ClassID)
	}
	if filter.Keyword != "" {
		query.Set("keyword", filter.Keyword)
	}
	return &url.URL{Path: "/api/users", RawQuery: query.Encode()}
}

// mustUUID parses a stored id; invalid ids cannot come from the DB (uuid column).
func mustUUID(value string) uuid.UUID {
	parsed, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil
	}
	return parsed
}

// intOrZero dereferences an optional generated limit.
func intOrZero(value *privateapi.Limit) int {
	if value == nil {
		return 0
	}
	return int(*value)
}

// stringOrEmpty dereferences an optional generated string.
func stringOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
