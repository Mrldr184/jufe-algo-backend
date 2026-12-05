//go:build integration

package service

// 班级 / 团队 of-user / 后台用户 / 批次状态过滤 集成测试（v1：无学期维度）。
// 共享一次性容器，必须串行：go test -p 1 -tags=integration ...

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"jufe-algo/app/common/permission"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/dal"
	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/gorm"
)

// newClassTestService 用真实 DB + ProfileDal 构造班级服务（操作日志写 operation_logs）。
func newClassTestService(db *gorm.DB) *ClassService {
	dataSet := &data.Data{DB: db}
	return NewClassService(dataSet, dal.NewProfileDal(dataSet))
}

// withRole 构造带登录态上下文；UserID 仅用于操作日志，不要求真实存在。
func withRole(roleID int) context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: 900 + int64(roleID), RoleID: roleID, Name: "tester"})
}

func mustDBUser(t *testing.T, db *gorm.DB, username, name string, roleID int) *model.User {
	t.Helper()
	user := &model.User{
		Username: username,
		Password: "x",
		Name:     name,
		RoleID:   roleID,
		Status:   UserStatusActive,
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	return user
}

func mustDBTeam(t *testing.T, db *gorm.DB, name string, leaderID int64, memberIDs []int64) *model.Team {
	t.Helper()
	team := &model.Team{Name: name, LeaderID: leaderID, Status: model.TeamStatusActive}
	if err := db.Create(team).Error; err != nil {
		t.Fatalf("创建测试团队失败: %v", err)
	}
	for _, userID := range memberIDs {
		role := model.TeamMemberRoleMember
		if userID == leaderID {
			role = model.TeamMemberRoleLeader
		}
		if err := db.Create(&model.TeamMember{TeamID: int64(team.ID), UserID: userID, Role: role}).Error; err != nil {
			t.Fatalf("创建测试团队成员失败: %v", err)
		}
	}
	return team
}

func mustQueryClass(t *testing.T, db *gorm.DB, classID int64) *model.Class {
	t.Helper()
	var class model.Class
	if err := db.Where("id = ?", classID).First(&class).Error; err != nil {
		t.Fatalf("查询班级 %d 失败: %v", classID, err)
	}
	return &class
}

// TestClassAdminIntegration 班级 CRUD + 合并 + 恢复 + 权限（v1：无学期/年级/班主任字段）。
func TestClassAdminIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	svc := newClassTestService(db)
	ctxAdmin := withRole(permission.RoleAdmin)
	ctxTeacher := withRole(permission.RoleTeacher)
	ctxStudent := withRole(permission.RoleUser)

	// 1) 新建班级：教师/学生 403；type 非法/空名/超长名 400。
	created, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{
		Type: "admin", Name: "软件工程231班", College: "计算机学院", Major: "软件工程",
	})
	if err != nil || created.ClassID <= 0 {
		t.Fatalf("创建班级 = (%+v,%v)", created, err)
	}
	if _, err := svc.Create(ctxTeacher, &AdminClassCreateRequest{Type: "admin", Name: "教师不能建"}); kerrors.Code(err) != 403 {
		t.Fatalf("教师创建班级 err=%v, want 403", err)
	}
	if _, err := svc.Create(ctxStudent, &AdminClassCreateRequest{Type: "admin", Name: "学生不能建"}); kerrors.Code(err) != 403 {
		t.Fatalf("学生创建班级 err=%v, want 403", err)
	}
	if _, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "group", Name: "x"}); kerrors.Code(err) != 400 {
		t.Fatalf("非法 type err=%v, want 400", err)
	}
	if _, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "admin", Name: "   "}); kerrors.Code(err) != 400 {
		t.Fatalf("空班级名 err=%v, want 400", err)
	}
	if _, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "admin", Name: strings.Repeat("班", classNameMaxLen+1)}); kerrors.Code(err) != 400 {
		t.Fatalf("超长班级名 err=%v, want 400", err)
	}
	// 同类型同名（大小写不敏感）409；不同类型同名允许。
	if _, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "admin", Name: "  软件工程231班 "}); kerrors.Code(err) != 409 {
		t.Fatalf("重复班级 err=%v, want 409", err)
	}

	// 2) staff 读：只返回 active、可按 type 过滤；学生 403。
	list, err := svc.List(ctxTeacher, &ClassListRequest{})
	if err != nil || len(list.List) != 1 {
		t.Fatalf("staff 班级列表 = (%+v,%v)", list, err)
	}
	if list.List[0].Members != 0 || list.List[0].Type != "admin" || list.List[0].Name != "软件工程231班" {
		t.Fatalf("班级行 = %+v", list.List[0])
	}
	if _, err := svc.List(ctxStudent, &ClassListRequest{}); kerrors.Code(err) != 403 {
		t.Fatalf("学生读班级列表 err=%v, want 403", err)
	}
	if elective, err := svc.List(ctxAdmin, &ClassListRequest{Type: "elective"}); err != nil || len(elective.List) != 0 {
		t.Fatalf("type=elective 过滤 = (%+v,%v)", elective, err)
	}
	if _, err := svc.List(ctxAdmin, &ClassListRequest{Type: "bogus"}); kerrors.Code(err) != 400 {
		t.Fatalf("非法 type 过滤 err=%v, want 400", err)
	}

	// 3) 有学生引用：members=1、删除 409。
	student := mustDBUser(t, db, "stu1", "张三", permission.RoleUser)
	if err := db.Model(&model.User{}).Where("id = ?", student.ID).Update("class_id", created.ClassID).Error; err != nil {
		t.Fatalf("绑定学生班级失败: %v", err)
	}
	list, err = svc.List(ctxAdmin, &ClassListRequest{})
	if err != nil || len(list.List) != 1 || list.List[0].Members != 1 {
		t.Fatalf("成员数统计 = (%+v,%v)", list, err)
	}
	if _, err := svc.Delete(ctxAdmin, &AdminClassDeleteRequest{ClassID: created.ClassID}); kerrors.Code(err) != 409 {
		t.Fatalf("有学生删班 err=%v, want 409", err)
	}

	// 4) 改名：class_id 不变、用户跟随；同名冲突 409（大小写不同也算）。
	renamed := "软件工程231班（改）"
	if _, err := svc.Update(ctxAdmin, &AdminClassUpdateRequest{ClassID: created.ClassID, Name: &renamed}); err != nil {
		t.Fatalf("改名失败: %v", err)
	}
	if reloaded := mustQueryClass(t, db, created.ClassID); reloaded.Name != renamed {
		t.Fatalf("改名后班级 = %+v", reloaded)
	}
	other, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "admin", Name: "软件工程232班"})
	if err != nil {
		t.Fatalf("创建第二个班级失败: %v", err)
	}
	if _, err := svc.Update(ctxAdmin, &AdminClassUpdateRequest{ClassID: other.ClassID, Name: &renamed}); kerrors.Code(err) != 409 {
		t.Fatalf("重名改名 err=%v, want 409", err)
	}

	// 5) 合并：成员迁移到目标班、源班归档；重复合并/自合并/跨类型 拒绝。
	merged, err := svc.Merge(ctxAdmin, &AdminClassMergeRequest{SourceClassID: created.ClassID, TargetClassID: other.ClassID})
	if err != nil || merged.ClassID != other.ClassID || merged.MovedUsers != 1 {
		t.Fatalf("合并班级 = (%+v,%v)", merged, err)
	}
	var moved model.User
	if err := db.Where("id = ?", student.ID).First(&moved).Error; err != nil || moved.ClassIDOrZero() != other.ClassID {
		t.Fatalf("合并后用户班级 = (%d,%v)", moved.ClassIDOrZero(), err)
	}
	if archived := mustQueryClass(t, db, created.ClassID); archived.Status != model.ClassStatusArchived {
		t.Fatalf("合并后源班 = %+v", archived)
	}
	if _, err := svc.Merge(ctxAdmin, &AdminClassMergeRequest{SourceClassID: created.ClassID, TargetClassID: other.ClassID}); kerrors.Code(err) != 409 {
		t.Fatalf("重复合并 err=%v, want 409", err)
	}
	if _, err := svc.Merge(ctxAdmin, &AdminClassMergeRequest{SourceClassID: other.ClassID, TargetClassID: other.ClassID}); kerrors.Code(err) != 400 {
		t.Fatalf("自合并 err=%v, want 400", err)
	}
	electiveA, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "elective", Name: "算法竞赛1班"})
	if err != nil {
		t.Fatalf("创建选班班失败: %v", err)
	}
	if _, err := svc.Merge(ctxAdmin, &AdminClassMergeRequest{SourceClassID: electiveA.ClassID, TargetClassID: other.ClassID}); kerrors.Code(err) != 400 {
		t.Fatalf("跨类型合并 err=%v, want 400", err)
	}

	// 6) 同名归档班：再次 create 会恢复为 active（class_id 不变），而不是唯一约束报错。
	revived, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "admin", Name: renamed})
	if err != nil || revived.ClassID != created.ClassID {
		t.Fatalf("恢复归档班 = (%+v,%v), want classID=%d", revived, err, created.ClassID)
	}
	if revivedClass := mustQueryClass(t, db, created.ClassID); revivedClass.Status != model.ClassStatusActive {
		t.Fatalf("恢复后班级状态 = %+v", revivedClass)
	}

	// 7) 目标班仍有成员时不能删；清空成员后可软删；重复删 409、不存在 404。
	if _, err := svc.Delete(ctxAdmin, &AdminClassDeleteRequest{ClassID: other.ClassID}); kerrors.Code(err) != 409 {
		t.Fatalf("有成员删目标班 err=%v, want 409", err)
	}
	if err := db.Model(&model.User{}).Where("id = ?", student.ID).Update("class_id", nil).Error; err != nil {
		t.Fatalf("清空用户班级失败: %v", err)
	}
	if _, err := svc.Delete(ctxAdmin, &AdminClassDeleteRequest{ClassID: other.ClassID}); err != nil {
		t.Fatalf("清空后删班失败: %v", err)
	}
	if deletedClass := mustQueryClass(t, db, other.ClassID); deletedClass.Status != model.ClassStatusArchived {
		t.Fatalf("软删后班级 = %+v", deletedClass)
	}
	if _, err := svc.Delete(ctxAdmin, &AdminClassDeleteRequest{ClassID: other.ClassID}); kerrors.Code(err) != 409 {
		t.Fatalf("重复删除 err=%v, want 409", err)
	}
	if _, err := svc.Delete(ctxAdmin, &AdminClassDeleteRequest{ClassID: 999999}); kerrors.Code(err) != 404 {
		t.Fatalf("删除不存在班级 err=%v, want 404", err)
	}
}

// TestTeamOfUserIntegration 他人当前团队只读映射：隐私字段不返回、无队为 null、用户不存在 404。
func TestTeamOfUserIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	teamSvc := NewTeamService(&data.Data{DB: db}, nil)
	ctx := withRole(permission.RoleUser)

	u1 := mustDBUser(t, db, "team_u1", "甲", permission.RoleUser)
	u2 := mustDBUser(t, db, "team_u2", "乙", permission.RoleUser)
	team := mustDBTeam(t, db, "红队", int64(u1.ID), []int64{int64(u1.ID), int64(u2.ID)})

	reply, err := teamSvc.OfUser(ctx, &TeamOfUserRequest{UserID: int64(u1.ID)})
	if err != nil || reply.Team == nil || reply.Team.TeamID != int64(team.ID) || reply.Team.TeamName != "红队" {
		t.Fatalf("of-user 有团队 = (%+v,%v)", reply, err)
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	for _, forbidden := range []string{"members", "studentId", "email", "password", "leaderName", "applications"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("of-user 响应泄露字段 %q: %s", forbidden, string(encoded))
		}
	}

	// 未加入团队：team=null。
	noTeam := mustDBUser(t, db, "team_u3", "丙", permission.RoleUser)
	reply, err = teamSvc.OfUser(ctx, &TeamOfUserRequest{UserID: int64(noTeam.ID)})
	if err != nil || reply.Team != nil {
		t.Fatalf("of-user 无团队 = (%+v,%v), want team=null", reply, err)
	}
	// 用户不存在：404；userId 缺失：400。
	if _, err := teamSvc.OfUser(ctx, &TeamOfUserRequest{UserID: 999999}); kerrors.Code(err) != 404 {
		t.Fatalf("of-user 不存在用户 err=%v, want 404", err)
	}
	if _, err := teamSvc.OfUser(ctx, &TeamOfUserRequest{}); kerrors.Code(err) != 400 {
		t.Fatalf("of-user 空 userId err=%v, want 400", err)
	}
	// 未登录：401。
	if _, err := teamSvc.OfUser(context.Background(), &TeamOfUserRequest{UserID: int64(u1.ID)}); kerrors.Code(err) != 401 {
		t.Fatalf("of-user 未登录 err=%v, want 401", err)
	}
}

// TestAdminUserIntegration 教师账号过滤/禁用/重置密码 + v1 单学号后台修改（7/10 位归一、唯一冲突、清空）。
func TestAdminUserIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	dataSet := &data.Data{DB: db}
	adminSvc := NewAdminService(dataSet, dal.NewProfileDal(dataSet))
	ctxAdmin := withRole(permission.RoleAdmin)

	teacher := mustDBUser(t, db, "teacher1", "王老师", permission.RoleTeacher)
	student := mustDBUser(t, db, "student1", "张三", permission.RoleUser)

	// roleId=3 过滤只返回教师；学生角色 0 也能过滤。
	teachers, err := adminSvc.ListUsers(ctxAdmin, &AdminUserListRequest{RoleID: "3"})
	if err != nil || teachers.Total != 1 || teachers.List[0].UserID != int64(teacher.ID) {
		t.Fatalf("教师列表 = (%+v,%v)", teachers, err)
	}
	students, err := adminSvc.ListUsers(ctxAdmin, &AdminUserListRequest{RoleID: "0"})
	if err != nil || students.Total != 1 || students.List[0].UserID != int64(student.ID) {
		t.Fatalf("学生列表 = (%+v,%v)", students, err)
	}
	encoded, err := json.Marshal(teachers)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if strings.Contains(strings.ToLower(string(encoded)), "password") {
		t.Fatalf("用户列表不得返回密码: %s", string(encoded))
	}
	if teachers.List[0].Email != "" || teachers.List[0].RoleName != "教师" {
		t.Fatalf("教师行字段 = %+v", teachers.List[0])
	}
	// 非法 roleId/status 400。
	if _, err := adminSvc.ListUsers(ctxAdmin, &AdminUserListRequest{RoleID: "9"}); kerrors.Code(err) != 400 {
		t.Fatalf("非法 roleId err=%v, want 400", err)
	}
	if _, err := adminSvc.ListUsers(ctxAdmin, &AdminUserListRequest{Status: "unknown"}); kerrors.Code(err) != 400 {
		t.Fatalf("非法 status err=%v, want 400", err)
	}
	// 教师调用后台用户列表：403。
	if _, err := adminSvc.ListUsers(withRole(permission.RoleTeacher), &AdminUserListRequest{}); kerrors.Code(err) != 403 {
		t.Fatalf("教师读后台用户列表 err=%v, want 403", err)
	}

	// v1 学号：7 位输入归一成 10 位写单列；只读字段 studentId7 由生成列派生。
	studentID7 := "0256853"
	if _, err := adminSvc.UpdateOrg(ctxAdmin, &AdminUpdateOrgRequest{UserID: int64(student.ID), StudentID7: &studentID7}); err != nil {
		t.Fatalf("后台设 7 位学号失败: %v", err)
	}
	var updated model.User
	if err := db.Where("id = ?", student.ID).First(&updated).Error; err != nil {
		t.Fatalf("查询学生失败: %v", err)
	}
	if updated.StudentIDOrEmpty() != "2202506853" || updated.StudentID7OrEmpty() != "0256853" {
		t.Fatalf("单学号写入/派生错误: student_id=%q student_id_7=%q", updated.StudentIDOrEmpty(), updated.StudentID7OrEmpty())
	}
	// 关键字可用 10 位或 7 位命中。
	if result, err := adminSvc.ListUsers(ctxAdmin, &AdminUserListRequest{Keyword: "2202506853"}); err != nil || result.Total != 1 {
		t.Fatalf("10 位关键字搜索 = (%+v,%v)", result, err)
	}
	if result, err := adminSvc.ListUsers(ctxAdmin, &AdminUserListRequest{Keyword: "0256853"}); err != nil || result.Total != 1 {
		t.Fatalf("7 位关键字搜索 = (%+v,%v)", result, err)
	}
	// 重复学号：把别人的学号改成一个已被占用的 10 位学号 → 409。
	conflictUser := mustCreateStudentUser(t, db, "conflict1", "冲突", "")
	dup := "2202506853"
	if _, err := adminSvc.UpdateOrg(ctxAdmin, &AdminUpdateOrgRequest{UserID: int64(conflictUser.ID), StudentID10: &dup}); kerrors.Code(err) != 409 {
		t.Fatalf("重复学号 err=%v, want 409", err)
	}
	// 清空学号：两个兼容字段都传空串 → student_id=NULL（教师/管理员无学号场景）。
	empty := ""
	if _, err := adminSvc.UpdateOrg(ctxAdmin, &AdminUpdateOrgRequest{UserID: int64(student.ID), StudentID7: &empty, StudentID10: &empty}); err != nil {
		t.Fatalf("清空学号失败: %v", err)
	}
	var cleared model.User
	if err := db.Where("id = ?", student.ID).First(&cleared).Error; err != nil || cleared.StudentID != nil {
		t.Fatalf("清空后学号应为 NULL: student_id=%v err=%v", cleared.StudentID, err)
	}

	// 禁用教师：status=disabled 且 token_version+1。
	var before model.User
	if err := db.Where("id = ?", teacher.ID).First(&before).Error; err != nil {
		t.Fatalf("读取教师失败: %v", err)
	}
	if _, err := adminSvc.UpdateOrg(ctxAdmin, &AdminUpdateOrgRequest{UserID: int64(teacher.ID), Status: UserStatusDisabled}); err != nil {
		t.Fatalf("禁用教师失败: %v", err)
	}
	var disabled model.User
	if err := db.Where("id = ?", teacher.ID).First(&disabled).Error; err != nil || disabled.Status != UserStatusDisabled {
		t.Fatalf("禁用后教师 = (%+v,%v)", disabled, err)
	}
	if disabled.TokenVersion <= before.TokenVersion {
		t.Fatalf("禁用后 token_version 未增加: before=%d after=%d", before.TokenVersion, disabled.TokenVersion)
	}

	// 重置教师密码：返回一次性临时密码，token_version 继续增加。
	reset, err := adminSvc.ResetPassword(ctxAdmin, &AdminResetPasswordRequest{UserID: int64(teacher.ID)})
	if err != nil || len(reset.TempPassword) < 8 {
		t.Fatalf("重置教师密码 = (%+v,%v)", reset, err)
	}
	var resetUser model.User
	if err := db.Where("id = ?", teacher.ID).First(&resetUser).Error; err != nil {
		t.Fatalf("读取重置后教师失败: %v", err)
	}
	if resetUser.TokenVersion <= disabled.TokenVersion {
		t.Fatalf("重置密码后 token_version 未增加: before=%d after=%d", disabled.TokenVersion, resetUser.TokenVersion)
	}
}

// TestRosterBatchStatusFilterIntegration 导入记录按类型/状态过滤（后台记录列表：kind 过滤 + 状态页签 + 分页）。
// v1 无学期维度；kind 与 status 同时传时取交集，total 为过滤后的总数。
func TestRosterBatchStatusFilterIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	rosterSvc := NewRosterService(&data.Data{DB: db})
	ctx := context.Background()

	batches := []model.RosterBatch{
		{Kind: model.RosterKindAdmin, FileName: "a.csv", Status: model.RosterBatchStatusCommitted},
		{Kind: model.RosterKindAdmin, FileName: "b.csv", Status: model.RosterBatchStatusPreviewed},
		{Kind: model.RosterKindAdmin, FileName: "c.csv", Status: model.RosterBatchStatusFailed},
		{Kind: model.RosterKindAdmin, FileName: "d.csv", Status: model.RosterBatchStatusFailed},
		{Kind: model.RosterKindElective, FileName: "e.csv", Status: model.RosterBatchStatusCommitted},
		{Kind: model.RosterKindElective, FileName: "f.csv", Status: model.RosterBatchStatusPreviewed},
	}
	for i := range batches {
		if err := db.Create(&batches[i]).Error; err != nil {
			t.Fatalf("创建导入批次失败: %v", err)
		}
	}

	// 1) 既有 status 过滤语义不变（全库 6 条：4 admin + 2 elective）。
	failed, err := rosterSvc.Batches(ctx, 1, 10, "failed", "")
	if err != nil || failed.Total != 2 || len(failed.List) != 2 {
		t.Fatalf("failed 过滤 = (%+v,%v), want 2", failed, err)
	}
	for _, item := range failed.List {
		if item.Status != model.RosterBatchStatusFailed {
			t.Fatalf("failed 过滤混入其它状态: %+v", item)
		}
	}
	all, err := rosterSvc.Batches(ctx, 1, 10, "", "")
	if err != nil || all.Total != 6 || len(all.List) != 6 {
		t.Fatalf("不过滤 = (%+v,%v), want 6（4 admin + 2 elective）", all, err)
	}
	if _, err := rosterSvc.Batches(ctx, 1, 10, "bogus", ""); kerrors.Code(err) != 400 {
		t.Fatalf("非法 status err=%v, want 400", err)
	}

	// 2) kind 过滤：list 只含对应类型，total 为过滤后总数。
	adminOnly, err := rosterSvc.Batches(ctx, 1, 10, "", "admin")
	if err != nil || adminOnly.Total != 4 || len(adminOnly.List) != 4 {
		t.Fatalf("kind=admin 过滤 = (%+v,%v), want total=4", adminOnly, err)
	}
	for _, item := range adminOnly.List {
		if item.Kind != model.RosterKindAdmin {
			t.Fatalf("kind=admin 过滤混入其它类型: %+v", item)
		}
	}
	electiveOnly, err := rosterSvc.Batches(ctx, 1, 10, "", "elective")
	if err != nil || electiveOnly.Total != 2 || len(electiveOnly.List) != 2 {
		t.Fatalf("kind=elective 过滤 = (%+v,%v), want total=2", electiveOnly, err)
	}
	for _, item := range electiveOnly.List {
		if item.Kind != model.RosterKindElective {
			t.Fatalf("kind=elective 过滤混入其它类型: %+v", item)
		}
	}

	// 3) kind + status 取交集。
	electivePreviewed, err := rosterSvc.Batches(ctx, 1, 10, "previewed", "elective")
	if err != nil || electivePreviewed.Total != 1 || len(electivePreviewed.List) != 1 || electivePreviewed.List[0].FileName != "f.csv" {
		t.Fatalf("kind+status 交集 = (%+v,%v), want 仅 f.csv", electivePreviewed, err)
	}
	adminFailed, err := rosterSvc.Batches(ctx, 1, 10, "failed", "admin")
	if err != nil || adminFailed.Total != 2 || len(adminFailed.List) != 2 {
		t.Fatalf("admin+failed 交集 = (%+v,%v), want total=2", adminFailed, err)
	}

	// 4) kind 归一化：大小写/首尾空格；非法值 400 且提示中文白名单。
	normalized, err := rosterSvc.Batches(ctx, 1, 10, "", " ELECTIVE ")
	if err != nil || normalized.Total != 2 {
		t.Fatalf("kind 归一化 = (%+v,%v), want total=2", normalized, err)
	}
	for _, badKind := range []string{"bogus", "admins", "elec", "admin,elective"} {
		_, err := rosterSvc.Batches(ctx, 1, 10, "", badKind)
		if kerrors.Code(err) != 400 || !strings.Contains(kerrors.FromError(err).Message, "kind 只能是 admin 或 elective") {
			t.Fatalf("非法 kind=%q err=%v, want 400 且提示白名单", badKind, err)
		}
	}

	// 5) 过滤后分页：越界页返回空列表，total 仍是过滤后总数。
	if extra, err := rosterSvc.Batches(ctx, 999, 10, "", "elective"); err != nil || extra.Total != 2 || len(extra.List) != 0 {
		t.Fatalf("kind 过滤越界分页 = (%+v,%v), want total=2 list=[]", extra, err)
	}
	if extra, err := rosterSvc.Batches(ctx, 999, 10, "failed", ""); err != nil || extra.Total != 2 || len(extra.List) != 0 {
		t.Fatalf("status 过滤越界分页 = (%+v,%v), want total=2 list=[]", extra, err)
	}
}
