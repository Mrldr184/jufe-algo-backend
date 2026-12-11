//go:build integration

package e2e_test

// 链路②（08 §2.12 / §6-8）：学生 A 申请入队 → 组长红点=1 且 scope=REVIEW 可见
//   → PATCH approve → 成员列表含 A、待审批队列清空、申请人红点=1→已读清零
//   → GET /api/teams/{id}/statistics 的 members/total_ac/week_ac
//     与 GET /api/rankings?scope=TEAM&scope_id= 的行数/分数之和一致，且与 SQL 事实一致。
//
// 黄金值（08 §1 已解决题数 / week_ac；全部由事实现算）：
//   · 组长：非力扣 AC 3 题（w4-l-1/w4-l-2/w4-l-week-1）+ 力扣快照 total_ac=4 → 生涯 7；本周 AC 1；
//   · 申请人：ATCODER AC 2 题（w4-p-1/w4-p-week-1）→ 生涯 2；本周 AC 1；
//   · 团队统计：members=2 / total_ac=9 / week_ac=2（跨周边界时按事实推导）/ avg_ac=4.5 /
//     active_members=2；排行榜 TEAM 榜行同样 2 行、score 之和 9、week_score 之和 2。

import (
	"bytes"
	"net/http"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// 链路②：团队申请 → 审批 → 团队统计与排行榜一致（08 §2.12 / §6-8）
// ---------------------------------------------------------------------------

func TestW4TeamChain(t *testing.T) {
	dsn, conn := newW4Database(t)
	fx := seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	leader := stack.newClient("leader")
	leaderCSRF := leader.login("w4_leader", w4Password)
	applicant := stack.newClient("applicant")
	applicantCSRF := applicant.login("w4_applicant", w4Password)

	// 排行榜 / 团队统计的 OJ 事实（08 §1 已解决题数 / week_ac）：
	//   组长：CODEFORCES 3 条 AC 流水（2 条历史 + 1 条本周）+ 力扣快照 total_ac=4 → 生涯 7；本周 AC 1。
	//   申请人：ATCODER 2 条 AC 流水（1 条历史 + 1 条本周）→ 生涯 2；本周 AC 1。
	// 力扣只进生涯（视图按快照夹取），时间窗三数排除力扣——两条口径一次覆盖。
	now := time.Now().UTC()
	recent := w4RecentThisWeek(now)
	weekStart := w4WeekStart(now)
	w4InsertACSubmission(t, conn, fx.leader, "CODEFORCES", "w4-l-1", "w4-l-1", now.Add(-30*24*time.Hour))
	w4InsertACSubmission(t, conn, fx.leader, "CODEFORCES", "w4-l-2", "w4-l-2", now.Add(-29*24*time.Hour))
	w4InsertPlatformSnapshot(t, conn, fx.leader, "LEETCODE", 4, 4, 4, now.Add(-24*time.Hour))
	w4InsertSubmission(t, conn, fx.leader, "CODEFORCES", "w4-l-week", "w4-l-week-1", "AC", recent)
	w4InsertACSubmission(t, conn, fx.applicant, "ATCODER", "w4-p-1", "w4-p-1", now.Add(-10*24*time.Hour))
	w4InsertSubmission(t, conn, fx.applicant, "ATCODER", "w4-p-week", "w4-p-week-1", "AC", recent)

	// 本周窗口边界：跨周（周一 00:00 前后几秒）时本周 AC/活跃人数为 0，期望值随事实推导，
	// 不让测试在时钟边界假红。
	weekInWindow := recent.After(weekStart) && recent.Before(now)
	expectedWeekAC, expectedActive := 0, 0
	if weekInWindow {
		expectedWeekAC, expectedActive = 2, 2
	}

	// ---- 段 1：组长建队 → 201 + Location（08 §2.12-1）-------------------------
	teamName := "W4-E2E-战队"
	status, headers, payload := leader.request(http.MethodPost, "/api/teams", map[string]any{
		"name": teamName, "intro": "W4 e2e 团队链路",
	}, leaderCSRF)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/teams")
	assertW4Schema(t, "postTeam", status, headers, payload)
	team := decodeW4JSON[teamJSON](t, payload)
	requireW4Equal(t, headers.Get("Location"), "/api/teams/"+team.ID, "201 Location 指向新团队")
	requireW4Equal(t, team.Name, teamName, "team.name")
	requireW4Equal(t, team.MemberCount, 1, "建队者自动成为 LEADER，member_count=1")
	requireW4Equal(t, team.Leader.ID, fx.leader, "team.leader.id")
	if team.MyRole == nil || *team.MyRole != "LEADER" {
		t.Fatalf("组长视角 my_role 必须是 LEADER，got=%v", team.MyRole)
	}

	// GET /api/teams：列表契约（分页六字段 + Team 投影）也要过 schema。
	teamsHeaders, teamsPayload := w4MustOK(t, leader, http.MethodGet, "/api/teams")
	assertW4Schema(t, "getTeams", http.StatusOK, teamsHeaders, teamsPayload)
	teamsPage := decodeW4JSON[teamsPageJSON](t, teamsPayload)
	if !w4HasTeam(teamsPage.Items, team.ID) {
		t.Fatalf("GET /api/teams 必须包含刚创建的团队 %s", team.ID)
	}

	// ---- 段 2：学生申请入队 → 201 + Location（08 §2.12-2）---------------------
	status, headers, payload = applicant.request(http.MethodPost, "/api/team-applications", map[string]any{
		"team_id": team.ID, "reason": "想参加训练",
	}, applicantCSRF)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/team-applications")
	assertW4Schema(t, "postTeamApplication", status, headers, payload)
	application := decodeW4JSON[applicationJSON](t, payload)
	requireW4Equal(t, headers.Get("Location"), "/api/team-applications/"+application.ID, "201 Location 指向申请")
	requireW4Equal(t, application.Status, "PENDING", "新申请状态 PENDING")
	requireW4Equal(t, application.TeamID, team.ID, "application.team_id")
	requireW4Equal(t, application.TeamName, teamName, "application.team_name 快照")
	requireW4Equal(t, application.User.ID, fx.applicant, "application.user.id")
	if application.Reason == nil || *application.Reason != "想参加训练" {
		t.Fatalf("申请理由必须原样保存，got=%v", application.Reason)
	}
	if application.ReviewerID != nil || application.ReviewedAt != nil {
		t.Fatalf("PENDING 申请不得有 reviewer_id/reviewed_at")
	}
	requireW4Equal(t, application.ViewedByApplicant, false, "新申请 viewed_by_applicant=false")

	// MINE（缺省）能看到自己的申请。
	mineHeaders, minePayload := w4MustOK(t, applicant, http.MethodGet, "/api/team-applications")
	assertW4Schema(t, "getTeamApplications", http.StatusOK, mineHeaders, minePayload)
	mine := decodeW4JSON[applicationsPageJSON](t, minePayload)
	requireW4Equal(t, len(mine.Items), 1, "scope=MINE 必须包含我发出的申请")
	requireW4Equal(t, mine.Items[0].ID, application.ID, "scope=MINE 行 id")

	// ---- 段 3：组长红点=1 + scope=REVIEW 可见（08 §2.12-5 / R-W4-11）----------
	badgeHeaders, badgePayload := w4MustOK(t, leader, http.MethodGet, "/api/team-badge-counts")
	assertW4Schema(t, "getTeamBadgeCounts", http.StatusOK, badgeHeaders, badgePayload)
	badge := decodeW4JSON[teamBadgeJSON](t, badgePayload)
	requireW4Equal(t, badge.PendingApplications, 1, "组长红点 = 本队 PENDING 申请数")
	requireW4Equal(t, badge.ApplicationUpdates, 0, "组长没有「我的申请」红点")
	reviewHeaders, reviewPayload := w4MustOK(t, leader, http.MethodGet,
		"/api/team-applications?scope=REVIEW")
	assertW4Schema(t, "getTeamApplications", http.StatusOK, reviewHeaders, reviewPayload)
	review := decodeW4JSON[applicationsPageJSON](t, reviewPayload)
	requireW4Equal(t, len(review.Items), 1, "scope=REVIEW 必须返回待我审批的申请")
	requireW4Equal(t, review.Items[0].ID, application.ID, "scope=REVIEW 行 id")
	requireW4Equal(t, review.Items[0].User.ID, fx.applicant, "scope=REVIEW 行申请人")

	// ---- 段 4：审批通过 → 成员落库、pending 清空（08 §2.12-2、§6-8）-----------
	decidedStatus, decidedHeaders, decidedPayload := leader.request(http.MethodPatch,
		"/api/team-applications/"+application.ID, map[string]any{"decision": "APPROVE"}, leaderCSRF)
	requireW4Status(t, decidedStatus, decidedPayload, http.StatusOK, "PATCH /api/team-applications/{id}")
	assertW4Schema(t, "patchTeamApplication", decidedStatus, decidedHeaders, decidedPayload)
	decided := decodeW4JSON[applicationJSON](t, decidedPayload)
	requireW4Equal(t, decided.Status, "APPROVED", "审批后状态 APPROVED")
	requireW4Equal(t, decided.ViewedByApplicant, false, "审批不自动标记已读")
	if decided.ReviewerID == nil || *decided.ReviewerID != fx.leader {
		t.Fatalf("reviewer_id 必须是审批人，got=%v", decided.ReviewerID)
	}
	if decided.ReviewedAt == nil {
		t.Fatalf("审批后 reviewed_at 必须非 null")
	}
	if decided.Reason == nil || *decided.Reason != "想参加训练" {
		t.Fatalf("审批不得覆盖申请人理由（08 §2.12-2 定稿），got=%v", decided.Reason)
	}
	// 重复审批同一申请 → 409 FAILED_PRECONDITION（只有 PENDING 可审）。
	w4RequireProblem(t, leader, http.MethodPatch, "/api/team-applications/"+application.ID,
		map[string]any{"decision": "APPROVE"}, leaderCSRF, http.StatusConflict, "FAILED_PRECONDITION")

	membersHeaders, membersPayload := w4MustOK(t, leader, http.MethodGet, "/api/teams/"+team.ID+"/members")
	assertW4Schema(t, "getTeamMembers", http.StatusOK, membersHeaders, membersPayload)
	members := decodeW4JSON[teamMemberListJSON](t, membersPayload)
	requireW4Equal(t, len(members.Items), 2, "审批通过后成员数=2")
	roles := map[string]string{}
	for _, member := range members.Items {
		roles[member.UserID] = member.Role
	}
	requireW4Equal(t, roles[fx.leader], "LEADER", "组长角色")
	requireW4Equal(t, roles[fx.applicant], "MEMBER", "新成员角色")
	// 成员投影不含学号/邮箱（08 §0.1）。
	if bytes.Contains(membersPayload, []byte(`"student_id"`)) || bytes.Contains(membersPayload, []byte(`"email"`)) {
		t.Fatalf("团队成员投影不得返回学号/邮箱（08 §0.1）: %s", membersPayload)
	}
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM team.team_members WHERE team_id = $1::uuid`,
		team.ID), 2, "DB 事实：team_members 两行")

	// 待审批队列清空、组长红点归零；申请人红点=1（已处理未读）→ viewed 清零。
	//
	// REVIEW 语义（08 §2.12-2 申请制 + 负责人 F-1 裁决）：**缺省只返回待我审批（PENDING）**；
	// 显式 status 按值过滤；status=ALL 返回该队全部历史。刚审批掉唯一一条申请后，
	// 缺省 REVIEW 必须是 0 行，历史只能靠显式 status 取回。
	emptyReviewHeaders, emptyReviewPayload := w4MustOK(t, leader, http.MethodGet,
		"/api/team-applications?scope=REVIEW")
	assertW4Schema(t, "getTeamApplications", http.StatusOK, emptyReviewHeaders, emptyReviewPayload)
	review = decodeW4JSON[applicationsPageJSON](t, emptyReviewPayload)
	requireW4Equal(t, len(review.Items), 0, "审批后 REVIEW 缺省必须为 0 行（缺省只返回 PENDING）")

	approvedReviewHeaders, approvedReviewPayload := w4MustOK(t, leader, http.MethodGet,
		"/api/team-applications?scope=REVIEW&status=APPROVED")
	assertW4Schema(t, "getTeamApplications", http.StatusOK, approvedReviewHeaders, approvedReviewPayload)
	approvedReview := decodeW4JSON[applicationsPageJSON](t, approvedReviewPayload)
	requireW4Equal(t, len(approvedReview.Items), 1, "显式 status=APPROVED 必须能取回已处理申请")
	requireW4Equal(t, approvedReview.Items[0].ID, application.ID, "status=APPROVED 行 id")
	requireW4Equal(t, approvedReview.Items[0].Status, "APPROVED", "status=APPROVED 行状态")

	allReviewHeaders, allReviewPayload := w4MustOK(t, leader, http.MethodGet,
		"/api/team-applications?scope=REVIEW&status=ALL")
	assertW4Schema(t, "getTeamApplications", http.StatusOK, allReviewHeaders, allReviewPayload)
	allReview := decodeW4JSON[applicationsPageJSON](t, allReviewPayload)
	requireW4Equal(t, len(allReview.Items), 1, "status=ALL 必须返回该队全部历史")
	requireW4Equal(t, allReview.Items[0].ID, application.ID, "status=ALL 行 id")

	// MINE 缺省仍是「我发出的全部申请」（只有 REVIEW 缺省收窄为 PENDING）。
	mineAfter := decodeW4JSON[applicationsPageJSON](t, w4MustStatus(t, applicant, http.MethodGet,
		"/api/team-applications", nil, ""))
	requireW4Equal(t, len(mineAfter.Items), 1, "MINE 缺省返回我发出的全部申请")
	requireW4Equal(t, mineAfter.Items[0].Status, "APPROVED", "MINE 缺省行状态")
	badge = decodeW4JSON[teamBadgeJSON](t, w4MustStatus(t, leader, http.MethodGet, "/api/team-badge-counts", nil, ""))
	requireW4Equal(t, badge.PendingApplications, 0, "组长红点清零")
	badge = decodeW4JSON[teamBadgeJSON](t, w4MustStatus(t, applicant, http.MethodGet, "/api/team-badge-counts", nil, ""))
	requireW4Equal(t, badge.ApplicationUpdates, 1, "申请人：我的申请已处理未读=1（R-W4-11）")
	viewedStatus, viewedHeaders, viewedPayload := applicant.request(http.MethodPost,
		"/api/team-applications/"+application.ID+"/viewed", nil, applicantCSRF)
	requireW4Status(t, viewedStatus, viewedPayload, http.StatusOK, "POST /api/team-applications/{id}/viewed")
	assertW4Schema(t, "postTeamApplicationViewed", viewedStatus, viewedHeaders, viewedPayload)
	viewed := decodeW4JSON[applicationJSON](t, viewedPayload)
	requireW4Equal(t, viewed.ViewedByApplicant, true, "POST /viewed 后 viewed_by_applicant=true")
	badge = decodeW4JSON[teamBadgeJSON](t, w4MustStatus(t, applicant, http.MethodGet, "/api/team-badge-counts", nil, ""))
	requireW4Equal(t, badge.ApplicationUpdates, 0, "已读后申请人红点清零")

	// 一人一队：已是成员再申请 → 409 FAILED_PRECONDITION（08 §2.12-2 / §6-8）。
	w4RequireProblem(t, applicant, http.MethodPost, "/api/team-applications",
		map[string]any{"team_id": team.ID}, applicantCSRF, http.StatusConflict, "FAILED_PRECONDITION")

	// 成员都能看到团队详情与自己的角色。
	teamHeaders, teamPayload := w4MustOK(t, applicant, http.MethodGet, "/api/teams/"+team.ID)
	assertW4Schema(t, "getTeam", http.StatusOK, teamHeaders, teamPayload)
	applicantTeam := decodeW4JSON[teamJSON](t, teamPayload)
	requireW4Equal(t, applicantTeam.MemberCount, 2, "团队详情 member_count")
	if applicantTeam.MyRole == nil || *applicantTeam.MyRole != "MEMBER" {
		t.Fatalf("申请人视角 my_role 必须是 MEMBER，got=%v", applicantTeam.MyRole)
	}

	// ---- 段 5：团队统计 vs 排行榜同源一致（08 §1 team_stats / ranking）--------
	//
	// /api/rankings 读 60s 读模型快照；测试刚创建的队伍可能被 River 周期任务在审批前
	// 抓过快照（旧成员集合）。这里主动清掉该 scope 的快照，让下一次 GET 走
	// RankingService 的「缓存丢失 → 同步重建」路径（ADR-012 文档化行为），
	// 避免把「快照刷新时序」误判成口径不一致。
	w4Exec(t, conn, `DELETE FROM ojdata.ranking_snapshots WHERE scope_type = 'TEAM' AND scope_id = $1::uuid`, team.ID)
	rankingsHeaders, rankingsPayload := w4MustOK(t, leader, http.MethodGet,
		"/api/rankings?scope=TEAM&scope_id="+team.ID)
	assertW4Schema(t, "getRankings", http.StatusOK, rankingsHeaders, rankingsPayload)
	rankings := decodeW4JSON[rankingsPageJSON](t, rankingsPayload)
	requireW4Equal(t, rankings.Scope, "TEAM", "rankings.scope")
	requireW4Equal(t, rankings.Period, "CAREER", "rankings.period 缺省 CAREER")
	requireW4Equal(t, len(rankings.Items), 2, "TEAM 榜必须恰好包含审批后的两名成员")
	rows := map[string]rankingRowJSON{}
	for _, row := range rankings.Items {
		rows[row.UserID] = row
	}
	leaderRow, ok := rows[fx.leader]
	if !ok {
		t.Fatalf("TEAM 榜缺少组长行: %s", payloadString(rankings))
	}
	applicantRow, ok := rows[fx.applicant]
	if !ok {
		t.Fatalf("TEAM 榜缺少申请人员工行: %s", payloadString(rankings))
	}
	requireW4Equal(t, leaderRow.Rank, 1, "组长已解决题数更高，排名第一")
	requireW4Equal(t, leaderRow.Score, 7, "组长已解决题数 = 非力扣 3 题 + 力扣快照 4")
	requireW4Equal(t, applicantRow.Score, 2, "申请人已解决题数 = ATCODER 2 题")
	if leaderRow.WeekScore == nil || applicantRow.WeekScore == nil {
		t.Fatalf("week_score 必须返回（本周 AC 口径 08 §1）")
	}
	requireW4Equal(t, *leaderRow.WeekScore, 1, "组长本周 AC")
	requireW4Equal(t, *applicantRow.WeekScore, 1, "申请人本周 AC")
	if leaderRow.TeamID == nil || *leaderRow.TeamID != team.ID || leaderRow.TeamName == nil || *leaderRow.TeamName != teamName {
		t.Fatalf("TEAM 榜行的组织字段必须指向该队，got team_id=%v team_name=%v", leaderRow.TeamID, leaderRow.TeamName)
	}
	// 与视图交叉验证（08 §1 唯一口径，不是拿接口自证）。
	requireW4Equal(t, leaderRow.Score, w4CareerSolvedFromDB(t, conn, fx.leader), "组长已解决题数必须与视图一致")
	requireW4Equal(t, applicantRow.Score, w4CareerSolvedFromDB(t, conn, fx.applicant), "申请人已解决题数必须与视图一致")

	teamStatsHeaders, teamStatsPayload := w4MustOK(t, leader, http.MethodGet,
		"/api/teams/"+team.ID+"/statistics")
	assertW4Schema(t, "getTeamStatistics", http.StatusOK, teamStatsHeaders, teamStatsPayload)
	stats := decodeW4JSON[teamStatisticsJSON](t, teamStatsPayload)
	requireW4Equal(t, stats.TeamID, team.ID, "team-statistics.team_id")
	requireW4Equal(t, stats.TeamName, teamName, "team-statistics.team_name")
	requireW4Equal(t, stats.Members, 2, "team-statistics.members")
	requireW4Equal(t, stats.TotalAC, 9, "team-statistics.total_ac（视图生涯已解决题数求和）")
	requireW4Equal(t, stats.WeekAC, expectedWeekAC, "team-statistics.week_ac（排除力扣的本周 distinct AC）")
	if stats.AvgAC != 4.5 {
		t.Fatalf("team-statistics.avg_ac = %v, want 4.5", stats.AvgAC)
	}
	if stats.ActiveMembers == nil || *stats.ActiveMembers != expectedActive {
		t.Fatalf("team-statistics.active_members = %v, want %d（本周有提交的成员数）",
			stats.ActiveMembers, expectedActive)
	}

	// 同源一致：队伍统计的成员/合计/本周 = 排行榜 TEAM 榜行的 count/sum（08 §1 / W4-08）。
	rankCount := len(rankings.Items)
	rankTotal, rankWeek := 0, 0
	for _, row := range rankings.Items {
		rankTotal += row.Score
		if row.WeekScore != nil {
			rankWeek += *row.WeekScore
		}
	}
	requireW4Equal(t, stats.Members, rankCount, "团队统计 members == 排行榜 TEAM 行数（同源一致）")
	requireW4Equal(t, stats.TotalAC, rankTotal, "团队统计 total_ac == 排行榜 score 之和（同源一致）")
	requireW4Equal(t, stats.WeekAC, rankWeek, "团队统计 week_ac == 排行榜 week_score 之和（同源一致）")

	// 未登录读团队统计 → 401（真会话中间件，08 §0.1 statistics.read 需登录）。
	anonymous := stack.newClient("anonymous")
	w4RequireProblem(t, anonymous, http.MethodGet, "/api/teams/"+team.ID+"/statistics", nil, "",
		http.StatusUnauthorized, "UNAUTHENTICATED")
}

// w4HasTeam 判断列表里是否包含指定团队（team id 可预测性不做假设）。
func w4HasTeam(teams []teamJSON, teamID string) bool {
	for _, team := range teams {
		if team.ID == teamID {
			return true
		}
	}
	return false
}
