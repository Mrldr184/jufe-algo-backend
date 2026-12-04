//go:build integration

package service

// 二期团队集成测试（默认不参与 CI）：需要真实 PostgreSQL 16。
//
//	JUXFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -tags=integration -run TestTeamIntegration ./app/user/internal/service
//
// 覆盖验收要求：建队→申请→审批→满员拒绝→重复审批→移出→退出→转让→解散→解散后可入新队；
// 并发双审批不超 10；同一用户被两个团队并发审批时只入一队；教师只读/非组长权限拒绝/管理员治理。

import (
	"context"
	"strconv"
	"sync"
	"testing"

	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/user/internal/data"
	"cwxu-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/gorm"
)

// fakeTeamStatsBridge 是 contracts.CoreBridge 的最小测试替身：团队统计返回预置快照。
type fakeTeamStatsBridge struct {
	stats map[int64]contracts.UserACStat
}

func (f *fakeTeamStatsBridge) GetLastSubmitTimes(context.Context, []int64) (map[int64]int64, error) {
	return map[int64]int64{}, nil
}

func (f *fakeTeamStatsBridge) GetUserSpiders(context.Context, int64) ([]contracts.SpiderAccount, error) {
	return []contracts.SpiderAccount{}, nil
}

func (f *fakeTeamStatsBridge) PurgeUserDataTx(context.Context, *gorm.DB, int64) error { return nil }

func (f *fakeTeamStatsBridge) InvalidateUserCache(context.Context, int64) {}

func (f *fakeTeamStatsBridge) GetUserACStats(_ context.Context, userIDs []int64) (map[int64]contracts.UserACStat, error) {
	result := make(map[int64]contracts.UserACStat, len(userIDs))
	for _, id := range userIDs {
		result[id] = f.stats[id]
	}
	return result, nil
}

// 编译期兜底：fakeTeamStatsBridge 必须实现 contracts.CoreBridge。
var _ contracts.CoreBridge = (*fakeTeamStatsBridge)(nil)

// openTeamTestDB 复用认领注册集成测试的迁移/清理流程，并额外清空团队三张表。
func openTeamTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := openIntegrationDB(t)
	if err := db.Exec("TRUNCATE team_applications, team_members, teams RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清理团队表失败: %v", err)
	}
	return db
}

func newTestTeamService(db *gorm.DB, stats map[int64]contracts.UserACStat) *TeamService {
	var bridge contracts.CoreBridge
	if stats != nil {
		bridge = &fakeTeamStatsBridge{stats: stats}
	}
	return NewTeamService(&data.Data{DB: db}, bridge)
}

// teamCtx 构造登录态上下文（auth.WithSession 的测试用途）。
func teamCtx(user *model.User) context.Context {
	return auth.WithSession(context.Background(), &auth.Session{
		UserID:   int64(user.ID),
		Username: user.Username,
		RoleID:   user.RoleID,
	})
}

func mustCreateTeamUser(t *testing.T, db *gorm.DB, username, name string, roleID int) *model.User {
	t.Helper()
	user := &model.User{
		Username: username,
		Password: "x",
		Name:     name,
		RoleID:   roleID,
		Status:   UserStatusActive,
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("创建测试用户 %s 失败: %v", username, err)
	}
	return user
}

func mustWantCode(t *testing.T, err error, want int, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: 期望错误码 %d，实际成功", label, want)
	}
	if got := kerrors.Code(err); got != want {
		t.Fatalf("%s: 错误码 = %d, want %d (err=%v)", label, got, want, err)
	}
}

func mustNoErr(t *testing.T, err error, label string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: 期望成功，实际报错: %v", label, err)
	}
}

func mustApplyAndApprove(t *testing.T, svc *TeamService, db *gorm.DB, leader, applicant *model.User, teamID int64) {
	t.Helper()
	_, err := svc.Apply(teamCtx(applicant), &TeamApplyRequest{TeamID: teamID, Reason: "一起训练"})
	mustNoErr(t, err, "申请加入")
	var app model.TeamApplication
	if err := db.Where("team_id = ? AND user_id = ? AND status = ?", teamID, int64(applicant.ID), model.TeamApplicationPending).
		First(&app).Error; err != nil {
		t.Fatalf("查询待审申请失败: %v", err)
	}
	_, err = svc.Review(teamCtx(leader), &TeamReviewRequest{ApplicationID: int64(app.ID), Approve: true})
	mustNoErr(t, err, "审批通过")
}

func countTeamMembers(t *testing.T, db *gorm.DB, teamID int64) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&model.TeamMember{}).Where("team_id = ?", teamID).Count(&count).Error; err != nil {
		t.Fatalf("统计成员数失败: %v", err)
	}
	return count
}

func strPtr(v string) *string { return &v }

func TestTeamIntegrationFullFlow(t *testing.T) {
	db := openTeamTestDB(t)
	svc := newTestTeamService(db, nil)

	leader := mustCreateTeamUser(t, db, "leader1", "队长", permission.RoleUser)
	u2 := mustCreateTeamUser(t, db, "student2", "队员二", permission.RoleUser)
	u3 := mustCreateTeamUser(t, db, "student3", "队员三", permission.RoleUser)
	u4 := mustCreateTeamUser(t, db, "student4", "队员四", permission.RoleUser)
	u5 := mustCreateTeamUser(t, db, "student5", "队员五", permission.RoleUser)
	u6 := mustCreateTeamUser(t, db, "student6", "队员六", permission.RoleUser)
	u7 := mustCreateTeamUser(t, db, "student7", "队员七", permission.RoleUser)
	u8 := mustCreateTeamUser(t, db, "student8", "队员八", permission.RoleUser)
	u9 := mustCreateTeamUser(t, db, "student9", "队员九", permission.RoleUser)
	u10 := mustCreateTeamUser(t, db, "student10", "队员十", permission.RoleUser)
	u11 := mustCreateTeamUser(t, db, "student11", "队员十一", permission.RoleUser)
	u12 := mustCreateTeamUser(t, db, "student12", "队员十二", permission.RoleUser)
	teacher := mustCreateTeamUser(t, db, "teacher1", "教师", permission.RoleTeacher)

	// 1) 建队：自动成为组长；重名/重复建队/教师建队全部拒绝。
	created, err := svc.Create(teamCtx(leader), &TeamCreateRequest{Name: "算法一队", Intro: "测试团队"})
	mustNoErr(t, err, "建队")
	teamID := created.TeamID
	if teamID == 0 || created.Name != "算法一队" {
		t.Fatalf("建队响应异常: %+v", created)
	}
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Create(teamCtx(leader), &TeamCreateRequest{Name: "算法一队"})
		return e
	}), 409, "一人一队")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Create(teamCtx(u2), &TeamCreateRequest{Name: " 算法一队 "})
		return e
	}), 409, "重名团队")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Create(teamCtx(teacher), &TeamCreateRequest{Name: "教师队"})
		return e
	}), 403, "教师建队只读")
	if got := countTeamMembers(t, db, teamID); got != 1 {
		t.Fatalf("建队后成员数 = %d, want 1", got)
	}

	// 2) 详情：组长视角 members=1、myStatus=leader；学生视角 myStatus=none。
	detail, err := svc.Detail(teamCtx(leader), &TeamDetailRequest{ID: teamID})
	mustNoErr(t, err, "组长查看详情")
	if detail.MyStatus != TeamMyStatusLeader || len(detail.Members) != 1 || detail.Team.LeaderID != int64(leader.ID) {
		t.Fatalf("组长详情异常: %+v", detail)
	}
	detailOutsider, err := svc.Detail(teamCtx(u2), &TeamDetailRequest{ID: teamID})
	mustNoErr(t, err, "学生查看详情")
	if detailOutsider.MyStatus != TeamMyStatusNone || detailOutsider.MyApplication != nil {
		t.Fatalf("未申请人详情异常: %+v", detailOutsider)
	}
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Detail(teamCtx(u2), &TeamDetailRequest{ID: 99999})
		return e
	}), 404, "团队不存在")
	if _, err := svc.Detail(teamCtx(teacher), &TeamDetailRequest{ID: teamID}); err != nil {
		t.Fatalf("教师只读应可看详情: %v", err)
	}

	// 3) 申请：成功后 myStatus=applied；重复申请 409；教师申请 403。
	_, err = svc.Apply(teamCtx(u2), &TeamApplyRequest{TeamID: teamID, Reason: "想进队"})
	mustNoErr(t, err, "申请加入")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Apply(teamCtx(u2), &TeamApplyRequest{TeamID: teamID})
		return e
	}), 409, "重复申请")
	detailApplied, err := svc.Detail(teamCtx(u2), &TeamDetailRequest{ID: teamID})
	mustNoErr(t, err, "申请人查看详情")
	if detailApplied.MyStatus != TeamMyStatusApplied || detailApplied.MyApplication == nil || detailApplied.MyApplication.Status != model.TeamApplicationPending {
		t.Fatalf("申请人详情异常: %+v", detailApplied)
	}
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Apply(teamCtx(teacher), &TeamApplyRequest{TeamID: teamID})
		return e
	}), 403, "教师申请只读")

	// 4) 审批权限：非组长 403；审批通过后成员行出现、申请结果未读。
	var appU2 model.TeamApplication
	if err := db.Where("team_id = ? AND user_id = ? AND status = ?", teamID, int64(u2.ID), model.TeamApplicationPending).First(&appU2).Error; err != nil {
		t.Fatalf("查询 u2 待审申请失败: %v", err)
	}
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Review(teamCtx(u3), &TeamReviewRequest{ApplicationID: int64(appU2.ID), Approve: true})
		return e
	}), 403, "非组长审批")
	reviewReply, err := svc.Review(teamCtx(leader), &TeamReviewRequest{ApplicationID: int64(appU2.ID), Approve: true})
	mustNoErr(t, err, "组长审批通过")
	if reviewReply.Status != model.TeamApplicationApproved {
		t.Fatalf("审批状态 = %q", reviewReply.Status)
	}
	if got := countTeamMembers(t, db, teamID); got != 2 {
		t.Fatalf("审批通过后成员数 = %d, want 2", got)
	}
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Review(teamCtx(leader), &TeamReviewRequest{ApplicationID: int64(appU2.ID), Approve: true})
		return e
	}), 409, "重复审批")

	// 5) 红点：申请结果未读 → badge=1；清未读后 badge=0。
	badge, err := svc.Badge(teamCtx(u2))
	mustNoErr(t, err, "申请人红点")
	if badge.Count != 1 || badge.UnreadResults != 1 {
		t.Fatalf("审批结果红点异常: %+v", badge)
	}
	viewed, err := svc.MarkApplicationsViewed(teamCtx(u2), &TeamApplicationsViewedRequest{})
	mustNoErr(t, err, "清红点")
	if viewed.Updated != 1 || viewed.UnreadCount != 0 {
		t.Fatalf("清红点响应异常: %+v", viewed)
	}
	badgeAfter, err := svc.Badge(teamCtx(u2))
	mustNoErr(t, err, "清红点后 badge")
	if badgeAfter.Count != 0 {
		t.Fatalf("清红点后 badge = %d, want 0", badgeAfter.Count)
	}
	leaderBadge, err := svc.Badge(teamCtx(leader))
	mustNoErr(t, err, "组长红点")
	if leaderBadge.Count != 0 || leaderBadge.PendingReview != 0 {
		t.Fatalf("组长红点异常: %+v", leaderBadge)
	}

	// 6) 拒绝：u3 申请被拒 → 状态 rejected、可再申请。
	_, err = svc.Apply(teamCtx(u3), &TeamApplyRequest{TeamID: teamID, Reason: "第一次"})
	mustNoErr(t, err, "u3 申请")
	var appU3 model.TeamApplication
	if err := db.Where("team_id = ? AND user_id = ? AND status = ?", teamID, int64(u3.ID), model.TeamApplicationPending).First(&appU3).Error; err != nil {
		t.Fatalf("查询 u3 待审申请失败: %v", err)
	}
	_, err = svc.Review(teamCtx(leader), &TeamReviewRequest{ApplicationID: int64(appU3.ID), Approve: false})
	mustNoErr(t, err, "拒绝申请")
	var rejected model.TeamApplication
	if err := db.First(&rejected, appU3.ID).Error; err != nil {
		t.Fatalf("查询被拒申请失败: %v", err)
	}
	if rejected.Status != model.TeamApplicationRejected {
		t.Fatalf("申请状态 = %q, want rejected", rejected.Status)
	}
	_, err = svc.Apply(teamCtx(u3), &TeamApplyRequest{TeamID: teamID, Reason: "再来一次"})
	mustNoErr(t, err, "被拒后可再申请")

	// 7) 填满 10 人：u2 已入队，再通过 u4..u10 共 7 人 → 组长 + 8 = 9，再通过 u3 = 10。
	for _, user := range []*model.User{u4, u5, u6, u7, u8, u9, u10} {
		mustApplyAndApprove(t, svc, db, leader, user, teamID)
	}
	if got := countTeamMembers(t, db, teamID); got != 9 {
		t.Fatalf("成员数 = %d, want 9", got)
	}
	var appU3Second model.TeamApplication
	if err := db.Where("team_id = ? AND user_id = ? AND status = ?", teamID, int64(u3.ID), model.TeamApplicationPending).First(&appU3Second).Error; err != nil {
		t.Fatalf("查询 u3 第二次待审申请失败: %v", err)
	}
	_, err = svc.Review(teamCtx(leader), &TeamReviewRequest{ApplicationID: int64(appU3Second.ID), Approve: true})
	mustNoErr(t, err, "通过第 10 人")
	if got := countTeamMembers(t, db, teamID); got != 10 {
		t.Fatalf("满员成员数 = %d, want 10", got)
	}
	// 满员后申请 → 409。
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Apply(teamCtx(u11), &TeamApplyRequest{TeamID: teamID})
		return e
	}), 409, "满员申请")
	// 造一条 pending 用于解散时校验取消（u12 非成员）。
	pendingForDisband := &model.TeamApplication{TeamID: teamID, UserID: int64(u12.ID), Reason: "排队", Status: model.TeamApplicationPending}
	if err := db.Create(pendingForDisband).Error; err != nil {
		t.Fatalf("造 pending 申请失败: %v", err)
	}

	// 8) 转让组长：非组长 403；转给自己 400；转给普通成员成功，角色互换。
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Transfer(teamCtx(u4), &TeamTransferRequest{TeamID: teamID, UserID: int64(u5.ID)})
		return e
	}), 403, "非组长转让")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Transfer(teamCtx(leader), &TeamTransferRequest{TeamID: teamID, UserID: int64(leader.ID)})
		return e
	}), 400, "转让给自己")
	_, err = svc.Transfer(teamCtx(leader), &TeamTransferRequest{TeamID: teamID, UserID: int64(u2.ID)})
	mustNoErr(t, err, "转让组长")
	var teamAfterTransfer model.Team
	if err := db.First(&teamAfterTransfer, teamID).Error; err != nil {
		t.Fatalf("查询转让后的团队失败: %v", err)
	}
	if teamAfterTransfer.LeaderID != int64(u2.ID) {
		t.Fatalf("组长 = %d, want %d", teamAfterTransfer.LeaderID, u2.ID)
	}
	var newLeaderMember, oldLeaderMember model.TeamMember
	if err := db.Where("team_id = ? AND user_id = ?", teamID, int64(u2.ID)).First(&newLeaderMember).Error; err != nil {
		t.Fatalf("查询新组长成员行失败: %v", err)
	}
	if err := db.Where("team_id = ? AND user_id = ?", teamID, int64(leader.ID)).First(&oldLeaderMember).Error; err != nil {
		t.Fatalf("查询原组长成员行失败: %v", err)
	}
	if newLeaderMember.Role != model.TeamMemberRoleLeader || oldLeaderMember.Role != model.TeamMemberRoleMember {
		t.Fatalf("转让后角色错误: new=%q old=%q", newLeaderMember.Role, oldLeaderMember.Role)
	}

	// 9) 组长未转让不能退出；原组长已是普通成员 → 可退出并立即建新队。
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Leave(teamCtx(u2), &TeamLeaveRequest{TeamID: teamID})
		return e
	}), 409, "组长未转让退出")
	_, err = svc.Leave(teamCtx(leader), &TeamLeaveRequest{TeamID: teamID})
	mustNoErr(t, err, "原组长退出")
	if got := countTeamMembers(t, db, teamID); got != 9 {
		t.Fatalf("退出后成员数 = %d, want 9", got)
	}
	secondTeam, err := svc.Create(teamCtx(leader), &TeamCreateRequest{Name: "算法二队"})
	mustNoErr(t, err, "退出后可建新队")
	// 改名冲突：二队不能改成仍在 active 的一队队名。
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Update(teamCtx(leader), &TeamUpdateRequest{TeamID: secondTeam.TeamID, Name: strPtr("算法一队")})
		return e
	}), 409, "改名冲突")
	// 组长改队名/简介/公告。
	_, err = svc.Update(teamCtx(leader), &TeamUpdateRequest{
		TeamID: secondTeam.TeamID, Name: strPtr("算法二队改"), Intro: strPtr("新简介"), Announcement: strPtr("训练公告"),
	})
	mustNoErr(t, err, "组长修改团队信息")
	var updatedTeam model.Team
	if err := db.First(&updatedTeam, secondTeam.TeamID).Error; err != nil {
		t.Fatalf("查询修改后的团队失败: %v", err)
	}
	if updatedTeam.Name != "算法二队改" || updatedTeam.Intro != "新简介" || updatedTeam.Announcement != "训练公告" {
		t.Fatalf("团队信息未更新: %+v", updatedTeam)
	}
	// 我的团队：组长视角带 pendingReviewCount 与 stats。
	myReply, err := svc.My(teamCtx(leader))
	mustNoErr(t, err, "我的团队")
	if myReply.Team == nil || myReply.MyRole != model.TeamMemberRoleLeader || myReply.Team.ID != secondTeam.TeamID {
		t.Fatalf("我的团队响应异常: %+v", myReply)
	}
	// 我的申请列表：退出/建队不影响历史申请查询。
	apps, err := svc.Applications(teamCtx(leader), &TeamApplicationsRequest{Page: 1, PageSize: 10})
	mustNoErr(t, err, "我的申请列表")
	if apps.List == nil {
		t.Fatal("申请列表必须是空数组而不是 nil")
	}

	// 10) 移出：非组长移人 403；组长移出 u5；被移出后可申请二队。
	mustWantCode(t, errAfter(func() error {
		_, e := svc.RemoveMember(teamCtx(u4), &TeamMemberRemoveRequest{TeamID: teamID, UserID: int64(u5.ID)})
		return e
	}), 403, "非组长移人")
	_, err = svc.RemoveMember(teamCtx(u2), &TeamMemberRemoveRequest{TeamID: teamID, UserID: int64(u5.ID)})
	mustNoErr(t, err, "组长移出成员")
	if _, err := svc.Apply(teamCtx(u5), &TeamApplyRequest{TeamID: secondTeam.TeamID}); err != nil {
		t.Fatalf("被移出后申请新队失败: %v", err)
	}

	// 11) 解散：确认队名不一致 400；正确后成员清零、pending 取消、状态 disbanded。
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Disband(teamCtx(u2), &TeamDisbandRequest{TeamID: teamID, ConfirmName: "错误队名"})
		return e
	}), 400, "解散二次确认失败")
	_, err = svc.Disband(teamCtx(u2), &TeamDisbandRequest{TeamID: teamID, ConfirmName: "算法一队"})
	mustNoErr(t, err, "解散团队")
	if got := countTeamMembers(t, db, teamID); got != 0 {
		t.Fatalf("解散后成员数 = %d, want 0", got)
	}
	var disbanded model.Team
	if err := db.First(&disbanded, teamID).Error; err != nil {
		t.Fatalf("查询解散团队失败: %v", err)
	}
	if disbanded.Status != model.TeamStatusDisbanded {
		t.Fatalf("解散后状态 = %q", disbanded.Status)
	}
	var cancelledApp model.TeamApplication
	if err := db.First(&cancelledApp, pendingForDisband.ID).Error; err != nil {
		t.Fatalf("查询解散后 pending 申请失败: %v", err)
	}
	if cancelledApp.Status != model.TeamApplicationCancelled {
		t.Fatalf("解散后 pending 状态 = %q, want cancelled", cancelledApp.Status)
	}
	// 解散团队详情仍可查（status=disbanded、成员空、myStatus=none），但不进 active 列表。
	disbandedDetail, err := svc.Detail(teamCtx(u4), &TeamDetailRequest{ID: teamID})
	mustNoErr(t, err, "查看解散团队详情")
	if disbandedDetail.Team.Status != model.TeamStatusDisbanded || len(disbandedDetail.Members) != 0 || disbandedDetail.MyStatus != TeamMyStatusNone {
		t.Fatalf("解散团队详情异常: %+v", disbandedDetail)
	}
	// 列表排序参数生效（members 排序不报错且仍只含 active）。
	sortedList, err := svc.List(teamCtx(u11), &TeamListRequest{Sort: "members", Page: 1, PageSize: 50})
	mustNoErr(t, err, "按人数排序团队列表")
	if len(sortedList.List) != 1 {
		t.Fatalf("按人数排序后 active 团队数 = %d, want 1（此时只剩算法二队改）", len(sortedList.List))
	}
	// 解散后原成员可立即加入新队并被审批。
	_, err = svc.Apply(teamCtx(u4), &TeamApplyRequest{TeamID: secondTeam.TeamID})
	mustNoErr(t, err, "解散后原成员申请新队")
	var u4NewApp model.TeamApplication
	if err := db.Where("team_id = ? AND user_id = ? AND status = ?", secondTeam.TeamID, int64(u4.ID), model.TeamApplicationPending).First(&u4NewApp).Error; err != nil {
		t.Fatalf("查询新队申请失败: %v", err)
	}
	_, err = svc.Review(teamCtx(leader), &TeamReviewRequest{ApplicationID: int64(u4NewApp.ID), Approve: true})
	mustNoErr(t, err, "新队审批通过")
	// 解散后队名可复用（唯一索引只约束 active）。
	_, err = svc.Create(teamCtx(u12), &TeamCreateRequest{Name: "算法一队"})
	mustNoErr(t, err, "解散后队名可复用")

	// 12) 列表只返回 active；解散团队不进列表。
	list, err := svc.List(teamCtx(u11), &TeamListRequest{Page: 1, PageSize: 50})
	mustNoErr(t, err, "团队列表")
	for _, item := range list.List {
		if item.ID == teamID {
			t.Fatalf("解散团队不应出现在列表: %+v", item)
		}
	}
	if len(list.List) != 2 {
		t.Fatalf("active 团队数 = %d, want 2（算法二队 + u12 新队）: %+v", len(list.List), list.List)
	}
}

func TestTeamIntegrationStats(t *testing.T) {
	db := openTeamTestDB(t)
	leader := mustCreateTeamUser(t, db, "stats-leader", "统计队长", permission.RoleUser)
	u2 := mustCreateTeamUser(t, db, "stats-member", "统计队员", permission.RoleUser)
	svc := newTestTeamService(db, map[int64]contracts.UserACStat{
		int64(leader.ID): {UserID: int64(leader.ID), TotalAC: 100, WeekAC: 6, WeekSubmit: 2},
		int64(u2.ID):     {UserID: int64(u2.ID), TotalAC: 50, WeekAC: 2, WeekSubmit: 0},
	})
	created, err := svc.Create(teamCtx(leader), &TeamCreateRequest{Name: "统计队"})
	mustNoErr(t, err, "建队")
	mustApplyAndApprove(t, svc, db, leader, u2, created.TeamID)

	detail, err := svc.Detail(teamCtx(leader), &TeamDetailRequest{ID: created.TeamID})
	mustNoErr(t, err, "统计详情")
	if detail.Stats.TotalAC != 150 || detail.Stats.WeekAC != 8 || detail.Stats.ActiveMembers != 1 || detail.Stats.Members != 2 {
		t.Fatalf("团队统计异常: %+v", detail.Stats)
	}
	if detail.Stats.AvgAC != 75 {
		t.Fatalf("人均 AC = %d, want 75", detail.Stats.AvgAC)
	}
	if len(detail.Members) != 2 {
		t.Fatalf("成员数 = %d, want 2", len(detail.Members))
	}
	for _, member := range detail.Members {
		switch member.UserID {
		case int64(leader.ID):
			if member.TotalAC != 100 || member.WeekAC != 6 {
				t.Fatalf("队长成员行统计异常: %+v", member)
			}
		case int64(u2.ID):
			if member.TotalAC != 50 || member.WeekAC != 2 {
				t.Fatalf("队员成员行统计异常: %+v", member)
			}
		}
	}
}

func TestTeamIntegrationConcurrentApprovalNotOverCap(t *testing.T) {
	db := openTeamTestDB(t)
	svc := newTestTeamService(db, nil)

	for round := 0; round < 3; round++ {
		suffix := strconv.Itoa(round)
		leader := mustCreateTeamUser(t, db, "cap-leader-"+suffix, "队长", permission.RoleUser)
		members := make([]*model.User, 0, 8)
		for i := 0; i < 8; i++ {
			members = append(members, mustCreateTeamUser(t, db, "cap-m-"+suffix+"-"+strconv.Itoa(i), "队员", permission.RoleUser))
		}
		applicants := []*model.User{
			mustCreateTeamUser(t, db, "cap-a-"+suffix+"-0", "申请人甲", permission.RoleUser),
			mustCreateTeamUser(t, db, "cap-a-"+suffix+"-1", "申请人乙", permission.RoleUser),
		}
		created, err := svc.Create(teamCtx(leader), &TeamCreateRequest{Name: "并发队-" + suffix})
		mustNoErr(t, err, "建队")
		for _, member := range members {
			mustApplyAndApprove(t, svc, db, leader, member, created.TeamID)
		}
		appIDs := make([]int64, 0, 2)
		for _, applicant := range applicants {
			if _, err := svc.Apply(teamCtx(applicant), &TeamApplyRequest{TeamID: created.TeamID}); err != nil {
				t.Fatalf("并发用例申请失败: %v", err)
			}
			var app model.TeamApplication
			if err := db.Where("team_id = ? AND user_id = ? AND status = ?", created.TeamID, int64(applicant.ID), model.TeamApplicationPending).
				First(&app).Error; err != nil {
				t.Fatalf("查询并发待审申请失败: %v", err)
			}
			appIDs = append(appIDs, int64(app.ID))
		}

		var wg sync.WaitGroup
		errs := make([]error, len(appIDs))
		for i, appID := range appIDs {
			wg.Add(1)
			go func(index int, id int64) {
				defer wg.Done()
				_, reviewErr := svc.Review(teamCtx(leader), &TeamReviewRequest{ApplicationID: id, Approve: true})
				errs[index] = reviewErr
			}(i, appID)
		}
		wg.Wait()

		success := 0
		for _, reviewErr := range errs {
			if reviewErr == nil {
				success++
			}
		}
		if success != 1 {
			t.Fatalf("round %d: 并发双审批成功数 = %d, want 1（errs=%v）", round, success, errs)
		}
		if got := countTeamMembers(t, db, created.TeamID); got != 10 {
			t.Fatalf("round %d: 并发审批后成员数 = %d, want 10", round, got)
		}
	}
}

func TestTeamIntegrationConcurrentSameUserTwoTeams(t *testing.T) {
	db := openTeamTestDB(t)
	svc := newTestTeamService(db, nil)

	leaderA := mustCreateTeamUser(t, db, "cross-leader-a", "队长甲", permission.RoleUser)
	leaderB := mustCreateTeamUser(t, db, "cross-leader-b", "队长乙", permission.RoleUser)
	applicant := mustCreateTeamUser(t, db, "cross-applicant", "跨队申请人", permission.RoleUser)

	teamA, err := svc.Create(teamCtx(leaderA), &TeamCreateRequest{Name: "跨队A"})
	mustNoErr(t, err, "建队 A")
	teamB, err := svc.Create(teamCtx(leaderB), &TeamCreateRequest{Name: "跨队B"})
	mustNoErr(t, err, "建队 B")

	appIDs := make([]int64, 0, 2)
	for _, teamID := range []int64{teamA.TeamID, teamB.TeamID} {
		if _, err := svc.Apply(teamCtx(applicant), &TeamApplyRequest{TeamID: teamID}); err != nil {
			t.Fatalf("跨队申请失败: %v", err)
		}
		var app model.TeamApplication
		if err := db.Where("team_id = ? AND user_id = ? AND status = ?", teamID, int64(applicant.ID), model.TeamApplicationPending).
			First(&app).Error; err != nil {
			t.Fatalf("查询跨队待审申请失败: %v", err)
		}
		appIDs = append(appIDs, int64(app.ID))
	}

	var wg sync.WaitGroup
	errs := make([]error, len(appIDs))
	leaders := []*model.User{leaderA, leaderB}
	for i, appID := range appIDs {
		wg.Add(1)
		go func(index int, id int64) {
			defer wg.Done()
			_, reviewErr := svc.Review(teamCtx(leaders[index]), &TeamReviewRequest{ApplicationID: id, Approve: true})
			errs[index] = reviewErr
		}(i, appID)
	}
	wg.Wait()

	success := 0
	for i, reviewErr := range errs {
		if reviewErr == nil {
			success++
			continue
		}
		if kerrors.Code(reviewErr) != 409 {
			t.Fatalf("跨队并发失败方 code = %d, want 409 (err=%v)", kerrors.Code(reviewErr), reviewErr)
		}
		// 死锁/唯一键竞争路径可能留下 pending：重试一次必须收敛为「已加入他队」并取消本申请。
		_, retryErr := svc.Review(teamCtx(leaders[i]), &TeamReviewRequest{ApplicationID: appIDs[i], Approve: true})
		if retryErr == nil || kerrors.Code(retryErr) != 409 {
			t.Fatalf("重试失败方 code 异常: %v", retryErr)
		}
	}
	if success != 1 {
		t.Fatalf("跨队并发成功数 = %d, want 1 (errs=%v)", success, errs)
	}
	var memberCount int64
	if err := db.Model(&model.TeamMember{}).Where("user_id = ?", int64(applicant.ID)).Count(&memberCount).Error; err != nil {
		t.Fatalf("统计申请人团队数失败: %v", err)
	}
	if memberCount != 1 {
		t.Fatalf("申请人同时入队数 = %d, want 1", memberCount)
	}
	var pendingCount int64
	if err := db.Model(&model.TeamApplication{}).
		Where("user_id = ? AND status = ?", int64(applicant.ID), model.TeamApplicationPending).
		Count(&pendingCount).Error; err != nil {
		t.Fatalf("统计悬挂申请失败: %v", err)
	}
	if pendingCount != 0 {
		t.Fatalf("跨队并发后悬挂 pending 数 = %d, want 0", pendingCount)
	}
}

func TestTeamIntegrationPermissions(t *testing.T) {
	db := openTeamTestDB(t)
	svc := newTestTeamService(db, nil)

	leader := mustCreateTeamUser(t, db, "perm-leader", "权限队长", permission.RoleUser)
	member := mustCreateTeamUser(t, db, "perm-member", "权限队员", permission.RoleUser)
	outsider := mustCreateTeamUser(t, db, "perm-outsider", "权限路人", permission.RoleUser)
	teacher := mustCreateTeamUser(t, db, "perm-teacher", "权限教师", permission.RoleTeacher)
	admin := mustCreateTeamUser(t, db, "perm-admin", "权限管理员", permission.RoleAdmin)

	created, err := svc.Create(teamCtx(leader), &TeamCreateRequest{Name: "权限队"})
	mustNoErr(t, err, "建队")
	mustApplyAndApprove(t, svc, db, leader, member, created.TeamID)
	// 另建一队用于「已在队再申请」的 409 场景（目标团队必须存在）。
	otherTeam, err := svc.Create(teamCtx(outsider), &TeamCreateRequest{Name: "另一队"})
	mustNoErr(t, err, "建另一队")

	// 教师：读接口全部可用，写接口全部 403。
	if _, err := svc.List(teamCtx(teacher), &TeamListRequest{}); err != nil {
		t.Fatalf("教师看团队列表失败: %v", err)
	}
	if _, err := svc.Detail(teamCtx(teacher), &TeamDetailRequest{ID: created.TeamID}); err != nil {
		t.Fatalf("教师看团队详情失败: %v", err)
	}
	if _, err := svc.My(teamCtx(teacher)); err != nil {
		t.Fatalf("教师看我的团队失败: %v", err)
	}
	if _, err := svc.Badge(teamCtx(teacher)); err != nil {
		t.Fatalf("教师看红点失败: %v", err)
	}
	for label, call := range map[string]func() error{
		"教师申请": func() error {
			_, e := svc.Apply(teamCtx(teacher), &TeamApplyRequest{TeamID: created.TeamID})
			return e
		},
		"教师审批": func() error {
			_, e := svc.Review(teamCtx(teacher), &TeamReviewRequest{ApplicationID: 1, Approve: true})
			return e
		},
		"教师退出": func() error {
			_, e := svc.Leave(teamCtx(teacher), &TeamLeaveRequest{TeamID: created.TeamID})
			return e
		},
		"教师转让": func() error {
			_, e := svc.Transfer(teamCtx(teacher), &TeamTransferRequest{TeamID: created.TeamID, UserID: int64(member.ID)})
			return e
		},
		"教师解散": func() error {
			_, e := svc.Disband(teamCtx(teacher), &TeamDisbandRequest{TeamID: created.TeamID, ConfirmName: "权限队"})
			return e
		},
		"教师改队名": func() error {
			_, e := svc.Update(teamCtx(teacher), &TeamUpdateRequest{TeamID: created.TeamID, Name: strPtr("教师改")})
			return e
		},
	} {
		mustWantCode(t, call(), 403, label)
	}

	// 非组长写操作 403。
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Update(teamCtx(member), &TeamUpdateRequest{TeamID: created.TeamID, Intro: strPtr("x")})
		return e
	}), 403, "非组长改资料")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.RemoveMember(teamCtx(member), &TeamMemberRemoveRequest{TeamID: created.TeamID, UserID: int64(outsider.ID)})
		return e
	}), 403, "非组长移人")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Disband(teamCtx(member), &TeamDisbandRequest{TeamID: created.TeamID, ConfirmName: "权限队"})
		return e
	}), 403, "非组长解散")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Transfer(teamCtx(member), &TeamTransferRequest{TeamID: created.TeamID, UserID: int64(leader.ID)})
		return e
	}), 403, "非组长转让")

	// 一人一队：已在队成员再申请/建队都 409。
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Apply(teamCtx(member), &TeamApplyRequest{TeamID: otherTeam.TeamID})
		return e
	}), 409, "已在队再申请")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.Create(teamCtx(member), &TeamCreateRequest{Name: "又一个队"})
		return e
	}), 409, "已在队再建队")

	// 管理员治理：后台列表可用；教师不可用；强制解散需二次确认；踢人不能踢组长。
	adminList, err := svc.AdminList(teamCtx(admin), &AdminTeamListRequest{})
	mustNoErr(t, err, "管理员团队列表")
	if adminList.Total < 2 {
		t.Fatalf("管理员团队列表 total = %d", adminList.Total)
	}
	mustWantCode(t, errAfter(func() error {
		_, e := svc.AdminList(teamCtx(teacher), &AdminTeamListRequest{})
		return e
	}), 403, "教师后台团队列表")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.AdminDisband(teamCtx(admin), &AdminTeamDisbandRequest{TeamID: created.TeamID, ConfirmName: "错名"})
		return e
	}), 400, "管理员强制解散二次确认")
	_, err = svc.AdminRemoveMember(teamCtx(admin), &AdminTeamMemberRemoveRequest{TeamID: created.TeamID, UserID: int64(member.ID)})
	mustNoErr(t, err, "管理员踢人")
	mustWantCode(t, errAfter(func() error {
		_, e := svc.AdminRemoveMember(teamCtx(admin), &AdminTeamMemberRemoveRequest{TeamID: created.TeamID, UserID: int64(leader.ID)})
		return e
	}), 400, "管理员不能踢组长")
	_, err = svc.AdminDisband(teamCtx(admin), &AdminTeamDisbandRequest{TeamID: created.TeamID, ConfirmName: "权限队"})
	mustNoErr(t, err, "管理员强制解散")
	disbanded, err := svc.AdminList(teamCtx(admin), &AdminTeamListRequest{Status: model.TeamStatusDisbanded})
	mustNoErr(t, err, "管理员按 disbanded 过滤")
	found := false
	for _, item := range disbanded.List {
		if item.ID == created.TeamID {
			found = true
		}
	}
	if !found {
		t.Fatal("admin list 按 disbanded 过滤应包含被强制解散的团队")
	}
}

// errAfter 支持「调用一次再断言错误码」的紧凑写法。
func errAfter(fn func() error) error { return fn() }
