package auth

// 本文件定义路线 A 的强类型登录态 *Session 与能力方法（docs/06 §3B.2）。
// 旧 JWT 工具（JwtPayload / VerifyMinRole / VerifySelfOrAbove / GetCurrentUser 等）已删除，
// 全仓权限判断统一改为 FromContext(ctx) + 能力方法，避免字符串/数字比较造成越权。

import (
	"context"

	"cwxu-algo/app/common/permission"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// sessionContextKey 是 *Session 在请求上下文中的私有键，只有本包能写入。
type sessionContextKey struct{}

// Session 是当前请求已登录用户的强类型快照。
// 只由 SessionAuthMiddleware 在会话验签通过后写入上下文，业务代码通过 FromContext 读取。
type Session struct {
	UserID       int64  // 用户 ID
	Username     string // 用户名
	Name         string // 姓名
	RoleID       int    // 角色 ID：0=普通用户 1=教练(教师) 2=管理员
	TokenVersion int    // 登录时的 users.token_version 快照
}

// FromContext 取出当前请求的强类型会话。
// 未登录、无会话或会话缺少 userId 时返回 401 错误，调用方应直接向上返回该错误。
func FromContext(ctx context.Context) (*Session, error) {
	if ctx == nil {
		return nil, kerrors.Unauthorized("未登录", "请先登录")
	}
	sess, ok := ctx.Value(sessionContextKey{}).(*Session)
	if !ok || sess == nil || sess.UserID <= 0 {
		return nil, kerrors.Unauthorized("未登录", "请先登录")
	}
	return sess, nil
}

// WithSession 把会话写入上下文。
// 仅用于 SessionAuthMiddleware 内部与单元测试构造登录态；业务代码不要调用。
func WithSession(ctx context.Context, sess *Session) context.Context {
	if ctx == nil {
		return ctx
	}
	return context.WithValue(ctx, sessionContextKey{}, sess)
}

// IsAdmin 是否为管理员（RoleID=2）。
func (s *Session) IsAdmin() bool {
	return s != nil && s.RoleID == permission.RoleAdmin
}

// IsCoach 是否为教练（RoleID=1）。
func (s *Session) IsCoach() bool {
	return s != nil && s.RoleID == permission.RoleCoach
}

// IsStudent 是否为普通用户/学生（RoleID=0）。未知角色一律不是学生，避免误放行。
func (s *Session) IsStudent() bool {
	return s != nil && s.RoleID == permission.RoleUser
}

// IsCoachOrAdmin 是否为教练或管理员。
func (s *Session) IsCoachOrAdmin() bool {
	return s != nil && (s.RoleID == permission.RoleCoach || s.RoleID == permission.RoleAdmin)
}

// CanManageBulletin 是否可管理公告：教练与管理员均可。
func (s *Session) CanManageBulletin() bool {
	return s.IsCoachOrAdmin()
}

// CanManageGroup 是否可管理分组：教练与管理员均可。
func (s *Session) CanManageGroup() bool {
	return s.IsCoachOrAdmin()
}

// CanOperateUser 是否可操作（查看/管理）目标用户：本人，或教练/管理员。
// 与旧 canOperateUserDetail 语义一致；签名只有目标 ID，无法判定目标角色，
// 若某处要求"教练仅可操作学生"，需在调用点结合目标用户 RoleID 额外判断。
func (s *Session) CanOperateUser(targetUserID int64) bool {
	if s == nil {
		return false
	}
	return targetUserID == s.UserID || s.IsCoachOrAdmin()
}

// CanEditProfile 是否可编辑目标用户资料：本人，或管理员。
// 与旧 VerifySelfOrAbove 语义一致（管理员任意、教练/学生仅本人），
// 用于资料修改、邮件开关、OJ 绑定等"写他人资料"的严格口径。
func (s *Session) CanEditProfile(targetUserID int64) bool {
	if s == nil {
		return false
	}
	return targetUserID == s.UserID || s.IsAdmin()
}
