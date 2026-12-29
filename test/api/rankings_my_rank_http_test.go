package api_test

// L3 HTTP：GET /api/rankings 的 my_rank（真 PG、真二进制、真会话）。
//
// 断言的是契约与快照语义：my_rank 是同一快照里 principal 的完整行、与 items 中
// 自己行逐字段一致、教师/不在 scope 成员集合的非成员为显式 null、零分 ACTIVE
// 学生仍然在榜且有 my_rank；cursor 续页整条链上的 my_rank 始终来自钉住的快照。
// 无 PostgreSQL 时 RequirePostgres 会 skip（CI 的集成 job 负责执行）。

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/test/contractkit"
	"jufe-algo/test/testutil"
)

type rankingRowHTTP struct {
	Rank         int     `json:"rank"`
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
}

type rankingsPageHTTP struct {
	Items       []rankingRowHTTP `json:"items"`
	Scope       string           `json:"scope"`
	Period      string           `json:"period"`
	GeneratedAt string           `json:"generated_at"`
	ExpiresAt   string           `json:"expires_at"`
	Self        string           `json:"self"`
	First       string           `json:"first"`
	Prev        *string          `json:"prev"`
	Next        *string          `json:"next"`
	Last        string           `json:"last"`
	MyRank      *rankingRowHTTP  `json:"my_rank"`
}

func fetchRankingsPageHTTP(t *testing.T, f *w4PermFixture, key, path string, doc *openapi3.T) rankingsPageHTTP {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, path, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	if err := contractkit.CheckResponse(doc, "getRankings", http.StatusOK, resp.Header, payload); err != nil {
		t.Fatalf("GET %s as %s violates getRankings contract: %v\nbody=%s", path, key, err, payload)
	}
	var page rankingsPageHTTP
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode rankings page: %v (%s)", err, payload)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(payload, &members); err != nil {
		t.Fatalf("decode rankings page members: %v (%s)", err, payload)
	}
	if _, present := members["my_rank"]; !present {
		t.Fatalf("rankings response omits required my_rank: %s", payload)
	}
	if page.MyRank == nil && string(members["my_rank"]) != "null" {
		t.Fatalf("my_rank decoded as nil but JSON is %s, want null", members["my_rank"])
	}
	return page
}

func rankingRowHTTPOf(t *testing.T, rows []rankingRowHTTP, userID string) rankingRowHTTP {
	t.Helper()
	for _, row := range rows {
		if row.UserID == userID {
			return row
		}
	}
	t.Fatalf("ranking items have no row for %s (got %d rows)", userID, len(rows))
	return rankingRowHTTP{}
}

func hasRankingRowHTTP(rows []rankingRowHTTP, userID string) bool {
	for _, row := range rows {
		if row.UserID == userID {
			return true
		}
	}
	return false
}

func requireSameRankingRowHTTP(t *testing.T, label string, a, b rankingRowHTTP) {
	t.Helper()
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("%s: row A = %+v, row B = %+v, want identical RankingRow fields", label, a, b)
	}
}

// TestRankingsMyRankHTTP covers the read-side contract over all three scopes and
// both periods with zero-score users (the fixture has no submissions).
func TestRankingsMyRankHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "排行榜 my_rank HTTP")
	f := newW4PermFixture(t)
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	// 快照可能由启动时 River 周期任务在夹具写入前生成；清掉后下一次读取按当前事实同步重建。
	f.exec(t, `DELETE FROM ojdata.ranking_snapshots`)

	for _, period := range []string{"CAREER", "WEEK"} {
		globalPath := "/api/rankings?scope=GLOBAL&period=" + period + "&limit=100"
		leaderPage := fetchRankingsPageHTTP(t, f, "leader", globalPath, doc)
		if leaderPage.Scope != "GLOBAL" || leaderPage.Period != period {
			t.Fatalf("global %s page scope/period = %s/%s", period, leaderPage.Scope, leaderPage.Period)
		}
		if leaderPage.MyRank == nil {
			t.Fatalf("global %s: leader my_rank = nil, want own snapshot row", period)
		}
		leaderRow := rankingRowHTTPOf(t, leaderPage.Items, f.users.leader)
		requireSameRankingRowHTTP(t, "global "+period+" leader items row vs my_rank", leaderRow, *leaderPage.MyRank)

		// 教师永不收录；教师请求的 my_rank 必须是显式 null。
		teacherPage := fetchRankingsPageHTTP(t, f, "teacher", globalPath, doc)
		if teacherPage.MyRank != nil {
			t.Fatalf("global %s: teacher my_rank = %+v, want null", period, *teacherPage.MyRank)
		}
		if hasRankingRowHTTP(teacherPage.Items, f.users.teacher) {
			t.Fatalf("global %s: teacher must not appear in items", period)
		}

		// 零分 ACTIVE 学生仍在榜（不是只给有提交的人排行）。
		zeroRow := rankingRowHTTPOf(t, leaderPage.Items, f.users.teamCreator)
		if zeroRow.Score != 0 || zeroRow.WeekScore == nil || *zeroRow.WeekScore != 0 {
			t.Fatalf("global %s: zero-score student row = %+v, want score 0 and week_score 0", period, zeroRow)
		}
		zeroPage := fetchRankingsPageHTTP(t, f, "teamCreator", globalPath, doc)
		if zeroPage.MyRank == nil {
			t.Fatalf("global %s: zero-score ACTIVE student my_rank = nil, want own row", period)
		}
		requireSameRankingRowHTTP(t, "global "+period+" zero-score student my_rank vs items row", zeroRow, *zeroPage.MyRank)
	}

	for _, period := range []string{"CAREER", "WEEK"} {
		classPath := "/api/rankings?scope=CLASS&scope_id=" + f.classA + "&period=" + period + "&limit=100"
		memberPage := fetchRankingsPageHTTP(t, f, "leader", classPath, doc)
		if memberPage.MyRank == nil {
			t.Fatalf("class %s: class member leader my_rank = nil", period)
		}
		memberRow := rankingRowHTTPOf(t, memberPage.Items, f.users.leader)
		requireSameRankingRowHTTP(t, "class "+period+" member items row vs my_rank", memberRow, *memberPage.MyRank)
		nonMemberPage := fetchRankingsPageHTTP(t, f, "other", classPath, doc)
		if nonMemberPage.MyRank != nil {
			t.Fatalf("class %s: non-member my_rank = %+v, want null", period, *nonMemberPage.MyRank)
		}
		if hasRankingRowHTTP(nonMemberPage.Items, f.users.other) {
			t.Fatalf("class %s: non-member must not appear in items", period)
		}

		teamPath := "/api/rankings?scope=TEAM&scope_id=" + f.leaderTeamID + "&period=" + period + "&limit=100"
		teamMemberPage := fetchRankingsPageHTTP(t, f, "leader", teamPath, doc)
		if teamMemberPage.MyRank == nil {
			t.Fatalf("team %s: team member leader my_rank = nil", period)
		}
		teamRow := rankingRowHTTPOf(t, teamMemberPage.Items, f.users.leader)
		requireSameRankingRowHTTP(t, "team "+period+" member items row vs my_rank", teamRow, *teamMemberPage.MyRank)
		teamOutsiderPage := fetchRankingsPageHTTP(t, f, "other", teamPath, doc)
		if teamOutsiderPage.MyRank != nil {
			t.Fatalf("team %s: non-member my_rank = %+v, want null", period, *teamOutsiderPage.MyRank)
		}
		if hasRankingRowHTTP(teamOutsiderPage.Items, f.users.other) {
			t.Fatalf("team %s: non-member must not appear in items", period)
		}
	}
}

// TestRankingsMyRankPinnedAcrossHTTPPages follows next with limit=1 over the tie-
// heavy zero-score snapshot: every page must carry the same principal row from the
// pinned snapshot, and the page containing leader must have exactly that item row.
func TestRankingsMyRankPinnedAcrossHTTPPages(t *testing.T) {
	_ = testutil.RequirePostgres(t, "排行榜 my_rank 跨页同快照 HTTP")
	f := newW4PermFixture(t)
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	f.exec(t, `DELETE FROM ojdata.ranking_snapshots`)

	path := "/api/rankings?scope=GLOBAL&period=WEEK&limit=1"
	current := fetchRankingsPageHTTP(t, f, "leader", path, doc)
	if current.MyRank == nil {
		t.Fatal("first page my_rank = nil, want leader's snapshot row")
	}
	if len(current.Items) != 1 || current.Next == nil {
		t.Fatalf("first page items=%d next=%v, want 1 item and a next link", len(current.Items), current.Next)
	}
	want := *current.MyRank
	seenRanks := map[int]bool{}
	seenSelf := false
	pages := 0
	for {
		pages++
		if current.MyRank == nil || !reflect.DeepEqual(*current.MyRank, want) {
			t.Fatalf("page %d my_rank = %+v, want original pinned snapshot row %+v", pages, current.MyRank, want)
		}
		for _, item := range current.Items {
			if seenRanks[item.Rank] {
				t.Fatalf("page %d repeated rank %d across pages", pages, item.Rank)
			}
			seenRanks[item.Rank] = true
			if item.UserID == f.users.leader {
				seenSelf = true
				requireSameRankingRowHTTP(t, "leader page item vs my_rank", item, *current.MyRank)
			}
		}
		if current.Next == nil {
			break
		}
		if !strings.HasPrefix(*current.Next, "/api/rankings?") {
			t.Fatalf("next link = %q, want relative /api/rankings URL", *current.Next)
		}
		if pages >= 100 {
			t.Fatalf("pagination did not terminate after %d pages", pages)
		}
		current = fetchRankingsPageHTTP(t, f, "leader", *current.Next, doc)
	}
	if pages < 2 {
		t.Fatalf("pagination returned %d page(s), want at least 2 with limit=1", pages)
	}
	if !seenSelf {
		t.Fatalf("leader's own row never appeared in items across %d pages", pages)
	}
	for rank := 1; rank <= len(seenRanks); rank++ {
		if !seenRanks[rank] {
			t.Fatalf("ranks across pages are not contiguous 1..%d: missing %d", len(seenRanks), rank)
		}
	}
}
