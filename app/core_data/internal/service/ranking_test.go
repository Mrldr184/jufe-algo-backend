package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/core_data/internal/data"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// ---------------------------------------------------------------- 测试替身

// fakeRankingBridge 是 contracts.UserBridge 的内存替身：组织关系全部用 map 模拟 user 模块。
//
// 注意：ListRankingSnapshot 故意返回**未过滤**的全量用户（含教师/测试号/离校），
// 用来验证 core_data 侧 loadRankingSnapshot 的二次过滤兜底不会被契约实现退化绕过。
type fakeRankingBridge struct {
	classes map[int64]contracts.ClassBrief
	teams   map[int64]contracts.TeamBrief
	users   map[int64]contracts.OrgUser
}

var _ contracts.UserBridge = (*fakeRankingBridge)(nil)

func newFakeRankingBridge() *fakeRankingBridge {
	return &fakeRankingBridge{
		classes: make(map[int64]contracts.ClassBrief),
		teams:   make(map[int64]contracts.TeamBrief),
		users:   make(map[int64]contracts.OrgUser),
	}
}

func (f *fakeRankingBridge) addClass(class contracts.ClassBrief) { f.classes[class.ClassID] = class }
func (f *fakeRankingBridge) addTeam(team contracts.TeamBrief)    { f.teams[team.TeamID] = team }
func (f *fakeRankingBridge) addUser(user contracts.OrgUser)      { f.users[user.UserID] = user }

func (f *fakeRankingBridge) GetUserOrg(_ context.Context, userID int64) (*contracts.OrgUser, error) {
	user, ok := f.users[userID]
	if !ok {
		return nil, nil
	}
	copied := user
	return &copied, nil
}

func (f *fakeRankingBridge) GetUserOrgs(_ context.Context, userIDs []int64) (map[int64]contracts.OrgUser, error) {
	result := make(map[int64]contracts.OrgUser, len(userIDs))
	for _, userID := range userIDs {
		if user, ok := f.users[userID]; ok {
			result[userID] = user
		}
	}
	return result, nil
}

func (f *fakeRankingBridge) ListClassMembers(_ context.Context, classID int64) ([]contracts.OrgUser, error) {
	class, ok := f.classes[classID]
	if !ok {
		return nil, nil
	}
	result := make([]contracts.OrgUser, 0)
	for _, user := range f.users {
		column := user.ClassID
		if class.Type == "elective" {
			column = user.ElectiveClassID
		}
		if column == classID {
			result = append(result, user)
		}
	}
	return result, nil
}

func (f *fakeRankingBridge) ListTeamMembers(_ context.Context, teamID int64) ([]contracts.OrgUser, error) {
	if _, ok := f.teams[teamID]; !ok {
		return nil, nil
	}
	result := make([]contracts.OrgUser, 0)
	for _, user := range f.users {
		if user.TeamID == teamID {
			result = append(result, user)
		}
	}
	return result, nil
}

func (f *fakeRankingBridge) GetClassBrief(_ context.Context, classID int64) (*contracts.ClassBrief, error) {
	class, ok := f.classes[classID]
	if !ok {
		return nil, nil
	}
	copied := class
	return &copied, nil
}

func (f *fakeRankingBridge) GetTeamBrief(_ context.Context, teamID int64) (*contracts.TeamBrief, error) {
	team, ok := f.teams[teamID]
	if !ok {
		return nil, nil
	}
	copied := team
	return &copied, nil
}

func (f *fakeRankingBridge) ListRankingSnapshot(_ context.Context) (*contracts.OrgRankingSnapshot, error) {
	snapshot := &contracts.OrgRankingSnapshot{
		Classes: make([]contracts.ClassBrief, 0, len(f.classes)),
		Teams:   make([]contracts.TeamBrief, 0, len(f.teams)),
		Users:   make([]contracts.OrgUser, 0, len(f.users)),
	}
	for _, class := range f.classes {
		snapshot.Classes = append(snapshot.Classes, class)
	}
	for _, team := range f.teams {
		if team.Status == "active" {
			snapshot.Teams = append(snapshot.Teams, team)
		}
	}
	for _, user := range f.users {
		snapshot.Users = append(snapshot.Users, user)
	}
	return snapshot, nil
}

func (f *fakeRankingBridge) ListTeamsByLeaderClass(_ context.Context, classID int64) ([]contracts.TeamBrief, error) {
	class, ok := f.classes[classID]
	if !ok {
		return nil, nil
	}
	result := make([]contracts.TeamBrief, 0)
	for _, team := range f.teams {
		if team.Status != "active" {
			continue
		}
		leader, ok := f.users[team.LeaderID]
		if !ok {
			continue
		}
		column := leader.ClassID
		if class.Type == "elective" {
			column = leader.ElectiveClassID
		}
		if column == classID {
			result = append(result, team)
		}
	}
	return result, nil
}

func (f *fakeRankingBridge) GetUsersByIDs(_ context.Context, userIDs []int64) (map[int64]contracts.UserBrief, error) {
	result := make(map[int64]contracts.UserBrief, len(userIDs))
	for _, userID := range userIDs {
		if user, ok := f.users[userID]; ok {
			result[userID] = contracts.UserBrief{UserID: user.UserID, Username: user.Username, Name: user.Name, RoleID: user.RoleID}
		}
	}
	return result, nil
}

func (f *fakeRankingBridge) GetUserBrief(_ context.Context, userID int64) (*contracts.UserBrief, error) {
	user, ok := f.users[userID]
	if !ok {
		return nil, nil
	}
	return &contracts.UserBrief{UserID: user.UserID, Username: user.Username, Name: user.Name, RoleID: user.RoleID}, nil
}

func (f *fakeRankingBridge) ValidatePluginToken(context.Context, string, string) (*contracts.PluginTokenInfo, error) {
	return nil, nil
}

// newTestRankingService 构造一个只带 fake 组织桥、无 DB/Redis 的统计服务：
// 聚合 SQL 会因 DB 为空直接返回空 map，纯聚合/过滤/404 语义仍可完整单测。
func newTestRankingService(bridge contracts.UserBridge) *StatisticService {
	return &StatisticService{data: &data.Data{}, userBridge: bridge}
}

// ---------------------------------------------------------------- 参数归一化

// TestNormalizeRankingMode 排名模式只接受 user/class/team，缺省 user，其它 400。
func TestNormalizeRankingMode(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: rankingModeUser},
		{in: "user", want: rankingModeUser},
		{in: " USER ", want: rankingModeUser},
		{in: "class", want: rankingModeClass},
		{in: "Class", want: rankingModeClass},
		{in: "team", want: rankingModeTeam},
		{in: "Team", want: rankingModeTeam},
		{in: "group", wantErr: true},
		{in: "all", wantErr: true},
	}
	for _, tt := range tests {
		got, err := normalizeRankingMode(tt.in)
		if tt.wantErr {
			if kerrors.Code(err) != 400 {
				t.Fatalf("normalizeRankingMode(%q) err=%v, want 400", tt.in, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Fatalf("normalizeRankingMode(%q) = (%q, %v), want %q", tt.in, got, err, tt.want)
		}
	}
}

// TestNormalizeRankingScope 范围参数：user 模式 classId/teamId 二选一，class/team 模式只认自己的 id。
func TestNormalizeRankingScope(t *testing.T) {
	tests := []struct {
		name      string
		mode      string
		classID   int64
		teamID    int64
		wantErr   bool
		wantScope rankingScope
	}{
		{name: "user 全站", mode: rankingModeUser, wantScope: rankingScope{}},
		{name: "user 班级内", mode: rankingModeUser, classID: 5, wantScope: rankingScope{ClassID: 5}},
		{name: "user 团队内", mode: rankingModeUser, teamID: 7, wantScope: rankingScope{TeamID: 7}},
		{name: "user 同时指定", mode: rankingModeUser, classID: 5, teamID: 7, wantErr: true},
		{name: "user 负 classId", mode: rankingModeUser, classID: -1, wantErr: true},
		{name: "class 模式带 classId", mode: rankingModeClass, classID: 5, wantScope: rankingScope{ClassID: 5}},
		{name: "class 模式带 teamId", mode: rankingModeClass, teamID: 7, wantErr: true},
		{name: "team 模式带 teamId", mode: rankingModeTeam, teamID: 7, wantScope: rankingScope{TeamID: 7}},
		{name: "team 模式带 classId", mode: rankingModeTeam, classID: 5, wantErr: true},
	}
	for _, tt := range tests {
		got, err := normalizeRankingScope(tt.mode, tt.classID, tt.teamID)
		if tt.wantErr {
			if kerrors.Code(err) != 400 {
				t.Fatalf("%s: err=%v, want 400", tt.name, err)
			}
			continue
		}
		if err != nil || got != tt.wantScope {
			t.Fatalf("%s: got=%+v err=%v, want %+v", tt.name, got, err, tt.wantScope)
		}
	}
}

// TestNormalizeRankingPagination 分页上限：page>=1 且 <=maxRankingPage，pageSize∈[1,50]。
func TestNormalizeRankingPagination(t *testing.T) {
	tests := []struct {
		page, pageSize, wantPage, wantSize int64
	}{
		{0, 0, 1, defaultRankingPageSize},
		{-5, -1, 1, defaultRankingPageSize},
		{1, 1, 1, 1},
		{2, 10, 2, 10},
		{3, 50, 3, 50},
		{4, 51, 4, maxRankingPageSize},
		{9999999, 500, maxRankingPage, maxRankingPageSize},
	}
	for _, tt := range tests {
		page, size := normalizeRankingPagination(tt.page, tt.pageSize)
		if page != tt.wantPage || size != tt.wantSize {
			t.Fatalf("normalizeRankingPagination(%d,%d) = (%d,%d), want (%d,%d)",
				tt.page, tt.pageSize, page, size, tt.wantPage, tt.wantSize)
		}
	}
}

// TestNormalizeRankingSort 排序时间窗白名单：缺省/空=life，week=本周，其它值 400。
func TestNormalizeRankingSort(t *testing.T) {
	cases := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{input: "", want: rankingSortLife},
		{input: "life", want: rankingSortLife},
		{input: " LIFE ", want: rankingSortLife},
		{input: "week", want: rankingSortWeek},
		{input: "Week", want: rankingSortWeek},
		{input: "month", wantErr: true},
		{input: "1", wantErr: true},
	}
	for _, tt := range cases {
		got, err := normalizeRankingSort(tt.input)
		if tt.wantErr {
			if err == nil || kerrors.Code(err) != 400 {
				t.Fatalf("normalizeRankingSort(%q) error = %v, want 400", tt.input, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Fatalf("normalizeRankingSort(%q) = (%q,%v), want (%q,nil)", tt.input, got, err, tt.want)
		}
	}
}

// TestRankingCacheKey 缓存 key 收敛为 (mode, sort, scope)：不含分页；sort 必须参与 key（否则 life/week 串缓存）。
func TestRankingCacheKey(t *testing.T) {
	cases := []struct {
		mode  string
		sort  string
		scope rankingScope
		want  string
	}{
		{mode: rankingModeUser, sort: rankingSortLife, scope: rankingScope{}, want: "statistic:ranking:v3:user:life:all"},
		{mode: rankingModeUser, sort: rankingSortWeek, scope: rankingScope{}, want: "statistic:ranking:v3:user:week:all"},
		{mode: rankingModeClass, sort: rankingSortLife, scope: rankingScope{}, want: "statistic:ranking:v3:class:life:all"},
		{mode: rankingModeTeam, sort: rankingSortWeek, scope: rankingScope{}, want: "statistic:ranking:v3:team:week:all"},
		{mode: rankingModeUser, sort: rankingSortLife, scope: rankingScope{ClassID: 5}, want: "statistic:ranking:v3:user:life:class:5"},
		{mode: rankingModeUser, sort: rankingSortWeek, scope: rankingScope{TeamID: 7}, want: "statistic:ranking:v3:user:week:team:7"},
	}
	for _, tt := range cases {
		if got := rankingCacheKey(tt.mode, tt.sort, tt.scope); got != tt.want {
			t.Fatalf("rankingCacheKey(%s,%s,%+v) = %q, want %q", tt.mode, tt.sort, tt.scope, got, tt.want)
		}
	}
	// 同一 (mode, scope) 的 life/week 必须命中不同 key；不同模式也不能共用。
	if rankingCacheKey(rankingModeUser, rankingSortLife, rankingScope{}) == rankingCacheKey(rankingModeUser, rankingSortWeek, rankingScope{}) {
		t.Fatal("life/week 不能共用缓存 key（60s 缓存必须含 sort）")
	}
	if rankingCacheKey(rankingModeUser, rankingSortLife, rankingScope{}) == rankingCacheKey(rankingModeClass, rankingSortLife, rankingScope{}) {
		t.Fatal("不同模式不能共用缓存 key")
	}
}

// TestSortRankingRowsByWeekAc 用户榜 week 排序：本周 AC 降序 → 生涯 AC 降序 → userID 升序。
func TestSortRankingRowsByWeekAc(t *testing.T) {
	rows := []RankingRow{
		{ID: 1, AcCount: 100, Period: &RankingPeriod{Ac: RankingCount{ThisWeek: 2}}},
		{ID: 2, AcCount: 10, Period: &RankingPeriod{Ac: RankingCount{ThisWeek: 9}}},
		{ID: 3, AcCount: 50, Period: &RankingPeriod{Ac: RankingCount{ThisWeek: 9}}},
		{ID: 4, AcCount: 0, Period: nil},
		{ID: 5, AcCount: 0, Period: &RankingPeriod{Ac: RankingCount{ThisWeek: 9}}},
	}
	sortRankingRowsByWeekAc(rows)
	want := []int64{3, 2, 5, 1, 4}
	for i, row := range rows {
		if row.ID != want[i] {
			t.Fatalf("week 排序第 %d 行 = %d, want %d（全部：%v）", i, row.ID, want[i], rankingRowIDs(rows))
		}
	}
}

// TestSortRankingRowsByAvgWeek class/team 榜 week 排序：本周人均 AC 降序 → 本周合计降序 → ID 升序。
func TestSortRankingRowsByAvgWeek(t *testing.T) {
	rows := []RankingRow{
		{ID: 1, Members: 10, WeekAC: 50}, // 人均 5
		{ID: 2, Members: 2, WeekAC: 4},   // 人均 2
		{ID: 3, Members: 3, WeekAC: 15},  // 人均 5，合计更高 → 排在 ID=1 前
		{ID: 4, Members: 0, WeekAC: 0},   // 空对象 0
	}
	sortRankingRowsByAvgWeek(rows)
	want := []int64{1, 3, 2, 4}
	for i, row := range rows {
		if row.ID != want[i] {
			t.Fatalf("week 人均排序第 %d 行 = %d, want %d（全部：%v）", i, row.ID, want[i], rankingRowIDs(rows))
		}
	}
}

// rankingRowIDs 辅助输出行 ID 便于失败信息阅读。
func rankingRowIDs(rows []RankingRow) []int64 {
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

// TestClassCacheKeys 班级详情/班级团队缓存 key 必须按 classId 隔离。
func TestClassCacheKeys(t *testing.T) {
	if got := classDetailCacheKey(1); got != "statistic:class-detail:v1:1" {
		t.Fatalf("classDetailCacheKey = %q", got)
	}
	if got := classTeamsCacheKey(2); got != "statistic:class-teams:v1:2" {
		t.Fatalf("classTeamsCacheKey = %q", got)
	}
	if classDetailCacheKey(1) == classDetailCacheKey(2) {
		t.Fatal("不同班级的详情缓存 key 必须不同")
	}
}

// ---------------------------------------------------------------- 时间窗

func mustFixedShanghai(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("Asia/Shanghai", 8*60*60)
	}
	return loc
}

// TestRankingWindows 7 个时间窗边界必须首尾相接，且全部使用 Asia/Shanghai 零点。
func TestRankingWindows(t *testing.T) {
	loc := mustFixedShanghai(t)
	now := time.Date(2026, 12, 2, 15, 4, 5, 0, loc)
	windows := rankingWindows(now)
	if len(windows) != 7 {
		t.Fatalf("windows = %d, want 7", len(windows))
	}
	bySuffix := map[string]rankingWindow{}
	for _, w := range windows {
		bySuffix[w.suffix] = w
		if w.start.Location() != loc && w.start.Location().String() != loc.String() {
			t.Fatalf("window %s start location = %v, want Asia/Shanghai", w.suffix, w.start.Location())
		}
	}
	if bySuffix["today"].start != time.Date(2026, 12, 2, 0, 0, 0, 0, loc) {
		t.Fatalf("today start = %v", bySuffix["today"].start)
	}
	if bySuffix["this_week"].start != time.Date(2026, 11, 30, 0, 0, 0, 0, loc) {
		t.Fatalf("this_week start = %v", bySuffix["this_week"].start)
	}
	if bySuffix["last_week"].end != bySuffix["this_week"].start {
		t.Fatal("last_week.end 必须等于 this_week.start")
	}
	if bySuffix["last_month"].end != bySuffix["this_month"].start {
		t.Fatal("last_month.end 必须等于 this_month.start")
	}
	if bySuffix["last_year"].end != bySuffix["this_year"].start {
		t.Fatal("last_year.end 必须等于 this_year.start")
	}
	if bySuffix["today"].end != now {
		t.Fatal("today.end 必须等于 now")
	}
}

// ---------------------------------------------------------------- SQL 构造

// TestBuildRankingUserStatsSQL 用户榜 SQL：成员 user_id 下推到 4 个 CTE、占位符与参数一致、
// 不再 JOIN users、不再硬排除 username='admin'。
func TestBuildRankingUserStatsSQL(t *testing.T) {
	loc := mustFixedShanghai(t)
	now := time.Date(2026, 12, 2, 15, 4, 5, 0, loc)
	ids := []int64{7, 8, 9}
	sql, args := buildRankingUserStatsSQL(now, ids)
	if got, want := strings.Count(sql, "?"), len(args); got != want {
		t.Fatalf("占位符 %d 个，参数 %d 个，不匹配", got, want)
	}
	for _, fragment := range []string{
		"FROM submit_logs WHERE user_id IN ?",
		"FROM user_platform_daily_stats WHERE platform = 'LeetCode' AND user_id IN ?",
		"FROM user_platform_stats WHERE platform = 'LeetCode' AND user_id IN ?",
		"FROM user_solved_problems WHERE user_id IN ?",
		"GREATEST(COALESCE(l.total_ac, 0), COALESCE(v.lc_ac, 0))",
		"COUNT(DISTINCT (platform, problem_key)) FILTER (WHERE verdict = 'AC'",
		"MAX(time) AS last_submit_time",
		"FULL JOIN solved v",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("SQL 缺少 %q", fragment)
		}
	}
	// B5 红线：不再直查 user 模块表、不再有 username 硬排除。
	if strings.Contains(sql, "FROM users") || strings.Contains(sql, "JOIN users") {
		t.Fatal("用户榜 SQL 不应再 JOIN users（跨模块走 contracts 快照）")
	}
	if strings.Contains(sql, "username <") || strings.Contains(sql, "admin") {
		t.Fatal("用户榜 SQL 不应再硬排除 admin（R19 要求管理员参与排行）")
	}
	// submit_total(1) + 7 submit + 7 ac + 7 力扣日汇总 + solved 的 non_lc/lc(2) = 24 个 FILTER 表达式。
	if strings.Count(sql, "FILTER (WHERE") != 24 {
		t.Fatalf("FILTER 表达式数量 = %d, want 24", strings.Count(sql, "FILTER (WHERE"))
	}
	// 4 个 CTE 的 user_id 集合参数必须是 []int64。
	idArgs := 0
	for _, arg := range args {
		if list, ok := arg.([]int64); ok {
			idArgs++
			if len(list) != len(ids) {
				t.Fatalf("user_id 参数长度 = %d, want %d", len(list), len(ids))
			}
		}
	}
	if idArgs != 4 {
		t.Fatalf("user_id IN 参数个数 = %d, want 4", idArgs)
	}
}

// TestBuildRankingBasicStatsSQL 轻量聚合 SQL：生涯 AC + 本周 AC + 最近提交，成员过滤下推。
func TestBuildRankingBasicStatsSQL(t *testing.T) {
	loc := mustFixedShanghai(t)
	now := time.Date(2026, 12, 2, 15, 4, 5, 0, loc)
	ids := []int64{7, 8}
	sql, args := buildRankingBasicStatsSQL(now, ids)
	if got, want := strings.Count(sql, "?"), len(args); got != want {
		t.Fatalf("占位符 %d 个，参数 %d 个，不匹配", got, want)
	}
	for _, fragment := range []string{
		"FROM user_solved_problems WHERE user_id IN ?",
		"WHERE platform = 'LeetCode' AND user_id IN ?",
		"FROM submit_logs WHERE user_id IN ? AND verdict = 'AC' AND time >= ? AND time < ?",
		"FROM submit_logs WHERE user_id IN ? GROUP BY user_id",
		"GREATEST(COALESCE(l.total_ac, 0), COALESCE(v.lc_ac, 0))",
		"AS week_ac",
		"MAX(time) AS last_submit_time",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("SQL 缺少 %q", fragment)
		}
	}
	if strings.Contains(sql, "FROM users") {
		t.Fatal("轻量聚合 SQL 不应 JOIN users")
	}
	if len(args) != 6 {
		t.Fatalf("参数数量 = %d, want 6", len(args))
	}
}

// TestBuildClassDailySQL 每日 AC/活跃 SQL：按上海自然日聚合，成员过滤下推，活跃人数用 UNION 去重。
func TestBuildClassDailySQL(t *testing.T) {
	loc := mustFixedShanghai(t)
	now := time.Date(2026, 12, 2, 15, 4, 5, 0, loc)
	start, end := rankingClassDailyRange(now)
	if got := end.Sub(start); got != 365*24*time.Hour {
		t.Fatalf("每日序列范围 = %v, want 365 天", got)
	}
	ids := []int64{7, 8}

	acSQL, acArgs := buildClassDailyAcSQL(ids, start, end)
	if strings.Count(acSQL, "?") != len(acArgs) {
		t.Fatalf("每日 AC 占位符/参数不匹配")
	}
	for _, fragment := range []string{
		"WHERE user_id IN ? AND verdict = 'AC' AND time >= ? AND time < ?",
		"AT TIME ZONE 'Asia/Shanghai'",
		"COUNT(DISTINCT (user_id, platform, problem_key))",
	} {
		if !strings.Contains(acSQL, fragment) {
			t.Fatalf("每日 AC SQL 缺少 %q", fragment)
		}
	}

	activeSQL, activeArgs := buildClassDailyActiveSQL(ids, start, end)
	if strings.Count(activeSQL, "?") != len(activeArgs) {
		t.Fatalf("每日活跃占位符/参数不匹配")
	}
	for _, fragment := range []string{
		"FROM submit_logs WHERE user_id IN ?",
		"FROM user_platform_daily_stats",
		"UNION",
		"submits > 0",
		"COUNT(DISTINCT user_id)",
	} {
		if !strings.Contains(activeSQL, fragment) {
			t.Fatalf("每日活跃 SQL 缺少 %q", fragment)
		}
	}
}

// TestRankingPeriodFromRow SQL 行 -> 周期结构映射正确。
func TestRankingPeriodFromRow(t *testing.T) {
	row := rankingUserRow{
		UserID: 7, AcCount: 12, SubmitCount: 30, LastSubmitTime: 1700000000,
		SubmitToday: 1, SubmitThisWeek: 5, SubmitLastWeek: 2,
		SubmitThisMonth: 9, SubmitLastMonth: 4, SubmitThisYear: 20, SubmitLastYear: 3,
		AcToday: 1, AcThisWeek: 3, AcLastWeek: 1,
		AcThisMonth: 5, AcLastMonth: 2, AcThisYear: 10, AcLastYear: 1,
	}
	period := rankingPeriodFromRow(row)
	if period.Ac.Total != 12 || period.Submit.Total != 30 {
		t.Fatalf("period total = ac %d / submit %d", period.Ac.Total, period.Submit.Total)
	}
	if period.Ac.ThisWeek != 3 || period.Submit.ThisMonth != 9 {
		t.Fatalf("period window mapping = ac.thisWeek %d / submit.thisMonth %d",
			period.Ac.ThisWeek, period.Submit.ThisMonth)
	}
}

// ---------------------------------------------------------------- 榜单聚合口径

// TestAggregateClassRankingRows 班级榜口径：合计 = 成员生涯 AC 之和；人均向下取整；
// 本周 AC 求和；零成员班级保留；默认人均降序。
func TestAggregateClassRankingRows(t *testing.T) {
	classes := []contracts.ClassBrief{
		{ClassID: 1, Type: "admin", Name: "一班", Status: "active"},
		{ClassID: 2, Type: "elective", Name: "选班A", Status: "active"},
		{ClassID: 3, Type: "admin", Name: "空班", Status: "active"},
	}
	users := []contracts.OrgUser{
		{UserID: 11, ClassID: 1},
		{UserID: 12, ClassID: 1},
		{UserID: 13, ClassID: 1},
		{UserID: 21, ElectiveClassID: 2},
	}
	admin, elective := groupUsersByClass(users)
	stats := map[int64]rankingBasicStat{
		11: {TotalAC: 10, WeekAC: 2},
		12: {TotalAC: 3, WeekAC: 1},
		13: {TotalAC: 0, WeekAC: 0},
		21: {TotalAC: 30, WeekAC: 5},
	}
	rows := aggregateClassRankingRows(classes, admin, elective, stats, rankingSortLife)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}

	byID := make(map[int64]RankingRow, len(rows))
	for _, row := range rows {
		byID[row.ClassID] = row
	}
	one := byID[1]
	if one.Members != 3 || one.TotalAC != 13 || one.WeekAC != 3 || one.AvgAC != 4 {
		t.Fatalf("一班聚合 = %+v, want members=3 total=13 week=3 avg=4", one)
	}
	if one.Name != "一班" || one.ClassName != "一班" || one.ClassType != "admin" || one.ID != 1 {
		t.Fatalf("一班行字段 = %+v", one)
	}
	electiveRow := byID[2]
	if electiveRow.Members != 1 || electiveRow.TotalAC != 30 || electiveRow.AvgAC != 30 {
		t.Fatalf("选班A聚合 = %+v", electiveRow)
	}
	empty := byID[3]
	if empty.Members != 0 || empty.TotalAC != 0 || empty.AvgAC != 0 {
		t.Fatalf("空班聚合 = %+v（零成员班级也应保留）", empty)
	}
	// 默认人均 AC 降序：选班A(30) > 一班(4) > 空班(0)。
	if rows[0].ClassID != 2 || rows[1].ClassID != 1 || rows[2].ClassID != 3 {
		t.Fatalf("排序 = %d,%d,%d, want 2,1,3", rows[0].ClassID, rows[1].ClassID, rows[2].ClassID)
	}
}

// TestAggregateTeamRankingRows 团队榜口径：合计 = 成员生涯 AC 之和，本周 AC 求和，人均降序。
func TestAggregateTeamRankingRows(t *testing.T) {
	teams := []contracts.TeamBrief{
		{TeamID: 1, Name: "红队", Status: "active"},
		{TeamID: 2, Name: "蓝队", Status: "active"},
		{TeamID: 3, Name: "空队", Status: "active"},
	}
	users := []contracts.OrgUser{
		{UserID: 101, TeamID: 1},
		{UserID: 102, TeamID: 1},
		{UserID: 201, TeamID: 2},
	}
	members := map[int64][]contracts.OrgUser{}
	for _, user := range users {
		members[user.TeamID] = append(members[user.TeamID], user)
	}
	stats := map[int64]rankingBasicStat{
		101: {TotalAC: 5, WeekAC: 1},
		102: {TotalAC: 5, WeekAC: 1},
		201: {TotalAC: 4, WeekAC: 4},
	}
	rows := aggregateTeamRankingRows(teams, members, stats, rankingSortLife)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	byID := make(map[int64]RankingRow, len(rows))
	for _, row := range rows {
		byID[row.TeamID] = row
	}
	if got := byID[1]; got.Members != 2 || got.TotalAC != 10 || got.WeekAC != 2 || got.AvgAC != 5 || got.Name != "红队" || got.TeamName != "红队" {
		t.Fatalf("红队聚合 = %+v", got)
	}
	if got := byID[2]; got.Members != 1 || got.TotalAC != 4 || got.AvgAC != 4 {
		t.Fatalf("蓝队聚合 = %+v", got)
	}
	if got := byID[3]; got.Members != 0 || got.TotalAC != 0 {
		t.Fatalf("空队聚合 = %+v（无成员团队也应保留）", got)
	}
	// 人均降序：红队(5) > 蓝队(4) > 空队(0)。
	if rows[0].TeamID != 1 || rows[1].TeamID != 2 || rows[2].TeamID != 3 {
		t.Fatalf("排序 = %d,%d,%d", rows[0].TeamID, rows[1].TeamID, rows[2].TeamID)
	}
}

// TestBuildClassMemberRows 班内榜：按生涯 AC 降序、userID 升序；零贡献成员保留；rank 连续。
func TestBuildClassMemberRows(t *testing.T) {
	members := []contracts.OrgUser{
		{UserID: 1, Username: "a", Name: "甲"},
		{UserID: 2, Username: "b", Name: "乙"},
		{UserID: 3, Username: "c", Name: "丙"},
	}
	stats := map[int64]rankingBasicStat{
		1: {TotalAC: 8, WeekAC: 2, LastSubmitTime: 100},
		2: {TotalAC: 8, WeekAC: 1, LastSubmitTime: 200},
		3: {TotalAC: 0, WeekAC: 0},
	}
	rows, total, week := buildClassMemberRows(members, stats)
	if total != 16 || week != 3 {
		t.Fatalf("合计 = %d / 本周 = %d, want 16/3", total, week)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d", len(rows))
	}
	// 同分按 userID 升序：1,2,3；三人 rank 依次 1/2/3。
	for i, row := range rows {
		if row.Rank != int64(i+1) {
			t.Fatalf("rank[%d] = %d, want %d", i, row.Rank, i+1)
		}
	}
	if rows[0].UserID != 1 || rows[1].UserID != 2 || rows[2].UserID != 3 {
		t.Fatalf("排序 = %d,%d,%d", rows[0].UserID, rows[1].UserID, rows[2].UserID)
	}
	if rows[0].LastSubmitTime != 100 || rows[1].LastSubmitTime != 200 || rows[2].LastSubmitTime != 0 {
		t.Fatalf("lastSubmitTime 映射错误: %+v", rows)
	}
}

// TestAggregateClassTeamRows 本班团队行：成员/合计/人均/本周/队长名，按合计 AC 降序。
func TestAggregateClassTeamRows(t *testing.T) {
	teams := []contracts.TeamBrief{
		{TeamID: 1, Name: "一队", LeaderID: 10, Status: "active"},
		{TeamID: 2, Name: "二队", LeaderID: 20, Status: "active"},
	}
	usersByTeam := map[int64][]contracts.OrgUser{
		1: {{UserID: 11}, {UserID: 12}},
		2: {{UserID: 21}},
	}
	leaderNames := map[int64]string{10: "队长甲", 20: "队长乙"}
	stats := map[int64]rankingBasicStat{
		11: {TotalAC: 6, WeekAC: 2},
		12: {TotalAC: 2, WeekAC: 1},
		21: {TotalAC: 3, WeekAC: 0},
	}
	rows := aggregateClassTeamRows(teams, usersByTeam, leaderNames, stats)
	if len(rows) != 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	if rows[0].TeamID != 1 || rows[0].TeamName != "一队" || rows[0].LeaderName != "队长甲" ||
		rows[0].Members != 2 || rows[0].TotalAC != 8 || rows[0].WeekAC != 3 || rows[0].AvgAC != 4 {
		t.Fatalf("一队 = %+v", rows[0])
	}
	if rows[1].TeamID != 2 || rows[1].TotalAC != 3 || rows[1].AvgAC != 3 {
		t.Fatalf("二队 = %+v", rows[1])
	}
}

// ---------------------------------------------------------------- 过滤口径

// TestRankingEligibility 统一过滤：教师/测试号/非 active 不参与排行，管理员参与。
func TestRankingEligibility(t *testing.T) {
	tests := []struct {
		name string
		user contracts.OrgUser
		want bool
	}{
		{name: "学生", user: contracts.OrgUser{UserID: 1, RoleID: 0, Status: "active"}, want: true},
		{name: "助教", user: contracts.OrgUser{UserID: 2, RoleID: 1, Status: "active"}, want: true},
		{name: "管理员参与", user: contracts.OrgUser{UserID: 3, RoleID: 2, Status: "active"}, want: true},
		{name: "教师排除", user: contracts.OrgUser{UserID: 4, RoleID: 3, Status: "active"}, want: false},
		{name: "测试号排除", user: contracts.OrgUser{UserID: 5, RoleID: 0, Status: "active", IsTest: true}, want: false},
		{name: "离校排除", user: contracts.OrgUser{UserID: 6, RoleID: 0, Status: "left"}, want: false},
		{name: "禁用排除", user: contracts.OrgUser{UserID: 7, RoleID: 0, Status: "disabled"}, want: false},
	}
	for _, tt := range tests {
		if got := isRankingEligibleUser(tt.user); got != tt.want {
			t.Fatalf("%s: isRankingEligibleUser = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestFilterUsersByClassAndTeam 班级内/团队内成员过滤（行政班看 ClassID、选班班看 ElectiveClassID）。
func TestFilterUsersByClassAndTeam(t *testing.T) {
	users := []contracts.OrgUser{
		{UserID: 1, ClassID: 1, ElectiveClassID: 9, TeamID: 100},
		{UserID: 2, ClassID: 2, ElectiveClassID: 9, TeamID: 100},
		{UserID: 3, ClassID: 1, ElectiveClassID: 8, TeamID: 200},
	}
	admin := filterUsersByClass(users, 1, "admin")
	if len(admin) != 2 || admin[0].UserID != 1 || admin[1].UserID != 3 {
		t.Fatalf("行政班过滤 = %+v", admin)
	}
	elective := filterUsersByClass(users, 9, "elective")
	if len(elective) != 2 || elective[0].UserID != 1 || elective[1].UserID != 2 {
		t.Fatalf("选班班过滤 = %+v", elective)
	}
	team := filterUsersByTeam(users, 100)
	if len(team) != 2 || team[0].UserID != 1 || team[1].UserID != 2 {
		t.Fatalf("团队过滤 = %+v", team)
	}
}

// TestLoadRankingSnapshotFilters 契约实现退化（返回教师/测试号/离校）时 core_data 侧必须兜底过滤。
func TestLoadRankingSnapshotFilters(t *testing.T) {
	bridge := newFakeRankingBridge()
	bridge.addUser(contracts.OrgUser{UserID: 1, RoleID: 0, Status: "active"})
	bridge.addUser(contracts.OrgUser{UserID: 2, RoleID: 3, Status: "active"})
	bridge.addUser(contracts.OrgUser{UserID: 3, RoleID: 0, Status: "active", IsTest: true})
	bridge.addUser(contracts.OrgUser{UserID: 4, RoleID: 0, Status: "left"})
	service := newTestRankingService(bridge)
	snapshot, err := service.loadRankingSnapshot(context.Background())
	if err != nil {
		t.Fatalf("loadRankingSnapshot err = %v", err)
	}
	if len(snapshot.Users) != 1 || snapshot.Users[0].UserID != 1 {
		t.Fatalf("过滤后用户 = %+v, want only user 1", snapshot.Users)
	}
}

// ---------------------------------------------------------------- 榜单 scope / 404

// TestBuildUserRankingScope 用户榜范围：班级内只含该班成员；团队内只含该队成员；不存在 404。
func TestBuildUserRankingScope(t *testing.T) {
	bridge := newFakeRankingBridge()
	bridge.addClass(contracts.ClassBrief{ClassID: 1, Type: "admin", Name: "一班", Status: "active"})
	bridge.addTeam(contracts.TeamBrief{TeamID: 100, Name: "红队", LeaderID: 11, Status: "active"})
	bridge.addUser(contracts.OrgUser{UserID: 11, Username: "u11", Name: "甲", RoleID: 0, Status: "active", ClassID: 1, TeamID: 100})
	bridge.addUser(contracts.OrgUser{UserID: 12, Username: "u12", Name: "乙", RoleID: 0, Status: "active", ClassID: 1, TeamID: 100})
	bridge.addUser(contracts.OrgUser{UserID: 13, Username: "u13", Name: "丙", RoleID: 0, Status: "active", ClassID: 2})
	service := newTestRankingService(bridge)

	snapshot, err := service.loadRankingSnapshot(context.Background())
	if err != nil {
		t.Fatalf("snapshot err = %v", err)
	}
	rows, err := service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{ClassID: 1})
	if err != nil {
		t.Fatalf("班级内用户榜 err = %v", err)
	}
	if len(rows) != 2 || rows[0].UserID != 11 || rows[1].UserID != 12 {
		t.Fatalf("班级内用户榜 = %+v", rows)
	}
	rows, err = service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{TeamID: 100})
	if err != nil {
		t.Fatalf("团队内用户榜 err = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("团队内用户榜 = %+v", rows)
	}
	if _, err := service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{ClassID: 999}); kerrors.Code(err) != 404 {
		t.Fatalf("不存在班级 err=%v, want 404", err)
	}
	if _, err := service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{TeamID: 999}); kerrors.Code(err) != 404 {
		t.Fatalf("不存在团队 err=%v, want 404", err)
	}
}

// TestBuildUserRankingOrgFields 用户行带展示用组织字段（R17：姓名+班级+团队，不含学号）：
// 行政班/选班班/团队名称由快照一次性映射填充；无组织归属的用户字段为空；教师行仍被过滤。
func TestBuildUserRankingOrgFields(t *testing.T) {
	bridge := newFakeRankingBridge()
	bridge.addClass(contracts.ClassBrief{ClassID: 1, Type: "admin", Name: "软件工程231班", Status: "active"})
	bridge.addClass(contracts.ClassBrief{ClassID: 2, Type: "elective", Name: "算法竞赛1班", Status: "active"})
	bridge.addTeam(contracts.TeamBrief{TeamID: 100, Name: "红队", LeaderID: 11, Status: "active"})
	bridge.addUser(contracts.OrgUser{
		UserID: 11, Username: "u11", Name: "甲", RoleID: 0, Status: "active",
		ClassID: 1, ElectiveClassID: 2, TeamID: 100, StudentID7: "0256853", StudentID10: "2202506853",
	})
	bridge.addUser(contracts.OrgUser{UserID: 12, Username: "u12", Name: "乙", RoleID: 0, Status: "active"})
	bridge.addUser(contracts.OrgUser{UserID: 13, Username: "teacher", Name: "教师", RoleID: 3, Status: "active", ClassID: 1})
	service := newTestRankingService(bridge)
	snapshot, err := service.loadRankingSnapshot(context.Background())
	if err != nil {
		t.Fatalf("snapshot err = %v", err)
	}
	rows, err := service.buildUserRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("buildUserRanking err = %v", err)
	}
	if len(rows) != 2 || rows[0].UserID != 11 || rows[1].UserID != 12 {
		t.Fatalf("用户榜 = %+v, want [11,12]（教师被过滤）", rows)
	}
	first := rows[0]
	if first.ClassID != 1 || first.ClassName != "软件工程231班" {
		t.Fatalf("行政班字段 = (%d,%q)", first.ClassID, first.ClassName)
	}
	if first.ElectiveClassID != 2 || first.ElectiveClassName != "算法竞赛1班" {
		t.Fatalf("选班班字段 = (%d,%q)", first.ElectiveClassID, first.ElectiveClassName)
	}
	if first.TeamID != 100 || first.TeamName != "红队" {
		t.Fatalf("团队字段 = (%d,%q)", first.TeamID, first.TeamName)
	}
	// 隐私红线：ranking 行不得下发学号（R17）。
	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	for _, forbidden := range []string{"studentId", "0256853", "2202506853"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("ranking 行不应包含学号相关字段 %q: %s", forbidden, string(encoded))
		}
	}
	// 无班级/团队归属：ID 与名称均为空（JSON omitempty 不出现）。
	second := rows[1]
	if second.ClassID != 0 || second.ClassName != "" || second.ElectiveClassID != 0 ||
		second.ElectiveClassName != "" || second.TeamID != 0 || second.TeamName != "" {
		t.Fatalf("无组织用户字段应全空: %+v", second)
	}
}

// TestBuildClassRankingScope class 榜：默认只列 active 班级；classId 过滤不存在/已归档 404。
func TestBuildClassRankingScope(t *testing.T) {
	bridge := newFakeRankingBridge()
	bridge.addClass(contracts.ClassBrief{ClassID: 1, Type: "admin", Name: "一班", Status: "active"})
	bridge.addClass(contracts.ClassBrief{ClassID: 2, Type: "admin", Name: "旧班", Status: "archived"})
	bridge.addUser(contracts.OrgUser{UserID: 11, RoleID: 0, Status: "active", ClassID: 1})
	bridge.addUser(contracts.OrgUser{UserID: 12, RoleID: 0, Status: "active", ClassID: 2})
	service := newTestRankingService(bridge)
	snapshot, err := service.loadRankingSnapshot(context.Background())
	if err != nil {
		t.Fatalf("snapshot err = %v", err)
	}
	rows, err := service.buildClassRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("class 榜 err = %v", err)
	}
	if len(rows) != 1 || rows[0].ClassID != 1 {
		t.Fatalf("class 榜 = %+v, want only active class 1", rows)
	}
	rows, err = service.buildClassRanking(context.Background(), snapshot, rankingSortLife, rankingScope{ClassID: 1})
	if err != nil || len(rows) != 1 || rows[0].Members != 1 {
		t.Fatalf("classId=1 过滤 = %+v err=%v", rows, err)
	}
	if _, err := service.buildClassRanking(context.Background(), snapshot, rankingSortLife, rankingScope{ClassID: 2}); kerrors.Code(err) != 404 {
		t.Fatalf("已归档班级 err=%v, want 404", err)
	}
	if _, err := service.buildClassRanking(context.Background(), snapshot, rankingSortLife, rankingScope{ClassID: 999}); kerrors.Code(err) != 404 {
		t.Fatalf("不存在班级 err=%v, want 404", err)
	}
}

// TestBuildTeamRankingScope team 榜：读 active 团队；解散团队不出现在快照里（404）。
func TestBuildTeamRankingScope(t *testing.T) {
	bridge := newFakeRankingBridge()
	bridge.addTeam(contracts.TeamBrief{TeamID: 100, Name: "红队", LeaderID: 11, Status: "active"})
	bridge.addTeam(contracts.TeamBrief{TeamID: 200, Name: "解散队", LeaderID: 12, Status: "disbanded"})
	bridge.addUser(contracts.OrgUser{UserID: 11, RoleID: 0, Status: "active", TeamID: 100})
	service := newTestRankingService(bridge)
	snapshot, err := service.loadRankingSnapshot(context.Background())
	if err != nil {
		t.Fatalf("snapshot err = %v", err)
	}
	rows, err := service.buildTeamRanking(context.Background(), snapshot, rankingSortLife, rankingScope{})
	if err != nil {
		t.Fatalf("team 榜 err = %v", err)
	}
	if len(rows) != 1 || rows[0].TeamID != 100 || rows[0].Members != 1 {
		t.Fatalf("team 榜 = %+v, want only active team 100", rows)
	}
	if _, err := service.buildTeamRanking(context.Background(), snapshot, rankingSortLife, rankingScope{TeamID: 200}); kerrors.Code(err) != 404 {
		t.Fatalf("已解散团队 err=%v, want 404", err)
	}
	if _, err := service.buildTeamRanking(context.Background(), snapshot, rankingSortLife, rankingScope{TeamID: 999}); kerrors.Code(err) != 404 {
		t.Fatalf("不存在团队 err=%v, want 404", err)
	}
}

// ---------------------------------------------------------------- 内存分页

// TestPaginateRankingRows 内存分页：total 恒为全量；越界返回空数组（不是 null）。
func TestPaginateRankingRows(t *testing.T) {
	rows := []RankingRow{{ID: 1}, {ID: 2}, {ID: 3}}
	page, total := paginateRankingRows(rows, 1, 2)
	if total != 3 || len(page) != 2 || page[0].ID != 1 || page[1].ID != 2 {
		t.Fatalf("第一页 = %+v total=%d", page, total)
	}
	page, total = paginateRankingRows(rows, 2, 2)
	if total != 3 || len(page) != 1 || page[0].ID != 3 {
		t.Fatalf("第二页 = %+v total=%d", page, total)
	}
	page, total = paginateRankingRows(rows, 9, 2)
	if total != 3 || page == nil || len(page) != 0 {
		t.Fatalf("越界页 = %+v total=%d", page, total)
	}
	page, total = paginateRankingRows(nil, 1, 10)
	if total != 0 || page == nil || len(page) != 0 {
		t.Fatalf("空榜 = %+v total=%d", page, total)
	}
}

// ---------------------------------------------------------------- 班级详情 / 班级团队

// TestClassDetailEmptyClass 空班详情：汇总全 0、成员空数组、每日序列 365 天零填充。
func TestClassDetailEmptyClass(t *testing.T) {
	bridge := newFakeRankingBridge()
	bridge.addClass(contracts.ClassBrief{ClassID: 1, Type: "admin", Name: "空班", Status: "active"})
	service := newTestRankingService(bridge)
	detail, err := service.buildClassDetail(context.Background(), 1)
	if err != nil {
		t.Fatalf("buildClassDetail err = %v", err)
	}
	if detail.Summary.ClassID != 1 || detail.Summary.ClassName != "空班" {
		t.Fatalf("summary = %+v", detail.Summary)
	}
	if detail.Summary.Members != 0 || detail.Summary.TotalAC != 0 || detail.Summary.AvgAC != 0 || detail.Summary.WeekAC != 0 {
		t.Fatalf("空班汇总 = %+v", detail.Summary)
	}
	if detail.Members == nil || len(detail.Members) != 0 {
		t.Fatalf("空班成员 = %+v, want []", detail.Members)
	}
	if len(detail.DailyAc) != rankingClassDetailDays || len(detail.DailyActive) != rankingClassDetailDays {
		t.Fatalf("每日序列长度 = %d/%d, want 365", len(detail.DailyAc), len(detail.DailyActive))
	}
	last := detail.DailyAc[len(detail.DailyAc)-1]
	first := detail.DailyAc[0]
	today := rankingNow().Format("2006-01-02")
	if last.Date != today {
		t.Fatalf("序列最后一天 = %s, want %s", last.Date, today)
	}
	expectedFirst := rankingNow().AddDate(0, 0, -(rankingClassDetailDays - 1)).Format("2006-01-02")
	if first.Date != expectedFirst {
		t.Fatalf("序列第一天 = %s, want %s", first.Date, expectedFirst)
	}
	for _, point := range detail.DailyAc {
		if point.Count != 0 {
			t.Fatalf("空班每日 AC 应为 0: %+v", point)
		}
	}
}

// TestClassDetailFiltersMembers 班级详情成员过滤教师/测试号/离校；成员数=过滤后人数。
func TestClassDetailFiltersMembers(t *testing.T) {
	bridge := newFakeRankingBridge()
	bridge.addClass(contracts.ClassBrief{ClassID: 1, Type: "admin", Name: "一班", Status: "active"})
	bridge.addUser(contracts.OrgUser{UserID: 11, Username: "u11", Name: "甲", RoleID: 0, Status: "active", ClassID: 1})
	bridge.addUser(contracts.OrgUser{UserID: 12, Username: "u12", Name: "乙", RoleID: 0, Status: "active", ClassID: 1, IsTest: true})
	bridge.addUser(contracts.OrgUser{UserID: 13, Username: "u13", Name: "丙", RoleID: 3, Status: "active", ClassID: 1})
	bridge.addUser(contracts.OrgUser{UserID: 14, Username: "u14", Name: "丁", RoleID: 0, Status: "left", ClassID: 1})
	service := newTestRankingService(bridge)
	detail, err := service.buildClassDetail(context.Background(), 1)
	if err != nil {
		t.Fatalf("buildClassDetail err = %v", err)
	}
	if detail.Summary.Members != 1 || len(detail.Members) != 1 || detail.Members[0].UserID != 11 {
		t.Fatalf("成员过滤 = %+v / summary=%+v", detail.Members, detail.Summary)
	}
}

// TestClassDetailNotFound 班级不存在：返回 404 语义。
func TestClassDetailNotFound(t *testing.T) {
	service := newTestRankingService(newFakeRankingBridge())
	if _, err := service.buildClassDetail(context.Background(), 999); kerrors.Code(err) != 404 {
		t.Fatalf("buildClassDetail err=%v, want 404", err)
	}
	if _, err := service.ClassDetail(context.Background(), 0); kerrors.Code(err) != 400 {
		t.Fatalf("classId=0 err=%v, want 400", err)
	}
}

// TestClassTeams 本班团队：只返回队长属于该班的 active 团队，并补队长名与成员统计。
func TestClassTeams(t *testing.T) {
	bridge := newFakeRankingBridge()
	bridge.addClass(contracts.ClassBrief{ClassID: 1, Type: "admin", Name: "一班", Status: "active"})
	bridge.addClass(contracts.ClassBrief{ClassID: 2, Type: "admin", Name: "二班", Status: "active"})
	bridge.addTeam(contracts.TeamBrief{TeamID: 100, Name: "红队", LeaderID: 11, Status: "active"})
	bridge.addTeam(contracts.TeamBrief{TeamID: 200, Name: "外班队", LeaderID: 21, Status: "active"})
	bridge.addUser(contracts.OrgUser{UserID: 11, Username: "u11", Name: "队长甲", RoleID: 0, Status: "active", ClassID: 1, TeamID: 100})
	bridge.addUser(contracts.OrgUser{UserID: 12, Username: "u12", Name: "队员乙", RoleID: 0, Status: "active", ClassID: 2, TeamID: 100})
	bridge.addUser(contracts.OrgUser{UserID: 21, Username: "u21", Name: "外班队长", RoleID: 0, Status: "active", ClassID: 2, TeamID: 200})
	service := newTestRankingService(bridge)
	result, err := service.buildClassTeams(context.Background(), 1)
	if err != nil {
		t.Fatalf("buildClassTeams err = %v", err)
	}
	if result.ClassID != 1 || result.ClassName != "一班" || result.ClassType != "admin" {
		t.Fatalf("class teams data = %+v", result)
	}
	if len(result.Teams) != 1 {
		t.Fatalf("团队列表 = %+v, want only team 100", result.Teams)
	}
	team := result.Teams[0]
	if team.TeamID != 100 || team.TeamName != "红队" || team.LeaderName != "队长甲" || team.Members != 2 {
		t.Fatalf("团队行 = %+v", team)
	}
	if _, err := service.buildClassTeams(context.Background(), 999); kerrors.Code(err) != 404 {
		t.Fatalf("不存在班级 err=%v, want 404", err)
	}
}
