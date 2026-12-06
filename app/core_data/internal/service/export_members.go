package service

// 「历史做题记录导出」权限判定与成员解析（03 §3.3/§5.1/§5.2）。
//
// 跨模块铁律：成员/学号/姓名只通过 contracts.OrgBridge 读取，core_data 不 JOIN users/classes/teams。
// 权限只组合既有能力方法，不新造 CanExportOwnData / CanOperateUser 之外的权限判断。

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/utils/auth"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// ExportMember 是导出成员的只读快照：UserID 用于查 submit_logs，学号/姓名只用于文件名。
type ExportMember struct {
	UserID    int64
	Username  string
	Name      string
	StudentID string // StudentID10 优先，回落 StudentID7（DB 生成列）
}

// exportMemberFromOrg 把跨模块只读用户快照转成导出口径：
// 学号取 10 位原始值，缺失回落 7 位生成列（与 03 §3.1 文件名规则一致）。
func exportMemberFromOrg(user contracts.OrgUser) ExportMember {
	studentID := strings.TrimSpace(user.StudentID10)
	if studentID == "" {
		studentID = strings.TrimSpace(user.StudentID7)
	}
	return ExportMember{
		UserID:    user.UserID,
		Username:  strings.TrimSpace(user.Username),
		Name:      strings.TrimSpace(user.Name),
		StudentID: studentID,
	}
}

// authorizeSyncScope 是同步单人导出的鉴权（先鉴权、后查库）：
//   - self：CanExportOwnData；教师 role3 无 OJ，403 专门文案；
//   - user：CanOperateUser(target)（本人或 staff）；
//   - class/team：同步接口不支持；非 staff 仍按越权 403，staff 返回 400「请使用异步导出」。
func authorizeSyncScope(sess *auth.Session, query *ExportQuery) error {
	if sess == nil || query == nil {
		return kerrors.Unauthorized("未登录", "请先登录")
	}
	switch query.Scope {
	case ExportScopeSelf:
		if sess.CanExportOwnData() {
			return nil
		}
		if sess.IsTeacher() {
			return exportForbidden("教师账号没有 OJ 数据，无法导出自己的记录")
		}
		return exportForbidden("无权导出自己的做题记录")
	case ExportScopeUser:
		if sess.CanOperateUser(query.UserID) {
			return nil
		}
		return exportForbidden("只有教师/助教/管理员可以导出他人记录")
	case ExportScopeClass, ExportScopeTeam:
		if !sess.CanExportClassData() {
			return exportForbidden("只有教师/助教/管理员可以导出班级记录")
		}
		return exportInvalidParam("class / team 请使用异步导出（POST /v1/core/export/job）")
	default:
		return exportInvalidParam("scope 只能是 self / user / class / team")
	}
}

// resolveSyncTarget 解析同步导出的目标学生（self 取会话本人，user 取指定 userId）。
// 用户不存在返回 404；未绑定组织桥接（装配顺序问题）返回 500。
func (s *ExportService) resolveSyncTarget(ctx context.Context, sess *auth.Session, query *ExportQuery) (*ExportMember, error) {
	if s == nil || s.org == nil {
		return nil, exportInternal("导出服务未初始化")
	}
	switch query.Scope {
	case ExportScopeSelf:
		user, err := s.org.GetUserOrg(ctx, sess.UserID)
		if err != nil {
			return nil, s.exportMappedError("获取用户组织信息失败", "ExportService.resolveSyncTarget", err)
		}
		if user != nil {
			member := exportMemberFromOrg(*user)
			member.UserID = sess.UserID
			if member.Username == "" {
				member.Username = strings.TrimSpace(sess.Username)
			}
			if member.Name == "" {
				member.Name = strings.TrimSpace(sess.Name)
			}
			return &member, nil
		}
		// 用户行不存在（极端情况：会话有效但账号被物理清理）：用会话快照兜底，仍允许导出。
		return &ExportMember{UserID: sess.UserID, Username: sess.Username, Name: sess.Name}, nil
	case ExportScopeUser:
		user, err := s.org.GetUserOrg(ctx, query.UserID)
		if err != nil {
			return nil, s.exportMappedError("获取用户组织信息失败", "ExportService.resolveSyncTarget", err)
		}
		if user == nil {
			return nil, exportNotFound("用户不存在")
		}
		member := exportMemberFromOrg(*user)
		return &member, nil
	default:
		return nil, exportInvalidParam("同步导出只支持 scope=self / user")
	}
}

// resolveScopeMembers 解析班级/队伍导出成员（PR2 异步 ZIP 复用；同步接口不会走到这里）：
//   - 班级/队伍不存在 → 404；
//   - 排除测试号 is_test（04 §4 第 5 条）；保留 status≠active（离校/禁用）成员（04 第 5 轮）；
//   - 成员数 0 → 400；超过人数上限 → 413；
//   - 排序：学号升序，学号相同或为空按 userId 升序（03 §3.3）。
func (s *ExportService) resolveScopeMembers(ctx context.Context, scope string, targetID int64) (string, []ExportMember, error) {
	if s == nil || s.org == nil {
		return "", nil, exportInternal("导出服务未初始化")
	}
	if targetID <= 0 {
		return "", nil, exportInvalidParam("targetId 必须为正整数")
	}
	var (
		targetName string
		users      []contracts.OrgUser
		err        error
	)
	switch scope {
	case ExportScopeClass:
		brief, briefErr := s.org.GetClassBrief(ctx, targetID)
		if briefErr != nil {
			return "", nil, s.exportMappedError("获取班级信息失败", "ExportService.resolveScopeMembers", briefErr)
		}
		if brief == nil {
			return "", nil, exportNotFound("班级不存在")
		}
		targetName = brief.Name
		users, err = s.org.ListClassMembers(ctx, targetID)
		if err != nil {
			return "", nil, s.exportMappedError("获取班级成员失败", "ExportService.resolveScopeMembers", err)
		}
	case ExportScopeTeam:
		brief, briefErr := s.org.GetTeamBrief(ctx, targetID)
		if briefErr != nil {
			return "", nil, s.exportMappedError("获取团队信息失败", "ExportService.resolveScopeMembers", briefErr)
		}
		if brief == nil {
			return "", nil, exportNotFound("团队不存在")
		}
		targetName = brief.Name
		users, err = s.org.ListTeamMembers(ctx, targetID)
		if err != nil {
			return "", nil, s.exportMappedError("获取团队成员失败", "ExportService.resolveScopeMembers", err)
		}
	default:
		return "", nil, exportInvalidParam("scope 只能是 class / team")
	}
	members := exportMembersFromOrgUsers(users)
	if len(members) == 0 {
		if scope == ExportScopeClass {
			return "", nil, exportInvalidParam("该班级没有成员")
		}
		return "", nil, exportInvalidParam("该队伍没有成员")
	}
	if s.limits.MaxStudents > 0 && len(members) > s.limits.MaxStudents {
		return "", nil, exportTooLarge(fmt.Sprintf(
			"本次导出 %d 人，超过单次上限 %d 人；请缩小范围后重试", len(members), s.limits.MaxStudents))
	}
	return targetName, members, nil
}

// exportMembersFromOrgUsers 过滤并排序成员快照：
//   - 排除 is_test=true（测试号不是真实学生，04 §4 第 5 条）；
//   - 不按 status 过滤（离校/禁用成员历史不断档，04 第 5 轮）；
//   - 排序：有学号的按学号升序，学号相同按 userId 升序，空学号统一排最后（稳定，保证 ZIP 条目顺序可复现）。
func exportMembersFromOrgUsers(users []contracts.OrgUser) []ExportMember {
	members := make([]ExportMember, 0, len(users))
	for _, user := range users {
		if user.IsTest {
			continue
		}
		members = append(members, exportMemberFromOrg(user))
	}
	sort.SliceStable(members, func(i, j int) bool {
		left, right := members[i], members[j]
		// 学号为空的学生排在最后，避免 ZIP 里 user-<id>.csv 排在真实学号前面。
		if left.StudentID == "" || right.StudentID == "" {
			if left.StudentID != right.StudentID {
				return right.StudentID == ""
			}
			return left.UserID < right.UserID
		}
		if left.StudentID != right.StudentID {
			return left.StudentID < right.StudentID
		}
		return left.UserID < right.UserID
	})
	return members
}
