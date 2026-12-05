package auth

// 本文件定义路线 A 的强类型登录态 *Session 与能力方法（docs/06 §3B.2）。
// 旧 JWT 工具（JwtPayload / VerifyMinRole / VerifySelfOrAbove / GetCurrentUser 等）已删除，
// 全仓权限判断统一改为 FromContext(ctx) + 能力方法，避免字符串/数字比较造成越权。
//
// 二期（教学组织与任务系统 §3.2）新增 role3=教师：只读全站 + 建任务 + 公告 + 导出 + 审文化，
// 进不了后台、不能绑定 OJ、不参与排行榜。新增能力方法一律带 Can 前缀并写清口径。

import (
	"context"

	"jufe-algo/app/common/permission"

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
	RoleID       int    // 角色 ID：0=学生 1=助教 2=管理员 3=教师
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

// IsCoach 是否为助教（RoleID=1，原「教练」）。
func (s *Session) IsCoach() bool {
	return s != nil && s.RoleID == permission.RoleCoach
}

// IsStudent 是否为学生（RoleID=0）。未知角色一律不是学生，避免误放行。
func (s *Session) IsStudent() bool {
	return s != nil && s.RoleID == permission.RoleUser
}

// IsTeacher 是否为教师（RoleID=3，无 OJ、不进后台）。
func (s *Session) IsTeacher() bool {
	return s != nil && s.RoleID == permission.RoleTeacher
}

// IsKnownRole 是否为已定义角色（0/1/2/3）；未知角色不授予任何能力。
func (s *Session) IsKnownRole() bool {
	return s != nil && permission.IsValid(s.RoleID)
}

// IsCoachOrAdmin 是否为助教或管理员（不含教师）。
func (s *Session) IsCoachOrAdmin() bool {
	return s != nil && (s.RoleID == permission.RoleCoach || s.RoleID == permission.RoleAdmin)
}

// IsStaff 是否为助教 / 管理员 / 教师（教师按只读口径参与部分能力）。
func (s *Session) IsStaff() bool {
	return s != nil && (s.RoleID == permission.RoleCoach || s.RoleID == permission.RoleAdmin || s.RoleID == permission.RoleTeacher)
}

// CanManageBulletin 是否可发布/管理全站公告：助教、管理员、教师均可（§3.2）。
func (s *Session) CanManageBulletin() bool {
	return s.IsStaff()
}

// CanManageGroup 是否可管理旧分组：助教与管理员均可；教师与学生在二期不参与分组管理（§12.1）。
// 二期 teams 已由 B2 落地：团队内「组长」来自 team_members.role（DB 事实），不再用本方法判断；
// 本方法只保留给旧分组相关代码过渡（新代码勿用）。
func (s *Session) CanManageGroup() bool {
	return s.IsCoachOrAdmin()
}

// CanViewAllStats 是否可看全站统计/排行榜/班级/团队：四种角色均可（学生也不受限制）。
func (s *Session) CanViewAllStats() bool {
	return s.IsKnownRole()
}

// CanViewMemberProfile 是否可查看任意班/团队成员名单与资料：四种角色均可（邮箱仅管理员）。
func (s *Session) CanViewMemberProfile() bool {
	return s.IsKnownRole()
}

// CanCreatePersonalTask 是否可建个人任务：四种角色均可。
func (s *Session) CanCreatePersonalTask() bool {
	return s.IsKnownRole()
}

// CanCreateClassTask 是否可建班级任务（行政班/选班班）：助教、管理员、教师；
// 学生不可（组长建本队任务由 B3 的队长能力单独判定）。
func (s *Session) CanCreateClassTask() bool {
	return s.IsStaff()
}

// CanManualConfirmTask 是否可手动确认任务完成：助教（仅自己选班班）、管理员、教师。
// 助教的范围收窄在 B3 业务层按班级校验，这里只判角色。
func (s *Session) CanManualConfirmTask() bool {
	return s.IsStaff()
}

// CanManageTeam 是否可执行团队治理（强制解散/踢人）：管理员；日常建队/审批/转让/解散由组长负责。
func (s *Session) CanManageTeam() bool {
	return s.IsAdmin()
}

// CanExportClassData 是否可导出班级/任务/过题记录：助教、管理员、教师（§3.2）。
func (s *Session) CanExportClassData() bool {
	return s.IsStaff()
}

// CanExportOwnData 是否可导出自己的过题记录：学生、助教、管理员；
// 教师没有 OJ 数据，不允许导出自己的过题记录（§3.2）。
func (s *Session) CanExportOwnData() bool {
	return s != nil && (s.RoleID == permission.RoleUser || s.RoleID == permission.RoleCoach || s.RoleID == permission.RoleAdmin)
}

// CanAccessAdmin 是否可进后台管理：仅管理员。
func (s *Session) CanAccessAdmin() bool {
	return s.IsAdmin()
}

// CanReviewCulture 是否可审核文化投稿：助教、管理员、教师（2026-12-05 负责人补录）。
func (s *Session) CanReviewCulture() bool {
	return s.IsStaff()
}

// CanPublishCulture 是否可直接发布文化文章（学生投稿需审核）：助教、管理员、教师。
func (s *Session) CanPublishCulture() bool {
	return s.IsStaff()
}

// CanManageUsers 是否可管理用户/班级/教师账号/导入名单：仅管理员。
func (s *Session) CanManageUsers() bool {
	return s.IsAdmin()
}

// CanBindOJ 是否可绑定/同步 OJ 账号：学生、助教、管理员；教师没有 OJ（接口直接拒绝）。
func (s *Session) CanBindOJ() bool {
	return s != nil && (s.RoleID == permission.RoleUser || s.RoleID == permission.RoleCoach || s.RoleID == permission.RoleAdmin)
}

// CanOperateUser 是否可操作（查看/管理）目标用户：本人，或助教/管理员/教师。
// 教师只读全站，因此可查看任意用户；写操作由 CanEditProfile 单独收紧。
// 签名只有目标 ID，无法判定目标角色；若某处要求"助教仅可操作学生"，需在调用点结合目标用户 RoleID 额外判断。
func (s *Session) CanOperateUser(targetUserID int64) bool {
	if s == nil {
		return false
	}
	return targetUserID == s.UserID || s.IsStaff()
}

// CanEditProfile 是否可编辑目标用户资料：本人，或管理员。
// 与旧 VerifySelfOrAbove 语义一致（管理员任意、助教/教师/学生仅本人），
// 用于资料修改、邮件开关、OJ 绑定等"写他人资料"的严格口径。
func (s *Session) CanEditProfile(targetUserID int64) bool {
	if s == nil {
		return false
	}
	return targetUserID == s.UserID || s.IsAdmin()
}
