//go:build integration

package service

// 二期 B6 后台管理集成测试（默认不参与 CI）：需要真实 PostgreSQL 16（迁移 0011）。
//
//	JUXFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -tags=integration -run 'TestClassAdminIntegration|TestTeamOfUserIntegration|TestAdminUserIntegration|TestRosterBatchStatusFilterIntegration' ./app/user/internal/service
//
// 覆盖验收要求：班级建/改/删/合并（有学生禁删 409、改名后用户跟随、合并迁移成员并归档源班、
// 同名归档班恢复）、staff 读/管理员写权限矩阵、当前学期设置、team/of-user 隐私与 404、
// 教师账号 role 过滤/禁用/重置密码且不回密码、roster batches failed 过滤。

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/user/internal/data"
	"cwxu-algo/app/user/internal/data/dal"
	"cwxu-algo/app/user/internal/data/model"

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

// resetAdminIntegrationTables 在 openIntegrationDB 基础上清掉团队/系统配置等本次用例涉及的表。
func resetAdminIntegrationTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, stmt := range []string{
		"TRUNCATE team_members, teams RESTART IDENTITY CASCADE",
		"DELETE FROM system_configs WHERE key = 'org.current_term'",
		"DELETE FROM operation_logs",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("清理测试表失败 %q: %v", stmt, err)
		}
	}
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

// TestClassAdminIntegration 班级 CRUD + 合并 + 权限 + 当前学期。
func TestClassAdminIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	resetAdminIntegrationTables(t, db)
	svc := newClassTestService(db)
	ctxAdmin := withRole(permission.RoleAdmin)
	ctxTeacher := withRole(permission.RoleTeacher)
	ctxStudent := withRole(permission.RoleUser)

	// 1) 当前学期：管理员可设，教师/学生 403，非法格式 400。
	termReply, err := svc.SetOrgTerm(ctxAdmin, &AdminOrgTermRequest{Term: "2026-1"})
	if err != nil || termReply.Term != "2026-1" || termReply.OldTerm != "" {
		t.Fatalf("设置当前学期 = (%+v,%v)", termReply, err)
	}
	if _, err := svc.SetOrgTerm(ctxTeacher, &AdminOrgTermRequest{Term: "2026-2"}); kerrors.Code(err) != 403 {
		t.Fatalf("教师设置学期 err=%v, want 403", err)
	}
	if _, err := svc.SetOrgTerm(ctxAdmin, &AdminOrgTermRequest{Term: "2026/1"}); kerrors.Code(err) != 400 {
		t.Fatalf("非法学期 err=%v, want 400", err)
	}

	// 2) 新建班级：教师/学生 403；重复 active 409。
	created, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{
		Type: "admin", Term: "2026-1", Name: "软件工程231班",
		College: "计算机学院", Major: "软件工程", Grade: "2023",
	})
	if err != nil || created.ClassID <= 0 {
		t.Fatalf("创建班级 = (%+v,%v)", created, err)
	}
	if _, err := svc.Create(ctxTeacher, &AdminClassCreateRequest{Type: "admin", Term: "2026-1", Name: "教师不能建"}); kerrors.Code(err) != 403 {
		t.Fatalf("教师创建班级 err=%v, want 403", err)
	}
	if _, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "admin", Term: "2026-1", Name: "软件工程231班"}); kerrors.Code(err) != 409 {
		t.Fatalf("重复班级 err=%v, want 409", err)
	}

	// 3) staff 读：缺省学期取 org.current_term，只返回 active；学生 403。
	list, err := svc.List(ctxTeacher, &ClassListRequest{})
	if err != nil || list.Term != "2026-1" || len(list.List) != 1 {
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

	// 4) 有学生引用：列表 members=1、删除 409。
	student := mustDBUser(t, db, "stu1", "张三", permission.RoleUser)
	if err := db.Model(&model.User{}).Where("id = ?", student.ID).Update("class_id", created.ClassID).Error; err != nil {
		t.Fatalf("绑定学生班级失败: %v", err)
	}
	list, err = svc.List(ctxAdmin, &ClassListRequest{Term: "2026-1"})
	if err != nil || len(list.List) != 1 || list.List[0].Members != 1 {
		t.Fatalf("成员数统计 = (%+v,%v)", list, err)
	}
	if _, err := svc.Delete(ctxAdmin, &AdminClassDeleteRequest{ClassID: created.ClassID}); kerrors.Code(err) != 409 {
		t.Fatalf("有学生删班 err=%v, want 409", err)
	}

	// 5) 改名：class_id 不变，用户跟随；同名冲突 409。
	renamed := "软件工程231班（改）"
	if _, err := svc.Update(ctxAdmin, &AdminClassUpdateRequest{ClassID: created.ClassID, Name: &renamed}); err != nil {
		t.Fatalf("改名失败: %v", err)
	}
	var reloaded model.Class
	if err := db.Where("id = ?", created.ClassID).First(&reloaded).Error; err != nil || reloaded.Name != renamed {
		t.Fatalf("改名后班级 = (%+v,%v)", reloaded, err)
	}
	other, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "admin", Term: "2026-1", Name: "软件工程232班"})
	if err != nil {
		t.Fatalf("创建第二个班级失败: %v", err)
	}
	if _, err := svc.Update(ctxAdmin, &AdminClassUpdateRequest{ClassID: other.ClassID, Name: &renamed}); kerrors.Code(err) != 409 {
		t.Fatalf("重名改名 err=%v, want 409", err)
	}

	// 6) 合并：成员迁移到目标班、源班归档；重复合并/自合并/跨类型 拒绝。
	merged, err := svc.Merge(ctxAdmin, &AdminClassMergeRequest{SourceClassID: created.ClassID, TargetClassID: other.ClassID})
	if err != nil || merged.ClassID != other.ClassID || merged.MovedUsers != 1 {
		t.Fatalf("合并班级 = (%+v,%v)", merged, err)
	}
	var moved model.User
	if err := db.Where("id = ?", student.ID).First(&moved).Error; err != nil || moved.ClassIDOrZero() != other.ClassID {
		t.Fatalf("合并后用户班级 = (%d,%v)", moved.ClassIDOrZero(), err)
	}
	var archivedAfterMerge model.Class
	if err := db.Where("id = ?", created.ClassID).First(&archivedAfterMerge).Error; err != nil || archivedAfterMerge.Status != model.ClassStatusArchived {
		t.Fatalf("合并后源班 = (%+v,%v)", archivedAfterMerge, err)
	}
	if _, err := svc.Merge(ctxAdmin, &AdminClassMergeRequest{SourceClassID: created.ClassID, TargetClassID: other.ClassID}); kerrors.Code(err) != 409 {
		t.Fatalf("重复合并 err=%v, want 409", err)
	}
	if _, err := svc.Merge(ctxAdmin, &AdminClassMergeRequest{SourceClassID: other.ClassID, TargetClassID: other.ClassID}); kerrors.Code(err) != 400 {
		t.Fatalf("自合并 err=%v, want 400", err)
	}
	electiveA, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "elective", Term: "2026-1", Name: "算法竞赛1班"})
	if err != nil {
		t.Fatalf("创建选班班失败: %v", err)
	}
	if _, err := svc.Merge(ctxAdmin, &AdminClassMergeRequest{SourceClassID: electiveA.ClassID, TargetClassID: other.ClassID}); kerrors.Code(err) != 400 {
		t.Fatalf("跨类型合并 err=%v, want 400", err)
	}

	// 7) 同名归档班：再次 create 会恢复为 active（class_id 不变），而不是唯一约束报错。
	revived, err := svc.Create(ctxAdmin, &AdminClassCreateRequest{Type: "admin", Term: "2026-1", Name: renamed})
	if err != nil || revived.ClassID != created.ClassID {
		t.Fatalf("恢复归档班 = (%+v,%v), want classID=%d", revived, err, created.ClassID)
	}
	var revivedClass model.Class
	if err := db.Where("id = ?", created.ClassID).First(&revivedClass).Error; err != nil || revivedClass.Status != model.ClassStatusActive {
		t.Fatalf("恢复后班级状态 = (%+v,%v)", revivedClass, err)
	}

	// 8) 目标班仍有成员时不能删；清空成员后可软删。
	if _, err := svc.Delete(ctxAdmin, &AdminClassDeleteRequest{ClassID: other.ClassID}); kerrors.Code(err) != 409 {
		t.Fatalf("有成员删目标班 err=%v, want 409", err)
	}
	if err := db.Model(&model.User{}).Where("id = ?", student.ID).Update("class_id", nil).Error; err != nil {
		t.Fatalf("清空用户班级失败: %v", err)
	}
	if _, err := svc.Delete(ctxAdmin, &AdminClassDeleteRequest{ClassID: other.ClassID}); err != nil {
		t.Fatalf("清空后删班失败: %v", err)
	}
	var deletedClass model.Class
	if err := db.Where("id = ?", other.ClassID).First(&deletedClass).Error; err != nil || deletedClass.Status != model.ClassStatusArchived {
		t.Fatalf("软删后班级 = (%+v,%v)", deletedClass, err)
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
	resetAdminIntegrationTables(t, db)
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

// TestAdminUserIntegration 教师账号：role 过滤、禁用、重置密码、响应不含密码。
func TestAdminUserIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	resetAdminIntegrationTables(t, db)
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

	// 重置教师密码：返回一次性临时密码，token_version 继续增加，不回密码字段到列表。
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

// TestRosterBatchStatusFilterIntegration 导入记录按状态过滤（后台「失败导入批次数」用）。
func TestRosterBatchStatusFilterIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	resetAdminIntegrationTables(t, db)
	rosterSvc := NewRosterService(&data.Data{DB: db})
	ctx := context.Background()

	batches := []model.RosterBatch{
		{Kind: model.RosterKindAdmin, Term: "2026-1", FileName: "a.csv", Status: model.RosterBatchStatusCommitted},
		{Kind: model.RosterKindAdmin, Term: "2026-1", FileName: "b.csv", Status: model.RosterBatchStatusPreviewed},
		{Kind: model.RosterKindAdmin, Term: "2026-1", FileName: "c.csv", Status: model.RosterBatchStatusFailed},
		{Kind: model.RosterKindAdmin, Term: "2026-1", FileName: "d.csv", Status: model.RosterBatchStatusFailed},
	}
	for i := range batches {
		if err := db.Create(&batches[i]).Error; err != nil {
			t.Fatalf("创建导入批次失败: %v", err)
		}
	}
	failed, err := rosterSvc.Batches(ctx, 1, 10, "failed")
	if err != nil || failed.Total != 2 || len(failed.List) != 2 {
		t.Fatalf("failed 过滤 = (%+v,%v), want 2", failed, err)
	}
	for _, item := range failed.List {
		if item.Status != model.RosterBatchStatusFailed {
			t.Fatalf("failed 过滤混入其它状态: %+v", item)
		}
	}
	all, err := rosterSvc.Batches(ctx, 1, 10, "")
	if err != nil || all.Total != 4 {
		t.Fatalf("不过滤 = (%+v,%v), want 4", all, err)
	}
	if _, err := rosterSvc.Batches(ctx, 1, 10, "bogus"); kerrors.Code(err) != 400 {
		t.Fatalf("非法 status err=%v, want 400", err)
	}
	// 越界页返回空列表即可（不报错）。
	if extra, err := rosterSvc.Batches(ctx, 999, 10, "failed"); err != nil || extra.Total != 2 || len(extra.List) != 0 {
		t.Fatalf("越界分页 = (%+v,%v), want total=2 list=[]", extra, err)
	}
}
