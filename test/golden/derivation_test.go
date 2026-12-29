package golden_test

// 独立复核（t5）：golden 期望值之间的代数关系。
//
// 这组断言不需要 PostgreSQL：它只读 testdata/ 里手算出来的期望 JSON，
// 检查各页面在同一份事实上的数值必须互相一致、以及旧字段真的消失了。
// 它挡不住「算错但自洽」的单点错误，但能挡住手算/搬运时的抄写错，
// 也是 golden 期望「不是 -update 自签」的旁证（数值必须能被这里的关系式重现）。
//
// 推导见 testdata/NOTES.md；口径依据 《统计怎么算》 与 ADR-029。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type goldenStatistics struct {
	SolvedProblems int    `json:"solved_problems"`
	ACSubmits      int    `json:"ac_submits"`
	Submits        int    `json:"submits"`
	ActiveDays     int    `json:"active_days"`
	Period         string `json:"period"`
}

type goldenPlatform struct {
	Platform               string  `json:"platform"`
	Bound                  bool    `json:"bound"`
	Solved                 *int    `json:"solved"`
	ACSubmits              *int    `json:"ac_submits"`
	Submits                *int    `json:"submits"`
	ObservedAt             *string `json:"observed_at"`
	PreviousObservedAt     *string `json:"previous_observed_at"`
	PreviousSolved         *int    `json:"previous_solved"`
	Delta24H               *int    `json:"delta_24h"`
	SubmitHistoryAvailable bool    `json:"submit_history_available"`
	DailyACAvailable       bool    `json:"daily_ac_available"`
}

type goldenHeatmap struct {
	Days []struct {
		Date    string `json:"date"`
		Submits int    `json:"submits"`
		AC      *int   `json:"ac"`
	} `json:"days"`
	Totals struct {
		Submits int  `json:"submits"`
		AC      *int `json:"ac"`
	} `json:"totals"`
}

type goldenRankRow struct {
	UserID       string  `json:"user_id"`
	Username     string  `json:"username"`
	Name         string  `json:"name"`
	Role         string  `json:"role"`
	ClassID      *string `json:"class_id"`
	ClassName    *string `json:"class_name"`
	TeamID       *string `json:"team_id"`
	TeamName     *string `json:"team_name"`
	Score        int     `json:"score"`
	WeekScore    *int    `json:"week_score"`
	LastSubmitAt *string `json:"last_submit_at"`
	Rank         int     `json:"rank"`
}

type goldenRankPage struct {
	Items  []goldenRankRow `json:"items"`
	MyRank *goldenRankRow  `json:"my_rank"`
}

type goldenClass struct {
	MemberCount int                 `json:"member_count"`
	TotalAC     int                 `json:"total_ac"`
	WeekAC      int                 `json:"week_ac"`
	AvgAC       float64             `json:"avg_ac"`
	Members     []goldenClassMember `json:"members"`
	Teams       []struct {
		TeamID  string  `json:"team_id"`
		Members int     `json:"members"`
		TotalAC int     `json:"total_ac"`
		WeekAC  int     `json:"week_ac"`
		AvgAC   float64 `json:"avg_ac"`
	} `json:"teams"`
}

type goldenClassMember struct {
	UserID  string `json:"user_id"`
	TotalAC int    `json:"total_ac"`
	WeekAC  int    `json:"week_ac"`
}

type goldenTeam struct {
	TeamID  string  `json:"team_id"`
	Members int     `json:"members"`
	TotalAC int     `json:"total_ac"`
	WeekAC  int     `json:"week_ac"`
	AvgAC   float64 `json:"avg_ac"`
}

func readGolden[T any](t *testing.T, name string) T {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode golden %s: %v", name, err)
	}
	return out
}

// readGoldenRaw keeps the decoded document so retired-key checks can look at the
// actual member set (typed decoding would silently drop them).
func readGoldenRaw(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode golden %s: %v", name, err)
	}
	return out
}

// assertSortedOrEqual pins the read-model ordering: CAREER ranks by 已解决题数,
// WEEK ranks by the week score; ties break by user_id ASC (《统计怎么算》 / ADR-012).
func assertSortedOrEqual(t *testing.T, rows []goldenRankRow, label string, byWeek bool) {
	t.Helper()
	key := func(row goldenRankRow) int {
		if !byWeek {
			return row.Score
		}
		if row.WeekScore == nil {
			return 0
		}
		return *row.WeekScore
	}
	for i := 1; i < len(rows); i++ {
		prev, cur := rows[i-1], rows[i]
		if key(prev) < key(cur) {
			t.Fatalf("%s 第 %d 行 %d 小于上一行 %d：榜单必须降序", label, i+1, key(cur), key(prev))
		}
		if key(prev) == key(cur) && prev.UserID > cur.UserID {
			t.Fatalf("%s 并列时 user_id 必须升序：%s 在 %s 之前", label, prev.UserID, cur.UserID)
		}
		if cur.Rank != i+1 {
			t.Fatalf("%s 第 %d 行 rank=%d，want %d", label, i+1, cur.Rank, i+1)
		}
	}
}

// TestGoldenRetiredStatisticsKeysAreGone 是「旧字段消失」在 golden 侧的兜底：
// 契约测试校验 schema，这里校验期望文件也没留旧字段（否则 -update 会把它们带回来）。
func TestGoldenRetiredStatisticsKeysAreGone(t *testing.T) {
	retired := []string{"career_ac", "period_ac", "period_submits", "period_ac_rate"}
	for _, name := range []string{
		"statistics_career.json", "statistics_today.json", "statistics_week.json",
		"statistics_month.json", "statistics_year.json",
	} {
		doc := readGoldenRaw(t, name)
		for _, key := range retired {
			if _, ok := doc[key]; ok {
				t.Fatalf("%s still contains the retired key %q（ADR-029 已删除该字段）", name, key)
			}
		}
		for _, key := range []string{"solved_problems", "ac_submits", "submits"} {
			if _, ok := doc[key]; !ok {
				t.Fatalf("%s missing %q（三数契约）", name, key)
			}
		}
	}

	platforms := readGoldenRaw(t, "platforms.json")
	items, _ := platforms["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("platforms.json has no items")
	}
	for _, raw := range items {
		row, _ := raw.(map[string]any)
		for _, key := range []string{"total_ac", "total_submits", "updated_at"} {
			if _, ok := row[key]; ok {
				t.Fatalf("platforms.json row still contains the retired key %q", key)
			}
		}
		for _, key := range []string{"solved", "ac_submits", "submits", "observed_at", "bound",
			"previous_observed_at", "previous_solved", "delta_24h"} {
			if _, ok := row[key]; !ok {
				t.Fatalf("platforms.json row missing %q", key)
			}
		}
	}
}

// TestGoldenPlatformsSumToCareer 把分平台三数加总，必须等于个人生涯三数：
// 两处读的都是 v_platform_totals，任何一处口径漂移都会在这里显形。
func TestGoldenPlatformsSumToCareer(t *testing.T) {
	platforms := readGolden[struct {
		Items []goldenPlatform `json:"items"`
	}](t, "platforms.json")
	career := readGolden[goldenStatistics](t, "statistics_career.json")

	var solved, acSubmits, submits int
	for _, row := range platforms.Items {
		if !row.Bound {
			if row.Solved != nil || row.ACSubmits != nil || row.Submits != nil {
				t.Fatalf("%s 未绑定，三数必须是 null（不是 0）", row.Platform)
			}
			continue
		}
		if row.Solved == nil || row.ACSubmits == nil || row.Submits == nil {
			t.Fatalf("%s 已绑定，三数必须非 null", row.Platform)
		}
		if *row.Solved > *row.ACSubmits || *row.ACSubmits > *row.Submits {
			t.Fatalf("%s 分平台三数倒挂：%d/%d/%d", row.Platform, *row.Solved, *row.ACSubmits, *row.Submits)
		}
		solved, acSubmits, submits = solved+*row.Solved, acSubmits+*row.ACSubmits, submits+*row.Submits
	}
	if solved != career.SolvedProblems || acSubmits != career.ACSubmits || submits != career.Submits {
		t.Fatalf("分平台合计 %d/%d/%d != 生涯 %d/%d/%d（同一视图、同一口径）",
			solved, acSubmits, submits, career.SolvedProblems, career.ACSubmits, career.Submits)
	}
	if career.SolvedProblems > career.ACSubmits || career.ACSubmits > career.Submits {
		t.Fatalf("生涯三数倒挂：%d/%d/%d（《统计怎么算》）",
			career.SolvedProblems, career.ACSubmits, career.Submits)
	}

	// 力扣 = 快照口径：能力差异必须显式声明；observed_at 只有它（和其他快照平台）有值。
	// 24h 增量三元组同理：有基线才有值，没基线必须整体 null（不是 0）。
	for _, row := range platforms.Items {
		switch row.Platform {
		case "LEETCODE":
			if row.SubmitHistoryAvailable || row.DailyACAvailable {
				t.Fatalf("LEETCODE 必须声明 submit_history_available/daily_ac_available = false")
			}
			if row.ObservedAt == nil {
				t.Fatalf("LEETCODE 有快照，observed_at 不能是 null")
			}
			if row.PreviousObservedAt == nil || row.PreviousSolved == nil || row.Delta24H == nil {
				t.Fatalf("LEETCODE 有基线快照，previous_observed_at/previous_solved/delta_24h 不能是 null")
			}
			observedAt, err := time.Parse(time.RFC3339, *row.ObservedAt)
			if err != nil {
				t.Fatalf("parse observed_at %q: %v", *row.ObservedAt, err)
			}
			baselineAt, err := time.Parse(time.RFC3339, *row.PreviousObservedAt)
			if err != nil {
				t.Fatalf("parse previous_observed_at %q: %v", *row.PreviousObservedAt, err)
			}
			if !baselineAt.Before(observedAt) {
				t.Fatalf("previous_observed_at %s 必须早于 observed_at %s", *row.PreviousObservedAt, *row.ObservedAt)
			}
			if observedAt.Sub(baselineAt) < 24*time.Hour {
				t.Fatalf("基线快照只早了 %s：近 24h 的基线必须至少 24h 前（%s → %s）",
					observedAt.Sub(baselineAt), *row.PreviousObservedAt, *row.ObservedAt)
			}
			if *row.Delta24H != *row.Solved-*row.PreviousSolved {
				t.Fatalf("delta_24h = %d，want solved−previous_solved = %d−%d",
					*row.Delta24H, *row.Solved, *row.PreviousSolved)
			}
		case "LUOGU", "QOJ":
			if row.Bound {
				t.Fatalf("%s 在 fixture 里未绑定，bound 必须是 false", row.Platform)
			}
		default:
			if row.ObservedAt != nil {
				t.Fatalf("%s 是流水平台，没有快照，observed_at 必须是 null", row.Platform)
			}
		}
		if row.Platform != "LEETCODE" &&
			(row.PreviousObservedAt != nil || row.PreviousSolved != nil || row.Delta24H != nil) {
			t.Fatalf("%s 没有基线快照，previous_* 与 delta_24h 必须是 null", row.Platform)
		}
	}
}

// TestGoldenWindowTotalsAgreeWithHeatmap 钉住「同一批提交流水」在不同页面上的加总关系。
func TestGoldenWindowTotalsAgreeWithHeatmap(t *testing.T) {
	today := readGolden[goldenStatistics](t, "statistics_today.json")
	week := readGolden[goldenStatistics](t, "statistics_week.json")
	month := readGolden[goldenStatistics](t, "statistics_month.json")
	year := readGolden[goldenStatistics](t, "statistics_year.json")
	career := readGolden[goldenStatistics](t, "statistics_career.json")

	// 窗口嵌套：today ⊆ week ⊆ month ⊆ year ⊆ career（三数都单调不减）。
	windowOrder := []struct {
		name string
		got  goldenStatistics
	}{{"today", today}, {"week", week}, {"month", month}, {"year", year}, {"career", career}}
	for i := 1; i < len(windowOrder); i++ {
		prev, cur := windowOrder[i-1], windowOrder[i]
		if prev.got.Submits > cur.got.Submits || prev.got.SolvedProblems > cur.got.SolvedProblems ||
			prev.got.ACSubmits > cur.got.ACSubmits {
			t.Fatalf("%s 的三数不应大于 %s：%+v vs %+v", prev.name, cur.name, prev.got, cur.got)
		}
	}
	for _, period := range windowOrder {
		if period.got.SolvedProblems > period.got.ACSubmits || period.got.ACSubmits > period.got.Submits {
			t.Fatalf("%s 三数倒挂：%+v（《统计怎么算》）", period.name, period.got)
		}
	}
	if career.Period != "CAREER" || today.Period != "TODAY" || week.Period != "WEEK" ||
		month.Period != "MONTH" || year.Period != "YEAR" {
		t.Fatalf("period 字段与文件名不一致：%s/%s/%s/%s/%s",
			career.Period, today.Period, week.Period, month.Period, year.Period)
	}

	heatmap := readGolden[goldenHeatmap](t, "heatmap_submit.json")
	var submitSum int
	for _, day := range heatmap.Days {
		submitSum += day.Submits
	}
	// 热力图区间 12-01..12-08 与 MONTH 窗口同一批流水（力扣没有流水，不再补贴）。
	if submitSum != month.Submits || heatmap.Totals.Submits != month.Submits {
		t.Fatalf("热力图 SUBMIT 合计 %d / totals %d，want 与 month.submits=%d 一致（同一批流水）",
			submitSum, heatmap.Totals.Submits, month.Submits)
	}
	if today.Submits != 4 {
		t.Fatalf("today.submits = %d，want 4（12-08 的 a04..a07）", today.Submits)
	}

	acHeatmap := readGolden[goldenHeatmap](t, "heatmap_ac.json")
	var acSum int
	for _, day := range acHeatmap.Days {
		if day.AC != nil {
			acSum += *day.AC
		}
	}
	// 本 fixture 的 AC 题两两不同，因此窗口内 distinct AC 题数 = 按日 AC 计数之和。
	if acSum != month.SolvedProblems {
		t.Fatalf("热力图 AC 合计 %d，want 与 month.solved_problems=%d 一致", acSum, month.SolvedProblems)
	}
}

// TestGoldenRankingsAgreeWithStatistics 钉住「榜单 score = 已解决题数」与跨页面同值。
func TestGoldenRankingsAgreeWithStatistics(t *testing.T) {
	career := readGolden[goldenStatistics](t, "statistics_career.json")
	week := readGolden[goldenStatistics](t, "statistics_week.json")
	globalCareer := readGolden[goldenRankPage](t, "rank_global_career.json")
	globalWeek := readGolden[goldenRankPage](t, "rank_global_week.json")
	classC1 := readGolden[goldenClass](t, "class_c1.json")
	classC2 := readGolden[goldenClass](t, "class_c2.json")
	rankC1 := readGolden[goldenRankPage](t, "rank_class_c1.json")
	rankC2 := readGolden[goldenRankPage](t, "rank_class_c2.json")
	rankAlpha := readGolden[goldenRankPage](t, "rank_team_alpha.json")
	teamAlpha := readGolden[goldenTeam](t, "team_alpha.json")
	teamBeta := readGolden[goldenTeam](t, "team_beta.json")
	teamGamma := readGolden[goldenTeam](t, "team_gamma.json")

	assertSortedOrEqual(t, globalCareer.Items, "GLOBAL CAREER", false)
	assertSortedOrEqual(t, globalWeek.Items, "GLOBAL WEEK", true)

	alice := findRow(t, globalCareer.Items, userAlice)
	if alice.Score != career.SolvedProblems {
		t.Fatalf("GLOBAL CAREER alice score = %d，want 与 statistics career %d 一致", alice.Score, career.SolvedProblems)
	}
	aliceWeek := findRow(t, globalWeek.Items, userAlice)
	if aliceWeek.WeekScore == nil || *aliceWeek.WeekScore != week.SolvedProblems {
		t.Fatalf("GLOBAL WEEK alice week_score = %v，want %d", aliceWeek.WeekScore, week.SolvedProblems)
	}

	// 班级成员行与个人/榜单同源；汇总 = 成员求和。
	for _, class := range []struct {
		name string
		got  goldenClass
		rank goldenRankPage
	}{{"c1", classC1, rankC1}, {"c2", classC2, rankC2}} {
		var total, weekTotal int
		for _, member := range class.got.Members {
			total += member.TotalAC
			weekTotal += member.WeekAC
		}
		if class.got.MemberCount != len(class.got.Members) {
			t.Fatalf("班级 %s member_count = %d，want %d", class.name, class.got.MemberCount, len(class.got.Members))
		}
		if class.got.TotalAC != total || class.got.WeekAC != weekTotal {
			t.Fatalf("班级 %s 汇总 %d/%d != 成员求和 %d/%d",
				class.name, class.got.TotalAC, class.got.WeekAC, total, weekTotal)
		}
		if class.got.MemberCount > 0 && class.got.AvgAC != float64(class.got.TotalAC)/float64(class.got.MemberCount) {
			t.Fatalf("班级 %s avg_ac = %v，want %d/%d", class.name, class.got.AvgAC, class.got.TotalAC, class.got.MemberCount)
		}
		var rankSum int
		for _, row := range class.rank.Items {
			rankSum += row.Score
		}
		if rankSum != class.got.TotalAC {
			t.Fatalf("班级 %s 榜单求和 %d != 班级合计 %d（同一读模型）", class.name, rankSum, class.got.TotalAC)
		}
	}
	if findClassMember(t, classC1, userAlice).TotalAC != career.SolvedProblems {
		t.Fatalf("班级成员行 alice 已解决题数与个人生涯不一致")
	}

	// 团队统计 = TEAM 榜单成员求和 = 班级 team block。
	var alphaSum int
	for _, row := range rankAlpha.Items {
		alphaSum += row.Score
	}
	if alphaSum != teamAlpha.TotalAC {
		t.Fatalf("Alpha 榜单求和 %d != team.total_ac %d", alphaSum, teamAlpha.TotalAC)
	}
	if teamAlpha.TotalAC != classC1.TotalAC || teamAlpha.WeekAC != classC1.WeekAC {
		t.Fatalf("team_alpha %d/%d != class_c1 %d/%d", teamAlpha.TotalAC, teamAlpha.WeekAC,
			classC1.TotalAC, classC1.WeekAC)
	}
	if teamAlpha.AvgAC != float64(teamAlpha.TotalAC)/float64(teamAlpha.Members) {
		t.Fatalf("team_alpha avg_ac = %v，want %d/%d", teamAlpha.AvgAC, teamAlpha.TotalAC, teamAlpha.Members)
	}
	alphaBlock := findClassTeam(t, classC1, teamAlpha.TeamID)
	if !reflect.DeepEqual(alphaBlock, goldenClassTeam(teamAlpha)) {
		t.Fatalf("class_c1 的 Alpha block = %+v，want 与 team_alpha %+v 一致", alphaBlock, goldenClassTeam(teamAlpha))
	}

	// c2 的两个 team block 必须等于各自的 team statistics。
	for _, pair := range []struct {
		player goldenTeam
		id     string
	}{{teamBeta, teamBeta.TeamID}, {teamGamma, teamGamma.TeamID}} {
		block := findClassTeam(t, classC2, pair.id)
		if !reflect.DeepEqual(block, goldenClassTeam(pair.player)) {
			t.Fatalf("class_c2 team block %s = %+v，want %+v", pair.id, block, goldenClassTeam(pair.player))
		}
	}
	// dave 已解决题数 = 力扣快照 total_ac（明细表已删除，不再取 GREATEST(明细, 汇总)）。
	dave := findRow(t, globalCareer.Items, userDave)
	if dave.Score != 5 {
		t.Fatalf("dave career score = %d，want 5（力扣快照 total_ac）", dave.Score)
	}
}

// goldenClassTeam / findClassTeam keep the DeepEqual comparison readable.
type goldenClassTeamView struct {
	TeamID  string
	Members int
	TotalAC int
	WeekAC  int
	AvgAC   float64
}

func goldenClassTeam(team goldenTeam) goldenClassTeamView {
	return goldenClassTeamView{Members: team.Members, TotalAC: team.TotalAC, WeekAC: team.WeekAC, AvgAC: team.AvgAC}
}

func findClassTeam(t *testing.T, class goldenClass, teamID string) goldenClassTeamView {
	t.Helper()
	for _, block := range class.Teams {
		if block.TeamID == teamID {
			return goldenClassTeamView{Members: block.Members, TotalAC: block.TotalAC, WeekAC: block.WeekAC, AvgAC: block.AvgAC}
		}
	}
	t.Fatalf("team %s missing from class teams block", teamID)
	return goldenClassTeamView{}
}

func findRow(t *testing.T, rows []goldenRankRow, userID string) goldenRankRow {
	t.Helper()
	for _, row := range rows {
		if row.UserID == userID {
			return row
		}
	}
	t.Fatalf("user %s missing from ranking page", userID)
	return goldenRankRow{}
}

func findClassMember(t *testing.T, class goldenClass, userID string) goldenClassMember {
	t.Helper()
	for _, member := range class.Members {
		if member.UserID == userID {
			return member
		}
	}
	t.Fatalf("user %s missing from class members", userID)
	return goldenClassMember{}
}

// TestGoldenEligibleUsersOnly 是资格过滤的代数版：被排除用户（frank/gina/hank/ivan）
// 不得出现在榜单里，否则 c1 合计会多出 190。
func TestGoldenEligibleUsersOnly(t *testing.T) {
	globalCareer := readGolden[goldenRankPage](t, "rank_global_career.json")
	want := []string{userAlice, userBob, userDave, userJudy, userErin, userCarol}
	got := make([]string, 0, len(globalCareer.Items))
	for _, row := range globalCareer.Items {
		got = append(got, row.UserID)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GLOBAL CAREER 顺序 = %v，want %v（eligible 6 人，按 score DESC/user_id ASC）", got, want)
	}
	excluded := map[string]bool{userFrank: true, userGina: true, userHank: true, userIvan: true}
	for _, row := range globalCareer.Items {
		if excluded[row.UserID] {
			t.Fatalf("%s 必须被资格过滤排除", row.Username)
		}
	}
}

// TestGoldenMyRankMatchesFixedCaller 复核 5 份排行榜 golden 的 my_rank：
// golden 调用者固定为 Alice，在榜的 4 份必须是 items 里她的完整行；class_c2 的
// 成员集合不含 Alice，必须显式 null。它不跑接口，只保证手算的期望彼此自洽。
func TestGoldenMyRankMatchesFixedCaller(t *testing.T) {
	cases := []struct {
		name    string
		wantRow bool
	}{
		{"rank_global_career.json", true},
		{"rank_global_week.json", true},
		{"rank_class_c1.json", true},
		{"rank_class_c2.json", false},
		{"rank_team_alpha.json", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := readGoldenRaw(t, tc.name)
			if _, present := raw["my_rank"]; !present {
				t.Fatalf("%s omits required my_rank", tc.name)
			}
			page := readGolden[goldenRankPage](t, tc.name)
			if !tc.wantRow {
				if page.MyRank != nil {
					t.Fatalf("%s my_rank = %+v, want null for the non-member caller", tc.name, *page.MyRank)
				}
				for _, row := range page.Items {
					if row.UserID == userAlice {
						t.Fatalf("%s items contain Alice but my_rank is null", tc.name)
					}
				}
				return
			}
			if page.MyRank == nil {
				t.Fatalf("%s my_rank = null, want Alice's full row", tc.name)
			}
			want := findRow(t, page.Items, userAlice)
			if !reflect.DeepEqual(*page.MyRank, want) {
				t.Fatalf("%s my_rank = %+v, want Alice's items row %+v", tc.name, *page.MyRank, want)
			}
		})
	}
}
