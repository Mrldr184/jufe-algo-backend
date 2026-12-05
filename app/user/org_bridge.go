package user

// 二期 B3：contracts.OrgBridge 的进程内实现（任务系统跨模块组织只读查询）。
//
// 任务系统（app/core_data）需要按当前班级/团队成员实时解析任务对象、读取用户学号与
// 所属行政班/选班班/团队，但模块边界禁止 core_data 直接 JOIN users/classes/teams。
// 因此由 user 模块在 contracts.OrgBridge 上提供只读实现；全部字段最小化，不含邮箱/密码。

import (
	"context"
	stderrors "errors"
	"fmt"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/permission"
	"jufe-algo/app/user/internal/data/model"

	"gorm.io/gorm"
)

// orgUserColumns 是任务系统需要的最小用户列集合（禁止 SELECT *，避免带出邮箱/密码）。
// v1 学号只有单列 student_id，student_id_7 是 DB 生成列（只读）；对外仍同时给出 7/10 位兼容字段。
const orgUserColumns = "id, username, name, avatar, role_id, status, is_test, student_id, student_id_7, class_id, elective_class_id"

// rankingUserColumns 是排行榜快照需要的最小用户列集合（比 orgUserColumns 更窄：不要学号）。
// 只返回 id/username/name/avatar/role_id/status/is_test/class_id/elective_class_id。
const rankingUserColumns = "id, username, name, avatar, role_id, status, is_test, class_id, elective_class_id"

// GetUserOrg 返回单个用户的组织快照；用户不存在返回 (nil, nil)。
func (b *userBridge) GetUserOrg(ctx context.Context, userID int64) (*contracts.OrgUser, error) {
	if userID <= 0 {
		return nil, nil
	}
	orgs, err := b.orgUsersByIDs(ctx, []int64{userID})
	if err != nil {
		return nil, err
	}
	if len(orgs) == 0 {
		return nil, nil
	}
	org := orgs[0]
	return &org, nil
}

// GetUserOrgs 批量返回用户组织快照；不存在的 ID 不出现在结果 map 中。
func (b *userBridge) GetUserOrgs(ctx context.Context, userIDs []int64) (map[int64]contracts.OrgUser, error) {
	result := make(map[int64]contracts.OrgUser, len(userIDs))
	orgs, err := b.orgUsersByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	for _, org := range orgs {
		result[org.UserID] = org
	}
	return result, nil
}

// ListClassMembers 返回班级当前成员（行政班按 users.class_id、选班班按 users.elective_class_id）；
// 班级不存在返回 (nil, nil)。返回全体未删除成员（含非 active 状态），由调用方按 status 过滤。
func (b *userBridge) ListClassMembers(ctx context.Context, classID int64) ([]contracts.OrgUser, error) {
	if classID <= 0 {
		return nil, nil
	}
	var class model.Class
	err := b.db.WithContext(ctx).Select("id", "type").Where("id = ?", classID).First(&class).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	column := "class_id"
	if class.Type == model.ClassTypeElective {
		column = "elective_class_id"
	}
	var users []model.User
	if err := b.db.WithContext(ctx).
		Select(orgUserColumns).
		Where("deleted_at IS NULL").
		Where(column+" = ?", classID).
		Find(&users).Error; err != nil {
		return nil, err
	}
	return b.orgUsersFromModels(ctx, users)
}

// ListTeamMembers 返回团队当前成员；团队不存在返回 (nil, nil)。
func (b *userBridge) ListTeamMembers(ctx context.Context, teamID int64) ([]contracts.OrgUser, error) {
	if teamID <= 0 {
		return nil, nil
	}
	var team model.Team
	err := b.db.WithContext(ctx).Select("id").Where("id = ?", teamID).First(&team).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var userIDs []int64
	if err := b.db.WithContext(ctx).Model(&model.TeamMember{}).
		Where("team_id = ?", teamID).Pluck("user_id", &userIDs).Error; err != nil {
		return nil, err
	}
	return b.orgUsersByIDs(ctx, userIDs)
}

// GetClassBrief 返回班级摘要；不存在返回 (nil, nil)。
func (b *userBridge) GetClassBrief(ctx context.Context, classID int64) (*contracts.ClassBrief, error) {
	if classID <= 0 {
		return nil, nil
	}
	var class model.Class
	err := b.db.WithContext(ctx).Select("id", "type", "name", "status").
		Where("id = ?", classID).First(&class).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &contracts.ClassBrief{
		ClassID: int64(class.ID),
		Type:    class.Type,
		// Term 为 Deprecated 兼容字段：v1 无学期，恒空；TODO(C2) 删除。
		Term:   "",
		Name:   class.Name,
		Status: class.Status,
	}, nil
}

// GetTeamBrief 返回团队摘要；不存在返回 (nil, nil)。
func (b *userBridge) GetTeamBrief(ctx context.Context, teamID int64) (*contracts.TeamBrief, error) {
	if teamID <= 0 {
		return nil, nil
	}
	var team model.Team
	err := b.db.WithContext(ctx).Select("id", "name", "leader_id", "status").
		Where("id = ?", teamID).First(&team).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &contracts.TeamBrief{
		TeamID:   int64(team.ID),
		Name:     team.Name,
		LeaderID: team.LeaderID,
		Status:   team.Status,
	}, nil
}

// ListRankingSnapshot 返回排行榜/班级统计所需的组织快照（B5）：
//   - Classes：全部班级（含 archived，榜单过滤由 core_data 决定）；
//   - Teams：仅 active 团队（解散团队不进团队榜）；
//   - Users：参与榜单的用户——未删除、role_id<>3、is_test=false、status='active'，
//     带当前行政班/选班班与所属团队（一人一队），供 core_data 内存分组聚合。
//
// 一次调用最多 4 条小查询（classes / teams / users / team_members），但只发生在
// core_data 的 60s 缓存回源里，不会随请求逐班/逐用户放大。全部只读、字段最小化。
func (b *userBridge) ListRankingSnapshot(ctx context.Context) (*contracts.OrgRankingSnapshot, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("user bridge: 数据库未初始化")
	}
	snapshot := &contracts.OrgRankingSnapshot{
		Classes: []contracts.ClassBrief{},
		Teams:   []contracts.TeamBrief{},
		Users:   []contracts.OrgUser{},
	}

	var classes []model.Class
	if err := b.db.WithContext(ctx).
		Select("id", "type", "name", "status").
		Order("id").
		Find(&classes).Error; err != nil {
		return nil, fmt.Errorf("查询班级摘要失败: %w", err)
	}
	for i := range classes {
		class := &classes[i]
		snapshot.Classes = append(snapshot.Classes, contracts.ClassBrief{
			ClassID: int64(class.ID),
			Type:    class.Type,
			// Term 为 Deprecated 兼容字段：v1 无学期，恒空；TODO(C2) 删除。
			Term:   "",
			Name:   class.Name,
			Status: class.Status,
		})
	}

	var teams []model.Team
	if err := b.db.WithContext(ctx).
		Select("id", "name", "leader_id", "status").
		Where("status = ?", model.TeamStatusActive).
		Order("id").
		Find(&teams).Error; err != nil {
		return nil, fmt.Errorf("查询团队摘要失败: %w", err)
	}
	for i := range teams {
		team := &teams[i]
		snapshot.Teams = append(snapshot.Teams, contracts.TeamBrief{
			TeamID:   int64(team.ID),
			Name:     team.Name,
			LeaderID: team.LeaderID,
			Status:   team.Status,
		})
	}

	var users []model.User
	if err := b.db.WithContext(ctx).
		Select(rankingUserColumns).
		Where("deleted_at IS NULL").
		Where("role_id <> ?", permission.RoleTeacher).
		Where("is_test = ?", false).
		Where("status = ?", "active").
		Order("id").
		Find(&users).Error; err != nil {
		return nil, fmt.Errorf("查询排行榜用户失败: %w", err)
	}
	orgUsers, err := b.orgUsersFromModels(ctx, users)
	if err != nil {
		return nil, err
	}
	snapshot.Users = orgUsers
	return snapshot, nil
}

// ListTeamsByLeaderClass 返回队长当前属于该班的 active 团队列表（spec §7.3 / §10.4）。
// 班级 type 决定匹配 users.class_id（行政班）还是 users.elective_class_id（选班班）；
// 班级不存在返回 (nil, nil)；队长已离校/为测试号/教师的团队不展示（与榜单过滤口径一致）。
func (b *userBridge) ListTeamsByLeaderClass(ctx context.Context, classID int64) ([]contracts.TeamBrief, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("user bridge: 数据库未初始化")
	}
	if classID <= 0 {
		return nil, nil
	}
	var class model.Class
	err := b.db.WithContext(ctx).Select("id", "type").Where("id = ?", classID).First(&class).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	column := "class_id"
	if class.Type == model.ClassTypeElective {
		column = "elective_class_id"
	}
	var teams []model.Team
	if err := b.db.WithContext(ctx).
		Table("teams").
		Select("teams.id", "teams.name", "teams.leader_id", "teams.status").
		Joins("JOIN users u ON u.id = teams.leader_id").
		Where("teams.status = ?", model.TeamStatusActive).
		Where("u.deleted_at IS NULL").
		Where("u.status = ?", "active").
		Where("u.is_test = ?", false).
		Where("u.role_id <> ?", permission.RoleTeacher).
		Where("u."+column+" = ?", classID).
		Order("teams.id").
		Find(&teams).Error; err != nil {
		return nil, fmt.Errorf("查询班级团队失败: %w", err)
	}
	result := make([]contracts.TeamBrief, 0, len(teams))
	for i := range teams {
		team := &teams[i]
		result = append(result, contracts.TeamBrief{
			TeamID:   int64(team.ID),
			Name:     team.Name,
			LeaderID: team.LeaderID,
			Status:   team.Status,
		})
	}
	return result, nil
}

// orgUsersByIDs 批量读取未删除用户的组织快照，并补当前团队归属。
// 去重、忽略非法 ID；返回顺序不保证（调用方需要稳定顺序时自行排序）。
func (b *userBridge) orgUsersByIDs(ctx context.Context, userIDs []int64) ([]contracts.OrgUser, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("user bridge: 数据库未初始化")
	}
	ids := make([]int64, 0, len(userIDs))
	seen := make(map[int64]struct{}, len(userIDs))
	for _, id := range userIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return []contracts.OrgUser{}, nil
	}
	var users []model.User
	if err := b.db.WithContext(ctx).
		Select(orgUserColumns).
		Where("id IN ? AND deleted_at IS NULL", ids).
		Find(&users).Error; err != nil {
		return nil, err
	}
	return b.orgUsersFromModels(ctx, users)
}

// orgUsersFromModels 把 users 行转换为 contracts.OrgUser 并补齐 team_members 归属。
func (b *userBridge) orgUsersFromModels(ctx context.Context, users []model.User) ([]contracts.OrgUser, error) {
	if len(users) == 0 {
		return []contracts.OrgUser{}, nil
	}
	result := make([]contracts.OrgUser, 0, len(users))
	ids := make([]int64, 0, len(users))
	for i := range users {
		user := &users[i]
		result = append(result, contracts.OrgUser{
			UserID:          int64(user.ID),
			Username:        user.Username,
			Name:            user.Name,
			Avatar:          user.Avatar,
			RoleID:          user.RoleID,
			Status:          user.Status,
			IsTest:          user.IsTest,
			StudentID7:      user.StudentID7OrEmpty(), // 生成列派生，只读（C2 收口）
			StudentID10:     user.StudentIDOrEmpty(),  // student_id 原始 10 位，只读
			ClassID:         user.ClassIDOrZero(),
			ElectiveClassID: user.ElectiveClassIDOrZero(),
		})
		ids = append(ids, int64(user.ID))
	}
	var members []model.TeamMember
	if err := b.db.WithContext(ctx).
		Select("team_id", "user_id", "role").
		Where("user_id IN ?", ids).
		Find(&members).Error; err != nil {
		return nil, err
	}
	teamByUser := make(map[int64]model.TeamMember, len(members))
	for _, member := range members {
		teamByUser[member.UserID] = member
	}
	for i := range result {
		if member, ok := teamByUser[result[i].UserID]; ok {
			result[i].TeamID = member.TeamID
			result[i].TeamRole = member.Role
		}
	}
	return result, nil
}
