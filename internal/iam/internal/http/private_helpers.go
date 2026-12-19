package http

// Private-handler helpers: principal resolution, field visibility, list filters
// and pagination. Kept out of private.go to respect the 400-line file budget.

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

// visibleUser applies the 《权限与可见性》 field visibility rules to list rows.
func visibleUser(actor authz.Principal, user app.User) privateapi.User {
	result := privateapi.User{
		Id:        openapi_types.UUID(mustUUID(user.ID)),
		Username:  user.Username,
		Name:      user.Name,
		Role:      privateapi.UserRole(user.Role),
		Status:    privateapi.UserStatus(user.Status),
		StudentId: visibleStudentID(actor, user),
		AvatarUrl: &user.AvatarURL,
	}
	if !user.CreatedAt.IsZero() {
		created := user.CreatedAt
		result.CreatedAt = &created
	}
	return result
}

// userDetail adds the current classes (org.memberships projection) and the public
// OJ accounts for the profile page. Missing directories in partial test wiring
// yield two null classes and an empty oj_accounts array.
func (h *PrivateHandler) userDetail(ctx context.Context, actor authz.Principal, user app.User) (privateapi.UserDetail, error) {
	base := visibleUser(actor, user)
	detail := privateapi.UserDetail{
		Id: base.Id, Username: base.Username, Name: base.Name, Role: base.Role,
		Status: base.Status, StudentId: base.StudentId, AvatarUrl: base.AvatarUrl,
		CreatedAt: base.CreatedAt, OjAccounts: []privateapi.UserOJAccount{},
	}
	accounts, err := h.userOJAccounts(ctx, user.ID)
	if err != nil {
		return privateapi.UserDetail{}, err
	}
	detail.OjAccounts = accounts
	if h.classes == nil {
		return detail, nil
	}
	admin, elective, err := h.classes.GetUserClasses(ctx, user.ID)
	if err != nil {
		return privateapi.UserDetail{}, err
	}
	detail.AdminClass = toAPIClassRef(admin)
	detail.ElectiveClass = toAPIClassRef(elective)
	return detail, nil
}

// userOJAccounts maps OJI's public projection. A nil directory (partial test
// wiring) or a user without bindings yields a non-nil empty array, never null.
func (h *PrivateHandler) userOJAccounts(ctx context.Context, userID string) ([]privateapi.UserOJAccount, error) {
	out := make([]privateapi.UserOJAccount, 0)
	if h.ojAccounts == nil {
		return out, nil
	}
	accounts, err := h.ojAccounts.ListUserOJAccounts(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, account := range accounts {
		out = append(out, privateapi.UserOJAccount{
			Platform: privateapi.Platform(account.Platform),
			Username: account.Username,
		})
	}
	return out, nil
}

// toAPIClassRef maps one class reference; nil stays nil (JSON null).
func toAPIClassRef(ref *ClassRef) *privateapi.ClassRef {
	if ref == nil || ref.ID == "" {
		return nil
	}
	id, err := uuid.Parse(ref.ID)
	if err != nil {
		return nil
	}
	return &privateapi.ClassRef{Id: openapi_types.UUID(id), Name: ref.Name}
}

// visibleStudentID implements 《权限与可见性》: student_id for self/staff only.
func visibleStudentID(actor authz.Principal, user app.User) *string {
	if actor.UserID == user.ID || isStaff(actor.Role) {
		return user.StudentID
	}
	return nil
}

// isStaff reports whether the role reads student ids (《权限与可见性》 staff surface).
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

// usersPage renders the page envelope with its six links (《接口怎么走》 #5).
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
