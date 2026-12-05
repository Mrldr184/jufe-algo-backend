package contracts

// 二期 B3（任务系统）跨模块组织只读契约（spec §12.1）。
//
// core_data 的任务判定/统计需要「当前班级成员 / 当前团队成员 / 用户所属组织」，
// 但 app/core_data 不许直接 JOIN users / classes / teams 等 user 模块的表
// （模块边界铁律；app/common/contracts/boundary_test.go 拦截反方向）。
// 因此由 user 模块实现下列只读方法，core_data 只依赖本文件的最小 DTO。
//
// 约定：
//   - 全部只读；返回最小字段集，不返回邮箱/密码等敏感字段；
//   - 用户不存在时 GetUserOrg/GetClassBrief/GetTeamBrief 返回 (nil, nil)，
//     core_data 侧按「对象不存在」返回 400/404；
//   - ListClassMembers/ListTeamMembers 返回全部未删除成员（含非 active 状态），
//     由调用方按 status 自行决定是否纳入任务/统计；核心成员解析口径统一在 core_data。

import "context"

// OrgUser 是组织维度的只读用户快照（任务对象成员解析 / 学号列 / 判权用）。
type OrgUser struct {
	UserID   int64
	Username string
	Name     string
	Avatar   string
	RoleID   int
	Status   string // active/left/graduated/disabled
	IsTest   bool   // 测试号标记（排行榜/班级统计统一排除）
	// StudentID7 由 users.student_id 的 DB 生成列派生，只读展示用（教师/管理员为空串）。
	// v1 起 users 只有单列 student_id；该字段为跨模块兼容保留，C2 收口时按需删除。
	StudentID7 string
	// StudentID10 是 users.student_id 原始值（10 位），只读。
	// v1 起不再存在 student_id_10 列，该字段为跨模块兼容保留，C2 收口时按需删除。
	StudentID10     string
	ClassID         int64  // 当前行政班（0=未分班）
	ElectiveClassID int64  // 当前选班班（0=未分班）
	TeamID          int64  // 当前团队（0=未加入）
	TeamRole        string // leader/member；未加入为空
}

// ClassBrief 是班级只读摘要（任务 target 校验/展示班级名用）。
type ClassBrief struct {
	ClassID int64
	Type    string // admin=行政班 / elective=选班班
	// Term Deprecated：v1 删除学期维度，该字段恒为空串，仅为 core_data 现有消费代码保留编译兼容；
	// TODO(C2)：ranking/班级统计去 term 后删除本字段与所有赋值。
	Term   string
	Name   string
	Status string // active/archived
}

// TeamBrief 是团队只读摘要（任务 target 校验/展示队名用）。
type TeamBrief struct {
	TeamID   int64
	Name     string
	LeaderID int64
	Status   string // active/disbanded
}

// OrgRankingSnapshot 是排行榜/班级统计所需的组织只读快照（B5）。
//
// 一次返回 class 榜、team 榜与用户榜的成员来源，避免 core_data 逐班/逐队/逐用户
// 反向查询 user 模块（N+1）。约定：
//   - Classes：全部班级（含 archived，是否纳入榜单由 core_data 按 status 决定）；
//   - Teams：仅 status=active 的团队（已解散团队不进团队榜，spec §7.2）；
//   - Users：仅参与统计的用户——未删除、role_id<>3（排除教师）、is_test=false、status='active'；
//     其 ClassID/ElectiveClassID/TeamID 为当前归属，供 core_data 内存分组聚合。
type OrgRankingSnapshot struct {
	Classes []ClassBrief
	Teams   []TeamBrief
	Users   []OrgUser
}

// OrgBridge 是 user 模块向 core_data 暴露的组织只读能力（任务系统 B3 使用）。
// 由 contracts.UserBridge 内嵌，user 模块的实现须同时满足两者。
type OrgBridge interface {
	// GetUserOrg 返回单个用户的组织快照；用户不存在返回 (nil, nil)。
	GetUserOrg(ctx context.Context, userID int64) (*OrgUser, error)
	// GetUserOrgs 批量返回用户组织快照；不存在的 ID 不出现在结果 map 中。
	GetUserOrgs(ctx context.Context, userIDs []int64) (map[int64]OrgUser, error)
	// ListClassMembers 返回班级当前成员（行政班按 users.class_id、选班班按 users.elective_class_id）；
	// 班级不存在返回 (nil, nil)。
	ListClassMembers(ctx context.Context, classID int64) ([]OrgUser, error)
	// ListTeamMembers 返回团队当前成员；团队不存在返回 (nil, nil)。
	ListTeamMembers(ctx context.Context, teamID int64) ([]OrgUser, error)
	// GetClassBrief 返回班级摘要；不存在返回 (nil, nil)。
	GetClassBrief(ctx context.Context, classID int64) (*ClassBrief, error)
	// GetTeamBrief 返回团队摘要；不存在返回 (nil, nil)。
	GetTeamBrief(ctx context.Context, teamID int64) (*TeamBrief, error)

	// ListRankingSnapshot 返回排行榜/班级统计所需的组织快照（班级 + active 团队 + 参与榜单的用户）。
	// 用户已按「未删除 + role_id<>3 + is_test=false + status=active」过滤；core_data 不 JOIN user 模块表。
	ListRankingSnapshot(ctx context.Context) (*OrgRankingSnapshot, error)
	// ListTeamsByLeaderClass 返回队长当前属于该班的 active 团队列表（班级 type 决定按
	// users.class_id 还是 users.elective_class_id 匹配）；班级不存在返回 (nil, nil)。
	ListTeamsByLeaderClass(ctx context.Context, classID int64) ([]TeamBrief, error)
}
