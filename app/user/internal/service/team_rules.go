package service

// 二期团队规则纯函数（spec §7.2）：校验长度、权限、状态机与统计聚合。
// 全部不依赖 DB，便于在 go test ./... 里覆盖；DB 事务与并发控制见 team.go。
//
// 口径提醒：
//   - 入队只有申请制（无邀请、无黑名单），被拒/被移出可再申请；
//   - 一人同时只能进 1 个团队；含队长共 10 人，申请中不占名额，审批通过时在行锁内校验；
//   - 组长必须先转让才能退出；解散/移出/退出同事务删除成员行；
//   - 教师（role3）对团队只读，任何写操作 403。

import (
	stderrors "errors"
	"strings"
	"unicode/utf8"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/permission"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

const (
	// TeamMaxMembers 团队人数上限：含队长共 10 人（spec §7.2 / R19）。
	TeamMaxMembers int64 = 10

	teamNameMaxRunes         = 64
	teamIntroMaxRunes        = 500
	teamAnnouncementMaxRunes = 2000
	teamApplyReasonMaxRunes  = 200

	teamDefaultPageSize int64 = 10
	teamMaxPageSize     int64 = 50
	// teamMyApplicationsLimit GET team/my 返回的「我的申请」条数上限（红点仍按全量统计）。
	teamMyApplicationsLimit = 20
)

// 前端用的团队 myStatus 取值。
const (
	TeamMyStatusNone    = "none"
	TeamMyStatusApplied = "applied"
	TeamMyStatusMember  = "member"
	TeamMyStatusLeader  = "leader"
)

// validateTeamName 校验并归一化队名：去首尾空白、非空、≤64 字符、单行。
func validateTeamName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", kerrors.BadRequest("参数错误", "团队名称不能为空")
	}
	if strings.ContainsAny(name, "\r\n\t") {
		return "", kerrors.BadRequest("参数错误", "团队名称不能包含换行或制表符")
	}
	if utf8.RuneCountInString(name) > teamNameMaxRunes {
		return "", kerrors.BadRequest("参数错误", "团队名称不能超过 64 个字符")
	}
	return name, nil
}

// validateTeamIntro 校验团队简介（可为空）。
func validateTeamIntro(raw string) (string, error) {
	intro := strings.TrimSpace(raw)
	if utf8.RuneCountInString(intro) > teamIntroMaxRunes {
		return "", kerrors.BadRequest("参数错误", "团队简介不能超过 500 个字符")
	}
	return intro, nil
}

// validateTeamAnnouncement 校验团队公告（可为空，允许换行）。
func validateTeamAnnouncement(raw string) (string, error) {
	announcement := strings.TrimSpace(raw)
	if utf8.RuneCountInString(announcement) > teamAnnouncementMaxRunes {
		return "", kerrors.BadRequest("参数错误", "团队公告不能超过 2000 个字符")
	}
	return announcement, nil
}

// validateTeamApplyReason 校验申请理由（可为空）。
func validateTeamApplyReason(raw string) (string, error) {
	reason := strings.TrimSpace(raw)
	if utf8.RuneCountInString(reason) > teamApplyReasonMaxRunes {
		return "", kerrors.BadRequest("参数错误", "申请理由不能超过 200 个字符")
	}
	return reason, nil
}

// validateTeamConfirmName 解散二次确认：必须与当前队名完全一致（去首尾空白后比较）。
func validateTeamConfirmName(confirmName, teamName string) error {
	if strings.TrimSpace(confirmName) == "" {
		return kerrors.BadRequest("参数错误", "请输入团队名称以确认解散")
	}
	if strings.TrimSpace(confirmName) != strings.TrimSpace(teamName) {
		return kerrors.BadRequest("确认失败", "输入的团队名称与当前团队不一致")
	}
	return nil
}

// normalizeTeamPagination 收敛分页参数：page≥1，pageSize∈[1,50]（与排行榜一致）。
func normalizeTeamPagination(page, pageSize int64) (int64, int64) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = teamDefaultPageSize
	}
	if pageSize > teamMaxPageSize {
		pageSize = teamMaxPageSize
	}
	return page, pageSize
}

// normalizeTeamListSort 归一化团队列表排序：created（默认，按创建时间倒序）/ members（按人数倒序）。
func normalizeTeamListSort(sort string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(sort)) {
	case "", "created":
		return "created", nil
	case "members":
		return "members", nil
	default:
		return "", kerrors.BadRequest("参数错误", "sort 仅支持 created/members")
	}
}

// normalizeAdminTeamStatus 归一化后台团队列表状态过滤（空串表示全部）。
func normalizeAdminTeamStatus(status string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "":
		return "", nil
	case model.TeamStatusActive:
		return model.TeamStatusActive, nil
	case model.TeamStatusDisbanded:
		return model.TeamStatusDisbanded, nil
	default:
		return "", kerrors.BadRequest("参数错误", "status 仅支持 active/disbanded")
	}
}

// isTeamFull 当前成员数是否已达上限（含队长共 10 人）。
func isTeamFull(memberCount int64) bool {
	return memberCount >= TeamMaxMembers
}

// canParticipateTeams 是否可参与团队写操作：教师（role3）对团队只读，其余角色可以。
func canParticipateTeams(roleID int) bool {
	return roleID != permission.RoleTeacher
}

// ensureCanParticipateTeams 教师账号直接 403（读接口不做此校验）。
func ensureCanParticipateTeams(roleID int) error {
	if canParticipateTeams(roleID) {
		return nil
	}
	return kerrors.Forbidden("权限不足", "教师账号对团队只读，不能建队/申请/审批/转让/解散")
}

// isApplicationReviewable 只有 pending 可以审批（重复审批返回 409 由 service 处理）。
func isApplicationReviewable(status string) bool {
	return status == model.TeamApplicationPending
}

// reviewTargetStatus 审批动作对应目标状态。
func reviewTargetStatus(approve bool) string {
	if approve {
		return model.TeamApplicationApproved
	}
	return model.TeamApplicationRejected
}

// canReviewApplication 是否是该 active 团队的组长（日常审批只归组长，管理员走后台强制治理）。
func canReviewApplication(team *model.Team, sess *auth.Session) bool {
	return team != nil && team.IsActive() && sess != nil && team.LeaderID == sess.UserID
}

// resolveTeamMyStatus 计算团队列表/详情里的 myStatus。
func resolveTeamMyStatus(isMember, isLeader, hasPendingApplication bool) string {
	switch {
	case isMember && isLeader:
		return TeamMyStatusLeader
	case isMember:
		return TeamMyStatusMember
	case hasPendingApplication:
		return TeamMyStatusApplied
	default:
		return TeamMyStatusNone
	}
}

// aggregateTeamStats 把成员 AC 快照聚合为团队统计：
// 本周 AC 合计 / 人均 AC（生涯合计 ÷ 成员数，向下取整）/ 本周活跃人数 / 成员生涯 AC 合计。
func aggregateTeamStats(memberCount int64, stats map[int64]contracts.UserACStat) TeamStats {
	result := TeamStats{Members: memberCount}
	for _, stat := range stats {
		result.TotalAC += stat.TotalAC
		result.WeekAC += stat.WeekAC
		if stat.WeekSubmit > 0 {
			result.ActiveMembers++
		}
	}
	if memberCount > 0 {
		result.AvgAC = result.TotalAC / memberCount
	}
	return result
}

// teamBadgeCount 侧栏团队红点口径（spec §11.3）：
// 组长看「待审批申请数」；其余人看「我的申请已处理且未读」数。
func teamBadgeCount(isLeader bool, pendingReview, unreadResults int64) int64 {
	if isLeader {
		return pendingReview
	}
	return unreadResults
}

// validateTransferTarget 转让组长的目标校验：不能转给自己，目标必须是本队普通成员。
func validateTransferTarget(operatorID, leaderID, targetUserID int64, targetRole string, targetIsMember bool) error {
	if targetUserID <= 0 {
		return kerrors.BadRequest("参数错误", "请选择要转让的成员")
	}
	if targetUserID == operatorID {
		return kerrors.BadRequest("参数错误", "不能转让给自己")
	}
	if operatorID != leaderID {
		return kerrors.Forbidden("权限不足", "仅组长可转让团队")
	}
	if !targetIsMember || targetRole != model.TeamMemberRoleMember {
		return kerrors.BadRequest("参数错误", "只能转让给本团队普通成员")
	}
	return nil
}

// isUniqueViolation 识别 PG 唯一索引冲突（SQLSTATE 23505）。
// 团队相关：team_members.user_id 一人一队、teams LOWER(name) active 唯一、申请 pending 唯一。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var sqlState interface{ SQLState() string }
	if stderrors.As(err, &sqlState) && sqlState.SQLState() == "23505" {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "23505") || strings.Contains(text, "duplicate key value violates unique constraint")
}

// isDeadlock 识别 PG 死锁（SQLSTATE 40P01）。同一用户被两个团队同时审批时，
// 两条事务都会去取消对方的 pending 申请，PG 会中止其中一条；对外映射成 409 让组长重试即可。
func isDeadlock(err error) bool {
	if err == nil {
		return false
	}
	var sqlState interface{ SQLState() string }
	if stderrors.As(err, &sqlState) && sqlState.SQLState() == "40P01" {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "40p01") ||
		strings.Contains(strings.ToLower(err.Error()), "deadlock detected")
}

// teamConflict 统一构造 409 冲突错误（面向用户的中文提示）。
func teamConflict(reason, message string) error {
	return kerrors.New(409, reason, message)
}
