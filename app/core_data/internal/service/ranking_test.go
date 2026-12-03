package service

import (
	"strings"
	"testing"
	"time"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// TestNormalizeRankingMode 排名模式只接受 user/team，缺省 user，其它 400。
func TestNormalizeRankingMode(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: rankingModeUser},
		{in: "user", want: rankingModeUser},
		{in: " USER ", want: rankingModeUser},
		{in: "team", want: rankingModeTeam},
		{in: "Team", want: rankingModeTeam},
		{in: "group", wantErr: true},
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

// TestRankingCacheKey 缓存 key 必须区分模式与分页。
func TestRankingCacheKey(t *testing.T) {
	if got := rankingCacheKey("user", 1, 10); got != "statistic:ranking:v1:user:1:10" {
		t.Fatalf("rankingCacheKey = %q", got)
	}
	a := rankingCacheKey("user", 1, 10)
	b := rankingCacheKey("team", 1, 10)
	c := rankingCacheKey("user", 2, 10)
	if a == b || a == c {
		t.Fatal("不同模式/分页必须使用不同缓存 key")
	}
}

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
	// 2026-12-02 周三 15:04:05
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

// TestBuildRankingUserSQL 用户排行 SQL：占位符与参数数量一致、固定稳定排序。
func TestBuildRankingUserSQL(t *testing.T) {
	loc := mustFixedShanghai(t)
	now := time.Date(2026, 12, 2, 15, 4, 5, 0, loc)
	sql, args := buildRankingUserSQL(now, 2, 10)
	if got, want := strings.Count(sql, "?"), len(args); got != want {
		t.Fatalf("占位符 %d 个，参数 %d 个，不匹配", got, want)
	}
	for _, fragment := range []string{
		"FROM submit_logs",
		"FROM user_solved_problems",
		"FROM user_platform_stats",
		"FROM user_platform_daily_stats",
		"GREATEST(COALESCE(lc_stats.total_ac, 0), COALESCE(solved.lc_ac, 0))",
		"ORDER BY ac_count DESC, u.id ASC",
		"LIMIT ? OFFSET ?",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("SQL 缺少 %q", fragment)
		}
	}
	// 参数尾部必须是 limit/offset（page=2,size=10 => 10/10）。
	if args[len(args)-2] != int64(10) || args[len(args)-1] != int64(10) {
		t.Fatalf("limit/offset args = %v/%v, want 10/10", args[len(args)-2], args[len(args)-1])
	}
	// 用户名过滤参数必须在 limit 之前。
	if args[len(args)-3] != rankingExcludedUsername {
		t.Fatalf("排除用户名参数 = %v", args[len(args)-3])
	}
	// submit_agg(1 submit_total + 7 submit + 7 ac) + lc_daily(7 submit) + solved(2) = 24 个 FILTER
	if strings.Count(sql, "FILTER (WHERE") != 24 {
		t.Fatalf("FILTER 表达式数量 = %d, want 24", strings.Count(sql, "FILTER (WHERE"))
	}
}

// TestBuildRankingTeamSQL 团队排行 SQL：稳定排序与参数数量。
func TestBuildRankingTeamSQL(t *testing.T) {
	loc := mustFixedShanghai(t)
	now := time.Date(2026, 12, 2, 15, 4, 5, 0, loc)
	sql, args := buildRankingTeamSQL(now, 1, 10)
	if got, want := strings.Count(sql, "?"), len(args); got != want {
		t.Fatalf("占位符 %d 个，参数 %d 个，不匹配", got, want)
	}
	for _, fragment := range []string{
		"FROM groups g",
		"FROM user_platform_stats",
		"GREATEST(COALESCE(lc_stats.total_ac, 0), COALESCE(solved.lc_ac, 0))",
		"JOIN member m ON m.group_id = g.id",
		"ORDER BY ac_count DESC, g.id ASC",
		"u.group_id <> 0",
		"g.deleted_at IS NULL",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("SQL 缺少 %q", fragment)
		}
	}
	if len(args) != 3 || args[0] != rankingExcludedUsername || args[1] != int64(10) || args[2] != int64(0) {
		t.Fatalf("args = %v, want [admin 10 0]", args)
	}
}

// TestRankingCountSQL 分页 total 查询参数校验。
func TestRankingCountSQL(t *testing.T) {
	sql, args := buildRankingUserCountSQL()
	if strings.Count(sql, "?") != len(args) || len(args) != 1 || args[0] != rankingExcludedUsername {
		t.Fatalf("user count sql/args mismatch: %q %v", sql, args)
	}
	sql, args = buildRankingTeamCountSQL()
	if strings.Count(sql, "?") != len(args) || len(args) != 1 || args[0] != rankingExcludedUsername {
		t.Fatalf("team count sql/args mismatch: %q %v", sql, args)
	}
}

// TestRankingRowConversion SQL 行 -> 接口行/周期结构映射正确。
func TestRankingRowConversion(t *testing.T) {
	rows := []rankingUserRow{{
		UserID: 7, Username: "alice", Name: "Alice", Avatar: "a.png", GroupID: 3,
		AcCount: 12, SubmitCount: 30, LastSubmitTime: 1700000000,
		SubmitToday: 1, SubmitThisWeek: 5, SubmitLastWeek: 2,
		SubmitThisMonth: 9, SubmitLastMonth: 4, SubmitThisYear: 20, SubmitLastYear: 3,
		AcToday: 1, AcThisWeek: 3, AcLastWeek: 1,
		AcThisMonth: 5, AcLastMonth: 2, AcThisYear: 10, AcLastYear: 1,
	}}
	items := userRowsToRankingRows(rows)
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	item := items[0]
	if item.ID != 7 || item.UserID != 7 || item.Username != "alice" || item.Members != 1 {
		t.Fatalf("user row mapping = %+v", item)
	}
	if item.Period == nil {
		t.Fatal("user 模式必须返回 period（训练状态徽章依赖）")
	}
	if item.Period.Ac.Total != 12 || item.Period.Submit.Total != 30 {
		t.Fatalf("period total = ac %d / submit %d", item.Period.Ac.Total, item.Period.Submit.Total)
	}
	if item.Period.Ac.ThisWeek != 3 || item.Period.Submit.ThisMonth != 9 {
		t.Fatalf("period window mapping = ac.thisWeek %d / submit.thisMonth %d",
			item.Period.Ac.ThisWeek, item.Period.Submit.ThisMonth)
	}

	teams := teamRowsToRankingRows([]rankingTeamRow{{
		GroupID: 3, Name: "Team A", Avatar: "t.png", Describe: "d",
		Members: 4, AcCount: 20, SubmitCount: 50, LastSubmitTime: 1700000001,
	}})
	if len(teams) != 1 || teams[0].ID != 3 || teams[0].Members != 4 ||
		teams[0].GroupName != "Team A" || teams[0].Name != "Team A" {
		t.Fatalf("team row mapping = %+v", teams)
	}
	if teams[0].Period != nil {
		t.Fatal("team 模式不需要 period")
	}
}
