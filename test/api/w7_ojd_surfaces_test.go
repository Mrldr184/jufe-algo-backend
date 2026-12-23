package api_test

// G-04（P0）GET /api/submissions 与 /{id}；G-05（P1）POST /api/problems/resolve。
//
// 真实二进制 + 真 PostgreSQL + 真 session/CSRF（复用 w4PermFixture 的 4 角色夹具）。
// 契约来源：api/openapi/private.yaml 的 submissions/problems 描述（含 SubmissionsPage、
// Submission、ProblemResolveItem schema）；《权限与可见性》 数据可见性 解析语义。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// w7SubmissionRow is the seeded submission fact used by the assertions.
type w7SubmissionRow struct {
	id          string
	userID      string
	platform    string
	problemKey  string
	verdict     string
	submittedAt time.Time
}

// seedSubmissions inserts submission facts for the given fixture users.
func seedSubmissions(t *testing.T, f *w4PermFixture) []w7SubmissionRow {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	rows := []w7SubmissionRow{
		{uuid.NewString(), f.users.leader, "CODEFORCES", "1679-B", "AC", now.Add(-3 * time.Hour)},
		{uuid.NewString(), f.users.leader, "ATCODER", "abc372_c", "WRONG_ANSWER", now.Add(-2 * time.Hour)},
		{uuid.NewString(), f.users.leader, "LUOGU", "P1001", "AC", now.Add(-1 * time.Hour)},
		{uuid.NewString(), f.users.other, "CODEFORCES", "4-A", "AC", now.Add(-30 * time.Minute)},
	}
	for _, row := range rows {
		f.exec(t, `INSERT INTO ojdata.submissions
			(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at, contest_id)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, 'cpp', $8, '')`,
			row.id, row.userID, row.platform, "ext-"+row.id, row.problemKey, "题目 "+row.problemKey, row.verdict, row.submittedAt)
	}
	return rows
}

// submissionsPage mirrors SubmissionsPage (schema fields only).
type submissionsPage struct {
	Items        []map[string]any `json:"items"`
	Availability struct {
		HistoryAvailable  bool     `json:"history_available"`
		ExcludedPlatforms []string `json:"excluded_platforms"`
	} `json:"availability"`
	Self  string  `json:"self"`
	First string  `json:"first"`
	Prev  *string `json:"prev"`
	Next  *string `json:"next"`
	Last  string  `json:"last"`
}

// TestG04SubmissionsListAndDetail covers G-04 end to end.
func TestG04SubmissionsListAndDetail(t *testing.T) {
	_ = testutil.RequirePostgres(t, "G-04 submissions 读取面")
	f := newW4PermFixture(t)
	rows := seedSubmissions(t, f)

	// 本人列表：只回本人 3 条，按 submitted_at DESC；能力声明显式说明力扣无明细。
	resp, payload := f.doAs(t, "leader", http.MethodGet, "/api/submissions", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page submissionsPage
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode submissions page: %v (%s)", err, payload)
	}
	if len(page.Items) != 3 {
		t.Fatalf("items = %d, want 3 (本人提交): %s", len(page.Items), payload)
	}
	wantOrder := []string{"LUOGU", "ATCODER", "CODEFORCES"} // submitted_at DESC
	for i, item := range page.Items {
		if got := item["platform"]; got != wantOrder[i] {
			t.Errorf("items[%d].platform = %v, want %s (submitted_at DESC)", i, got, wantOrder[i])
		}
		if got := item["user_id"]; got != f.users.leader {
			t.Errorf("items[%d].user_id = %v, want the caller %s", i, got, f.users.leader)
		}
		for _, forbidden := range []string{"student_id", "email", "name", "username"} {
			if _, present := item[forbidden]; present {
				t.Errorf("submission item leaks %q: %v", forbidden, item[forbidden])
			}
		}
	}
	if !page.Availability.HistoryAvailable {
		t.Error("availability.history_available = false, want true")
	}
	if len(page.Availability.ExcludedPlatforms) != 1 || page.Availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Errorf("excluded_platforms = %v, want [LEETCODE]", page.Availability.ExcludedPlatforms)
	}
	if page.Self == "" || page.First == "" {
		t.Errorf("page links incomplete: self=%q first=%q", page.Self, page.First)
	}
	if page.Prev != nil || page.Last != "" {
		t.Errorf("forward-only submissions prev/last = %v/%q, want nil/empty string", page.Prev, page.Last)
	}

	// 分页：limit=2 -> 2 条 + next；沿 next 取第二页不重复、末页 next 为空。
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?limit=2", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var firstPage submissionsPage
	if err := json.Unmarshal(payload, &firstPage); err != nil {
		t.Fatalf("decode page 1: %v", err)
	}
	if len(firstPage.Items) != 2 || firstPage.Next == nil {
		t.Fatalf("page1 items/next = %d/%v, want 2/non-nil", len(firstPage.Items), firstPage.Next)
	}
	resp, payload = f.doAs(t, "leader", http.MethodGet, *firstPage.Next, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var secondPage submissionsPage
	if err := json.Unmarshal(payload, &secondPage); err != nil {
		t.Fatalf("decode page 2: %v", err)
	}
	if len(secondPage.Items) != 1 {
		t.Fatalf("page2 items = %d, want 1", len(secondPage.Items))
	}
	if len(secondPage.Items) > 0 && secondPage.Items[0]["id"] == firstPage.Items[0]["id"] {
		t.Error("second page repeats a first-page row (cursor not exclusive)")
	}
	if secondPage.Next != nil {
		t.Errorf("last page next = %q, want omitted/null", *secondPage.Next)
	}

	// limit 边界：0 / 101 400 INVALID_ARGUMENT；1 / 100 合法。
	for _, bad := range []string{"0", "101"} {
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?limit="+bad, nil)
		requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	}
	for _, ok := range []string{"1", "100"} {
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?limit="+ok, nil)
		requireW4Status(t, resp, payload, http.StatusOK)
	}
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?limit=abc", nil)
	requireW4Status(t, resp, payload, http.StatusBadRequest)

	// 非法游标 400 INVALID_ARGUMENT（不落成 200 空页）。
	for _, bad := range []string{"not-a-cursor", "eyJhIjoxfQ"} {
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?cursor="+bad, nil)
		requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	}

	// 空页：无提交的成员仍 200 + items=[]（不是 404/500）。
	resp, payload = f.doAs(t, "member", http.MethodGet, "/api/submissions", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var emptyPage submissionsPage
	if err := json.Unmarshal(payload, &emptyPage); err != nil {
		t.Fatalf("decode empty page: %v", err)
	}
	if emptyPage.Items == nil || len(emptyPage.Items) != 0 {
		t.Errorf("empty user items = %v, want [] (explicit empty array)", emptyPage.Items)
	}

	// 学生看他人：列表 403 PERMISSION_DENIED；staff 可看。
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?user_id="+f.users.other, nil)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	for _, role := range []string{"assistant", "teacher", "admin"} {
		resp, payload = f.doAs(t, role, http.MethodGet, "/api/submissions?user_id="+f.users.leader, nil)
		requireW4Status(t, resp, payload, http.StatusOK)
	}

	// 匿名 401。
	resp, payload = f.doAnonymous(t, http.MethodGet, "/api/submissions", nil)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")

	// 筛选：platform/verdict/time 组合只回匹配行。
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?platform=CODEFORCES&verdict=AC", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var filtered submissionsPage
	if err := json.Unmarshal(payload, &filtered); err != nil {
		t.Fatalf("decode filtered page: %v", err)
	}
	if len(filtered.Items) != 1 || filtered.Items[0]["problem_key"] != "1679-B" {
		t.Errorf("filtered items = %v, want the single CF AC 1679-B", filtered.Items)
	}
	future := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?from="+future, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var futurePage submissionsPage
	if err := json.Unmarshal(payload, &futurePage); err != nil {
		t.Fatalf("decode future page: %v", err)
	}
	if len(futurePage.Items) != 0 {
		t.Errorf("from=future items = %d, want 0", len(futurePage.Items))
	}

	// 力扣没有提交流水：显式 availability，不用空数组冒充有数据。
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions?platform=LEETCODE", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var leetcodePage submissionsPage
	if err := json.Unmarshal(payload, &leetcodePage); err != nil {
		t.Fatalf("decode leetcode page: %v", err)
	}
	if leetcodePage.Availability.HistoryAvailable {
		t.Error("platform=LEETCODE must set history_available=false")
	}
	if len(leetcodePage.Items) != 0 {
		t.Errorf("platform=LEETCODE items = %d, want 0", len(leetcodePage.Items))
	}

	// 详情：本人 200 且字段齐；他人/不存在一律 404（不泄露存在性）。
	ownID := rows[0].id
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions/"+ownID, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var detail map[string]any
	if err := json.Unmarshal(payload, &detail); err != nil {
		t.Fatalf("decode submission detail: %v", err)
	}
	for _, key := range []string{"id", "user_id", "platform", "problem_key", "verdict", "submitted_at"} {
		if value, ok := detail[key]; !ok || value == nil || value == "" {
			t.Errorf("submission.%s missing/empty: %v", key, value)
		}
	}
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions/"+rows[3].id, nil)
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions/"+uuid.NewString(), nil)
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/submissions/not-a-uuid", nil)
	requireW4Status(t, resp, payload, http.StatusBadRequest)
	resp, payload = f.doAs(t, "teacher", http.MethodGet, "/api/submissions/"+ownID, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	resp, payload = f.doAnonymous(t, http.MethodGet, "/api/submissions/"+ownID, nil)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
}

// resolveItem mirrors ProblemResolveItem (schema fields only; all optional fields are
// pointers so the test can prove they stay null for unrecognized input).
type resolveItem struct {
	Input       string  `json:"input"`
	Recognized  bool    `json:"recognized"`
	Platform    *string `json:"platform"`
	ProblemKey  *string `json:"problem_key"`
	ProblemName *string `json:"problem_name"`
	Url         *string `json:"url"`
}

// TestG05ProblemsResolve covers G-05 per the current OpenAPI contract.
func TestG05ProblemsResolve(t *testing.T) {
	_ = testutil.RequirePostgres(t, "G-05 problems/resolve")
	f := newW4PermFixture(t)

	// 无写库：请求前后所有 OJD 事实表行数不变（00005 后只剩事实表：submissions +
	// platform_snapshots，派生三表已删除）。
	countTables := []string{
		"ojdata.submissions", "ojdata.platform_snapshots",
		"ojdata.contest_participations", "ojdata.achievement_unlocks",
	}
	before := tableCounts(t, f, countTables)

	type expect struct {
		input    string
		platform string
		key      string
	}
	recognized := []expect{
		{"https://codeforces.com/problemset/problem/1679/B", "CODEFORCES", "1679-B"},
		{"https://atcoder.jp/contests/abc372/tasks/abc372_c", "ATCODER", "abc372_c"},
		{"https://ac.nowcoder.com/acm/problem/21301", "NOWCODER", "21301"},
		{"https://www.luogu.com.cn/problem/p1001", "LUOGU", "P1001"},
		{"https://qoj.ac/problem/1000", "QOJ", "1000"},
		{"https://leetcode.cn/problems/two-sum/", "LEETCODE", "two-sum"},
	}
	urls := make([]string, 0, len(recognized)+4)
	for _, e := range recognized {
		urls = append(urls, e.input)
	}
	unrecognized := []string{
		"", "https://example.com/problem/1", "https://leetcode.com/problems/two-sum/", "not a url",
	}
	urls = append(urls, unrecognized...)

	resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/problems/resolve", map[string]any{"urls": urls})
	requireW4Status(t, resp, payload, http.StatusOK)
	var resolved struct {
		Items []resolveItem `json:"items"`
	}
	if err := json.Unmarshal(payload, &resolved); err != nil {
		t.Fatalf("decode resolve response: %v (%s)", err, payload)
	}
	if len(resolved.Items) != len(urls) {
		t.Fatalf("items = %d, want %d (order preserved)", len(resolved.Items), len(urls))
	}
	for i, e := range recognized {
		item := resolved.Items[i]
		if !item.Recognized || item.Platform == nil || *item.Platform != e.platform ||
			item.ProblemKey == nil || *item.ProblemKey != e.key || item.Url == nil || *item.Url == "" {
			t.Errorf("item[%d] %q = recognized=%v platform=%v key=%v url=%v, want %s/%s + canonical url",
				i, e.input, item.Recognized, deref(item.Platform), deref(item.ProblemKey), deref(item.Url), e.platform, e.key)
		}
	}
	for offset, input := range unrecognized {
		item := resolved.Items[len(recognized)+offset]
		if item.Recognized || item.Platform != nil || item.ProblemKey != nil || item.Url != nil {
			t.Errorf("item for %q = %+v, want recognized=false and null fields", input, item)
		}
	}

	// 力扣国际站明确拒绝（与 CN 站同 slug 也不得识别）。
	resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/problems/resolve",
		map[string]any{"urls": []string{"https://leetcode.com/problems/two-sum/"}})
	requireW4Status(t, resp, payload, http.StatusOK)
	var intl struct {
		Items []resolveItem `json:"items"`
	}
	if err := json.Unmarshal(payload, &intl); err != nil || len(intl.Items) != 1 {
		t.Fatalf("decode intl resolve: %v (%s)", err, payload)
	}
	if intl.Items[0].Recognized {
		t.Error("leetcode.com must be rejected (力扣仅中国站)")
	}

	// text 模式：按空白切分，能识别文本中的链接。
	resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/problems/resolve", map[string]any{
		"urls": []string{},
		"text": "https://codeforces.com/problemset/problem/4/A https://atcoder.jp/contests/abc300/tasks/abc300_a",
	})
	requireW4Status(t, resp, payload, http.StatusOK)
	var textResolved struct {
		Items []resolveItem `json:"items"`
	}
	if err := json.Unmarshal(payload, &textResolved); err != nil {
		t.Fatalf("decode text resolve: %v", err)
	}
	if len(textResolved.Items) != 2 || !textResolved.Items[0].Recognized || !textResolved.Items[1].Recognized {
		t.Errorf("text resolve items = %+v, want two recognized links", textResolved.Items)
	}

	// 空输入 400 INVALID_ARGUMENT（urls 与 text 都为空）。
	for _, body := range []map[string]any{
		{"urls": []string{}},
		{"urls": []string{}, "text": ""},
	} {
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/problems/resolve", body)
		requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	}

	// maxItems=50（urls 与 text 拆分后合计）：>50 条 → 400 INVALID_ARGUMENT，
	// 不静默截断（private.yaml#postProblemsResolve 明文；R30-1）。
	many := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		many = append(many, fmt.Sprintf("https://codeforces.com/problemset/problem/1679/%c", 'A'+i%6))
	}
	resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/problems/resolve", map[string]any{"urls": many})
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")

	// 边界另一侧：恰好 50 条仍 200 且逐条返回（上限是 >50 拒绝，不是 ≥50）。
	fifty := many[:50]
	resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/problems/resolve", map[string]any{"urls": fifty})
	requireW4Status(t, resp, payload, http.StatusOK)
	var atCap struct {
		Items []resolveItem `json:"items"`
	}
	if err := json.Unmarshal(payload, &atCap); err != nil {
		t.Fatalf("decode at-cap resolve: %v", err)
	}
	if len(atCap.Items) != 50 {
		t.Errorf("50 inputs items = %d, want 50", len(atCap.Items))
	}

	// 匿名 401。
	resp, payload = f.doAnonymous(t, http.MethodPost, "/api/problems/resolve",
		map[string]any{"urls": []string{"https://codeforces.com/problemset/problem/1/A"}})
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")

	// 无写库：行数完全不变。
	after := tableCounts(t, f, countTables)
	for i, table := range countTables {
		if before[i] != after[i] {
			t.Errorf("%s row count changed by problems/resolve: %d -> %d (接口必须无写库)", table, before[i], after[i])
		}
	}
}

// tableCounts returns the row counts of the given tables in one round trip each.
func tableCounts(t *testing.T, f *w4PermFixture, tables []string) []int {
	t.Helper()
	counts := make([]int, 0, len(tables))
	for _, table := range tables {
		var count int
		if err := f.conn.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		counts = append(counts, count)
	}
	return counts
}

// deref renders an optional string for failure messages.
func deref(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
}

var _ = strings.TrimSpace
