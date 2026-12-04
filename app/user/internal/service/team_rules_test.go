package service

// 二期团队规则单测（不依赖数据库）：校验、权限、状态机、统计聚合与错误识别。
// DB 事务/并发（SELECT FOR UPDATE、唯一索引）由 team_integration_test.go（-tags=integration）覆盖。

import (
	"testing"
	"time"

	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/user/internal/data/dal"
	"cwxu-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// fakeSQLStateError 模拟带 SQLSTATE 的驱动错误（pgconn.PgError 的最小替身）。
type fakeSQLStateError struct{ code string }

func (e fakeSQLStateError) Error() string    { return "fake sqlstate " + e.code }
func (e fakeSQLStateError) SQLState() string { return e.code }

func TestValidateTeamName(t *testing.T) {
	longName := ""
	for i := 0; i < 65; i++ {
		longName += "队"
	}
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "正常", input: "  算法一队  ", want: "算法一队"},
		{name: "空", input: "   ", wantErr: true},
		{name: "换行", input: "算法\n一队", wantErr: true},
		{name: "64 字符", input: "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四", want: "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四"},
		{name: "65 字符", input: longName, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateTeamName(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际成功: %q", got)
				}
				if kerrors.FromError(err).Code != 400 {
					t.Fatalf("期望 400，实际 %d", kerrors.FromError(err).Code)
				}
				return
			}
			if err != nil {
				t.Fatalf("期望成功，实际报错: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateTeamTextLimits(t *testing.T) {
	mk := func(n int) string {
		s := make([]rune, n)
		for i := range s {
			s[i] = '字'
		}
		return string(s)
	}
	if got, err := validateTeamIntro(" 简介 "); err != nil || got != "简介" {
		t.Fatalf("intro 归一化失败 got=%q err=%v", got, err)
	}
	if _, err := validateTeamIntro(mk(teamIntroMaxRunes + 1)); err == nil {
		t.Fatal("简介超长必须报错")
	}
	if _, err := validateTeamIntro(mk(teamIntroMaxRunes)); err != nil {
		t.Fatalf("简介恰好 500 字应通过: %v", err)
	}
	if _, err := validateTeamAnnouncement(mk(teamAnnouncementMaxRunes + 1)); err == nil {
		t.Fatal("公告超长必须报错")
	}
	if _, err := validateTeamApplyReason(mk(teamApplyReasonMaxRunes + 1)); err == nil {
		t.Fatal("申请理由超长必须报错")
	}
	if got, err := validateTeamApplyReason("  想一起训练 "); err != nil || got != "想一起训练" {
		t.Fatalf("申请理由归一化失败 got=%q err=%v", got, err)
	}
}

func TestValidateTeamConfirmName(t *testing.T) {
	if err := validateTeamConfirmName(" 算法一队 ", "算法一队"); err != nil {
		t.Fatalf("正确的二次确认应通过: %v", err)
	}
	if err := validateTeamConfirmName("", "算法一队"); err == nil {
		t.Fatal("空确认必须报错")
	}
	if err := validateTeamConfirmName("算法二队", "算法一队"); err == nil {
		t.Fatal("队名不一致必须报错")
	}
}

func TestNormalizeTeamPagination(t *testing.T) {
	cases := []struct{ page, pageSize, wantPage, wantSize int64 }{
		{0, 0, 1, teamDefaultPageSize},
		{-3, 500, 1, teamMaxPageSize},
		{2, 20, 2, 20},
		{1, 51, 1, teamMaxPageSize},
	}
	for _, tc := range cases {
		gotPage, gotSize := normalizeTeamPagination(tc.page, tc.pageSize)
		if gotPage != tc.wantPage || gotSize != tc.wantSize {
			t.Fatalf("normalize(%d,%d)=(%d,%d), want (%d,%d)", tc.page, tc.pageSize, gotPage, gotSize, tc.wantPage, tc.wantSize)
		}
	}
}

func TestNormalizeTeamSortAndStatus(t *testing.T) {
	if got, err := normalizeTeamListSort(""); err != nil || got != "created" {
		t.Fatalf("默认排序应为 created，got=%q err=%v", got, err)
	}
	if got, err := normalizeTeamListSort("MEMBERS"); err != nil || got != "members" {
		t.Fatalf("members 排序归一化失败 got=%q err=%v", got, err)
	}
	if _, err := normalizeTeamListSort("random"); err == nil {
		t.Fatal("非法排序必须 400")
	}
	if got, err := normalizeAdminTeamStatus(""); err != nil || got != "" {
		t.Fatalf("空状态应表示全部 got=%q err=%v", got, err)
	}
	if got, err := normalizeAdminTeamStatus("disbanded"); err != nil || got != model.TeamStatusDisbanded {
		t.Fatalf("disbanded 归一化失败 got=%q err=%v", got, err)
	}
	if _, err := normalizeAdminTeamStatus("archived"); err == nil {
		t.Fatal("非法状态必须 400")
	}
}

func TestIsTeamFull(t *testing.T) {
	if isTeamFull(0) || isTeamFull(9) {
		t.Fatal("未满 10 人不应判定满员")
	}
	if !isTeamFull(10) || !isTeamFull(11) {
		t.Fatal("达到/超过 10 人必须判定满员")
	}
}

func TestCanParticipateTeams(t *testing.T) {
	for _, role := range []int{permission.RoleUser, permission.RoleCoach, permission.RoleAdmin} {
		if !canParticipateTeams(role) {
			t.Fatalf("role=%d 应可参与团队", role)
		}
		if err := ensureCanParticipateTeams(role); err != nil {
			t.Fatalf("role=%d ensure 不应报错: %v", role, err)
		}
	}
	if canParticipateTeams(permission.RoleTeacher) {
		t.Fatal("教师（role3）对团队必须只读")
	}
	err := ensureCanParticipateTeams(permission.RoleTeacher)
	if err == nil {
		t.Fatal("教师写团队必须 403")
	}
	if code := kerrors.FromError(err).Code; code != 403 {
		t.Fatalf("教师写团队错误码 = %d, want 403", code)
	}
}

func TestApplicationStateMachine(t *testing.T) {
	if !isApplicationReviewable(model.TeamApplicationPending) {
		t.Fatal("pending 应可审批")
	}
	for _, status := range []string{model.TeamApplicationApproved, model.TeamApplicationRejected, model.TeamApplicationCancelled} {
		if isApplicationReviewable(status) {
			t.Fatalf("%s 不应可重复审批", status)
		}
	}
	if got := reviewTargetStatus(true); got != model.TeamApplicationApproved {
		t.Fatalf("approve 目标状态 = %q", got)
	}
	if got := reviewTargetStatus(false); got != model.TeamApplicationRejected {
		t.Fatalf("reject 目标状态 = %q", got)
	}
}

func TestCanReviewApplication(t *testing.T) {
	team := &model.Team{LeaderID: 7, Status: model.TeamStatusActive}
	leader := &auth.Session{UserID: 7, RoleID: permission.RoleUser}
	other := &auth.Session{UserID: 8, RoleID: permission.RoleUser}
	if !canReviewApplication(team, leader) {
		t.Fatal("组长应可审批")
	}
	if canReviewApplication(team, other) {
		t.Fatal("非组长不可审批")
	}
	if canReviewApplication(&model.Team{LeaderID: 7, Status: model.TeamStatusDisbanded}, leader) {
		t.Fatal("解散团队不可审批")
	}
	if canReviewApplication(nil, leader) || canReviewApplication(team, nil) {
		t.Fatal("nil 入参必须安全返回 false")
	}
}

func TestResolveTeamMyStatus(t *testing.T) {
	cases := []struct {
		isMember, isLeader, hasPending bool
		want                           string
	}{
		{false, false, false, TeamMyStatusNone},
		{false, false, true, TeamMyStatusApplied},
		{true, false, false, TeamMyStatusMember},
		{true, true, false, TeamMyStatusLeader},
		{true, true, true, TeamMyStatusLeader},
	}
	for _, tc := range cases {
		if got := resolveTeamMyStatus(tc.isMember, tc.isLeader, tc.hasPending); got != tc.want {
			t.Fatalf("resolve(%v,%v,%v)=%q, want %q", tc.isMember, tc.isLeader, tc.hasPending, got, tc.want)
		}
	}
}

func TestAggregateTeamStats(t *testing.T) {
	stats := map[int64]contracts.UserACStat{
		1: {UserID: 1, TotalAC: 100, WeekAC: 5, WeekSubmit: 3},
		2: {UserID: 2, TotalAC: 50, WeekAC: 1, WeekSubmit: 0},
		3: {UserID: 3, TotalAC: 0, WeekAC: 0, WeekSubmit: 0},
	}
	got := aggregateTeamStats(3, stats)
	if got.TotalAC != 150 || got.WeekAC != 6 || got.ActiveMembers != 1 || got.Members != 3 {
		t.Fatalf("团队统计聚合错误: %+v", got)
	}
	if got.AvgAC != 50 {
		t.Fatalf("人均 AC = %d, want 150/3=50", got.AvgAC)
	}
	empty := aggregateTeamStats(0, nil)
	if empty.TotalAC != 0 || empty.AvgAC != 0 || empty.Members != 0 {
		t.Fatalf("空团队统计应为零值: %+v", empty)
	}
}

func TestTeamBadgeCount(t *testing.T) {
	if got := teamBadgeCount(true, 3, 5); got != 3 {
		t.Fatalf("组长红点应取待审批数，got=%d", got)
	}
	if got := teamBadgeCount(false, 3, 5); got != 5 {
		t.Fatalf("学生红点应取申请结果未读数，got=%d", got)
	}
}

func TestValidateTransferTarget(t *testing.T) {
	if err := validateTransferTarget(1, 1, 2, model.TeamMemberRoleMember, true); err != nil {
		t.Fatalf("正常转让应通过: %v", err)
	}
	if err := validateTransferTarget(1, 1, 1, model.TeamMemberRoleMember, true); err == nil {
		t.Fatal("不能转让给自己")
	}
	if err := validateTransferTarget(2, 1, 3, model.TeamMemberRoleMember, true); err == nil {
		t.Fatal("非组长不能转让")
	}
	if err := validateTransferTarget(1, 1, 3, "", false); err == nil {
		t.Fatal("目标不是本队成员必须拒绝")
	}
	if err := validateTransferTarget(1, 1, 3, model.TeamMemberRoleLeader, true); err == nil {
		t.Fatal("目标已是组长必须拒绝")
	}
}

func TestUniqueViolationAndDeadlockDetection(t *testing.T) {
	if !isUniqueViolation(fakeSQLStateError{code: "23505"}) {
		t.Fatal("SQLSTATE 23505 应识别为唯一键冲突")
	}
	if !isUniqueViolation(wrapError(fakeSQLStateError{code: "23505"})) {
		t.Fatal("包装后的 23505 也应识别")
	}
	if isUniqueViolation(fakeSQLStateError{code: "23503"}) {
		t.Fatal("23503 不是唯一键冲突")
	}
	if !isDeadlock(fakeSQLStateError{code: "40P01"}) {
		t.Fatal("SQLSTATE 40P01 应识别为死锁")
	}
	if isDeadlock(nil) {
		t.Fatal("nil 不是死锁")
	}
}

func wrapError(err error) error {
	return &wrappedError{inner: err}
}

type wrappedError struct{ inner error }

func (e *wrappedError) Error() string { return "wrapped: " + e.inner.Error() }
func (e *wrappedError) Unwrap() error { return e.inner }

func TestApplicationItemsMapping(t *testing.T) {
	if items := applicationItemsFromRows(nil); items == nil || len(items) != 0 {
		t.Fatalf("空输入必须返回空数组而不是 nil: %#v", items)
	}
	reviewedAt := time.Unix(1700000000, 0)
	rows := []dal.TeamApplicationRow{
		{ID: 1, TeamID: 2, TeamName: "算法一队", UserID: 3, Status: model.TeamApplicationPending, ViewedByApplicant: false},
		{ID: 4, TeamID: 5, TeamName: "算法二队", UserID: 3, Status: model.TeamApplicationApproved, ViewedByApplicant: false, ReviewedAt: &reviewedAt},
		{ID: 6, TeamID: 7, UserID: 3, Status: model.TeamApplicationRejected, ViewedByApplicant: true},
	}
	items := applicationItemsFromRows(rows)
	if len(items) != 3 {
		t.Fatalf("转换条数 = %d", len(items))
	}
	if items[0].Unread {
		t.Fatal("pending 不计入未读结果")
	}
	if !items[1].Unread || items[1].ReviewedAt != reviewedAt.Unix() {
		t.Fatalf("approved 未读/时间转换错误: %+v", items[1])
	}
	if items[2].Unread {
		t.Fatal("已读 rejected 不应计入未读")
	}
	single := applicationItemFromRow(&rows[1])
	if single == nil || single.ID != 4 {
		t.Fatalf("单条转换错误: %+v", single)
	}
	if applicationItemFromRow(nil) != nil {
		t.Fatal("nil 行必须返回 nil")
	}
}

func TestCanViewPendingApplications(t *testing.T) {
	team := &model.Team{LeaderID: 1, Status: model.TeamStatusActive}
	if !canViewPendingApplications(team, &auth.Session{UserID: 1, RoleID: permission.RoleUser}) {
		t.Fatal("组长应可见待审批列表")
	}
	if !canViewPendingApplications(team, &auth.Session{UserID: 9, RoleID: permission.RoleAdmin}) {
		t.Fatal("管理员应可见待审批列表")
	}
	if canViewPendingApplications(team, &auth.Session{UserID: 2, RoleID: permission.RoleUser}) {
		t.Fatal("普通学生不可见待审批列表")
	}
	if canViewPendingApplications(team, &auth.Session{UserID: 3, RoleID: permission.RoleTeacher}) {
		t.Fatal("教师只读，不可见审批队列")
	}
	if canViewPendingApplications(&model.Team{LeaderID: 1, Status: model.TeamStatusDisbanded}, &auth.Session{UserID: 1, RoleID: permission.RoleUser}) {
		t.Fatal("解散团队不可见待审批列表")
	}
}

func TestCheckLeaderCanManage(t *testing.T) {
	active := &model.Team{LeaderID: 5, Status: model.TeamStatusActive}
	if err := checkLeaderCanManage(active, 5); err != nil {
		t.Fatalf("组长应可管理: %v", err)
	}
	if err := checkLeaderCanManage(active, 6); kerrors.FromError(err).Code != 403 {
		t.Fatalf("非组长应 403，got %v", err)
	}
	if err := checkLeaderCanManage(nil, 5); kerrors.FromError(err).Code != 404 {
		t.Fatalf("团队不存在应 404，got %v", err)
	}
	if err := checkLeaderCanManage(&model.Team{LeaderID: 5, Status: model.TeamStatusDisbanded}, 5); kerrors.FromError(err).Code != 409 {
		t.Fatalf("已解散团队应 409，got %v", err)
	}
}
