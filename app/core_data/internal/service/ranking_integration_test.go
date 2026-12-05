//go:build integration

package service

// 二期 B5 排行榜/班级统计集成测试（默认不参与 CI）：需要真实 PostgreSQL 16（迁移 0011）。
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -tags=integration -run TestRankingIntegration ./app/core_data/internal/service
//
// 覆盖验收要求：班级榜=成员生涯 AC 合计、人均/本周口径、教师/测试号排除、classId/teamId 过滤、
// 用户七窗口周期统计、class-detail 汇总/成员/近 365 天每日 AC+活跃、class-teams 队长所在班。
// 组织数据用 fakeRankingBridge（ranking_test.go）模拟 user 模块；本文件只造 core_data 的数据表，
// 不直接读写 users/classes/teams（与生产代码同一跨模块约束）。

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	migrate2 "jufe-algo/app/common/data/migrate"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/migrations"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// openRankingIntegrationDB 连接测试库、跑全部迁移并清空统计相关表。
func openRankingIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("JUFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUFE_TEST_POSTGRES_DSN 未设置，跳过排行榜集成测试")
	}
	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := migrate2.RunUp(context.Background(), sqlDB, migrations.FS); err != nil {
		t.Fatalf("测试库迁移失败: %v", err)
	}
	if err := resetRankingIntegrationTables(sqlDB); err != nil {
		t.Fatalf("清理排行榜测试表失败: %v", err)
	}
	return gdb
}

// resetRankingIntegrationTables 只清 core_data 的统计事实表，避免污染 user 模块数据。
func resetRankingIntegrationTables(db *sql.DB) error {
	_, err := db.Exec("TRUNCATE submit_logs, user_solved_problems, user_platform_stats, user_platform_daily_stats")
	return err
}

// rankingIntegrationFixture 集成测试固定数据（时间全部相对 now 计算，避免跨周抖动）。
type rankingIntegrationFixture struct {
	now        time.Time
	weekStart  time.Time
	today      time.Time
	classOne   contracts.ClassBrief
	classTwo   contracts.ClassBrief
	emptyClass contracts.ClassBrief
	teamOne    contracts.TeamBrief
	teamTwo    contracts.TeamBrief
}

// seedRankingIntegrationData 造数：
//   - user1（班级 1，队长）：非力扣 3 题 + 力扣汇总 5 题 → 生涯 8；本周 AC 2（同题重复只算 1）；
//   - user2（班级 1）：生涯 1、本周 1；
//   - user3（教师 role3，班级 1）：100 题，必须被排除；
//   - user4（测试号，班级 1）：50 题，必须被排除；
//   - user5（班级 2）：生涯 2、本周 4；
//   - team1 队长 user1（班级 1），成员 user1/user2；team2 队长 user5（班级 2）。
func seedRankingIntegrationData(t *testing.T, gdb *gorm.DB) *rankingIntegrationFixture {
	t.Helper()
	now := rankingNow()
	fixture := &rankingIntegrationFixture{
		now:        now,
		weekStart:  rankingWeekStart(now),
		today:      time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()),
		classOne:   contracts.ClassBrief{ClassID: 1, Type: "admin", Name: "一班", Status: "active"},
		classTwo:   contracts.ClassBrief{ClassID: 2, Type: "admin", Name: "二班", Status: "active"},
		emptyClass: contracts.ClassBrief{ClassID: 3, Type: "admin", Name: "空班", Status: "active"},
		teamOne:    contracts.TeamBrief{TeamID: 100, Name: "红队", LeaderID: 1, Status: "active"},
		teamTwo:    contracts.TeamBrief{TeamID: 200, Name: "蓝队", LeaderID: 5, Status: "active"},
	}

	// user_solved_problems：非力扣明细 + 力扣明细（与汇总表取 GREATEST 防双计）。
	solved := []struct {
		userID     int64
		platform   string
		problemKey string
	}{
		{1, "CodeForces", "cf-p1"}, {1, "CodeForces", "cf-p2"}, {1, "AtCoder", "at-p3"},
		{1, "LeetCode", "lc-p1"}, {1, "LeetCode", "lc-p2"},
		{2, "CodeForces", "cf-p1"},
		{3, "CodeForces", "t-p1"}, {3, "CodeForces", "t-p2"}, {3, "CodeForces", "t-p3"},
		{4, "CodeForces", "x-p1"}, {4, "CodeForces", "x-p2"},
		{5, "CodeForces", "c2-p1"}, {5, "CodeForces", "c2-p2"},
	}
	for _, row := range solved {
		if err := gdb.Exec(
			"INSERT INTO user_solved_problems (user_id, platform, problem_key, problem_name, first_ac_time) VALUES (?, ?, ?, '', ?)",
			row.userID, row.platform, row.problemKey, now.Add(-30*24*time.Hour),
		).Error; err != nil {
			t.Fatalf("插入 user_solved_problems 失败: %v", err)
		}
	}

	// user_platform_stats：user1 力扣生涯 5 题（> 明细 2 题，GREATEST 取 5）。
	if err := gdb.Exec(
		"INSERT INTO user_platform_stats (user_id, platform, total_submits, ac_submits, total_ac) VALUES (1, 'LeetCode', 10, 5, 5)",
	).Error; err != nil {
		t.Fatalf("插入 user_platform_stats 失败: %v", err)
	}

	// submit_logs：本周 AC 去重、非 AC 提交、上周 AC、教师/测试号 AC。
	type submitSeed struct {
		userID     int64
		platform   string
		submitID   string
		problemKey string
		verdict    string
		at         time.Time
	}
	seeds := []submitSeed{
		{1, "CodeForces", "s1", "cf-p1", "AC", now.Add(-1 * time.Hour)},
		{1, "CodeForces", "s2", "cf-p1", "AC", now.Add(-2 * time.Hour)},                   // 同题重复 AC：本周只算 1 题
		{1, "AtCoder", "s3", "at-p3", "AC", now.Add(-3 * time.Hour)},                      // 本周第 2 题
		{1, "CodeForces", "s4", "cf-p9", "WA", now.Add(-4 * time.Hour)},                   // 非 AC：计入提交数/活跃
		{1, "CodeForces", "s5", "cf-p-old", "AC", fixture.weekStart.Add(-24 * time.Hour)}, // 上周 AC
		{2, "CodeForces", "s6", "cf-p1", "AC", now.Add(-5 * time.Hour)},
		{5, "CodeForces", "s7", "c2-p1", "AC", now.Add(-6 * time.Hour)},
	}
	for _, seed := range seeds {
		insertRankingIntegrationSubmit(t, gdb, seed.userID, seed.platform, seed.submitID, seed.problemKey, seed.verdict, seed.at)
	}
	// 教师/测试号大量 AC：必须因组织过滤而不进任何榜单/汇总。
	for i := 0; i < 100; i++ {
		insertRankingIntegrationSubmit(t, gdb, 3, "CodeForces", "teacher-"+strconv.Itoa(i), "teacher-p"+strconv.Itoa(i), "AC", now.Add(-time.Duration(i)*time.Minute))
	}
	for i := 0; i < 50; i++ {
		insertRankingIntegrationSubmit(t, gdb, 4, "CodeForces", "test-"+strconv.Itoa(i), "test-p"+strconv.Itoa(i), "AC", now.Add(-time.Duration(i)*time.Minute))
	}
	// user5 另 3 个本周 AC（加上 s7 共 4 题）。
	for i := 0; i < 3; i++ {
		insertRankingIntegrationSubmit(t, gdb, 5, "AtCoder", "c2-a"+strconv.Itoa(i), "c2-a"+strconv.Itoa(i), "AC", now.Add(-time.Duration(i+1)*time.Hour))
	}

	// user_platform_daily_stats：力扣日汇总只影响「活跃人数」；今天 user1 已在 submit_logs 活跃，
	// 10 天前只有力扣汇总 → 该日活跃 1 人。
	if err := gdb.Exec(
		"INSERT INTO user_platform_daily_stats (user_id, platform, stat_date, submits, ac_submits, ac_count) VALUES (1, 'LeetCode', ?::date, 2, 0, 0)",
		fixture.today.Format("2006-01-02"),
	).Error; err != nil {
		t.Fatalf("插入力扣今日汇总失败: %v", err)
	}
	if err := gdb.Exec(
		"INSERT INTO user_platform_daily_stats (user_id, platform, stat_date, submits, ac_submits, ac_count) VALUES (1, 'LeetCode', ?::date, 1, 0, 0)",
		fixture.today.AddDate(0, 0, -10).Format("2006-01-02"),
	).Error; err != nil {
		t.Fatalf("插入力扣历史汇总失败: %v", err)
	}
	return fixture
}

// insertRankingIntegrationSubmit 插入一条提交事实行。
func insertRankingIntegrationSubmit(t *testing.T, gdb *gorm.DB, userID int64, platform, submitID, problemKey, verdict string, at time.Time) {
	t.Helper()
	if err := gdb.Exec(
		"INSERT INTO submit_logs (user_id, platform, submit_id, contest_id, problem_name, problem_key, language, verdict, raw_status, time) VALUES (?, ?, ?, '', '', ?, '', ?, '', ?)",
		userID, platform, submitID, problemKey, verdict, at,
	).Error; err != nil {
		t.Fatalf("插入 submit_logs 失败: %v", err)
	}
}

// buildRankingIntegrationService 用真实 DB + fake 组织桥构造统计服务。
func buildRankingIntegrationService(t *testing.T, gdb *gorm.DB, fixture *rankingIntegrationFixture) *StatisticService {
	t.Helper()
	bridge := newFakeRankingBridge()
	bridge.addClass(fixture.classOne)
	bridge.addClass(fixture.classTwo)
	bridge.addClass(fixture.emptyClass)
	bridge.addTeam(fixture.teamOne)
	bridge.addTeam(fixture.teamTwo)
	// 参与榜单的用户（学生/管理员）与必须排除的教师/测试号都交给 core_data 兜底过滤。
	bridge.addUser(contracts.OrgUser{UserID: 1, Username: "u1", Name: "甲", RoleID: 0, Status: "active", ClassID: 1, TeamID: 100})
	bridge.addUser(contracts.OrgUser{UserID: 2, Username: "u2", Name: "乙", RoleID: 0, Status: "active", ClassID: 1, TeamID: 100})
	bridge.addUser(contracts.OrgUser{UserID: 3, Username: "teacher", Name: "教师", RoleID: 3, Status: "active", ClassID: 1})
	bridge.addUser(contracts.OrgUser{UserID: 4, Username: "tester", Name: "测试号", RoleID: 0, Status: "active", ClassID: 1, IsTest: true})
	bridge.addUser(contracts.OrgUser{UserID: 5, Username: "u5", Name: "戊", RoleID: 0, Status: "active", ClassID: 2, TeamID: 200})
	return &StatisticService{data: &data.Data{DB: gdb}, userBridge: bridge}
}

// TestRankingIntegrationUserRanking 用户榜七窗口口径 + 教师/测试号排除。
func TestRankingIntegrationUserRanking(t *testing.T) {
	gdb := openRankingIntegrationDB(t)
	fixture := seedRankingIntegrationData(t, gdb)
	service := buildRankingIntegrationService(t, gdb, fixture)
	snapshot, err := service.loadRankingSnapshot(context.Background())
	if err != nil {
		t.Fatalf("loadRankingSnapshot err = %v", err)
	}
	rows, err := service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("buildUserRanking err = %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("用户榜行数 = %d, want 3（教师/测试号必须排除）: %+v", len(rows), rows)
	}
	if rows[0].UserID != 1 || rows[1].UserID != 5 || rows[2].UserID != 2 {
		t.Fatalf("用户榜排序 = %d,%d,%d, want 1,5,2", rows[0].UserID, rows[1].UserID, rows[2].UserID)
	}
	first := rows[0]
	// 生涯 AC = 非力扣 3 + GREATEST(力扣汇总 5, 明细 2) = 8。
	if first.AcCount != 8 {
		t.Fatalf("user1 生涯 AC = %d, want 8", first.AcCount)
	}
	// 提交数 = 非力扣 5 行 + 力扣汇总 10 = 15。
	if first.SubmitCount != 15 {
		t.Fatalf("user1 提交数 = %d, want 15", first.SubmitCount)
	}
	if first.Period == nil {
		t.Fatal("用户榜必须返回 period")
	}
	if first.Period.Ac.ThisWeek != 2 {
		t.Fatalf("user1 本周 AC = %d, want 2（同题重复 AC 去重）", first.Period.Ac.ThisWeek)
	}
	if first.Period.Ac.LastWeek != 1 {
		t.Fatalf("user1 上周 AC = %d, want 1", first.Period.Ac.LastWeek)
	}
	if first.LastSubmitTime <= 0 {
		t.Fatalf("user1 lastSubmitTime = %d, want >0", first.LastSubmitTime)
	}
	// R17：用户行带展示用组织信息（行政班/团队名称由快照一次性映射；不含学号）。
	if first.ClassID != 1 || first.ClassName != "一班" {
		t.Fatalf("user1 行政班字段 = (%d,%q), want (1,一班)", first.ClassID, first.ClassName)
	}
	if first.TeamID != 100 || first.TeamName != "红队" {
		t.Fatalf("user1 团队字段 = (%d,%q), want (100,红队)", first.TeamID, first.TeamName)
	}
	// user5 在二班/蓝队：同样填字段。
	for _, row := range rows {
		if row.UserID != 5 {
			continue
		}
		if row.ClassID != 2 || row.ClassName != "二班" || row.TeamID != 200 || row.TeamName != "蓝队" {
			t.Fatalf("user5 组织字段 = class(%d,%q) team(%d,%q)", row.ClassID, row.ClassName, row.TeamID, row.TeamName)
		}
	}

	classRows, err := service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{ClassID: 1})
	if err != nil {
		t.Fatalf("班级内用户榜 err = %v", err)
	}
	if len(classRows) != 2 || classRows[0].UserID != 1 || classRows[1].UserID != 2 {
		t.Fatalf("一班用户榜 = %+v, want [1,2]", classRows)
	}
	teamRows, err := service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{TeamID: 100})
	if err != nil {
		t.Fatalf("团队内用户榜 err = %v", err)
	}
	if len(teamRows) != 2 {
		t.Fatalf("红队用户榜 = %+v, want 2 人", teamRows)
	}
}

// TestRankingIntegrationClassAndTeamBoards 班级榜/团队榜口径：成员生涯合计、人均、本周、排序。
func TestRankingIntegrationClassAndTeamBoards(t *testing.T) {
	gdb := openRankingIntegrationDB(t)
	fixture := seedRankingIntegrationData(t, gdb)
	service := buildRankingIntegrationService(t, gdb, fixture)
	snapshot, err := service.loadRankingSnapshot(context.Background())
	if err != nil {
		t.Fatalf("loadRankingSnapshot err = %v", err)
	}

	classRows, err := service.buildClassRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("buildClassRanking err = %v", err)
	}
	// 一班 2 人合计 9；二班 1 人合计 2；空班保留。
	if len(classRows) != 3 {
		t.Fatalf("班级榜行数 = %d, want 3: %+v", len(classRows), classRows)
	}
	if classRows[0].ClassID != 1 || classRows[1].ClassID != 2 || classRows[2].ClassID != 3 {
		t.Fatalf("班级榜排序 = %d,%d,%d, want 1,2,3（人均降序）", classRows[0].ClassID, classRows[1].ClassID, classRows[2].ClassID)
	}
	one := classRows[0]
	if one.Members != 2 || one.TotalAC != 9 || one.AvgAC != 4 || one.WeekAC != 3 {
		t.Fatalf("一班聚合 = %+v, want members=2 total=9 avg=4 week=3（教师/测试号不计）", one)
	}
	if one.ClassName != "一班" || one.ClassType != "admin" {
		t.Fatalf("一班行字段 = %+v", one)
	}
	if classRows[2].Members != 0 || classRows[2].TotalAC != 0 {
		t.Fatalf("空班行 = %+v, want 0/0", classRows[2])
	}

	teamRows, err := service.buildTeamRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("buildTeamRanking err = %v", err)
	}
	if len(teamRows) != 2 {
		t.Fatalf("团队榜行数 = %d, want 2: %+v", len(teamRows), teamRows)
	}
	if teamRows[0].TeamID != 100 || teamRows[1].TeamID != 200 {
		t.Fatalf("团队榜排序 = %d,%d, want 100,200", teamRows[0].TeamID, teamRows[1].TeamID)
	}
	red := teamRows[0]
	if red.Members != 2 || red.TotalAC != 9 || red.AvgAC != 4 || red.WeekAC != 3 || red.TeamName != "红队" {
		t.Fatalf("红队聚合 = %+v", red)
	}
}

// TestRankingIntegrationClassDetail 班级详情：汇总/成员/每日 AC/活跃序列与 team 列表。
func TestRankingIntegrationClassDetail(t *testing.T) {
	gdb := openRankingIntegrationDB(t)
	fixture := seedRankingIntegrationData(t, gdb)
	service := buildRankingIntegrationService(t, gdb, fixture)

	detail, err := service.buildClassDetail(context.Background(), 1)
	if err != nil {
		t.Fatalf("buildClassDetail err = %v", err)
	}
	if detail.Summary.Members != 2 || detail.Summary.TotalAC != 9 || detail.Summary.AvgAC != 4 || detail.Summary.WeekAC != 3 {
		t.Fatalf("汇总 = %+v, want members=2 total=9 avg=4 week=3", detail.Summary)
	}
	if len(detail.Members) != 2 {
		t.Fatalf("成员表 = %+v, want 2 人", detail.Members)
	}
	if detail.Members[0].Rank != 1 || detail.Members[0].UserID != 1 || detail.Members[0].TotalAC != 8 || detail.Members[0].WeekAC != 2 {
		t.Fatalf("成员第一行 = %+v", detail.Members[0])
	}
	if detail.Members[1].Rank != 2 || detail.Members[1].UserID != 2 || detail.Members[1].TotalAC != 1 {
		t.Fatalf("成员第二行 = %+v", detail.Members[1])
	}
	if len(detail.DailyAc) != rankingClassDetailDays || len(detail.DailyActive) != rankingClassDetailDays {
		t.Fatalf("每日序列长度 = %d/%d, want 365", len(detail.DailyAc), len(detail.DailyActive))
	}

	acByDate := make(map[string]int64, len(detail.DailyAc))
	activeByDate := make(map[string]int64, len(detail.DailyActive))
	for _, point := range detail.DailyAc {
		acByDate[point.Date] = point.Count
	}
	for _, point := range detail.DailyActive {
		activeByDate[point.Date] = point.Count
	}
	today := fixture.today.Format("2006-01-02")
	if acByDate[today] != 3 {
		t.Fatalf("今日 AC 合计 = %d, want 3（user1 两题 + user2 一题）", acByDate[today])
	}
	if activeByDate[today] != 2 {
		t.Fatalf("今日活跃人数 = %d, want 2", activeByDate[today])
	}
	lcOnlyDay := fixture.today.AddDate(0, 0, -10).Format("2006-01-02")
	if activeByDate[lcOnlyDay] != 1 {
		t.Fatalf("力扣汇总日活跃人数 = %d, want 1", activeByDate[lcOnlyDay])
	}
	if acByDate[lcOnlyDay] != 0 {
		t.Fatalf("力扣汇总日 AC = %d, want 0（无逐日 AC 明细）", acByDate[lcOnlyDay])
	}

	teams, err := service.buildClassTeams(context.Background(), 1)
	if err != nil {
		t.Fatalf("buildClassTeams err = %v", err)
	}
	if len(teams.Teams) != 1 || teams.Teams[0].TeamID != 100 {
		t.Fatalf("一班团队 = %+v, want only team 100", teams.Teams)
	}
	team := teams.Teams[0]
	if team.LeaderName != "甲" || team.Members != 2 || team.TotalAC != 9 || team.AvgAC != 4 || team.WeekAC != 3 {
		t.Fatalf("红队行 = %+v", team)
	}
}

// TestRankingIntegrationSortWeek 集成测试：sort=life/week 在真实 DB 全量榜单上的排序口径。
//   - user 榜 week：period.ac.thisWeek 降序 → 生涯 AC 降序 → userID；
//   - class/team 榜 week：本周人均 AC 降序 → 本周合计降序 → ID；life 保持旧口径。
func TestRankingIntegrationSortWeek(t *testing.T) {
	gdb := openRankingIntegrationDB(t)
	fixture := seedRankingIntegrationData(t, gdb)
	service := buildRankingIntegrationService(t, gdb, fixture)
	snapshot, err := service.loadRankingSnapshot(context.Background())
	if err != nil {
		t.Fatalf("loadRankingSnapshot err = %v", err)
	}

	// user 榜：user5 本周 4 > user1 本周 2 > user2 本周 1；life 时 user1 生涯 8 仍第一。
	lifeRows, err := service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("buildUserRanking(life) err = %v", err)
	}
	weekRows, err := service.buildUserRanking(context.Background(), snapshot, rankingSortWeek, rankingScope{})
	if err != nil {
		t.Fatalf("buildUserRanking(week) err = %v", err)
	}
	if got := rankingIntegrationUserIDs(lifeRows); len(got) != 3 || got[0] != 1 || got[1] != 5 || got[2] != 2 {
		t.Fatalf("life 用户榜顺序 = %v, want [1 5 2]", got)
	}
	if got := rankingIntegrationUserIDs(weekRows); len(got) != 3 || got[0] != 5 || got[1] != 1 || got[2] != 2 {
		t.Fatalf("week 用户榜顺序 = %v, want [5 1 2]", got)
	}
	if weekRows[0].Period == nil || weekRows[0].Period.Ac.ThisWeek != 4 {
		t.Fatalf("week 榜首本周 AC = %+v, want 4", weekRows[0].Period)
	}

	// class 榜：life 人均 一班 9/2=4 > 二班 2/1=2；week 人均 二班 4 > 一班 3/2=1。
	lifeClasses, err := service.buildClassRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("buildClassRanking(life) err = %v", err)
	}
	weekClasses, err := service.buildClassRanking(context.Background(), snapshot, rankingSortWeek, rankingScope{})
	if err != nil {
		t.Fatalf("buildClassRanking(week) err = %v", err)
	}
	if lifeClasses[0].ClassID != 1 || lifeClasses[1].ClassID != 2 {
		t.Fatalf("life 班级榜 = %v, want [1 2 ...]", rankingIntegrationRowIDs(lifeClasses))
	}
	if weekClasses[0].ClassID != 2 || weekClasses[1].ClassID != 1 {
		t.Fatalf("week 班级榜 = %v, want [2 1 ...]", rankingIntegrationRowIDs(weekClasses))
	}
	if avgWeekAC(weekClasses[0]) != 4 || avgWeekAC(weekClasses[1]) != 1 {
		t.Fatalf("week 班级人均 = %d/%d, want 4/1", avgWeekAC(weekClasses[0]), avgWeekAC(weekClasses[1]))
	}

	// team 榜：life 红队 9/2=4 > 蓝队 2/1=2；week 蓝队 4 > 红队 3/2=1。
	lifeTeams, err := service.buildTeamRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("buildTeamRanking(life) err = %v", err)
	}
	weekTeams, err := service.buildTeamRanking(context.Background(), snapshot, rankingSortWeek, rankingScope{})
	if err != nil {
		t.Fatalf("buildTeamRanking(week) err = %v", err)
	}
	if lifeTeams[0].TeamID != 100 || lifeTeams[1].TeamID != 200 {
		t.Fatalf("life 团队榜 = %v, want [100 200]", rankingIntegrationRowIDs(lifeTeams))
	}
	if weekTeams[0].TeamID != 200 || weekTeams[1].TeamID != 100 {
		t.Fatalf("week 团队榜 = %v, want [200 100]", rankingIntegrationRowIDs(weekTeams))
	}
}

func rankingIntegrationUserIDs(rows []RankingRow) []int64 {
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UserID)
	}
	return ids
}

func rankingIntegrationRowIDs(rows []RankingRow) []int64 {
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}
